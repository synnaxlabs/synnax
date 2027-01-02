// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package graph tracks every calculated channel, its dependencies, and its inferred
// data type. It writes the status of each calculated channel.
package graph

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/coalesce"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// Changes is a batch of channel changes the Graph reconciles as a unit.
type Changes = gorp.TxReader[channel.Key, *channel.Channel]

// channelChange is one change to a channel. Value is the zero channel for a delete
// until keepDeletedName fills its name.
type channelChange struct {
	Key   channel.Key
	Value channel.Channel
	Kind  gorp.ChangeKind
}

// entryChanges returns batch as the changes that the Graph sends to its observers. A
// delete keeps the channel that batch holds for it, such as its name.
func entryChanges(batch []channelChange) Changes {
	return func(yield func(gorp.EntryChange[channel.Key, *channel.Channel]) bool) {
		for i := range batch {
			if !yield(gorp.EntryChange[channel.Key, *channel.Channel]{
				Key:   batch[i].Key,
				Value: &batch[i].Value,
				Kind:  batch[i].Kind,
			}) {
				return
			}
		}
	}
}

// updateOf returns the channelChange of an update to ch.
func updateOf(ch channel.Channel) channelChange {
	return channelChange{Key: ch.Key(), Value: ch, Kind: gorp.ChangeUpdate}
}

// changeOf returns the channelChange of ch.
func changeOf(ch gorp.EntryChange[channel.Key, *channel.Channel]) channelChange {
	c := channelChange{Key: ch.Key, Kind: ch.Kind}
	if ch.Value != nil {
		c.Value = *ch.Value
	}
	return c
}

type node struct {
	channel.Channel
	calculation calculation.Calculation
	deps        channel.Keys
	unresolved  []string
	invalid     bool
}

// Graph tracks all calculated channels, their dependency edges, and their inferred
// DataTypes. It subscribes to the channel observable and reactively re-inspects
// affected nodes when channels are created, updated, or deleted, or when a channel
// folder is renamed or moved.
//
// The Graph is the sole writer of calculated channel statuses. The calculation runtime
// reports through SetRuntimeStatus instead of writing the record itself.
type Graph struct {
	cfg        Config
	obs        observe.Observer[Changes]
	disconnect observe.Disconnect
	// guard orders Run against Close.
	guard lifetime.Guard
	// outputs maps the key of each calculation to the key of its output, so a delete of
	// a calculation, which carries no value, reaches its output.
	outputs struct {
		keys map[calculation.Key]channel.Key
		sync.Mutex
	}
	// changed reconciles the latest change to each channel that commits change, since a
	// reader of a commit must not commit.
	changed *coalesce.Worker[channel.Key, channelChange]
	// folders reconciles the channels under each channel folder that commits update.
	folders *coalesce.Worker[group.Key, group.Group]
	mu      struct {
		nodes            map[channel.Key]node
		dependents       map[channel.Key]set.Set[channel.Key]
		unresolvedByName map[string]set.Set[channel.Key]
		// rejected holds the channels reported through RejectDefinition.
		rejected set.Set[channel.Key]
		// reported holds the expression that the runtime ran for its last report on
		// each channel.
		reported map[channel.Key]string
		sync.RWMutex
	}
}

// Config configures a Graph.
type Config struct {
	// DB is the metadata database backing the channel table. It must be the same DB the
	// Channel service is configured with, so the graph can hydrate — retrieve, analyze,
	// and persist DataType repairs — within a single transaction consistent with the
	// channels it reads.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel is the service-layer channel service. The graph retrieves and writes
	// channels through its embedded distribution service and builds the Arc symbol
	// resolver (via resolver.New) used to analyze calculated channel expressions.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculation of each calculated channel, on the same DB. The
	// Graph reads the changes to calculations from it, so an edit of a calculation
	// re-inspects its output.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Status is used to publish error/clear statuses for calculated channels.
	//
	// [REQUIRED]
	Status *status.Service
	// Group is the group service, on the same DB. The Graph reads the changes to
	// channel folders from it, since a rename or a move of a folder changes the path of
	// each channel under it.
	//
	// [REQUIRED]
	Group *group.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[Config] = Config{}

func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("status", c.Status)
	v.NotNil("group", c.Group)
	return v.Error()
}

