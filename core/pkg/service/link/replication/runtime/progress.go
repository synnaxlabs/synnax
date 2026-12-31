// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// memoryTableName names the table that holds what this Core knows of each other Core.
// It has no reference to the task, as the store refuses to delete any task while it
// cannot read a record with one.
const memoryTableName = "link_copy_memory"

// changeSaveInterval is how often the factory saves new deletes and late data. A crash
// loses those since the last save.
const changeSaveInterval = time.Second

// maxFills is the most late spans of one copy, which keeps each save under about 1 MB.
// Spans that it joins cost a question to the other Core, never a sample sent twice.
const maxFills = 10_000

// progressKey returns the key of the status that says how far the copy to the Core with
// cluster key there is.
func progressKey(there uuid.UUID) status.Key { return "link_copy:" + there.String() }

// registry holds the progress of the copy to each other Core, whether or not its task
// works, and adds each change of stored data to it. It is safe for concurrent use.
type registry struct {
	cfg      FactoryConfig
	memories *gorp.Table[uuid.UUID, *Memory]
	ranges   *ranges.Registry
	// clearMu makes one clear work at a time. A holder can take mu, never the reverse.
	clearMu sync.Mutex
	// mu guards the fields below. A commit waits for it, so no holder does I/O.
	mu sync.RWMutex
	// unread is why the saved progress of the channels or of the ranges could not be
	// read. No task then copies, so that none sends again what a person deleted on
	// another Core.
	unread error
	// blockers holds the copy tasks from before unread that still exist. What cannot be
	// read can be theirs. A later task has copied nothing.
	blockers set.Set[task.Key]
	// unblocked holds a value once the last of blockers is deleted.
	unblocked chan struct{}
	// byCore holds the progress of each other Core by its cluster key.
	byCore map[uuid.UUID]*progress
}

// openRegistry returns a registry with each saved progress. When it or ranges cannot
// read them, only the copies fail. The caller must close the registry.
func openRegistry(
	ctx context.Context,
	cfg FactoryConfig,
	ranges *ranges.Registry,
) (*registry, error) {
	memories, err := gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *Memory]{
		DB:              cfg.DB,
		Name:            memoryTableName,
		Instrumentation: cfg.Instrumentation,
	})
	if err != nil {
		return nil, err
	}
	r := &registry{
		cfg:       cfg,
		memories:  memories,
		ranges:    ranges,
		unblocked: make(chan struct{}, 1),
		byCore:    make(map[uuid.UUID]*progress),
	}
	var saved []*Memory
	err = memories.NewRetrieve().Entries(&saved).Exec(ctx, cfg.DB)
	if err == nil {
		for _, m := range saved {
			r.at(m.Core).load(*m)
		}
		err = ranges.Unread()
	}
	if err != nil {
		if err = r.block(ctx, err); err != nil {
			return nil, errors.Combine(err, r.close())
		}
	}
	return r, nil
}

// block makes each copy fail, because of cause, until the copy tasks that exist now are
// deleted.
func (r *registry) block(ctx context.Context, cause error) error {
	var tasks []task.Task
	if err := r.cfg.Task.NewRetrieve().
		Where(task.MatchTypes(taskType)).
		Entries(&tasks).
		Exec(ctx, r.cfg.DB); err != nil {
		return err
	}
	r.unread = unreadError(cause)
	r.blockers = set.New(lo.Map(tasks, func(t task.Task, _ int) task.Key {
		return t.Key
	})...)
	r.clear(ctx)
	return nil
}

// readable returns why no task can copy, or nil.
func (r *registry) readable(ctx context.Context) error {
	// A new task can start before follow sees that the last old one is gone.
	r.clear(ctx)
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.unread
}

