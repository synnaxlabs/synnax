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
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
type Changes = gorp.TxReader[channel.Key, channel.Channel]

// channelChange is one change to a channel.
type channelChange = gorp.EntryChange[channel.Key, channel.Channel]

type node struct {
	channel.Channel
	deps       channel.Keys
	unresolved []string
	invalid    bool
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
	db         *gorp.DB
	svc        *channel.Service
	groups     *group.Service
	status     *status.Service
	obs        observe.Observer[Changes]
	disconnect observe.Disconnect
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
	// resolver (via NewArcSymbolResolver) used to analyze calculated channel
	// expressions.
	//
	// [REQUIRED]
	Channel *channel.Service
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
	v := validate.New("service.channel.calculation.graph")
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("status", c.Status)
	v.NotNil("group", c.Group)
	return v.Error()
}

func (c Config) Override(other Config) Config {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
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
		status:          cfg.Status,
		obs:             observe.New[Changes](),
	}
	g.mu.nodes = make(map[channel.Key]node)
	g.mu.dependents = make(map[channel.Key]set.Set[channel.Key])
	g.mu.unresolvedByName = make(map[string]set.Set[channel.Key])
	g.mu.rejected = make(set.Set[channel.Key])
	if err := g.db.WithTx(ctx, func(tx gorp.Tx) error {
		return g.hydrate(ctx, tx)
	}); err != nil {
		return nil, err
	}
	// ctx can end before the Graph closes.
	if g.changed, err = coalesce.Open(
		context.WithoutCancel(ctx),
		coalesce.Config[channel.Key, channelChange]{Handle: g.handleChanges},
	); err != nil {
		return nil, err
	}
	if g.folders, err = coalesce.Open(
		context.WithoutCancel(ctx),
		coalesce.Config[group.Key, group.Group]{Handle: g.handleFolderChanges},
	); err != nil {
		return nil, errors.Combine(err, g.changed.Close())
	}
	disconnectChannels := cfg.Channel.Observe().OnChange(
		func(_ context.Context, r Changes) {
			for ch := range r {
				g.changed.Add(ch.Key, ch)
			}
		},
	)
	disconnectFolders := cfg.DB.Observe().OnChange(
		func(_ context.Context, c gorp.Commit) {
			for chg := range cfg.Group.Changes(c) {
				if chg.Kind == gorp.ChangeUpdate &&
					chg.Value.Scope == resource.TypeChannel {
					g.folders.Add(chg.Key, chg.Value)
				}
			}
		},
	)
	g.disconnect = func() {
		disconnectChannels()
		disconnectFolders()
	}
	return g, nil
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
// channel with the given key when the report changes the stored status. A success
// changes only a stored error. Any other report changes a stored status with a
// different variant, message, or description. Routing runtime reports through the Graph
// keeps a single writer on the status record, so a report and a validity clear apply in
// submission order. The Graph drops a report for a deleted channel, and a report for a
// channel it holds as invalid or rejected: that record describes the channel
// definition. A report that changes nothing takes only the read lock of the DB.
func (g *Graph) SetRuntimeStatus(
	ctx context.Context,
	key channel.Key,
	stat *calculation.Status,
) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nd, ok := g.mu.nodes[key]; (ok && nd.invalid) || g.mu.rejected.Contains(key) {
		return nil
	}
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
		return found && stored.Variant == status.VariantError
	}
	return !found || stored.Variant != next.Variant ||
		stored.Message != next.Message || stored.Description != next.Description
}

// Failed returns true when the stored status of the channel with the given key is an
// error.
func (g *Graph) Failed(ctx context.Context, key channel.Key) (bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var failed bool
	err := g.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		stored, found, err := g.retrieveStatus(ctx, snap, key)
		failed = found && stored.Variant == status.VariantError
		return err
	})
	return failed, err
}

func (g *Graph) retrieveStatus(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) (calculation.Status, bool, error) {
	var stored calculation.Status
	err := g.status.NewRetrieve[struct{}]().
		Where(status.MatchOwners[struct{}](channel.ResourceID(key))).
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
	exists, err := g.svc.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Exists(ctx, tx)
	if err != nil {
		return err
	}
	if !exists {
		g.L.Debug("dropping runtime status for a deleted channel",
			zap.Stringer("channel", key),
		)
		return nil
	}
	stat.Owner = new(channel.ResourceID(key))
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
// the calculation runtime recovers. A node the Graph holds as invalid keeps its status:
// that record describes the channel definition, not the runtime.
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
		return g.deleteStatus(ctx, tx, key)
	})
}