func (c Config) Override(other Config) Config {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Status = override.Nil(c.Status, other.Status)
	c.Group = override.Nil(c.Group, other.Group)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Open creates a Graph, hydrates it from all existing calculated channels, and
// subscribes to the changes to channels and channel folders. Run handles those changes.
func Open(ctx context.Context, cfgs ...Config) (*Graph, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	g := &Graph{cfg: cfg, obs: observe.New[Changes]()}
	g.mu.nodes = make(map[channel.Key]node)
	g.mu.dependents = make(map[channel.Key]set.Set[channel.Key])
	g.mu.unresolvedByName = make(map[string]set.Set[channel.Key])
	g.mu.rejected = make(set.Set[channel.Key])
	g.mu.reported = make(map[channel.Key]string)
	g.outputs.keys = make(map[calculation.Key]channel.Key)
	if err := g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return g.hydrate(ctx, tx)
	}); err != nil {
		return nil, err
	}
	if g.changed, err = coalesce.New(coalesce.Config[channel.Key, channelChange]{
		Handle: g.handleChanges,
		Merge:  keepDeletedName,
	}); err != nil {
		return nil, err
	}
	if g.folders, err = coalesce.New(coalesce.Config[group.Key, group.Group]{
		Handle: g.handleFolderChanges,
	}); err != nil {
		return nil, err
	}
	g.subscribe()
	return g, nil
}

// Run reconciles the Graph with the changes to channels, calculations, and folders
// since Open, until ctx ends. It then returns nil. A second Run, or a Run after Close,
// returns an error.
func (g *Graph) Run(ctx context.Context) error {
	if err := g.guard.Begin(); err != nil {
		return err
	}
	defer g.guard.End()
	eg, ctx := errgroup.WithContext(ctx)
	eg.Go(func() error { return g.changed.Run(ctx) })
	eg.Go(func() error { return g.folders.Run(ctx) })
	return eg.Wait()
}

// subscribe subscribes g to the changes to channels, folders, and calculations.
func (g *Graph) subscribe() {
	disconnectChannels := g.cfg.Channel.Observe().OnChange(
		func(_ context.Context, r Changes) {
			for ch := range r {
				g.changed.Add(ch.Key, changeOf(ch))
			}
		},
	)
	disconnectFolders := g.cfg.DB.Observe().OnChange(
		func(_ context.Context, c gorp.Commit) {
			for chg := range g.cfg.Group.Changes(c) {
				if chg.Kind == gorp.ChangeUpdate &&
					chg.Value.Scope == resource.TypeChannel {
					g.folders.Add(chg.Key, *chg.Value)
				}
			}
		},
	)
	disconnectCalculations := g.cfg.DB.Observe().OnChange(g.observeCalculations)
	g.disconnect = func() {
		disconnectCalculations()
		disconnectChannels()
		disconnectFolders()
	}
}

// Observe returns an observable that fires with a channel change batch after the Graph
// has reconciled it and committed the resulting statuses and node state. The batch also
// holds an update for each calculated channel the Graph re-inspected and found valid
// because a channel it reads changed. Subscribers that act on calculated channels must
// use this instead of the channel observable, so that their work runs against a
// reconciled graph and their status reports land after the Graph's own.
func (g *Graph) Observe() observe.Observable[Changes] { return g.obs }

// RejectDefinition persists a status the calculation runtime reports when it cannot
// compile or request the definition of the channel with the given key. The Graph then
// drops runtime reports for the channel until ClearRuntimeStatus.
func (g *Graph) RejectDefinition(
	ctx context.Context,
	key channel.Key,
	stat *calculation.Status,
) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mu.rejected.Add(key)
	return g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return g.writeStatus(ctx, tx, key, stat)
	})
}

