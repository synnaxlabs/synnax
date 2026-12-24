// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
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
	alamos.Instrumentation
	db                     *gorp.DB
	svc                    *channel.Service
	groups                 *group.Service
	calculations           *calculation.Service
	status                 *status.Service
	obs                    observe.Observer[Changes]
	disconnect             observe.Disconnect
	disconnectCalculations observe.Disconnect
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
// subscribes to the changes to channels and channel folders for reactive updates.
func Open(ctx context.Context, cfgs ...Config) (*Graph, error) {
	cfg, err := config.New(Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	g := &Graph{
		Instrumentation: cfg.Instrumentation,
		db:              cfg.DB,
		svc:             cfg.Channel,
		groups:          cfg.Group,
		calculations:    cfg.Calculation,
		status:          cfg.Status,
		obs:             observe.New[Changes](),
	}
	g.mu.nodes = make(map[channel.Key]node)
	g.mu.dependents = make(map[channel.Key]set.Set[channel.Key])
	g.mu.unresolvedByName = make(map[string]set.Set[channel.Key])
	g.mu.rejected = make(set.Set[channel.Key])
	g.mu.reported = make(map[channel.Key]string)
	g.outputs.keys = make(map[calculation.Key]channel.Key)
	if err := g.db.WithTx(ctx, func(tx gorp.Tx) error {
		return g.hydrate(ctx, tx)
	}); err != nil {
		return nil, err
	}
	// ctx can end before the Graph closes.
	if g.changed, err = coalesce.Open(
		context.WithoutCancel(ctx),
		coalesce.Config[channel.Key, channelChange]{
			Handle: g.handleChanges,
			Merge:  keepDeletedName,
		},
	); err != nil {
		return nil, err
	}
	if g.folders, err = coalesce.Open(
		context.WithoutCancel(ctx),
		coalesce.Config[group.Key, group.Group]{Handle: g.handleFolderChanges},
	); err != nil {
		return nil, errors.Combine(err, g.changed.Close())
	}
	g.subscribe(cfg)
	return g, nil
}

// subscribe subscribes g to the changes to the channels, folders, and calculations of
// cfg.
func (g *Graph) subscribe(cfg Config) {
	disconnectChannels := cfg.Channel.Observe().OnChange(
		func(_ context.Context, r Changes) {
			for ch := range r {
				g.changed.Add(ch.Key, changeOf(ch))
			}
		},
	)
	disconnectFolders := cfg.DB.Observe().OnChange(
		func(_ context.Context, c gorp.Commit) {
			for chg := range cfg.Group.Changes(c) {
				if chg.Kind == gorp.ChangeUpdate &&
					chg.Value.Scope == resource.TypeChannel {
					g.folders.Add(chg.Key, *chg.Value)
				}
			}
		},
	)
	g.disconnect = func() {
		disconnectChannels()
		disconnectFolders()
	}
	g.disconnectCalculations = cfg.DB.Observe().OnChange(g.observeCalculations)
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
	return g.db.WithTx(ctx, func(tx gorp.Tx) error {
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
	if err := g.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		stored, found, err := g.retrieveStatus(ctx, snap, key)
		changed = changes(stored, found, stat)
		return err
	}); err != nil || !changed {
		return err
	}
	if stat.Variant == status.VariantError {
		g.L.Warn(stat.String())
	} else {
		g.L.Info(stat.String())
	}
	return g.db.WithTx(ctx, func(tx gorp.Tx) error {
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
	err := g.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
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
	err := g.status.NewRetrieve[struct{}]().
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
		g.L.Debug("dropping runtime status for a deleted calculation",
			zap.Stringer("channel", key),
		)
		return nil
	}
	stat.Owner = new(calculation.ResourceID(c.Key))
	return g.status.NewWriter(tx).Set(ctx, stat)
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
	return g.db.WithTx(ctx, func(tx gorp.Tx) error {
		c, ok, err := g.calculationOf(ctx, tx, key)
		if err != nil || !ok {
			return err
		}
		return g.status.NewWriter(tx).DeleteOwned(ctx, calculation.ResourceID(c.Key))
	})
}

// calculationOf returns the calculation that writes the channel with key, as snap sees
// it, and false when none does.
func (g *Graph) calculationOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) (calculation.Calculation, bool, error) {
	calcs, err := g.calculations.Outputs(ctx, snap, key)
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
	err := g.svc.NewRetrieve().Where(channel.MatchKeys(key)).Entry(&ch).Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return ch, false, nil
	}
	return ch, err == nil, err
}