// clear deletes all that the registry and ranges saved once unread blocks no task from
// before it. The copies then work again.
func (r *registry) clear(ctx context.Context) {
	r.clearMu.Lock()
	defer r.clearMu.Unlock()
	r.mu.RLock()
	isDue := r.unread != nil && len(r.blockers) == 0
	r.mu.RUnlock()
	if !isDue {
		return
	}
	if err := r.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		cores, err := r.memories.Keys(tx)
		if err != nil {
			return err
		}
		others, err := r.ranges.Cores(tx)
		if err != nil {
			return err
		}
		return r.erase(ctx, tx, lo.Uniq(append(cores, others...))...)
	}); err != nil {
		r.cfg.L.Error("failed to delete the unread progress of copies", zap.Error(err))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unread = nil
}

// erase deletes the saved progress of the copy to each of cores, with that of its
// ranges, and their statuses. It does not read them, so it also deletes one that is
// damaged. No task may copy to these Cores.
func (r *registry) erase(ctx context.Context, tx gorp.Tx, cores ...uuid.UUID) error {
	if err := gorp.WrapWriter[uuid.UUID, *Memory](tx).
		Delete(ctx, cores...); err != nil {
		return err
	}
	if err := r.cfg.Status.NewWriter(tx).Delete(ctx, lo.Map(
		cores, func(there uuid.UUID, _ int) status.Key { return progressKey(there) },
	)...); err != nil {
		return err
	}
	return r.ranges.Erase(ctx, tx, cores...)
}

// close closes the registry. Nothing may save a progress after it.
func (r *registry) close() error { return r.memories.Close() }

// at returns the progress of the copy to the Core with cluster key there.
func (r *registry) at(there uuid.UUID) *progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.byCore[there]
	if !ok {
		p = newProgress(r.cfg, r.memories, there)
		r.byCore[there] = p
	}
	return p
}

// find returns the progress of the copy to the Core with cluster key there, and false
// when there is none.
func (r *registry) find(there uuid.UUID) (*progress, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byCore[there]
	return p, ok
}