func (g *Graph) deleteStatus(ctx context.Context, tx gorp.Tx, key channel.Key) error {
	return g.status.NewWriter(tx).DeleteOwned(ctx, channel.ResourceID(key))
}

// Close disconnects the graph from the channel and folder changes.
func (g *Graph) Close() error {
	g.disconnect()
	return errors.Combine(g.changed.Close(), g.folders.Close())
}

func (g *Graph) hydrate(ctx context.Context, tx gorp.Tx) error {
	var channels []channel.Channel
	if err := g.svc.NewRetrieve().Where(
		channel.MatchCalculated(),
	).Entries(&channels).Exec(ctx, tx); err != nil {
		return err
	}
	g.L.Info("hydrating calculated channel graph", zap.Int("count", len(channels)))
	repairs := make([]channel.Channel, 0)
	var (
		pass int
		h    hydration
	)
	analyzer := g.newAnalyzer(tx)
	statuses := make(map[channel.Key]*calculation.Status)
	for {
		var passRepairs []channel.Channel
		h, passRepairs = g.hydratePass(ctx, tx, channels, analyzer, statuses)
		repairs = append(repairs, passRepairs...)
		pass++
		if len(passRepairs) == 0 {
			break
		}
		if pass > len(channels)+1 {
			g.L.Warn(
				"hydration fixpoint did not converge, breaking",
				zap.Int("pass", pass),
				zap.Int("channels", len(channels)),
			)
			break
		}
		g.L.Debug(
			"hydration fixpoint pass required another iteration",
			zap.Int("pass", pass),
			zap.Int("repairs", len(repairs)),
		)
	}
	for key, st := range statuses {
		if st != nil {
			g.setNodeStatus(ctx, tx, st)
		} else {
			g.clearNodeStatus(ctx, tx, key)
		}
	}
	g.mu.Lock()
	g.mu.nodes = h.nodes
	g.mu.dependents = h.dependents
	g.mu.unresolvedByName = h.unresolved
	g.mu.Unlock()
	if err := g.persistRepairs(ctx, tx, repairs); err != nil {
		return err
	}
	g.L.Info(
		"hydration complete",
		zap.Int("channels", len(channels)),
		zap.Int("invalid", h.invalid),
		zap.Int("repairs", len(repairs)),
		zap.Int("passes", pass),
	)
	return nil
}

// hydration is the graph that one hydration pass builds.
type hydration struct {
	nodes      map[channel.Key]node
	dependents map[channel.Key]set.Set[channel.Key]
	unresolved map[string]set.Set[channel.Key]
	// invalid is the number of channels with an invalid expression.
	invalid int
}

// hydratePass inspects each channel, records its status in statuses, and repairs the
// data type of each valid channel in place. It returns the graph it built and the
// channels it repaired.
func (g *Graph) hydratePass(
	ctx context.Context,
	tx gorp.Tx,
	channels []channel.Channel,
	analyzer *channel.CalculationAnalyzer,
	statuses map[channel.Key]*calculation.Status,
) (hydration, []channel.Channel) {
	h := hydration{
		nodes:      make(map[channel.Key]node),
		dependents: make(map[channel.Key]set.Set[channel.Key]),
		unresolved: make(map[string]set.Set[channel.Key]),
	}
	var repairs []channel.Channel
	for i, ch := range channels {
		nd, err := g.inspectNode(ctx, tx, ch, analyzer)
		if err != nil {
			statuses[ch.Key()] = calculation.StatusFromError(ch.Key(), ch.Name, err)
			h.invalid++
			g.L.Warn(
				"channel expression invalid",
				zap.Stringer("channel", ch.Key()),
				zap.String("name", ch.Name),
				zap.Error(err),
			)
		} else {
			statuses[ch.Key()] = nil
		}
		upsertNode(h.nodes, h.dependents, h.unresolved, nd)
		if !nd.invalid && ch.DataType != nd.DataType {
			g.L.Info(
				"repairing channel DataType",
				zap.Stringer("channel", ch.Key()),
				zap.String("name", ch.Name),
				zap.String("old", string(ch.DataType)),
				zap.String("new", string(nd.DataType)),
			)
			channels[i].DataType = nd.DataType
			repairs = append(repairs, channels[i])
		}
	}
	return h, repairs
}