// renameStatus gives the status of c the new name of its output.
func (g *Graph) renameStatus(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
	name string,
) {
	err := g.status.NewWriter(tx).RenameOwned(ctx, calculation.ResourceID(c.Key), name)
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		g.L.Warn(
			"failed to rename status for calculation",
			zap.Stringer("channel", c.Output),
			zap.Error(err),
		)
	}
}

// Close disconnects the graph from the channel and folder changes.
func (g *Graph) Close() error {
	g.disconnectCalculations()
	g.disconnect()
	return errors.Combine(g.changed.Close(), g.folders.Close())
}

// keepDeletedName keeps the name of a deleted channel when a change of its calculation
// follows the delete, so the Graph can still re-inspect the channels that name it.
func keepDeletedName(waiting, added channelChange) channelChange {
	if added.Value.Name == "" {
		added.Value.Name = waiting.Value.Name
	}
	return added
}

// observeCalculations hands the output of each calculation that commit changes to the
// Graph, which inspects the output again with its stored calculation.
func (g *Graph) observeCalculations(_ context.Context, commit gorp.Commit) {
	g.outputs.Lock()
	defer g.outputs.Unlock()
	for c := range g.calculations.Changes(commit) {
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

func (g *Graph) hydrate(ctx context.Context, tx gorp.Tx) error {
	h, err := g.loadHydration(ctx, tx)
	if err != nil {
		return err
	}
	g.L.Info("hydrating calculated channel graph", zap.Int("count", len(h.channels)))
	var (
		pass     int
		analyzer = g.newAnalyzer(tx)
	)
	for {
		changed := g.hydratePass(ctx, &h, analyzer)
		pass++
		if !changed {
			break
		}
		if pass > len(h.channels)+1 {
			g.L.Warn(
				"hydration fixpoint did not converge, breaking",
				zap.Int("pass", pass),
				zap.Int("channels", len(h.channels)),
			)
			break
		}
		g.L.Debug(
			"hydration fixpoint pass required another iteration",
			zap.Int("pass", pass),
			zap.Int("repairs", len(h.repairs)),
		)
	}
	if err := g.saveHydration(ctx, tx, h); err != nil {
		return err
	}
	g.mu.Lock()
	g.mu.nodes = h.nodes
	g.mu.dependents = h.dependents
	g.mu.unresolvedByName = h.unresolvedByName
	g.mu.Unlock()
	if err := g.saveRepairs(ctx, tx, h.repairs); err != nil {
		return err
	}
	g.L.Info(
		"hydration complete",
		zap.Int("channels", len(h.channels)),
		zap.Int("invalid", h.invalid),
		zap.Int("repairs", len(h.repairs)),
		zap.Int("passes", pass),
	)
	return nil
}

// hydration holds the calculated channels that hydrate loads, and the result of its
// last pass over them.
type hydration struct {
	byOutput map[channel.Key]calculation.Calculation
	// channels holds the output channels, with the data types of the repairs.
	channels []channel.Channel
	// repairs holds each channel whose data type a pass changed.
	repairs []channel.Channel
	// statuses holds the error status of each channel, or nil for a valid one.
	statuses map[channel.Key]*calculation.Status
	// invalid is the count of invalid channels.
	invalid          int
	nodes            map[channel.Key]node
	dependents       map[channel.Key]set.Set[channel.Key]
	unresolvedByName map[string]set.Set[channel.Key]
}

// loadHydration loads each calculation and its output channel, and sets the output of
// each calculation in g.
func (g *Graph) loadHydration(ctx context.Context, tx gorp.Tx) (hydration, error) {
	var calcs []calculation.Calculation
	if err := g.calculations.NewRetrieve().Entries(&calcs).Exec(ctx, tx); err != nil {
		return hydration{}, err
	}
	byOutput := make(map[channel.Key]calculation.Calculation, len(calcs))
	outputs := make([]channel.Key, len(calcs))
	for i, c := range calcs {
		byOutput[c.Output], outputs[i] = c, c.Output
		g.outputs.keys[c.Key] = c.Output
	}
	var channels []channel.Channel
	if len(outputs) > 0 {
		if err := g.svc.NewRetrieve().
			Where(channel.MatchKeys(outputs...)).
			Entries(&channels).
			Exec(ctx, tx); err != nil {
			return hydration{}, err
		}
	}
	return hydration{
		byOutput: byOutput,
		channels: channels,
		statuses: make(map[channel.Key]*calculation.Status),
	}, nil
}

// hydratePass inspects each channel of h and replaces the nodes of h. It reports
// whether it changed a data type, which another channel can depend on.
func (g *Graph) hydratePass(
	ctx context.Context,
	h *hydration,
	analyzer *compiler.Analyzer,
) (changed bool) {
	h.nodes = make(map[channel.Key]node)
	h.dependents = make(map[channel.Key]set.Set[channel.Key])
	h.unresolvedByName = make(map[string]set.Set[channel.Key])
	h.invalid = 0
	for i, ch := range h.channels {
		c := h.byOutput[ch.Key()]
		nd, err := g.inspectNode(ctx, ch, c, analyzer)
		if err != nil {
			h.statuses[ch.Key()] = calculation.StatusFromError(c.Key, ch.Name, err)
			h.invalid++
			g.L.Warn(
				"channel expression invalid",
				zap.Stringer("channel", ch.Key()),
				zap.String("name", ch.Name),
				zap.Error(err),
			)
		} else {
			h.statuses[ch.Key()] = nil
		}
		upsertNode(h.nodes, h.dependents, h.unresolvedByName, nd)
		if !nd.invalid && ch.DataType != nd.DataType {
			g.L.Info(
				"repairing channel DataType",
				zap.Stringer("channel", ch.Key()),
				zap.String("name", ch.Name),
				zap.String("old", string(ch.DataType)),
				zap.String("new", string(nd.DataType)),
			)
			h.channels[i].DataType = nd.DataType
			h.repairs = append(h.repairs, h.channels[i])
			changed = true
		}
	}
	return changed
}

// saveHydration writes the status and the reads of each calculation of h.
func (g *Graph) saveHydration(ctx context.Context, tx gorp.Tx, h hydration) error {
	for key, st := range h.statuses {
		if st != nil {
			g.setNodeStatus(ctx, tx, st)
		} else if err := g.status.NewWriter(tx).
			DeleteOwned(ctx, calculation.ResourceID(h.byOutput[key].Key)); err != nil {
			g.L.Warn(
				"failed to clear status for channel",
				zap.Stringer("channel", key),
				zap.Error(err),
			)
		}
	}
	// The start pass fills the reads of a record that the upgrade or a later rename
	// left behind.
	calcWriter := g.calculations.NewWriter(tx)
	for _, nd := range h.nodes {
		if nd.invalid {
			continue
		}
		if err := calcWriter.SetReads(ctx, nd.calculation, nd.deps); err != nil {
			return err
		}
	}
	return nil
}

// saveRepairs writes the data type of each of repairs.
func (g *Graph) saveRepairs(
	ctx context.Context,
	tx gorp.Tx,
	repairs []channel.Channel,
) error {
	if len(repairs) == 0 {
		return nil
	}
	g.L.Info(
		"persisting DataType repairs from hydration",
		zap.Int("count", len(repairs)),
	)
	w := g.svc.NewWriter(tx)
	for _, ch := range repairs {
		if err := w.ChangeDataType(ctx, ch.Key(), ch.DataType); err != nil {
			return err
		}
	}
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
	g.reconcile(ctx, func(context.Context, gorp.Tx) (
		map[channel.Key]channelChange,
		error,
	) {
		return latest, nil
	})
}

// handleFolderChanges reconciles the Graph with an update to each channel folder in
// latest, as an update to each channel under the folder: a rename or a move of a folder
// changes the path of each one.
func (g *Graph) handleFolderChanges(
	ctx context.Context,
	latest map[group.Key]group.Group,
) {
	g.reconcile(ctx, func(ctx context.Context, tx gorp.Tx) (
		map[channel.Key]channelChange,
		error,
	) {
		folders, err := g.subtree(ctx, tx, slices.Collect(maps.Keys(latest)))
		if err != nil {
			return nil, err
		}
		var channels []channel.Channel
		if err = g.svc.NewRetrieve().
			Where(channel.MatchGroups(folders...)).
			Entries(&channels).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		changes := make(map[channel.Key]channelChange, len(channels))
		for _, ch := range channels {
			changes[ch.Key()] = channelChange{
				Key:   ch.Key(),
				Value: ch,
				Kind:  gorp.ChangeUpdate,
			}
		}
		return changes, nil
	})
}

// subtree returns keys and the key of each folder under them, as tx holds them. It
// stops at a folder that it already passed, since an upgraded store can hold a cycle of
// folders.
func (g *Graph) subtree(
	ctx context.Context,
	tx gorp.Tx,
	keys []group.Key,
) ([]group.Key, error) {
	passed := set.New(keys...)
	for level := keys; len(level) > 0; {
		var children []group.Group
		if err := g.groups.NewRetrieve().
			Where(group.MatchParents(group.ResourceIDs(level)...)).
			Entries(&children).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		var next []group.Key
		for _, c := range children {
			if !passed.Contains(c.Key) {
				passed.Add(c.Key)
				next = append(next, c.Key)
			}
		}
		level = next
	}
	return passed.Slice(), nil
}

// reconcile reconciles the Graph with the channel changes that read returns from the
// transaction that it reconciles in.
func (g *Graph) reconcile(
	ctx context.Context,
	read func(context.Context, gorp.Tx) (map[channel.Key]channelChange, error),
) {
	var (
		updates []channel.Channel
		valid   []channel.Channel
		batch   []channelChange
	)
	g.mu.Lock()
	err := g.db.WithTx(ctx, func(tx gorp.Tx) error {
		latest, err := read(ctx, tx)
		if err != nil {
			return err
		}
		analyzer := g.newAnalyzer(tx)
		queued := make(set.Set[channel.Key])
		var unresolvedNames []string
		batch, unresolvedNames, updates, err = g.applyChanges(
			ctx, tx, latest, analyzer, queued,
		)
		if err != nil {
			return err
		}
		var reconciled []channel.Channel
		reconciled, valid = g.reconcileQueued(
			ctx, tx, queued, unresolvedNames, analyzer,
		)
		updates = append(updates, reconciled...)
		return nil
	})
	g.mu.Unlock()
	if err != nil {
		g.L.Error("failed to apply calculated channel changes", zap.Error(err))
		return
	}
	for _, ch := range valid {
		batch = append(batch, channelChange{
			Key:   ch.Key(),
			Value: ch,
			Kind:  gorp.ChangeUpdate,
		})
	}
	g.obs.Notify(ctx, entryChanges(batch))
	g.changeDataTypes(ctx, updates)
}

// applyChanges applies each change in latest to the Graph and adds the dependents to
// reconcile to queued. It returns the changes to notify, the names of the top-level
// channels and the paths of the channels in folders that a dependent may now resolve,
// and the calculated channels whose data types changed.
func (g *Graph) applyChanges(
	ctx context.Context,
	tx gorp.Tx,
	latest map[channel.Key]channelChange,
	analyzer *compiler.Analyzer,
	queued set.Set[channel.Key],
) ([]channelChange, []string, []channel.Channel, error) {
	calcs, err := g.calculations.Outputs(ctx, tx, slices.Collect(maps.Keys(latest))...)
	if err != nil {
		return nil, nil, nil, err
	}
	var (
		batch           []channelChange
		unresolvedNames []string
		updates         []channel.Channel
	)
	for _, chg := range latest {
		ch, found, err := g.channelOf(ctx, tx, chg)
		if err != nil {
			g.L.Warn(
				"failed to retrieve changed channel",
				zap.Stringer("channel", chg.Key),
				zap.Error(err),
			)
			continue
		}
		if !found {
			batch = append(batch, channelChange{
				Key:   chg.Key,
				Value: chg.Value,
				Kind:  gorp.ChangeDelete,
			})
			g.applyDelete(chg.Key, queued)
			if chg.Value.Name != "" {
				unresolvedNames = append(unresolvedNames, chg.Value.Name)
			}
			continue
		}
		batch = append(batch, channelChange{
			Key:   chg.Key,
			Value: ch,
			Kind:  gorp.ChangeUpdate,
		})
		if ch.Group == nil {
			unresolvedNames = append(unresolvedNames, ch.Name)
		}
		if update, changed := g.applyUpdate(
			ctx, tx, ch, calcs, analyzer, queued,
		); changed {
			updates = append(updates, update)
		}
	}
	paths, err := foldedPaths(ctx, tx, batch)
	if err != nil {
		return nil, nil, nil, err
	}
	return batch, append(unresolvedNames, paths...), updates, nil
}

// applyUpdate applies the update of the stored channel ch to the Graph and adds its
// dependents to queued. calcs maps the output of each calculation to the calculation.
// It returns ch with its new data type, and reports whether the data type changed.
func (g *Graph) applyUpdate(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
	analyzer *compiler.Analyzer,
	queued set.Set[channel.Key],
) (channel.Channel, bool) {
	key := ch.Key()
	prev, tracked := g.mu.nodes[key]
	c, calculated := calcs[key]
	if !calculated {
		delete(g.mu.reported, key)
		if tracked {
			g.removeNode(key)
			g.mu.rejected.Remove(key)
		}
		g.enqueueDependents(key, queued)
		return channel.Channel{}, false
	}
	var held *node
	if tracked {
		held = &prev
	}
	update, changed := g.applyCalculated(ctx, tx, ch, c, held, analyzer)
	g.enqueueDependents(key, queued)
	return update, changed
}

// applyDelete removes the node of the deleted channel with key and adds its dependents
// to queued.
func (g *Graph) applyDelete(key channel.Key, queued set.Set[channel.Key]) {
	g.L.Debug(
		"channel deleted, removing node and re-inspecting dependents",
		zap.Stringer("channel", key),
	)
	g.removeNode(key)
	delete(g.mu.reported, key)
	g.enqueueDependents(key, queued)
	g.mu.rejected.Remove(key)
}

// applyCalculated inspects the calculated channel ch with calculation c and stores its
// node. prev is the node that the Graph held for ch, or nil when it held none. It
// returns ch with its new data type, and reports whether the data type changed.
func (g *Graph) applyCalculated(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
	c calculation.Calculation,
	prev *node,
	analyzer *compiler.Analyzer,
) (channel.Channel, bool) {
	if prev != nil && prev.Name != ch.Name {
		g.renameStatus(ctx, tx, c, ch.Name)
	}
	nd, err := g.inspectNode(ctx, ch, c, analyzer)
	if err != nil {
		g.L.Info("calculated channel has invalid expression",
			zap.Stringer("channel", ch.Key()),
			zap.String("name", ch.Name),
			zap.Error(err),
		)
		g.setNodeStatus(ctx, tx, calculation.StatusFromError(c.Key, ch.Name, err))
	} else {
		g.L.Debug("calculated channel inspected",
			zap.Stringer("channel", ch.Key()),
			zap.String("name", ch.Name),
			zap.Stringers("deps", nd.deps),
		)
		var heldExpression *string
		if prev != nil {
			heldExpression = &prev.calculation.Expression
		}
		if (prev != nil && prev.invalid) || g.stale(ch.Key(), heldExpression, c) {
			g.clearNodeStatus(ctx, tx, c)
		}
	}
	changed := !nd.invalid && nd.DataType != ch.DataType
	if changed {
		g.L.Debug(
			"calculated channel DataType changed",
			zap.Stringer("channel", ch.Key()),
			zap.String("old", string(ch.DataType)),
			zap.String("new", string(nd.DataType)),
		)
	}
	g.upsertNode(nd)
	if !changed {
		return channel.Channel{}, false
	}
	return nd.Channel, true
}

// changeDataTypes writes the data type of each channel in updates, each in its own
// transaction. It logs each write that fails.
func (g *Graph) changeDataTypes(ctx context.Context, updates []channel.Channel) {
	if len(updates) == 0 {
		return
	}
	g.L.Info("updating channel data types", zap.Int("count", len(updates)))
	for _, ch := range updates {
		if err := g.db.WithTx(ctx, func(tx gorp.Tx) error {
			return g.svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), ch.DataType)
		}); err != nil {
			g.L.Error(
				"failed to update channel data type",
				zap.Stringer("channel", ch.Key()),
				zap.Error(err),
			)
		}
	}
}