// claim makes t the task of the progress of the copy to the Core with cluster key
// there, and ends the progress of a copy that t made to another Core before.
func (r *registry) claim(
	ctx context.Context,
	there uuid.UUID,
	t task.Task,
	cfg Config,
	name string,
) (*progress, error) {
	p := r.at(there)
	if err := p.claim(ctx, t, cfg, name); err != nil {
		return nil, err
	}
	for _, other := range r.all() {
		if other == p {
			continue
		}
		if err := other.release(ctx, t.Key); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// stopBack ends the read-back that a person asked the task with key for, also while the
// task does not reach the other Core.
func (r *registry) stopBack(ctx context.Context, key task.Key) {
	for _, p := range r.all() {
		if p.stopBack(key) {
			p.save(ctx)
		}
	}
}

func (r *registry) all() []*progress {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Collect(maps.Values(r.byCore))
}

// onHistoryChange adds a change of stored data to the progress of each other Core. A
// writer waits for it, so it does no I/O, except that it can read the newest part of a
// channel that has fewer samples now. The other Core keeps what this one lost, and what
// a retention rule deleted.
func (r *registry) onHistoryChange(_ context.Context, c framer.HistoryChange) {
	switch c.Kind {
	case framer.HistoryAdded:
		for _, p := range r.all() {
			if p.fills.Add(late.Fill{Channel: c.Key, TimeRange: c.TimeRange}) {
				p.unsaved.Store(true)
			}
		}
	case framer.HistoryDeleted:
		end := r.cfg.Channel.End(c.Key)
		for _, p := range r.all() {
			if p.deletes.Add(c.Key, c.TimeRange, end) {
				p.unsaved.Store(true)
			}
			p.sinceAsk.Add(c.Key, c.TimeRange, end)
		}
	case framer.HistoryLost, framer.HistoryExpired:
		end := r.cfg.Channel.End(c.Key)
		if end >= c.TimeRange.End {
			// Storage still reports each older sample as late.
			return
		}
		for _, p := range r.all() {
			if p.deletes.AddKept(c.Key, c.TimeRange, end) {
				p.unsaved.Store(true)
			}
		}
	default:
	}
}

// onTaskChange makes the next save end the progress of each deleted task. It runs in
// the commit of the change, so it does no I/O.
func (r *registry) onTaskChange(
	_ context.Context,
	changes gorp.TxReader[task.Key, *task.Task],
) {
	deleted := false
	for c := range changes {
		if c.Kind == gorp.ChangeDelete {
			deleted = true
			r.unblock(c.Key)
		}
	}
	if !deleted {
		return
	}
	for _, p := range r.all() {
		p.unsaved.Store(true)
	}
}

// unblock takes the deleted task with key out of blockers.
func (r *registry) unblock(key task.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.blockers.Contains(key) {
		return
	}
	r.blockers.Remove(key)
	if len(r.blockers) == 0 {
		// The last of blockers goes once, so the channel has room.
		r.unblocked <- struct{}{}
	}
}

// follow saves new changes at each changeSaveInterval until ctx ends, and clears what
// cannot be read once it can.
func (r *registry) follow(ctx context.Context) {
	ticker := time.NewTicker(changeSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.unblocked:
			r.clear(ctx)
		case <-ticker.C:
			r.save(ctx)
		}
	}
}

// save saves each progress with a change that no save holds.
func (r *registry) save(ctx context.Context) {
	for _, p := range r.all() {
		if p.unsaved.Load() {
			p.save(ctx)
		}
	}
}

// progress is how far the copy to one other Core has got, which each start of its task
// and the listener for changes share. It ends with its task: another task asks the
// other Core what it holds, and copies the rest. It is safe for concurrent use.
type progress struct {
	cfg      FactoryConfig
	memories *gorp.Table[uuid.UUID, *Memory]
	fills    *late.Fills
	deletes  *engine.Deletes
	// sinceAsk holds the deletes here since a person asked for a read-back, while the
	// other Core keeps what is deleted here. It makes none of them, and no save holds
	// them.
	sinceAsk *engine.Deletes
	// unsaved is set while a change waits for the next save of the registry.
	unsaved atomic.Bool
	// mu is taken before a transaction or a snapshot of the DB, never inside one.
	mu sync.Mutex
	// memory holds the task, the start, the store, and the pairs of projects. The other
	// fields hold the rest.
	memory    Memory
	positions map[channel.Key]telem.TimeStamp
	// deleted holds the channels here whose copy a person deleted there.
	deleted set.Set[channel.Key]
	// lost holds the channels of positions that the other Core lost when it was
	// rebuilt, until a start made their copies again. Nothing of them is sent.
	lost set.Set[channel.Key]
	// left holds the channels of positions that the last start did not copy.
	left set.Set[channel.Key]
	// refusedUnits holds why the other Core refused the units of channels here. Nothing
	// of them is sent.
	refusedUnits map[channel.Key]string
	// keepsDeleted is true when the other Core makes no deletes. The deletes then only
	// move the positions back.
	keepsDeleted bool
	// engine is the engine that copies, and nil while the task does not work.
	engine *engine.Engine
	// counted is engine.State.Counted as of the last save. While it is false, the
	// positions and the late data can leave out older samples.
	counted bool
	// onAsk ends the read-back that works when a person asks for another one.
	onAsk func()
	// back says how the last read-back goes.
	back string
}

func newProgress(
	cfg FactoryConfig,
	memories *gorp.Table[uuid.UUID, *Memory],
	there uuid.UUID,
) *progress {
	return &progress{
		cfg:       cfg,
		memories:  memories,
		memory:    Memory{Core: there},
		fills:     late.NewFills(maxFills),
		deletes:   engine.NewDeletes(),
		sinceAsk:  engine.NewDeletes(),
		positions: make(map[channel.Key]telem.TimeStamp),
		deleted:   make(set.Set[channel.Key]),
		lost:      make(set.Set[channel.Key]),
		left:      make(set.Set[channel.Key]),
		onAsk:     func() {},
	}
}

// load replaces the progress with the saved one.
func (p *progress) load(m Memory) {
	p.memory = m
	for _, pos := range m.Positions {
		for _, key := range pos.Channels {
			// A crash can take samples that crossed. This Core reports no sample from
			// its new end on as late.
			sent := min(pos.Sent, p.cfg.Channel.End(key))
			p.positions[key] = max(sent, m.Start)
		}
	}
	p.deleted = set.New(m.Deleted...)
	p.lost = set.New(m.Lost...)
	p.trackLocked()
	var fills []late.Fill
	for _, span := range m.Fills {
		for _, key := range span.Channels {
			fills = append(fills, late.Fill{Channel: key, TimeRange: span.TimeRange})
		}
	}
	p.fills.Start(m.Start, fills...)
	for _, d := range m.Deletes {
		for _, key := range d.Channels {
			p.deletes.Add(key, d.TimeRange, telem.TimeStampMax)
		}
	}
	// The first save ends the progress when its task is gone.
	p.unsaved.Store(true)
}

// trackLocked makes the late data and the deletes hold the channels of the progress.
// p.mu must be held.
func (p *progress) trackLocked() {
	keys := channel.Keys(slices.Collect(maps.Keys(p.positions)))
	p.fills.Track(keys)
	p.deletes.Track(keys)
	if !p.keepsDeleted || p.memory.ReadBack == nil {
		keys = nil
	}
	p.sinceAsk.Track(keys)
}

// claim makes t, which copies the samples from from on, the task of the progress. It
// starts again from nothing when the progress is that of another task. It returns an
// error when that task still copies to the Core.
func (p *progress) claim(
	ctx context.Context,
	t task.Task,
	cfg Config,
	name string,
) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if first := p.memory.Task; first != (task.Key{}) && first != t.Key {
		other, _, copies, err := p.taskLocked(ctx, p.cfg.DB)
		if err != nil {
			return err
		}
		if copies {
			return takenError(name, other.Name)
		}
		p.forgetLocked()
	}
	start := p.memory.Start
	p.memory.Task, p.memory.Link = t.Key, cfg.Link
	p.memory.Start = cfg.From
	if p.keepsDeleted && !cfg.KeepsDeleted {
		// The copies also keep what this Core deleted until now.
		p.goBackLocked(p.deletes.Ends())
		p.deletes.Track(nil)
	}
	p.keepsDeleted = cfg.KeepsDeleted
	p.trackLocked()
	p.fills.SetStart(cfg.From)
	for key, sent := range p.positions {
		p.positions[key] = max(sent, cfg.From)
		// The samples between the new start and the old one were never sent.
		p.fills.Add(late.Fill{Channel: key, TimeRange: cfg.From.Range(start)})
	}
	return nil
}