// SetRuntimeStatus persists a status reported by the calculation runtime for the
// channel with the given key when the report changes the stored status. expression is
// the expression that the runtime ran, and the Graph clears the status once the
// calculation holds another. A success changes only a stored error or warning. Any
// other report changes a stored status with a different variant, message, or
// description. Routing runtime reports through the Graph keeps a single writer on the
// status record, so a report and a validity clear apply in submission order. The Graph
// drops a report for a deleted channel, and a report for a channel it holds as invalid
// or rejected: that record describes the channel definition. A report that changes
// nothing takes only the read lock of the DB.
func (g *Graph) SetRuntimeStatus(
	ctx context.Context,
	key channel.Key,
	expression string,
	stat *calculation.Status,
) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nd, ok := g.mu.nodes[key]; (ok && nd.invalid) || g.mu.rejected.Contains(key) {
		return nil
	}
	g.mu.reported[key] = expression
	var changed bool
	if err := g.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		stored, found, err := g.retrieveStatus(ctx, snap, key)
		changed = changes(stored, found, stat)
		return err
	}); err != nil || !changed {
		return err
	}
	if stat.Variant == status.VariantError {
		g.cfg.L.Warn(stat.String())
	} else {
		g.cfg.L.Info(stat.String())
	}
	return g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return g.writeStatus(ctx, tx, key, stat)
	})
}

func changes(stored calculation.Status, found bool, next *calculation.Status) bool {
	if next.Variant == status.VariantSuccess {
		return found && unhealthy(stored)
	}
	return !found || stored.Variant != next.Variant ||
		stored.Message != next.Message || stored.Description != next.Description
}

// unhealthy returns true for a status that the next output of its calculation clears.
func unhealthy(st calculation.Status) bool {
	return st.Variant == status.VariantError || st.Variant == status.VariantWarning
}

// Failed returns true when the stored status of the channel with the given key is an
// error or a warning, which the next output of its calculation clears.
func (g *Graph) Failed(ctx context.Context, key channel.Key) (bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var failed bool
	err := g.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		stored, found, err := g.retrieveStatus(ctx, snap, key)
		failed = found && unhealthy(stored)
		return err
	})
	return failed, err
}

func (g *Graph) retrieveStatus(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) (calculation.Status, bool, error) {
	c, ok, err := g.calculationOf(ctx, snap, key)
	if err != nil || !ok {
		return calculation.Status{}, false, err
	}
	return g.statusOf(ctx, snap, c)
}

// statusOf returns the stored status of c, and false when c has none.
func (g *Graph) statusOf(
	ctx context.Context,
	snap gorp.Snapshot,
	c calculation.Calculation,
) (calculation.Status, bool, error) {
	var stored calculation.Status
	err := g.cfg.Status.NewRetrieve[struct{}]().
		Where(status.MatchOwners[struct{}](calculation.ResourceID(c.Key))).
		Entry(&stored).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return stored, false, nil
	}
	return stored, err == nil, err
}

func (g *Graph) writeStatus(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	stat *calculation.Status,
) error {
	c, ok, err := g.calculationOf(ctx, tx, key)
	if err != nil {
		return err
	}
	if !ok {
		g.cfg.L.Debug("dropping runtime status for a deleted calculation",
			zap.Stringer("channel", key),
		)
		return nil
	}
	stat.Owner = new(calculation.ResourceID(c.Key))
	return g.cfg.Status.NewWriter(tx).Set(ctx, stat)
}

// AcceptDefinition acts as ClearRuntimeStatus for the channel with the given key when
// RejectDefinition rejected the channel. It keeps the status of a channel that is not
// rejected: a running calculation owns that record.
func (g *Graph) AcceptDefinition(ctx context.Context, key channel.Key) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.mu.rejected.Contains(key) {
		return nil
	}
	return g.clearRuntimeStatus(ctx, key)
}

// ClearRuntimeStatus removes the status record for the channel with the given key after
// the calculation runtime recovers. A node the Graph holds as invalid keeps its status,
// which describes the channel definition, not the runtime.
func (g *Graph) ClearRuntimeStatus(ctx context.Context, key channel.Key) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.clearRuntimeStatus(ctx, key)
}

func (g *Graph) clearRuntimeStatus(ctx context.Context, key channel.Key) error {
	g.mu.rejected.Remove(key)
	if nd, ok := g.mu.nodes[key]; ok && nd.invalid {
		return nil
	}
	return g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		c, ok, err := g.calculationOf(ctx, tx, key)
		if err != nil || !ok {
			return err
		}
		return g.cfg.Status.NewWriter(tx).
			DeleteOwned(ctx, calculation.ResourceID(c.Key))
	})
}