func (g *Graph) setNodeStatus(
	ctx context.Context,
	tx gorp.Tx,
	stat *calculation.Status,
) {
	if err := g.status.NewWriter(tx).Set(ctx, stat); err != nil {
		g.L.Warn(
			"failed to set error status for channel",
			zap.String("key", stat.Key),
			zap.Error(err),
		)
	}
}

// stale reports whether the runtime status of c describes an expression that c no
// longer holds: the expression of the last report, or else held, the expression that
// the Graph held for the node. A status of an untracked node with no report is current.
func (g *Graph) stale(key channel.Key, held *string, c calculation.Calculation) bool {
	if reported, ok := g.mu.reported[key]; ok {
		return reported != c.Expression
	}
	return held != nil && *held != c.Expression
}

func (g *Graph) clearNodeStatus(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
) {
	delete(g.mu.reported, c.Output)
	err := g.status.NewWriter(tx).DeleteOwned(ctx, calculation.ResourceID(c.Key))
	if err != nil {
		g.L.Warn(
			"failed to clear status for channel",
			zap.Stringer("channel", c.Output),
			zap.Error(err),
		)
	}
}

func (g *Graph) newAnalyzer(tx gorp.Tx) *compiler.Analyzer {
	return compiler.NewAnalyzer(resolver.New(g.svc, tx), tx).WithChannels(g.svc, nil)
}