// goBackLocked moves the positions back to ends, those of deletes. p.mu must be held.
func (p *progress) goBackLocked(ends map[channel.Key]telem.TimeStamp) {
	for key, end := range ends {
		if sent, ok := p.positions[key]; ok {
			p.positions[key] = max(min(sent, end), p.memory.Start)
		}
	}
}

// forgetLocked makes the progress hold nothing but its task. p.mu must be held.
func (p *progress) forgetLocked() {
	p.memory = Memory{
		Core: p.memory.Core, Task: p.memory.Task, Link: p.memory.Link,
	}
	clear(p.positions)
	clear(p.deleted)
	clear(p.lost)
	clear(p.left)
	p.back = ""
	p.trackLocked()
}

// askBack makes the samples in tr the ones to read back.
func (p *progress) askBack(tr telem.TimeRange) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.askLocked(&tr)
}

// askLocked does what askBack does. p.mu must be held.
func (p *progress) askLocked(tr *telem.TimeRange) {
	p.memory.ReadBack, p.back = tr, ""
	// A person who asks again also wants what was deleted before.
	p.sinceAsk.Track(nil)
	p.trackLocked()
	p.onAsk()
}

// stopBack ends the read-back that a person asked the task with key for, and reports
// whether there was one.
func (p *progress) stopBack(key task.Key) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.Task != key || p.memory.ReadBack == nil {
		return false
	}
	p.askLocked(nil)
	return true
}

// backDeletes returns the deletes here whose samples a read-back leaves out.
func (p *progress) backDeletes() *engine.Deletes {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.keepsDeleted {
		return p.sinceAsk
	}
	return p.deletes
}