// calculationOf returns the calculation that writes the channel with key, as snap sees
// it, and false when none does.
func (g *Graph) calculationOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) (calculation.Calculation, bool, error) {
	calcs, err := g.cfg.Calculation.Outputs(ctx, snap, key)
	c, ok := calcs[key]
	return c, ok, err
}

// channelOf returns the channel of chg, and false when chg deletes it. A change of a
// calculation holds only the key of its output, so channelOf reads that channel from
// tx.
func (g *Graph) channelOf(
	ctx context.Context,
	tx gorp.Tx,
	chg channelChange,
) (channel.Channel, bool, error) {
	switch {
	case chg.Kind == gorp.ChangeDelete:
		return chg.Value, false, nil
	case chg.Value.Key() != 0:
		return chg.Value, true, nil
	default:
		return g.fetchChannel(ctx, tx, chg.Key)
	}
}

// fetchChannel returns the channel with key as tx sees it, and false when it does not
// exist. Each channel reads alone, so one that fails to read leaves the others.
func (g *Graph) fetchChannel(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
) (channel.Channel, bool, error) {
	var ch channel.Channel
	err := g.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return ch, false, nil
	}
	return ch, err == nil, err
}

// renameStatus gives the status of c the new display name of its output.
func (g *Graph) renameStatus(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
	name string,
) {
	err := g.cfg.Status.NewWriter(tx).
		RenameOwned(ctx, calculation.ResourceID(c.Key), name)
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		g.cfg.L.Warn(
			"failed to rename status for calculation",
			zap.Stringer("channel", c.Output),
			zap.Error(err),
		)
	}
}

// Close disconnects the graph from the channel and folder changes. Call it after Run
// returns: while Run runs, Close returns an error.
func (g *Graph) Close() error {
	if first, err := g.guard.Close(); !first || err != nil {
		return err
	}
	g.disconnect()
	return nil
}

// keepDeletedName keeps the name of a deleted channel when a change of its calculation
// follows the delete, so the Graph can still re-inspect the channels that name it.
func keepDeletedName(waiting, added channelChange) channelChange {
	if added.Value.Handle == "" {
		added.Value.Handle = waiting.Value.Handle
	}
	return added
}

// observeCalculations hands the output of each calculation that commit changes to the
// Graph, which inspects the output again with its stored calculation.
func (g *Graph) observeCalculations(_ context.Context, commit gorp.Commit) {
	g.outputs.Lock()
	defer g.outputs.Unlock()
	for c := range g.cfg.Calculation.Changes(commit) {
		output, ok := g.outputs.keys[c.Key]
		if c.Kind == gorp.ChangeDelete {
			delete(g.outputs.keys, c.Key)
		} else {
			output, ok = c.Value.Output, true
			g.outputs.keys[c.Key] = output
		}
		if ok {
			g.changed.Add(output, channelChange{Key: output, Kind: gorp.ChangeUpdate})
		}
	}
}

