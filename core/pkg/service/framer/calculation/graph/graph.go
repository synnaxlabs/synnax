// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package graph tracks the calculated channels that run and their dependencies. It puts
// calculations that read the same channels into one group.
package graph

import (
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Config configures a Graph.
type Config struct {
	// Channel resolves and retrieves calculated channels and builds the Arc symbol
	// resolver used to compile their expressions.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation holds the calculations that the graph compiles.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// DB holds the channels that the graph compiles.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Compile compiles a calculated channel. It is injectable for testing.
	//
	// [OPTIONAL] - defaults to compiler.Compile.
	Compile func(context.Context, *gorp.DB, ...compiler.Config) (compiler.Module, error)
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[Config] = Config{}

// ErrCycle is returned by Add and Update when a calculated channel reads itself through
// other calculated channels.
var ErrCycle = errors.New("circular dependency detected")

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Compile = override.Nil(c.Compile, other.Compile)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("db", c.DB)
	return v.Error()
}

// node is a calculated channel of the graph.
type node struct {
	module compiler.Module
	// calcDeps are the reads that were calculated when the graph linked them. The node
	// counts in depCount of each.
	calcDeps channel.Keys
	// baseDeps are the concrete channels the channel reads, directly or through other
	// calculated channels. No code changes a set in place, so copies of a node share
	// it.
	baseDeps      set.Set[channel.Key]
	groupID       int
	explicitCount int
	depCount      int
}

type group struct {
	// baseDeps holds at least the base dependencies of each member. No code changes a
	// set in place, so copies of a group share it.
	baseDeps set.Set[channel.Key]
	members  set.Set[channel.Key]
}

// Graph holds the calculated channels that run, each compiled, with the calculated
// channels they read. It is not safe for concurrent use.
type Graph struct {
	cfg    Config
	nodes  map[channel.Key]*node
	groups map[int]*group
	// examined holds the channels that the graph read since the last call of
	// TakeExamined, including ones that a failed Add or Update left out.
	examined    set.Set[channel.Key]
	nextGroupID int
}

// New creates a new Graph with the provided configuration.
func New(cfgs ...Config) (*Graph, error) {
	cfg, err := config.New(Config{Compile: compiler.Compile}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Graph{
		cfg:      cfg,
		nodes:    make(map[channel.Key]*node),
		groups:   make(map[int]*group),
		examined: make(set.Set[channel.Key]),
	}, nil
}

// Add compiles ch, which c writes, and its dependencies, then assigns ch to a group.
// Increments the explicit reference count for ch. A failed Add leaves the graph as it
// was.
func (g *Graph) Add(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) (err error) {
	if _, ok := g.nodes[ch.Key()]; !ok {
		defer g.restoreOnError(&err)()
		if err = g.add(ctx, ch, c); err != nil {
			return err
		}
	}
	g.nodes[ch.Key()].explicitCount++
	return nil
}

// restoreOnError saves the state of the graph. The returned function restores that
// state when *err is not nil.
func (g *Graph) restoreOnError(err *error) func() {
	nodes := make(map[channel.Key]*node, len(g.nodes))
	for k, n := range g.nodes {
		saved := *n
		nodes[k] = &saved
	}
	groups := make(map[int]*group, len(g.groups))
	for k, gr := range g.groups {
		groups[k] = &group{baseDeps: gr.baseDeps, members: gr.members.Copy()}
	}
	nextGroupID := g.nextGroupID
	return func() {
		if *err != nil {
			g.nodes, g.groups, g.nextGroupID = nodes, groups, nextGroupID
		}
	}
}

// add compiles ch, which the graph does not hold, adds it with the calculated channels
// that it reads, and assigns it to a group.
func (g *Graph) add(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) error {
	g.examined.Add(ch.Key())
	mod, err := g.compile(ctx, ch, c)
	if err != nil {
		return errors.Wrapf(err, "failed to compile calculated channel %s", ch)
	}
	n := &node{}
	g.nodes[ch.Key()] = n
	if err = g.link(ctx, n, mod); err != nil {
		return err
	}
	n.groupID = g.assignToGroup(n.baseDeps, n.calcDeps)
	g.groups[n.groupID].members.Add(ch.Key())
	g.cfg.L.Debug(
		"channel added to graph",
		zap.Stringer("channel", ch.Key()),
		zap.Stringers("calculated_dependencies", n.calcDeps),
		zap.Stringers("base_dependencies", n.baseDeps.Slice()),
		zap.Int("group_id", n.groupID),
	)
	return nil
}

// link sets mod as the module of n, a node of the graph. It adds each calculated
// channel that mod reads to the graph and counts n as its dependent. It leaves the
// counts of the former dependencies of n.
func (g *Graph) link(ctx context.Context, n *node, mod compiler.Module) error {
	key := mod.Channel.Key()
	n.module, n.calcDeps = mod, nil
	channels, calcs, err := g.fetchChannels(ctx, mod.Dependencies.Reads.Slice())
	if err != nil {
		return errors.Wrap(err, "failed to retrieve dependency channels")
	}
	for _, ch := range channels {
		c, ok := calcs[ch.Key()]
		if !ok {
			continue
		}
		if g.reads(ch.Key(), key) {
			return errors.Wrapf(ErrCycle, "channel %v", key)
		}
		if _, ok = g.nodes[ch.Key()]; !ok {
			if err = g.add(ctx, ch, c); err != nil {
				return errors.Wrapf(
					err,
					"failed to add calculated dependency %v",
					ch.Key(),
				)
			}
		}
		g.nodes[ch.Key()].depCount++
		n.calcDeps = append(n.calcDeps, ch.Key())
	}
	g.resolveBase(n)
	return nil
}

// reads returns true when source is target, or reads it directly or through other
// channels of the graph. It examines the channels between them, since an edit of any
// one can end the read.
func (g *Graph) reads(source, target channel.Key) bool {
	visited := make(set.Set[channel.Key])
	var visit func(channel.Key) bool
	visit = func(key channel.Key) bool {
		if key == target {
			return true
		}
		n, ok := g.nodes[key]
		if !ok || visited.Contains(key) {
			return false
		}
		visited.Add(key)
		for read := range n.module.Dependencies.Reads {
			if visit(read) {
				return true
			}
		}
		// A dependent that Update compiled again keeps its former links until its own
		// Update.
		return slices.ContainsFunc(n.calcDeps, visit)
	}
	if !visit(source) {
		return false
	}
	g.examined.Add(visited.Slice()...)
	return true
}

// resolveBase sets the base dependencies of n from its reads and those of its
// calculated dependencies.
func (g *Graph) resolveBase(n *node) {
	base := set.New(n.module.Dependencies.Reads.Slice()...)
	base.Remove(n.calcDeps...)
	for _, dep := range n.calcDeps {
		base.Add(g.nodes[dep].baseDeps.Slice()...)
	}
	n.baseDeps = base
}

// Update recompiles ch with c, the calculation that now writes it, and updates its
// dependencies and group assignment. Preserves reference counts - use this when a
// channel's calculation changes but the same users are still requesting it. If the
// channel's DataType or clock changes, all downstream channels that depend on it are
// recompiled in topological order. A failed Update leaves the graph as it was.
func (g *Graph) Update(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) (err error) {
	n, ok := g.nodes[ch.Key()]
	if !ok {
		return errNotFound(ch.Key())
	}
	defer g.restoreOnError(&err)()
	mod, err := g.compile(ctx, ch, c)
	if err != nil {
		return errors.Wrapf(err, "failed to compile calculated channel %s", ch)
	}
	dependents := g.Dependents(ch.Key())
	if old := n.module; old.Channel.DataType != mod.Channel.DataType ||
		!sameClock(old, mod) {
		if err = g.recompile(ctx, dependents); err != nil {
			return err
		}
	}
	former := n.calcDeps
	if err = g.link(ctx, n, mod); err != nil {
		return err
	}
	for _, dep := range former {
		g.nodes[dep].depCount--
		g.release(dep)
	}
	for _, key := range dependents {
		g.resolveBase(g.nodes[key])
	}
	g.regroup(n, dependents)
	return nil
}

// sameClock returns true when a reader of the output of a compiles the same as one of
// the output of b. A module with a primary input and no clock takes the clocks of its
// input as it runs.
func sameClock(a, b compiler.Module) bool {
	return a.Clock == b.Clock && (a.Primary == 0) == (b.Primary == 0)
}

// recompile compiles each channel of keys, dependencies first, with the calculation
// that now writes it. It leaves out one that no calculation writes.
func (g *Graph) recompile(ctx context.Context, keys channel.Keys) error {
	if len(keys) == 0 {
		return nil
	}
	channels, calcs, err := g.fetchChannels(ctx, keys)
	if err != nil {
		return errors.Wrap(err, "failed to fetch dependent channels for recompilation")
	}
	byKey := lo.KeyBy(channels, channel.Channel.Key)
	for _, key := range keys {
		c, ok := calcs[key]
		if !ok {
			continue
		}
		mod, err := g.compile(ctx, byKey[key], c)
		if err != nil {
			return errors.Wrapf(
				err,
				"failed to recompile dependent channel %s",
				byKey[key],
			)
		}
		g.nodes[key].module = mod
	}
	return nil
}

// Dependents returns the calculated channels that read root, a calculated channel,
// directly or through others, dependencies first. It returns none for a channel that
// the graph does not hold.
func (g *Graph) Dependents(root channel.Key) channel.Keys {
	found := make(set.Set[channel.Key])
	for queue := (channel.Keys{root}); len(queue) > 0; queue = queue[1:] {
		for key, n := range g.nodes {
			if !found.Contains(key) && slices.Contains(n.calcDeps, queue[0]) {
				found.Add(key)
				queue = append(queue, key)
			}
		}
	}
	return g.sorted(found)
}

// sorted returns keys, which the graph holds, with each channel after the ones it
// reads. The order is the same on each call for the same channels.
func (g *Graph) sorted(keys set.Set[channel.Key]) channel.Keys {
	var (
		visited = make(set.Set[channel.Key], len(keys))
		ordered = make(channel.Keys, 0, len(keys))
		visit   func(set.Set[channel.Key])
	)
	visit = func(next set.Set[channel.Key]) {
		for _, key := range slices.Sorted(maps.Keys(next)) {
			if keys.Contains(key) && !visited.Contains(key) {
				visited.Add(key)
				visit(g.nodes[key].module.Dependencies.Reads)
				ordered = append(ordered, key)
			}
		}
	}
	visit(keys)
	return ordered
}

// regroup moves n to the group that its dependencies now need, with dependents, the
// channels that read it. A calculation stays in its group while its reads fit, so an
// update that changes no read moves nothing.
func (g *Graph) regroup(n *node, dependents channel.Keys) {
	key, former := n.module.Channel.Key(), n.groupID
	if len(n.calcDeps) > 0 || !n.baseDeps.IsSubsetOf(g.groups[former].baseDeps) {
		n.groupID = g.assignToGroup(n.baseDeps, n.calcDeps)
	}
	if n.groupID != former {
		g.leaveGroup(key, former)
		g.groups[n.groupID].members.Add(key)
		g.resolveGroupBase(former)
		g.mergeGroups(append(dependents, key))
	}
	g.resolveGroupBase(n.groupID)
}

// leaveGroup removes key from the group with the given ID, and the group when it has
// no other member. It does nothing when the group merged into another one.
func (g *Graph) leaveGroup(key channel.Key, id int) {
	gr, ok := g.groups[id]
	if !ok {
		return
	}
	if gr.members.Remove(key); len(gr.members) == 0 {
		delete(g.groups, id)
	}
}

// resolveGroupBase sets the base dependencies of the group with the given ID, if it
// exists, to those of its members.
func (g *Graph) resolveGroupBase(id int) {
	gr, ok := g.groups[id]
	if !ok {
		return
	}
	gr.baseDeps = make(set.Set[channel.Key])
	for member := range gr.members {
		gr.baseDeps.Add(g.nodes[member].baseDeps.Slice()...)
	}
}

// assignToGroup returns the group for a channel with the given dependencies. A channel
// that reads calculated channels joins their group, merging their groups when they
// differ. Otherwise, it joins the best-fit group by base dependencies or a new one.
func (g *Graph) assignToGroup(
	baseDeps set.Set[channel.Key],
	calcDeps channel.Keys,
) int {
	if len(calcDeps) > 0 {
		id := g.mergeGroups(calcDeps)
		g.groups[id].baseDeps = union(g.groups[id].baseDeps, baseDeps)
		return id
	}
	best, smallest := -1, 0
	for id, gr := range g.groups {
		if !baseDeps.IsSubsetOf(gr.baseDeps) && !gr.baseDeps.IsSubsetOf(baseDeps) {
			continue
		}
		diff := max(len(gr.baseDeps), len(baseDeps)) -
			min(len(gr.baseDeps), len(baseDeps))
		if best < 0 || diff < smallest {
			best, smallest = id, diff
		}
	}
	if best < 0 {
		best = g.nextGroupID
		g.nextGroupID++
		g.groups[best] = &group{members: make(set.Set[channel.Key])}
	}
	g.groups[best].baseDeps = union(g.groups[best].baseDeps, baseDeps)
	return best
}

func union(a, b set.Set[channel.Key]) set.Set[channel.Key] {
	return set.New(a.Slice()...).Add(b.Slice()...)
}

// mergeGroups moves every member of the groups of the given channels into the
// lowest-numbered of those groups and returns its ID. Each key must be in the graph.
func (g *Graph) mergeGroups(keys channel.Keys) int {
	ids := make(set.Set[int], len(keys))
	for _, key := range keys {
		ids.Add(g.nodes[key].groupID)
	}
	target := slices.Min(ids.Slice())
	into := g.groups[target]
	for id := range ids.Remove(target) {
		source := g.groups[id]
		for member := range source.members {
			g.nodes[member].groupID = target
			into.members.Add(member)
		}
		into.baseDeps = union(into.baseDeps, source.baseDeps)
		delete(g.groups, id)
		g.cfg.L.Debug("group merged", zap.Int("source", id), zap.Int("target", target))
	}
	return target
}

// CalculateGrouped returns all modules grouped by their assigned group keys.
// Modules within each group are sorted in topological order (dependencies first).
func (g *Graph) CalculateGrouped() map[int][]compiler.Module {
	return lo.MapValues(g.groups, func(gr *group, _ int) []compiler.Module {
		return g.modules(gr.members)
	})
}

// CalculateFlat returns all modules in a flat list sorted in topological order
// (dependencies first). Unlike CalculateGrouped, this does not group modules and
// returns a single sorted list. The order is the same on each call for the same
// channels.
func (g *Graph) CalculateFlat() []compiler.Module {
	return g.modules(g.CalculatedKeys())
}

// modules returns the modules of keys, dependencies first.
func (g *Graph) modules(keys set.Set[channel.Key]) []compiler.Module {
	return lo.Map(g.sorted(keys), func(key channel.Key, _ int) compiler.Module {
		return g.nodes[key].module
	})
}

// TakeExamined returns the keys of the channels that the graph read since the last call
// of TakeExamined, including ones that a failed Add or Update left out.
func (g *Graph) TakeExamined() set.Set[channel.Key] {
	examined := g.examined
	g.examined = make(set.Set[channel.Key])
	return examined
}

// CalculatedKeys returns the keys of all calculated channels that the graph holds.
func (g *Graph) CalculatedKeys() set.Set[channel.Key] {
	return set.New(slices.Collect(maps.Keys(g.nodes))...)
}

// Requests returns the number of requests that the graph holds for the calculated
// channel with the given key.
func (g *Graph) Requests(key channel.Key) int {
	if n, ok := g.nodes[key]; ok {
		return n.explicitCount
	}
	return 0
}

// Contains returns whether the graph holds the calculated channel with the given key.
func (g *Graph) Contains(key channel.Key) bool {
	_, ok := g.nodes[key]
	return ok
}

// ConcreteBaseKeys returns the set of all concrete (non-calculated) base channel keys
// that the calculated channels depend on.
func (g *Graph) ConcreteBaseKeys() set.Set[channel.Key] {
	base := make(set.Set[channel.Key])
	for _, n := range g.nodes {
		base.Add(n.baseDeps.Slice()...)
	}
	return base
}

// BaseKeys returns the concrete channels that the calculated channel with the given key
// reads, directly or through other calculated channels. It returns an error if the
// graph does not hold the channel.
func (g *Graph) BaseKeys(key channel.Key) (set.Set[channel.Key], error) {
	n, ok := g.nodes[key]
	if !ok {
		return nil, errNotFound(key)
	}
	return n.baseDeps, nil
}

func errNotFound(key channel.Key) error {
	return errors.Wrapf(query.ErrNotFound, "calculated channel %v not found", key)
}

// Remove decrements the explicit reference count for a channel. When both explicit and
// dependency counts reach 0, removes the channel and cascades to dependencies. Returns
// true if the channel was found in the graph (i.e., it was a calculated channel).
func (g *Graph) Remove(key channel.Key) bool {
	n, ok := g.nodes[key]
	if !ok {
		return false
	}
	n.explicitCount--
	g.release(key)
	return true
}

// release removes the channel with key when nothing requests or reads it, then each
// dependency that this leaves unused.
func (g *Graph) release(key channel.Key) {
	n := g.nodes[key]
	if n.explicitCount > 0 || n.depCount > 0 {
		return
	}
	g.leaveGroup(key, n.groupID)
	delete(g.nodes, key)
	g.cfg.L.Debug(
		"channel removed from graph",
		zap.Stringer("channel", key),
		zap.Int("group_id", n.groupID),
	)
	for _, dep := range n.calcDeps {
		g.nodes[dep].depCount--
		g.release(dep)
	}
}

// fetchChannels retrieves channels by their keys, and the calculation of each one that
// a calculation writes.
func (g *Graph) fetchChannels(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Channel, map[channel.Key]calculation.Calculation, error) {
	g.examined.Add(keys...)
	var (
		channels []channel.Channel
		calcs    map[channel.Key]calculation.Calculation
	)
	if err := g.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		if err = g.cfg.Channel.NewRetrieve().
			Entries(&channels).
			Where(channel.MatchKeys(keys...)).
			Exec(ctx, snap); err != nil {
			return err
		}
		calcs, err = g.cfg.Calculation.Outputs(ctx, snap, keys...)
		return err
	}); err != nil {
		return nil, nil, err
	}
	return channels, calcs, nil
}