// backAsked returns the time range of the samples to read back, or nil without one. The
// next askBack calls onAsk.
func (p *progress) backAsked(onAsk func()) *telem.TimeRange {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onAsk = onAsk
	return p.memory.ReadBack
}

// sayBack makes text say how the read-back of ctx goes, unless a person asked for
// another one.
func (p *progress) sayBack(ctx context.Context, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() == nil && p.back != text {
		p.back = text
		p.unsaved.Store(true)
	}
}

// endBack makes text the result of the read-back of ctx, which is over, unless a person
// asked for another one.
func (p *progress) endBack(ctx context.Context, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() == nil {
		p.memory.ReadBack, p.back = nil, text
		p.trackLocked()
		p.unsaved.Store(true)
	}
}

// taskLocked returns the task of the progress and its config. copies is false when the
// task is gone or uses another link now. p.mu must be held.
func (p *progress) taskLocked(
	ctx context.Context,
	snap gorp.Snapshot,
) (t task.Task, cfg Config, copies bool, err error) {
	if err = p.cfg.Task.NewRetrieve().
		Where(task.MatchKeys(p.memory.Task)).
		Entry(&t).
		Exec(ctx, snap); err != nil {
		return task.Task{}, Config{}, false, errors.Skip(err, query.ErrNotFound)
	}
	if err = t.Config.Unmarshal(&cfg); err != nil {
		return task.Task{}, Config{}, false, errors.Wrapf(
			err, "failed to read the config of %s", t.Name,
		)
	}
	return t, cfg, cfg.Link == p.memory.Link, nil
}

// release ends the progress when it is that of the task with key.
func (p *progress) release(ctx context.Context, key task.Key) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.Task != key {
		return nil
	}
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return p.deleteLocked(ctx, tx)
	}); err != nil {
		return err
	}
	p.forgetLocked()
	p.memory.Task = task.Key{}
	return nil
}

// know drops the channels that this Core no longer has, and what the other Core, which
// holds held, lost. It returns the channels of here whose copy a start must make: those
// that the progress does not hold, and the lost ones. No rule here deletes the samples
// of a lost channel, also while the other Core does not take it again.
func (p *progress) know(
	here []copied,
	stored set.Set[channel.Key],
	held holdings,
) []copied {
	p.mu.Lock()
	defer p.mu.Unlock()
	named := set.New(lo.Map(here, func(c copied, _ int) channel.Key {
		return c.Key()
	})...)
	clear(p.left)
	for key := range p.positions {
		if !stored.Contains(key) {
			delete(p.positions, key)
			p.lost.Remove(key)
			continue
		}
		if p.isLostLocked(key, held) {
			p.positions[key] = p.memory.Start
			p.deleted.Remove(key)
			p.lost.Add(key)
			p.unsaved.Store(true)
		}
		if !named.Contains(key) {
			p.left.Add(key)
		}
	}
	p.memory.Projects = fromPairs(p.pairsLocked(held))
	p.memory.Store = held.store
	p.trackLocked()
	return p.unknownLocked(here, held)
}

// isLostLocked reports whether the other Core, which holds held, lost the samples of
// the channel with key, and maybe its copy, when it was rebuilt. A copy that a person
// deleted there before is not lost. p.mu must be held.
func (p *progress) isLostLocked(key channel.Key, held holdings) bool {
	return p.lost.Contains(key) || p.memory.Store != held.store &&
		(!p.deleted.Contains(key) || lo.HasKey(held.copies, key))
}

// pairsLocked returns the project on the other Core, which holds held, of each project
// here that has one, without those that it lost when it was rebuilt. p.mu must be held.
func (p *progress) pairsLocked(held holdings) map[project.Key]project.Key {
	pairs := toPairs(p.memory.Projects)
	if p.memory.Store != held.store {
		maps.DeleteFunc(pairs, func(_, there project.Key) bool {
			return !lo.HasKey(held.layout.projects, there)
		})
	}
	return pairs
}