func (g *Graph) inspectNode(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
	analyzer *compiler.Analyzer,
) (node, error) {
	if ch.Key() == 0 {
		return node{}, errors.Newf("channel %q has no key, cannot inspect", ch.Name)
	}
	result, err := analyzer.AnalyzeExpression(
		ctx,
		ch,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
	nd := node{
		Channel:     ch,
		calculation: c,
		deps:        result.Deps,
		unresolved:  result.Unresolved,
	}
	if err == nil {
		nd.DataType = result.ChanDataType
	}
	nd.invalid = err != nil
	return nd, err
}

func (g *Graph) reconcileQueued(
	ctx context.Context,
	tx gorp.Tx,
	queued set.Set[channel.Key],
	unresolvedNames []string,
	analyzer *compiler.Analyzer,
) (updates, valid []channel.Channel) {
	g.enqueueUnresolved(unresolvedNames, queued)
	if len(queued) > 0 {
		g.L.Debug("reconciling dependent channels", zap.Int("count", len(queued)))
	}
	updates = make([]channel.Channel, 0)
	for len(queued) > 0 {
		next := make(set.Set[channel.Key])
		tracked := make([]channel.Key, 0, len(queued))
		for key := range queued {
			if _, ok := g.mu.nodes[key]; ok {
				tracked = append(tracked, key)
			}
		}
		calcs, err := g.calculations.Outputs(ctx, tx, tracked...)
		if err != nil {
			g.L.Warn(
				"failed to refetch calculations during reconciliation",
				zap.Error(err),
			)
			return updates, valid
		}
		for _, key := range tracked {
			c, calculated := calcs[key]
			if !calculated {
				continue
			}
			ch, retyped, ok := g.reconcileNode(ctx, tx, key, c, analyzer, next)
			if !ok {
				continue
			}
			valid = append(valid, ch)
			if retyped {
				updates = append(updates, g.mu.nodes[key].Channel)
			}
		}
		queued = next
	}
	return updates, valid
}

// reconcileNode inspects the calculated channel at key again, with its calculation c,
// and adds its dependents to next when they can change. It returns the stored channel
// and whether its data type changed, or false for ok when the channel is not valid.
// g.mu must be held.
func (g *Graph) reconcileNode(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	c calculation.Calculation,
	analyzer *compiler.Analyzer,
	next set.Set[channel.Key],
) (ch channel.Channel, retyped, ok bool) {
	refetched, found, err := g.fetchChannel(ctx, tx, key)
	if err != nil || !found {
		if err != nil {
			g.L.Warn(
				"failed to refetch channel during reconciliation",
				zap.Stringer("channel", key),
				zap.Error(err),
			)
		}
		return channel.Channel{}, false, false
	}
	nd := g.mu.nodes[key]
	oldInvalid, oldType := nd.invalid, nd.DataType
	newNode, err := g.inspectNode(ctx, refetched, c, analyzer)
	g.upsertNode(newNode)
	if err != nil {
		g.L.Info(
			"dependent channel became invalid after reconciliation",
			zap.Stringer("channel", key),
			zap.String("name", refetched.Name),
			zap.Error(err),
		)
		g.setNodeStatus(
			ctx,
			tx,
			calculation.StatusFromError(c.Key, refetched.Name, err),
		)
		return channel.Channel{}, false, false
	}
	if oldInvalid || g.stale(key, &nd.calculation.Expression, c) {
		g.clearNodeStatus(ctx, tx, c)
	}
	retyped = oldType != newNode.DataType
	if retyped {
		g.L.Debug(
			"dependent channel DataType changed during reconciliation",
			zap.Stringer("channel", key),
			zap.String("name", refetched.Name),
			zap.String("old", string(oldType)),
			zap.String("new", string(newNode.DataType)),
		)
	}
	if oldInvalid || retyped {
		g.enqueueDependents(key, next)
	}
	return refetched, retyped, true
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

func (g *Graph) upsertNode(node node) {
	g.removeNode(node.Key())
	upsertNode(g.mu.nodes, g.mu.dependents, g.mu.unresolvedByName, node)
}

func upsertNode(
	nodes map[channel.Key]node,
	dependents map[channel.Key]set.Set[channel.Key],
	unresolvedByName map[string]set.Set[channel.Key],
	nd node,
) {
	nodes[nd.Key()] = nd
	for _, dep := range nd.deps {
		if dependents[dep] == nil {
			dependents[dep] = make(set.Set[channel.Key])
		}
		dependents[dep].Add(nd.Key())
	}
	for _, name := range nd.unresolved {
		if unresolvedByName[name] == nil {
			unresolvedByName[name] = make(set.Set[channel.Key])
		}
		unresolvedByName[name].Add(nd.Key())
	}
}

func (g *Graph) enqueueDependents(key channel.Key, queued set.Set[channel.Key]) {
	for dep := range g.mu.dependents[key] {
		queued.Add(dep)
	}
}

func (g *Graph) enqueueUnresolved(names []string, queued set.Set[channel.Key]) {
	for _, name := range names {
		for key := range g.mu.unresolvedByName[name] {
			queued.Add(key)
		}
	}
}