// compile compiles ch, which c writes. It logs a failure, and examines the channels
// that the expression of c reads, except for resolver.ErrLookupsChanged, which the
// caller retries.
func (g *Graph) compile(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) (compiler.Module, error) {
	mod, err := g.tryCompile(ctx, ch, c)
	if err == nil || errors.Is(err, resolver.ErrLookupsChanged) {
		return mod, err
	}
	fields := []zap.Field{
		zap.Stringer("channel", ch),
		zap.String("expression", c.Expression),
		zap.String("data_type", string(ch.DataType)),
		zap.Error(err),
	}
	// An expression that analyzes can still fail to compile, and a change to a channel
	// it reads can repair it.
	if result, analyzeErr := compiler.NewAnalyzer(
		resolver.ByReader(g.cfg.Channel, g.cfg.DB),
		g.cfg.DB,
	).WithChannels(g.cfg.Channel, nil).AnalyzeExpression(
		ctx,
		ch,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Units,
		c.Reads...,
	); analyzeErr == nil {
		g.examined.Add(result.Deps...)
		fields = append(fields, zap.Stringers("dependencies", result.Deps))
	}
	g.cfg.L.Error("failed to compile calculated channel", fields...)
	return mod, err
}

func (g *Graph) tryCompile(
	ctx context.Context,
	ch channel.Channel,
	c calculation.Calculation,
) (compiler.Module, error) {
	clocks, err := g.cfg.Calculation.Clocks(ctx, g.cfg.DB, c.Reads)
	if err != nil {
		return compiler.Module{}, err
	}
	return g.cfg.Compile(ctx, g.cfg.DB, compiler.Config{
		ChannelService: g.cfg.Channel,
		Channel:        ch,
		Calculation:    c,
		Clocks:         clocks,
	})
}