// toPairs returns pairs by the project here, with the zero key for Global.
func toPairs(pairs []ProjectPair) map[project.Key]project.Key {
	return lo.SliceToMap(pairs, func(p ProjectPair) (project.Key, project.Key) {
		return lo.FromPtr(p.Project), p.There
	})
}

// fromPairs returns pairs in the order of the projects here.
func fromPairs(pairs map[project.Key]project.Key) []ProjectPair {
	projects := make([]ProjectPair, 0, len(pairs))
	for here, there := range pairs {
		projects = append(projects, ProjectPair{Project: &here, There: there})
	}
	slices.SortFunc(projects, func(a, b ProjectPair) int {
		return cmp.Compare(a.Project.String(), b.Project.String())
	})
	return projects
}

// next returns the pairs of projects, and the channels of here that the progress does
// not hold, as the next start of a task that uses the link with key finds them. The
// other Core holds held. A start forgets the progress of a task that copies no more.
func (p *progress) next(
	ctx context.Context,
	key link.Key,
	here []copied,
	held holdings,
) (map[project.Key]project.Key, []copied, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, cfg, works, err := p.taskLocked(ctx, p.cfg.DB)
	if err != nil {
		return nil, nil, err
	}
	if !works && cfg.Link != key {
		return nil, here, nil
	}
	return p.pairsLocked(held), p.unknownLocked(here, held), nil
}

// unknownLocked returns the channels of here that the progress does not hold, or that
// the other Core, which holds held, lost. p.mu must be held.
func (p *progress) unknownLocked(here []copied, held holdings) []copied {
	return lo.Filter(here, func(c copied, _ int) bool {
		return !lo.HasKey(p.positions, c.Key()) || p.isLostLocked(c.Key(), held)
	})
}

// pairs returns the project on the other Core of each project here that has one.
func (p *progress) pairs() map[project.Key]project.Key {
	p.mu.Lock()
	defer p.mu.Unlock()
	return toPairs(p.memory.Projects)
}

// begin makes the progress that of a start which made what the other Core lacked. pairs
// are the pairs of projects, also after a project gets another name. The progress then
// holds each of added, with nothing sent. The other Core must have their copies: a
// channel of the progress with no copy counts as deleted there, unless it is lost.
func (p *progress) begin(pairs map[project.Key]project.Key, added []copied) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memory.Projects = fromPairs(pairs)
	for _, c := range added {
		p.positions[c.Key()] = p.memory.Start
		p.lost.Remove(c.Key())
	}
	p.trackLocked()
}

// findDeleted finds the channels of the task whose copy is not among copies any more.
func (p *progress) findDeleted(copies map[channel.Key]thereChannel) {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(p.deleted)
	for key := range p.positions {
		if _, ok := copies[key]; !ok && !p.left.Contains(key) && !p.lost.Contains(key) {
			p.deleted.Add(key)
		}
	}
}

// start returns the positions for an engine to go on from.
func (p *progress) start() map[channel.Key]telem.TimeStamp {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.positions)
}

// follow makes the progress that of e until stop, which saves it.
func (p *progress) follow(e *engine.Engine) (stop func(context.Context)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.engine, p.counted = e, false
	return func(ctx context.Context) {
		p.save(ctx)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.engine = nil
	}
}

// collectLocked puts what p and its engine hold now in the memory. p.mu must be held.
func (p *progress) collectLocked() {
	deletes, ends := p.deletes.All(), p.deletes.Ends()
	if p.keepsDeleted {
		// The positions hold all that these deletes change.
		deletes = nil
	}
	if p.engine != nil {
		// The state comes before the late data, which then holds what the state left
		// out.
		state := p.engine.State()
		p.counted = state.Counted
		maps.Copy(p.positions, state.Positions)
	}
	p.goBackLocked(ends)
	p.memory.Positions = toPositions(p.positions)
	p.memory.Fills = toSpans(p.fills.All())
	p.memory.Deletes = lo.FilterMap(
		deletes,
		func(d engine.Delete, _ int) (Span, bool) {
			// The positions hold all that a kept one changes.
			return Span{Channels: d.Channels, TimeRange: d.TimeRange}, !d.Kept
		},
	)
	p.memory.Deleted = slices.Sorted(maps.Keys(p.deleted))
	p.memory.Lost = slices.Sorted(maps.Keys(p.lost))
}