// hydrate inspects each stored calculation. It clears the status of each valid one,
// since no runtime report outlives its Core.
func (g *Graph) hydrate(ctx context.Context, tx gorp.Tx) error {
	var calcs []calculation.Calculation
	if err := g.cfg.Calculation.NewRetrieve().
		Entries(&calcs).
		Exec(ctx, tx); err != nil {
		return err
	}
	byOutput := make(map[channel.Key]calculation.Calculation, len(calcs))
	for _, c := range calcs {
		byOutput[c.Output] = c
		g.outputs.keys[c.Key] = c.Output
	}
	var channels []channel.Channel
	if len(calcs) > 0 {
		if err := g.cfg.Channel.NewRetrieve().
			Where(channel.MatchKeys(slices.Collect(maps.Keys(byOutput))...)).
			Entries(&channels).
			Exec(ctx, tx); err != nil {
			return err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.newPass(tx)
	for _, ch := range channels {
		if c := byOutput[ch.Key()]; p.inspect(ctx, ch, c) {
			g.clearNodeStatus(ctx, tx, c)
		}
	}
	p.inspectQueued(ctx)
	// The start fills the reads of a record that the upgrade or a later rename left
	// behind.
	var (
		calcWriter = g.cfg.Calculation.NewWriter(tx)
		invalid    int
	)
	for _, nd := range g.mu.nodes {
		if nd.invalid {
			invalid++
		} else if err := calcWriter.SetReads(ctx, nd.calculation, nd.deps); err != nil {
			return err
		}
	}
	channelWriter := g.cfg.Channel.NewWriter(tx)
	for key, nd := range p.retyped {
		if err := channelWriter.ChangeDataType(ctx, key, nd.DataType); err != nil {
			return err
		}
	}
	g.cfg.L.Info(
		"hydrated calculated channel graph",
		zap.Int("channels", len(channels)),
		zap.Int("invalid", invalid),
		zap.Int("repairs", len(p.retyped)),
	)
	return nil
}

// foldedPaths returns the path of each channel that batch creates or updates in a
// folder, as tx holds its folders, so that a calculation that reads it by path is
// reconciled. A channel at the top has its name as its path, and a delete heals
// nothing.
func foldedPaths(
	ctx context.Context,
	tx gorp.Tx,
	batch []channelChange,
) ([]string, error) {
	var folded []channel.Channel
	for _, chg := range batch {
		if chg.Kind != gorp.ChangeDelete && chg.Value.Group != nil {
			folded = append(folded, chg.Value)
		}
	}
	if len(folded) == 0 {
		return nil, nil
	}
	paths, err := channel.Paths(ctx, tx, folded)
	if err != nil {
		return nil, err
	}
	return channel.PathTexts(paths), nil
}

// handleChanges reconciles the Graph with the latest change to each channel.
func (g *Graph) handleChanges(
	ctx context.Context,
	latest map[channel.Key]channelChange,
) {
	g.reconcile(ctx, func(p *pass) error { return p.apply(ctx, latest) })
}

// handleFolderChanges reconciles the Graph with an update to each channel folder in
// latest, as an update to each channel under the folder: a rename or a move of a folder
// changes the path of each one.
func (g *Graph) handleFolderChanges(
	ctx context.Context,
	latest map[group.Key]group.Group,
) {
	g.reconcile(ctx, func(p *pass) error {
		var channels []channel.Channel
		if err := g.cfg.Channel.NewRetrieve().
			Where(channel.MatchWithin(slices.Collect(maps.Keys(latest))...)).
			Entries(&channels).
			Exec(ctx, p.tx); err != nil {
			return err
		}
		changes := make(map[channel.Key]channelChange, len(channels))
		for _, ch := range channels {
			changes[ch.Key()] = updateOf(ch)
		}
		return p.apply(ctx, changes)
	})
}

// reconcile brings the Graph up to date with the changes that apply gives to a pass. It
// then notifies the observers and writes the data types that changed.
func (g *Graph) reconcile(ctx context.Context, apply func(*pass) error) {
	var p *pass
	g.mu.Lock()
	err := g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		p = g.newPass(tx)
		if err := apply(p); err != nil {
			return err
		}
		p.inspectQueued(ctx)
		return nil
	})
	g.mu.Unlock()
	if err != nil {
		g.cfg.L.Error("failed to apply calculated channel changes", zap.Error(err))
		return
	}
	g.obs.Notify(ctx, entryChanges(p.batch))
	// Each data type has its own transaction, so one that fails leaves the others.
	for key, nd := range p.retyped {
		if err = g.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return g.retype(ctx, tx, nd)
		}); err != nil {
			g.cfg.L.Error(
				"failed to update channel data type",
				zap.Stringer("channel", key),
				zap.Error(err),
			)
		}
	}
}

// retype writes the data type of nd to its output, unless the calculation changed or
// went since the pass that inspected nd. A later pass handles that change.
func (g *Graph) retype(ctx context.Context, tx gorp.Tx, nd node) error {
	c, found, err := g.calculationOf(ctx, tx, nd.Key())
	if err != nil || !found || !reflect.DeepEqual(c, nd.calculation) {
		return err
	}
	return g.cfg.Channel.NewWriter(tx).ChangeDataType(ctx, nd.Key(), nd.DataType)
}