func (g *Graph) persistRepairs(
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

// foldedPaths returns the path of each channel that latest creates or updates in a
// folder, as tx holds its folders, so that a calculation that reads it by path is
// reconciled. A channel at the top has its name as its path, and a delete heals
// nothing.
func foldedPaths(
	ctx context.Context,
	tx gorp.Tx,
	latest map[channel.Key]channelChange,
) ([]string, error) {
	var folded []channel.Channel
	for _, chg := range latest {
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
		batch = slices.Collect(maps.Values(latest))
		analyzer := g.newAnalyzer(tx)
		queued, unresolvedNames, applied := g.applyChanges(ctx, tx, latest, analyzer)
		paths, err := foldedPaths(ctx, tx, latest)
		if err != nil {
			return err
		}
		unresolvedNames = append(unresolvedNames, paths...)
		var reconciled []channel.Channel
		reconciled, valid = g.reconcileQueued(
			ctx, tx, queued, unresolvedNames, analyzer,
		)
		updates = slices.Concat(applied, reconciled)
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
	g.obs.Notify(ctx, slices.Values(batch))
	g.changeDataTypes(ctx, updates)
}

// applyChanges applies each change in latest to the Graph. It returns the dependents to
// reconcile, the names of the top-level channels that a dependent may now resolve, and
// the calculations whose definitions changed.
func (g *Graph) applyChanges(
	ctx context.Context,
	tx gorp.Tx,
	latest map[channel.Key]channelChange,
	analyzer *channel.CalculationAnalyzer,
) (set.Set[channel.Key], []string, []channel.Channel) {
	var (
		queued          = make(set.Set[channel.Key])
		unresolvedNames []string
		updates         []channel.Channel
	)
	for _, chg := range latest {
		ch := chg.Value
		if chg.Kind == gorp.ChangeDelete {
			g.applyDelete(ctx, tx, chg, queued)
			if ch.Name != "" {
				unresolvedNames = append(unresolvedNames, ch.Name)
			}
			continue
		}
		if ch.Group == nil {
			unresolvedNames = append(unresolvedNames, ch.Name)
		}
		if ch.IsCalculated() {
			if update, changed := g.applyCalculated(ctx, tx, chg, analyzer); changed {
				updates = append(updates, update)
			}
		}
		g.enqueueDependents(ch.Key(), queued)
	}
	return queued, unresolvedNames, updates
}

// applyDelete removes the node of the channel that chg deletes and enqueues its
// dependents into queued.
func (g *Graph) applyDelete(
	ctx context.Context,
	tx gorp.Tx,
	chg channelChange,
	queued set.Set[channel.Key],
) {
	g.L.Debug(
		"channel deleted, removing node and re-inspecting dependents",
		zap.Stringer("channel", chg.Key),
	)
	if _, tracked := g.mu.nodes[chg.Key]; tracked {
		g.clearNodeStatus(ctx, tx, chg.Key)
	}
	g.removeNode(chg.Key)
	g.enqueueDependents(chg.Key, queued)
	g.mu.rejected.Remove(chg.Key)
}

// applyCalculated inspects the calculated channel that chg sets and stores its node. It
// returns the channel with its new data type, and reports whether the data type
// changed.
func (g *Graph) applyCalculated(
	ctx context.Context,
	tx gorp.Tx,
	chg channelChange,
	analyzer *channel.CalculationAnalyzer,
) (channel.Channel, bool) {
	ch := chg.Value
	nd, err := g.inspectNode(ctx, tx, ch, analyzer)
	if err != nil {
		g.L.Info("calculated channel has invalid expression",
			zap.Stringer("channel", ch.Key()),
			zap.String("name", ch.Name),
			zap.Error(err),
		)
		g.setNodeStatus(ctx, tx, calculation.StatusFromError(ch.Key(), ch.Name, err))
	} else {
		g.L.Debug("calculated channel inspected",
			zap.Stringer("channel", ch.Key()),
			zap.String("name", ch.Name),
			zap.Stringers("deps", nd.deps),
		)
		// An update to an untracked node holds a coalesced create, so the expression a
		// runtime status describes may be gone.
		prev, ok := g.mu.nodes[ch.Key()]
		if (!ok && chg.Kind == gorp.ChangeUpdate) ||
			(ok && (prev.invalid || prev.Expression != ch.Expression)) {
			g.clearNodeStatus(ctx, tx, ch.Key())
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

func (g *Graph) clearNodeStatus(ctx context.Context, tx gorp.Tx, key channel.Key) {
	if err := g.deleteStatus(ctx, tx, key); err != nil {
		g.L.Warn(
			"failed to clear status for channel",
			zap.Stringer("channel", key),
			zap.Error(err),
		)
	}
}

func (g *Graph) newAnalyzer(tx gorp.Tx) *channel.CalculationAnalyzer {
	return channel.NewCalculationAnalyzer(g.svc.NewArcSymbolResolver(tx), parser.Config{
		AllowDashedNames: !g.svc.ShouldValidateNames(),
	})
}

func (g *Graph) inspectNode(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
	analyzer *channel.CalculationAnalyzer,
) (node, error) {
	if analyzer == nil {
		analyzer = g.newAnalyzer(tx)
	}
	if ch.Key() == 0 {
		return node{}, errors.Newf("channel %q has no key, cannot inspect", ch.Name)
	}
	result, err := analyzer.Analyze(ctx, ch)
	nd := node{Channel: ch}
	if err == nil {
		nd.DataType = result.ChanDataType
		nd.deps = result.Deps
	} else {
		nd.unresolved = result.Unresolved
	}
	nd.invalid = err != nil
	return nd, err
}

func (g *Graph) reconcileQueued(
	ctx context.Context,
	tx gorp.Tx,
	queued set.Set[channel.Key],
	unresolvedNames []string,
	analyzer *channel.CalculationAnalyzer,
) (updates, valid []channel.Channel) {
	g.enqueueUnresolved(unresolvedNames, queued)
	if len(queued) > 0 {
		g.L.Debug("reconciling dependent channels", zap.Int("count", len(queued)))
	}
	updates = make([]channel.Channel, 0)
	for len(queued) > 0 {
		next := make(set.Set[channel.Key])
		for key := range queued {
			nd, ok := g.mu.nodes[key]
			if !ok {
				continue
			}
			refetched, ok := g.refetch(ctx, tx, nd.Channel)
			if !ok {
				continue
			}
			newNode, err := g.inspectNode(ctx, tx, refetched, analyzer)
			oldInvalid := nd.invalid
			oldType := nd.DataType
			g.upsertNode(newNode)
			if err != nil {
				g.setInvalidDependent(ctx, tx, refetched, err)
				continue
			}
			valid = append(valid, refetched)
			if oldInvalid || refetched.Expression != nd.Expression {
				g.clearNodeStatus(ctx, tx, key)
			}
			if oldInvalid || oldType != newNode.DataType {
				if oldType != newNode.DataType {
					g.L.Debug(
						"dependent channel DataType changed during reconciliation",
						zap.Stringer("channel", key),
						zap.String("name", refetched.Name),
						zap.String("old", string(oldType)),
						zap.String("new", string(newNode.DataType)),
					)
					updates = append(updates, newNode.Channel)
				}
				g.enqueueDependents(key, next)
			}
		}
		queued = next
	}
	return updates, valid
}

func (g *Graph) setInvalidDependent(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
	err error,
) {
	g.L.Info(
		"dependent channel became invalid after reconciliation",
		zap.Stringer("channel", ch.Key()),
		zap.String("name", ch.Name),
		zap.Error(err),
	)
	g.setNodeStatus(ctx, tx, calculation.StatusFromError(ch.Key(), ch.Name, err))
}

// refetch retrieves the stored copy of ch. It logs a failed retrieve and reports
// whether the retrieve succeeded.
func (g *Graph) refetch(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
) (channel.Channel, bool) {
	key := ch.Key()
	if err := g.svc.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, tx); err != nil {
		g.L.Warn(
			"failed to refetch channel during reconciliation",
			zap.Stringer("channel", key),
			zap.Error(err),
		)
		return channel.Channel{}, false
	}
	return ch, true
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