// save saves the progress and says in its status how far it is, or ends both when the
// task is gone.
func (p *progress) save(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A change during the save sets unsaved again.
	p.unsaved.Store(false)
	p.collectLocked()
	ended := false
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var t task.Task
		err := p.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(p.memory.Task)).
			Entry(&t).
			Exec(ctx, tx)
		if errors.Is(err, query.ErrNotFound) {
			ended = true
			return p.deleteLocked(ctx, tx)
		}
		if err != nil {
			return err
		}
		if err = p.memories.NewCreate().Entry(&p.memory).Exec(ctx, tx); err != nil {
			return err
		}
		var l link.Link
		if err = p.cfg.Link.NewRetrieve().
			Where(link.MatchKeys(p.memory.Link)).
			Entry(&l).
			Exec(ctx, tx); err != nil {
			// Without its link, the copy waits for the next start of the task.
			return errors.Skip(err, query.ErrNotFound)
		}
		stat := p.statusLocked(t.Name, l.Name)
		return p.cfg.Status.NewWriter(tx).Set(ctx, &stat)
	}); err != nil {
		p.unsaved.Store(true)
		p.cfg.L.Error(
			"failed to save the progress of a copy",
			zap.Stringer("core", p.memory.Core),
			zap.Error(err),
		)
		return
	}
	if ended {
		p.forgetLocked()
	}
}

// deleteLocked deletes the saved progress and its status. p.mu must be held.
func (p *progress) deleteLocked(ctx context.Context, tx gorp.Tx) error {
	if err := p.memories.NewDelete().
		Where(gorp.MatchKeys[uuid.UUID, *Memory](p.memory.Core)).
		Exec(ctx, tx); err != nil {
		return err
	}
	return p.cfg.Status.NewWriter(tx).Delete(ctx, progressKey(p.memory.Core))
}

// statusLocked returns the status that tells a person how far the copy of the task with
// the name taskName to the Core with the name there is. p.mu must be held.
func (p *progress) statusLocked(taskName, there string) status.Status[Details] {
	details := Details{
		Task:     p.memory.Task,
		Link:     p.memory.Link,
		Projects: p.memory.Projects,
		ReadBack: p.memory.ReadBack,
	}
	// The positions are in time order, and one at the start has nothing sent.
	if last, ok := lo.Last(p.memory.Positions); ok && last.Sent > p.memory.Start {
		details.Newest = &last.Sent
	}
	return status.Status[Details]{
		Key:         progressKey(p.memory.Core),
		Name:        taskName,
		Variant:     status.VariantInfo,
		Message:     progressMessage(there),
		Description: p.describeLocked(),
		Time:        telem.Now(),
		Details:     details,
	}
}

// describeLocked says how much the other Core still misses. p.mu must be held.
func (p *progress) describeLocked() string {
	var (
		text = fmt.Sprintf(
			"The other Core has a copy of %s.",
			count(lo.CountBy(lo.Keys(p.positions), p.copiesLocked), "channel"),
		)
		owed    = make(map[channel.Key]telem.TimeSpan)
		longest telem.TimeSpan
		// ever is set by a span from before every sample, whose length means nothing.
		ever bool
	)
	for _, span := range p.memory.Fills {
		for _, key := range span.Channels {
			if p.copiesLocked(key) {
				owed[key] += span.TimeRange.Span()
				longest = max(longest, owed[key])
				ever = ever || span.TimeRange.Start == 0
			}
		}
	}
	switch {
	case !p.counted && p.engine == nil:
		text += " Older samples are counted when the task starts."
	case !p.counted:
		text += " Older samples are not counted yet."
	case len(owed) > 0:
		text += fmt.Sprintf(
			" Older samples of %s still wait", count(len(owed), "channel"),
		)
		if !ever {
			text += fmt.Sprintf(
				", up to %s for one channel", longest.Truncate(telem.Second),
			)
		}
		text += "."
	}
	if n := len(p.deleted); n > 0 {
		text += fmt.Sprintf(
			" %s deleted on the other Core and not copied. To copy them again, "+
				"delete the task and make it again.",
			countWere(n, "channel"),
		)
	}
	if p.back != "" {
		text += " " + p.back
	}
	return text
}