// pass inspects calculations in one transaction. The caller holds the lock of the
// Graph.
type pass struct {
	*Graph
	tx       gorp.Tx
	analyzer *compiler.Analyzer
	// queued holds the outputs of the calculations to inspect again.
	queued set.Set[channel.Key]
	// retyped holds the node of each output whose stored data type is wrong.
	retyped map[channel.Key]node
	// batch holds the changes for the observers of the Graph.
	batch []channelChange
}

func (g *Graph) newPass(tx gorp.Tx) *pass {
	return &pass{
		Graph: g,
		tx:    tx,
		analyzer: compiler.NewAnalyzer(resolver.ByReader(g.cfg.Channel, tx), tx).
			WithChannels(g.cfg.Channel, nil),
		queued:  make(set.Set[channel.Key]),
		retyped: make(map[channel.Key]node),
	}
}

// apply applies each change in latest and queues the calculations that it can affect.
func (p *pass) apply(
	ctx context.Context,
	latest map[channel.Key]channelChange,
) error {
	calcs, err := p.cfg.Calculation.Outputs(
		ctx, p.tx, slices.Collect(maps.Keys(latest))...,
	)
	if err != nil {
		return err
	}
	// texts holds the names and paths that a calculation may now resolve.
	var texts []string
	for key, chg := range latest {
		ch, found, err := p.channelOf(ctx, p.tx, chg)
		if err != nil {
			p.cfg.L.Warn(
				"failed to retrieve changed channel",
				zap.Stringer("channel", key),
				zap.Error(err),
			)
			continue
		}
		if found {
			p.batch = append(p.batch, updateOf(ch))
		} else {
			ch, chg.Kind = chg.Value, gorp.ChangeDelete
			p.batch = append(p.batch, chg)
		}
		if !found || ch.Group == nil {
			texts = append(texts, ch.Handle)
		}
		if c, calculated := calcs[key]; found && calculated {
			p.inspect(ctx, ch, c)
		} else {
			p.removeNode(key)
			delete(p.mu.reported, key)
			p.mu.rejected.Remove(key)
		}
		p.enqueueDependents(key)
	}
	paths, err := foldedPaths(ctx, p.tx, p.batch)
	if err != nil {
		return err
	}
	for _, text := range append(texts, paths...) {
		for key := range p.mu.unresolvedByName[text] {
			p.queued.Add(key)
		}
	}
	return nil
}

// inspectQueued inspects each queued calculation, and those that they queue, until none
// is left. It adds an update to the batch for each valid one. Calculations that read
// each other, which a v0.62 Core could store, can queue each other without end, so it
// stops after more rounds than any graph with no cycle needs.
func (p *pass) inspectQueued(ctx context.Context) {
	for round := 0; len(p.queued) > 0; round++ {
		if round > len(p.mu.nodes) {
			p.cfg.L.Warn(
				"the data types of calculations that read each other did not settle",
				zap.Stringers("channels", p.queued.Slice()),
			)
			p.dropUnsettled()
			return
		}
		keys := p.queued.Slice()
		p.queued = make(set.Set[channel.Key])
		p.cfg.L.Debug("reconciling dependent channels", zap.Int("count", len(keys)))
		calcs, err := p.cfg.Calculation.Outputs(ctx, p.tx, keys...)
		if err != nil {
			p.cfg.L.Warn(
				"failed to refetch calculations during reconciliation",
				zap.Error(err),
			)
			return
		}
		for key, c := range calcs {
			ch, found, err := p.fetchChannel(ctx, p.tx, key)
			if err != nil {
				p.cfg.L.Warn(
					"failed to refetch channel during reconciliation",
					zap.Stringer("channel", key),
					zap.Error(err),
				)
			} else if found && p.inspect(ctx, ch, c) {
				p.batch = append(p.batch, updateOf(ch))
			}
		}
	}
}

// dropUnsettled drops the new data type of each queued calculation and of those that
// read it, directly or through others. A write of one would start the next pass, which
// would not settle either.
func (p *pass) dropUnsettled() {
	dropped := make(set.Set[channel.Key])
	for len(p.queued) > 0 {
		for key := range p.queued {
			p.queued.Remove(key)
			if !dropped.Contains(key) {
				dropped.Add(key)
				delete(p.retyped, key)
				p.enqueueDependents(key)
			}
		}
	}
}

// inspect analyzes ch, the output of c, and stores its node and its status. It queues
// the dependents of ch when ch recovers or changes its data type. It returns false when
// c is not valid.
func (p *pass) inspect(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) bool {
	key := ch.Key()
	prev, tracked := p.mu.nodes[key]
	if !tracked {
		prev.Channel = ch
	}
	name := channel.DisplayName(ch)
	if channel.DisplayName(prev.Channel) != name {
		p.renameStatus(ctx, p.tx, c, name)
	}
	result, err := p.analyzer.AnalyzeExpression(
		ctx,
		ch,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Units,
		c.Reads...,
	)
	nd := node{
		Channel:     ch,
		calculation: c,
		deps:        result.Deps,
		unresolved:  result.Unresolved,
		invalid:     err != nil,
	}
	delete(p.retyped, key)
	if err == nil && result.ChanDataType != ch.DataType {
		nd.DataType = result.ChanDataType
		p.retyped[key] = nd
	}
	p.removeNode(key)
	p.addNode(nd)
	if err != nil {
		p.cfg.L.Info("calculated channel has invalid expression",
			zap.Stringer("channel", key),
			zap.String("name", ch.Handle),
			zap.Error(err),
		)
		p.setNodeStatus(ctx, p.tx, calculation.StatusFromError(c.Key, name, err))
		return false
	}
	p.cfg.L.Debug("calculated channel inspected",
		zap.Stringer("channel", key),
		zap.String("name", ch.Handle),
		zap.Stringers("deps", nd.deps),
		zap.String("data_type", string(nd.DataType)),
	)
	// The status of a runtime is stale once c no longer holds the expression that it
	// ran. With no report, that is the expression that the Graph held. A status of an
	// untracked node with no report is current.
	ran, known := p.mu.reported[key]
	if !known && tracked {
		ran, known = prev.calculation.Expression, true
	}
	if prev.invalid || (known && ran != c.Expression) {
		p.clearNodeStatus(ctx, p.tx, c)
	}
	if prev.invalid || prev.DataType != nd.DataType {
		p.enqueueDependents(key)
	}
	return true
}

func (g *Graph) setNodeStatus(
	ctx context.Context,
	tx gorp.Tx,
	stat *calculation.Status,
) {
	if err := g.cfg.Status.NewWriter(tx).Set(ctx, stat); err != nil {
		g.cfg.L.Warn(
			"failed to set error status for channel",
			zap.String("key", stat.Key),
			zap.Error(err),
		)
	}
}

func (g *Graph) clearNodeStatus(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
) {
	delete(g.mu.reported, c.Output)
	err := g.cfg.Status.NewWriter(tx).DeleteOwned(ctx, calculation.ResourceID(c.Key))
	if err != nil {
		g.cfg.L.Warn(
			"failed to clear status for channel",
			zap.Stringer("channel", c.Output),
			zap.Error(err),
		)
	}
}

func (g *Graph) removeNode(key channel.Key) {
	nd, ok := g.mu.nodes[key]
	if !ok {
		return
	}
	for _, dep := range nd.deps {
		g.mu.dependents[dep].Remove(key)
		if len(g.mu.dependents[dep]) == 0 {
			delete(g.mu.dependents, dep)
		}
	}
	for _, name := range nd.unresolved {
		g.mu.unresolvedByName[name].Remove(key)
		if len(g.mu.unresolvedByName[name]) == 0 {
			delete(g.mu.unresolvedByName, name)
		}
	}
	delete(g.mu.nodes, key)
}

func (g *Graph) addNode(nd node) {
	key := nd.Key()
	g.mu.nodes[key] = nd
	for _, dep := range nd.deps {
		if g.mu.dependents[dep] == nil {
			g.mu.dependents[dep] = make(set.Set[channel.Key])
		}
		g.mu.dependents[dep].Add(key)
	}
	for _, name := range nd.unresolved {
		if g.mu.unresolvedByName[name] == nil {
			g.mu.unresolvedByName[name] = make(set.Set[channel.Key])
		}
		g.mu.unresolvedByName[name].Add(key)
	}
}

func (p *pass) enqueueDependents(key channel.Key) {
	for dep := range p.mu.dependents[key] {
		p.queued.Add(dep)
	}
}