// copiesLocked reports whether the other Core has a copy of the channel with key that
// the task keeps up to date. p.mu must be held.
func (p *progress) copiesLocked(key channel.Key) bool {
	return !p.deleted.Contains(key) && !p.lost.Contains(key) && !p.left.Contains(key)
}

// refuseUnits replaces why the other Core refused the units of channels.
func (p *progress) refuseUnits(refused map[channel.Key]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refusedUnits = refused
}

// refusals returns what refuseUnits got last. The caller must not change it.
func (p *progress) refusals() map[channel.Key]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refusedUnits
}

// deletedThere returns how many channels a person deleted on the other Core.
func (p *progress) deletedThere() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.deleted)
}

// toPositions joins the channels of positions that got equally far, so that the memory
// of many channels stays small.
func toPositions(positions map[channel.Key]telem.TimeStamp) []Position {
	bySent := make(map[telem.TimeStamp]channel.Keys)
	for key, sent := range positions {
		bySent[sent] = append(bySent[sent], key)
	}
	joined := make([]Position, 0, len(bySent))
	for sent, keys := range bySent {
		slices.Sort(keys)
		joined = append(joined, Position{Sent: sent, Channels: keys})
	}
	slices.SortFunc(
		joined,
		func(a, b Position) int { return cmp.Compare(a.Sent, b.Sent) },
	)
	return joined
}

// toSpans joins the channels of fills that owe the same time, as those of one clock do
// after a cut. fills must be in the order of their channels.
func toSpans(fills []late.Fill) []Span {
	byTime := make(map[telem.TimeRange]channel.Keys)
	for _, f := range fills {
		byTime[f.TimeRange] = append(byTime[f.TimeRange], f.Channel)
	}
	spans := make([]Span, 0, len(byTime))
	for tr, keys := range byTime {
		spans = append(spans, Span{Channels: keys, TimeRange: tr})
	}
	slices.SortFunc(spans, func(a, b Span) int {
		return cmp.Or(
			cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
			cmp.Compare(a.TimeRange.End, b.TimeRange.End),
		)
	})
	return spans
}

// progressMessage returns the message by which a person finds the status with the
// progress of the copy to the Core with the given name.
func progressMessage(there string) string { return "Progress of the copy to " + there }

// count returns n with noun, such as "1 channel" or "2 channels".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func countWere(n int, noun string) string {
	if n == 1 {
		return count(n, noun) + " was"
	}
	return count(n, noun) + " were"
}

// unsent returns what the task of the progress still copies.
func (p *progress) unsent(ctx context.Context) ([]Unsent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var (
		t     task.Task
		found found
	)
	if err := p.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		var (
			cfg    Config
			copies bool
		)
		if t, cfg, copies, err = p.taskLocked(ctx, snap); err != nil || !copies {
			return err
		}
		found, err = p.cfg.resolve(ctx, snap, cfg.Sources)
		return err
	}); err != nil {
		return nil, err
	}
	if p.engine != nil {
		maps.Copy(p.positions, p.engine.State().Positions)
	}
	var unsent []Unsent
	sends := make(set.Set[channel.Key], len(found.here))
	for _, c := range found.here {
		sent, ok := p.positions[c.Key()]
		if !ok || p.deleted.Contains(c.Key()) {
			continue
		}
		sends.Add(c.Key())
		unsent = append(unsent, Unsent{
			Task: t.Name, Channel: c.Key(), TimeRange: sent.Range(telem.TimeStampMax),
		})
	}
	for _, fill := range p.fills.All() {
		if sends.Contains(fill.Channel) {
			unsent = append(unsent, Unsent{
				Task: t.Name, Channel: fill.Channel, TimeRange: fill.TimeRange,
			})
		}
	}
	return unsent, nil
}
