// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/cover"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// memoryTableName names the table that holds what this Core knows of each other Core.
// It has no reference to the link, as the store refuses to delete any link while it
// cannot read a record with one.
const memoryTableName = "replication_memory"

// changeSaveInterval is how often the Runtime saves new deletes and late data. A crash
// loses those since the last save.
const changeSaveInterval = time.Second

// maxFills is the most late spans of one copy, which keeps each save under about 1 MB.
// Spans that it joins cost a question to the other Core, never a sample sent twice.
const maxFills = 10_000

// registry holds the progress of the copy to each other Core, whether or not its worker
// reaches that Core, and adds each change of stored data to it. It is safe for
// concurrent use.
type registry struct {
	cfg      Config
	memories *gorp.Table[uuid.UUID, *Memory]
	ranges   *ranges.Registry
	// mu guards the fields below. A commit waits for it, so no holder does I/O.
	mu sync.RWMutex
	// unread holds why the saved progress to a Core could not be read. Nothing is
	// copied to that Core then, so that it does not get again what a person deleted
	// there.
	unread map[uuid.UUID]error
	// byCore holds the progress of each other Core by its cluster key.
	byCore map[uuid.UUID]*progress
	// commits holds what deliver got, for the coverage of a new progress.
	commits cover.Commits
}

// openRegistry returns a registry with each saved progress. When it cannot read one,
// only the copy to that Core fails. The caller must close the registry.
func openRegistry(
	ctx context.Context,
	cfg Config,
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
		cfg:      cfg,
		memories: memories,
		ranges:   ranges,
		unread:   ranges.Unread(),
		byCore:   make(map[uuid.UUID]*progress),
	}
	cores, err := memories.Keys(cfg.DB)
	if err != nil {
		return nil, errors.Combine(err, r.close())
	}
	for _, there := range cores {
		var m Memory
		if err = gorp.BindValue(
			memories.NewRetrieve().Where(gorp.MatchKeys[uuid.UUID, *Memory](there)), &m,
		).Exec(ctx, cfg.DB); err != nil {
			r.unread[there] = err
			continue
		}
		r.at(there).load(m)
	}
	return r, nil
}

// readable returns why nothing can be copied to the Core with cluster key there, or
// nil.
func (r *registry) readable(there uuid.UUID) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err, ok := r.unread[there]; ok {
		return unreadError(err)
	}
	return nil
}

// forget makes the next start copy everything again to the Core with cluster key there,
// also when this Core cannot read what it knows of it. Nothing may copy to that Core
// meanwhile.
func (r *registry) forget(
	ctx context.Context,
	there uuid.UUID,
	key link.Key,
	covered channel.Keys,
) error {
	if err := r.ranges.Forget(ctx, there); err != nil {
		return err
	}
	// The progress stays the same object, since a save can hold it.
	if err := r.at(there).forgetCopies(ctx, key, covered); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.unread, there)
	return nil
}

// close closes the registry. Nothing may save a progress after it.
func (r *registry) close() error { return r.memories.Close() }

// at returns the progress of the copy to the Core with cluster key there.
func (r *registry) at(there uuid.UUID) *progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.byCore[there]
	if !ok {
		p = newProgress(r.cfg, r.memories, there, r.commits)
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

// claim makes the link with key that of the progress to the Core with cluster key
// there, and ends the progress that the link had to another Core.
func (r *registry) claim(
	ctx context.Context,
	there uuid.UUID,
	key link.Key,
	d replication.Destination,
) (*progress, error) {
	p := r.at(there)
	if err := p.claim(ctx, key, d); err != nil {
		return nil, err
	}
	for _, other := range r.all() {
		if other != p {
			other.end(key)
		}
	}
	return p, nil
}

// of returns the progress of the link with key, and false when it has none.
func (r *registry) of(key link.Key) (*progress, bool) {
	return lo.Find(r.all(), func(p *progress) bool { return p.isOf(key) })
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
			if p.coverage.Lose(c.Key, c.TimeRange, end, true) {
				p.unsaved.Store(true)
			}
			if p.sinceAsk.Add(c.Key, c.TimeRange, end) {
				p.unsaved.Store(true)
			}
		}
	case framer.HistoryLost, framer.HistoryExpired:
		end := r.cfg.Channel.End(c.Key)
		if end >= c.TimeRange.End {
			// Storage still reports each older sample as late.
			return
		}
		for _, p := range r.all() {
			if p.coverage.Lose(c.Key, c.TimeRange, end, false) {
				p.unsaved.Store(true)
			}
		}
	default:
	}
}

// onCommit makes the next save look whether the link of each progress is gone, once c
// deleted a link. After a change of what the policies cover, no delete crosses until
// the Runtime has read it. It runs in the commit, and a save waits in its own commit
// for this one, so it takes no lock that anything holds over a transaction.
func (r *registry) onCommit(_ context.Context, c gorp.Commit) {
	for ch := range r.cfg.Link.Changes(c) {
		if ch.Kind == gorp.ChangeDelete {
			for _, p := range r.all() {
				p.unsaved.Store(true)
			}
		}
	}
	r.deliver(c.Seq, r.cfg.changesCoverage(c))
}

// deliver gives the commit with number seq to each progress. changes is true when it
// can change which deletes cross.
func (r *registry) deliver(seq uint64, changes bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commits.Deliver(seq, changes)
	for _, p := range r.byCore {
		if p.coverage.Deliver(seq, changes) {
			p.unsaved.Store(true)
		}
	}
}

// follow saves new changes at each changeSaveInterval until ctx ends.
func (r *registry) follow(ctx context.Context) {
	ticker := time.NewTicker(changeSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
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

// progress is how far the copy to one other Core has got, which the worker of its link
// and the listener for changes share. It goes with the link, and not with the last
// policy: a policy that comes back brings back nothing that a person deleted there. It
// is safe for concurrent use.
type progress struct {
	cfg      Config
	memories *gorp.Table[uuid.UUID, *Memory]
	fills    *late.Fills
	deletes  *engine.Deletes
	// asked holds the channels to copy again because a person asked, until the other
	// Core is owed nothing old of them.
	asked *engine.Asked
	// askFirst holds the times that came back from the other Core, which a restart may
	// forget.
	askFirst *engine.AskFirst
	// coverage puts what leaves this Core in deletes.
	coverage *cover.Coverage
	// sinceAsk holds the deletes here of every channel since a person asked for the
	// read-back that goes on. The other Core makes none of them because of it. The
	// memory gets them at each save, as a delete cannot wait for mu.
	sinceAsk *engine.Deletes
	// unsaved is set while a change waits for the next save of the registry.
	unsaved atomic.Bool
	// mu is taken before a transaction or a snapshot of the DB, never inside one, nor
	// in a call for a commit.
	mu sync.Mutex
	// memory holds the link, the start, the store, the pairs of projects, and the
	// read-back without its deletes. The other fields hold the rest.
	memory    Memory
	positions map[channel.Key]telem.TimeStamp
	// deleted holds the channels here whose copy a person deleted there.
	deleted set.Set[channel.Key]
	// lost holds the channels of positions that the other Core lost when it was
	// rebuilt, and those to copy again, until a start made their copies. Nothing of
	// them is sent.
	lost set.Set[channel.Key]
	// copying holds in what detail each channel of positions is copied.
	copying map[channel.Key]copying
	// left holds the channels of positions that the last start did not copy.
	left set.Set[channel.Key]
	// refusedUnits holds why the other Core refused the units of channels here. Nothing
	// of them is sent.
	refusedUnits map[channel.Key]string
	// engine is the engine that copies, and nil while the link does not work.
	engine *engine.Engine
	// onAsk ends the read-back that works when a person asks for another one, or when
	// its link goes.
	onAsk func()
	// back says how the last read-back goes, unless the memory says what it misses.
	back backState
}

func newProgress(
	cfg Config,
	memories *gorp.Table[uuid.UUID, *Memory],
	there uuid.UUID,
	commits cover.Commits,
) *progress {
	deletes := engine.NewDeletes()
	return &progress{
		cfg:       cfg,
		memories:  memories,
		memory:    Memory{Core: there},
		fills:     late.NewFills(maxFills),
		deletes:   deletes,
		asked:     engine.NewAsked(),
		askFirst:  engine.NewAskFirst(),
		coverage:  cover.New(deletes, commits),
		sinceAsk:  engine.NewDeletes(),
		positions: make(map[channel.Key]telem.TimeStamp),
		deleted:   make(set.Set[channel.Key]),
		lost:      make(set.Set[channel.Key]),
		copying:   make(map[channel.Key]copying),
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
	for _, d := range m.Details {
		for _, key := range d.Channels {
			p.copying[key] = copying{detail: newDetail(d.Samples), since: d.Since}
		}
	}
	p.asked.Add(m.Asked...)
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
	if p.readsBackLocked() {
		p.sinceAsk.TrackAll()
		for _, d := range m.ReadBack.Deletes {
			for _, key := range d.Channels {
				p.sinceAsk.Add(key, d.TimeRange, telem.TimeStampMax)
			}
		}
	}
	// The first save ends the progress when its link is gone.
	p.unsaved.Store(true)
}

// trackLocked makes the late data and the deletes hold the channels of the progress.
// p.mu must be held.
func (p *progress) trackLocked() {
	keys := channel.Keys(slices.Collect(maps.Keys(p.positions)))
	p.fills.Track(keys)
	p.deletes.Track(keys)
	p.coverage.Track(keys)
}

// readsBackLocked reports whether a read-back goes on. p.mu must be held.
func (p *progress) readsBackLocked() bool {
	return p.memory.ReadBack != nil && p.memory.ReadBack.Missing == ""
}

// claim makes the link with key, whose copies are set up by d, that of the progress. It
// returns an error when the progress is that of another link.
func (p *progress) claim(
	ctx context.Context,
	key link.Key,
	d replication.Destination,
) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if held := p.memory.Link; held != (link.Key{}) && held != key {
		var first link.Link
		err := p.cfg.Link.NewRetrieve().
			Where(link.MatchKeys(held)).
			Entry(&first).
			Exec(ctx, p.cfg.DB)
		if err == nil {
			return takenError(first.Name)
		}
		if !errors.Is(err, query.ErrNotFound) {
			return err
		}
		p.forgetLocked()
	}
	before := p.memory.Start
	p.memory.Link, p.memory.Start = key, d.From
	p.trackLocked()
	p.fills.SetStart(d.From)
	for key, sent := range p.positions {
		var missed telem.TimeRange
		p.positions[key], missed = moveStart(sent, before, d.From)
		p.fills.Add(late.Fill{Channel: key, TimeRange: missed})
	}
	return nil
}

// moveStart returns the position of a channel that got to sent, once its copy starts at
// after instead of at before. missed holds the samples between the new start and the
// old one, which were never sent. It is empty or not valid when after is no earlier.
func moveStart(
	sent, before, after telem.TimeStamp,
) (moved telem.TimeStamp, missed telem.TimeRange) {
	return max(sent, after), after.Range(before)
}

// isOf reports whether the progress is that of the link with key.
func (p *progress) isOf(key link.Key) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory.Link == key
}

// isFree reports whether the progress has no link.
func (p *progress) isFree() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory.Link == (link.Key{})
}

// core returns the cluster key of the other Core.
func (p *progress) core() uuid.UUID {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory.Core
}

// end makes the progress hold nothing when it is that of the link with key. The next
// save deletes what is stored of it.
func (p *progress) end(key link.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.Link == key {
		p.forgetLocked()
		p.unsaved.Store(true)
	}
}

// goBackLocked moves the positions back to ends, those of deletes. p.mu must be held.
func (p *progress) goBackLocked(ends map[channel.Key]telem.TimeStamp) {
	for key, end := range ends {
		if sent, ok := p.positions[key]; ok {
			p.positions[key] = max(min(sent, end), p.memory.Start)
		}
	}
}

// forgetLocked makes the progress hold nothing but its Core, and ends the read-back
// that works. p.mu must be held.
func (p *progress) forgetLocked() {
	p.memory = Memory{Core: p.memory.Core}
	p.asked.Keep(func(channel.Key) bool { return false })
	clear(p.positions)
	clear(p.deleted)
	clear(p.lost)
	clear(p.copying)
	clear(p.left)
	p.refusedUnits = nil
	p.coverage.Forget()
	p.trackLocked()
	p.back = backState{}
	p.sinceAsk.Track(nil)
	p.onAsk()
}

// forgetCopies makes each copy of the progress and of covered a lost one with nothing
// sent, so that the next start makes it again. covered holds the channels that a rule
// of the link with key covers now: a person asked to replace only those. The deletes
// that the other Core has not made stay, and new ones still go to it. A read-back stays
// as well, since only a person ends it. Nothing may copy meanwhile.
func (p *progress) forgetCopies(
	ctx context.Context,
	key link.Key,
	covered channel.Keys,
) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.collectLocked()
	lost := set.New(covered...).Add(lo.Keys(p.positions)...)
	left := Memory{
		Core:     p.memory.Core,
		Link:     key,
		Start:    p.memory.Start,
		Lost:     slices.Sorted(maps.Keys(lost)),
		Asked:    slices.Sorted(slices.Values(covered)),
		Deletes:  p.memory.Deletes,
		ReadBack: p.memory.ReadBack,
	}
	sent := make(map[channel.Key]telem.TimeStamp, len(left.Lost))
	for _, key := range left.Lost {
		sent[key] = left.Start
	}
	left.Positions = toPositions(sent)
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// This also deletes a damaged record, since it does not read it.
		if err := gorp.WrapWriter[uuid.UUID, *Memory](tx).
			Delete(ctx, left.Core); err != nil {
			return err
		}
		return p.memories.NewCreate().Entry(&left).Exec(ctx, tx)
	}); err != nil {
		return err
	}
	// The next save takes the deletes since the commit.
	p.memory, p.positions, p.lost = left, sent, lost
	clear(p.copying)
	clear(p.deleted)
	clear(p.left)
	p.refusedUnits = nil
	p.trackLocked()
	p.fills.Start(left.Start)
	p.asked.Keep(func(channel.Key) bool { return false })
	p.asked.Add(left.Asked...)
	return nil
}

// askBack makes the samples of ask the ones to read back. A nil ask ends a read-back,
// and forgets what the last one missed.
func (p *progress) askBack(ask *ReadBack) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memory.ReadBack, p.back = ask, backState{}
	// A person who asks again also wants what was deleted before.
	p.sinceAsk.Track(nil)
	if ask != nil {
		p.sinceAsk.TrackAll()
	}
	p.onAsk()
}

// linkKey returns the key of the link of the progress.
func (p *progress) linkKey() link.Key {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory.Link
}

// asksBack returns the link of the progress, and whether samples come back over it.
func (p *progress) asksBack() (link.Key, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memory.Link, p.readsBackLocked()
}

// backState says how the last read-back goes. It is zero without one.
func (p *progress) backState() backState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.ReadBack != nil && p.memory.ReadBack.Missing != "" {
		return backState{text: p.memory.ReadBack.Missing, misses: true}
	}
	return p.back
}

// backDeletes returns the deletes here whose samples a read-back leaves out: those
// since a person asked for it, and those that the other Core still has to make.
func (p *progress) backDeletes(d replication.Destination) []*engine.Deletes {
	if d.KeepDeleted {
		return []*engine.Deletes{p.sinceAsk}
	}
	return []*engine.Deletes{p.sinceAsk, p.deletes}
}

// backAsked returns what a person asked to read back, or nil when no read-back goes on,
// or when key is not the link of the progress any more. The next askBack over the link
// calls onAsk.
func (p *progress) backAsked(key link.Key, onAsk func()) *ReadBack {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.Link != key {
		return nil
	}
	p.onAsk = onAsk
	if !p.readsBackLocked() {
		return nil
	}
	return &ReadBack{
		TimeRange:  p.memory.ReadBack.TimeRange,
		Incomplete: p.memory.ReadBack.Incomplete,
	}
}

// sayBack makes back say how the read-back of ctx goes, unless a person asked for
// another one.
func (p *progress) sayBack(ctx context.Context, back backState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() == nil && p.back != back {
		p.back = back
		p.unsaved.Store(true)
	}
}

// endBack makes back the result of the read-back of ctx, which is over, unless a person
// asked for another one.
func (p *progress) endBack(ctx context.Context, back backState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if back.misses {
		p.memory.ReadBack.Missing, p.back = back.text, backState{}
	} else {
		p.memory.ReadBack, p.back = nil, back
	}
	p.sinceAsk.Track(nil)
	p.unsaved.Store(true)
}

// older returns the channels of here whose copy in held is from before the progress,
// with nobody asking to replace it: those that it does not hold, and the lost ones.
func (p *progress) older(here []copied, held holdings) channel.Keys {
	p.mu.Lock()
	defer p.mu.Unlock()
	return lo.FilterMap(here, func(c copied, _ int) (channel.Key, bool) {
		key := c.Key()
		isOlder := !lo.HasKey(p.positions, key) ||
			!p.asked.Contains(key) && p.isLostLocked(key, held)
		return key, isOlder && lo.HasKey(held.copies, key)
	})
}

// know drops the channels that this Core no longer has, and what the other Core, which
// holds held, lost. It returns the channels of here whose copy a start must make: those
// that the progress does not hold, and the lost ones. No rule here deletes the samples
// of a lost channel, also while the other Core does not take it again. A channel that
// is copied in another detail now keeps what its copy got before.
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
			delete(p.copying, key)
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
	for _, c := range here {
		sent, known := p.positions[c.Key()]
		before, ok := p.copying[c.Key()]
		if known && !p.lost.Contains(c.Key()) && (!ok || !before.isSame(c.detail)) {
			p.copying[c.Key()] = copying{
				detail: c.detail, since: c.slot.RoundUp(sent),
			}
			p.unsaved.Store(true)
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
func toPairs(pairs []replication.ProjectPair) map[project.Key]project.Key {
	return lo.SliceToMap(
		pairs,
		func(p replication.ProjectPair) (project.Key, project.Key) {
			return lo.FromPtr(p.Project), p.There
		},
	)
}

// fromPairs returns pairs in the order of the projects here.
func fromPairs(pairs map[project.Key]project.Key) []replication.ProjectPair {
	projects := make([]replication.ProjectPair, 0, len(pairs))
	for here, there := range pairs {
		projects = append(
			projects,
			replication.ProjectPair{Project: &here, There: there},
		)
	}
	slices.SortFunc(projects, func(a, b replication.ProjectPair) int {
		return cmp.Compare(a.Project.String(), b.Project.String())
	})
	return projects
}

// next returns the pairs of projects, and the channels of here that the progress does
// not hold, as the next start finds them. The other Core holds held.
func (p *progress) next(
	here []copied,
	held holdings,
) (map[project.Key]project.Key, []copied) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pairsLocked(held), p.unknownLocked(here, held)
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
// holds each of added. adopted holds the times of the copies that nobody asked to
// replace, which get what they lack. Nothing is sent to the others yet. The other Core
// must have their copies: a channel of the progress with no copy counts as deleted
// there, unless it is lost.
func (p *progress) begin(
	pairs map[project.Key]project.Key,
	added []copied,
	adopted map[channel.Key][]telem.TimeRange,
) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memory.Projects = fromPairs(pairs)
	for _, c := range added {
		p.positions[c.Key()] = p.memory.Start
		p.copying[c.Key()] = copying{detail: c.detail}
		p.lost.Remove(c.Key())
	}
	p.trackLocked()
	for _, c := range added {
		if held := adopted[c.Key()]; len(held) > 0 && c.slot > 0 {
			p.takeOverLocked(c, held)
		}
	}
}

// takeOverLocked makes the copy of c, which holds samples at the times held in a detail
// that this Core does not know, get a value of each slot of which it holds nothing.
// p.mu must be held.
func (p *progress) takeOverLocked(c copied, held []telem.TimeRange) {
	var (
		since = c.slot.RoundUp(held[len(held)-1].End)
		// This Core reports no sample from its end on as late.
		sent = max(min(since, p.cfg.Channel.End(c.Key())), p.memory.Start)
		at   = p.memory.Start
	)
	for _, tr := range held {
		tr = c.slot.Around(tr)
		p.fills.Add(late.Fill{
			Channel: c.Key(), TimeRange: at.Range(min(tr.Start, sent)),
		})
		at = max(at, tr.End)
	}
	p.positions[c.Key()] = sent
	p.copying[c.Key()] = copying{detail: c.detail, since: since}
}

// cover makes the policies of from those that decide which deletes cross, and ends what
// a person asked for of the channels that they do not cover. It does nothing when the
// progress is that of another link by now.
func (p *progress) cover(from *placement) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.memory.Link != from.destination.Link {
		return
	}
	covered := set.New(lo.Map(
		from.here, func(c copied, _ int) channel.Key { return c.Key() },
	)...)
	p.asked.Keep(func(key channel.Key) bool {
		if covered.Contains(key) {
			return true
		}
		// A later policy must not replace what the copy still has from before.
		if lo.HasKey(p.positions, key) && !p.deleted.Contains(key) {
			p.lost.Add(key)
		}
		return false
	})
	if p.coverage.Set(cover.Policies{
		Seq:          from.seq,
		Covered:      covered,
		KeepsDeleted: from.destination.KeepDeleted,
	}) {
		p.unsaved.Store(true)
	}
}

// findDeleted finds the copied channels whose copy is not among copies any more.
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

// start returns the positions of the channels that an engine copies from now on, with
// each loss until now. Those after it are in the deletes.
func (p *progress) start() map[channel.Key]telem.TimeStamp {
	p.mu.Lock()
	defer p.mu.Unlock()
	copying := set.New(lo.Filter(
		lo.Keys(p.positions),
		func(key channel.Key, _ int) bool { return !p.left.Contains(key) },
	)...)
	p.goBackLocked(p.coverage.StartCopy(copying))
	p.goBackLocked(p.deletes.Ends())
	return lo.PickBy(p.positions, func(key channel.Key, _ telem.TimeStamp) bool {
		return copying.Contains(key)
	})
}

// follow makes the progress that of e until stop, which saves it.
func (p *progress) follow(e *engine.Engine) (stop func(context.Context)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.engine = e
	return func(ctx context.Context) {
		p.save(ctx)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.engine = nil
		p.coverage.StopCopy()
	}
}

// locateLocked makes the positions those of now. p.mu must be held.
func (p *progress) locateLocked() {
	// The ends come first: the state holds those of the deletes that the engine made
	// since.
	ends := p.deletes.Ends()
	if p.engine != nil {
		maps.Copy(p.positions, p.engine.State().Positions)
	}
	p.goBackLocked(ends)
	p.goBackLocked(p.coverage.TakeEnds())
}

// collectLocked puts what p and its engine hold now in the memory. p.mu must be held.
func (p *progress) collectLocked() {
	deletes := p.deletes.All()
	// The late data, which comes after the state of the engine, holds what the state
	// left out.
	p.locateLocked()
	p.memory.Positions = toPositions(p.positions)
	p.memory.Fills = toSpans(p.fills.All())
	p.memory.Deletes = toDeletes(deletes)
	if p.memory.ReadBack != nil {
		p.memory.ReadBack.Deletes = toDeletes(p.sinceAsk.All())
	}
	p.memory.Deleted = slices.Sorted(maps.Keys(p.deleted))
	p.memory.Lost = slices.Sorted(maps.Keys(p.lost))
	p.memory.Details = toDetails(p.copying)
	p.memory.Asked = p.keepAskedLocked()
}

// keepAskedLocked drops the asked channels of which the other Core is owed nothing old,
// and returns those left. p.mu must be held, and the positions and the late data of the
// memory must be those of now.
func (p *progress) keepAskedLocked() channel.Keys {
	owed := make(set.Set[channel.Key])
	for _, span := range p.memory.Fills {
		owed.Add(span.Channels...)
	}
	return p.asked.Keep(func(key channel.Key) bool {
		sent, ok := p.positions[key]
		return ok &&
			(owed.Contains(key) || p.lost.Contains(key) || sent <= p.memory.Start)
	})
}

// copying is in what detail a channel is copied.
type copying struct {
	detail
	// since is Detail.Since.
	since telem.TimeStamp
}

// toDetails joins the channels that are copied in the same detail since the same time.
func toDetails(channels map[channel.Key]copying) []Detail {
	joined := make(map[copying]channel.Keys)
	for key, c := range channels {
		joined[c] = append(joined[c], key)
	}
	details := make([]Detail, 0, len(joined))
	for c, keys := range joined {
		slices.Sort(keys)
		details = append(details, Detail{
			Channels: keys, Samples: c.samples(), Since: c.since,
		})
	}
	slices.SortFunc(details, func(a, b Detail) int {
		return cmp.Compare(a.Channels[0], b.Channels[0])
	})
	return details
}

// toDeletes returns the deletes as the memory holds them, without the kept ones: the
// positions hold all that those change.
func toDeletes(deletes []engine.Delete) []Span {
	return lo.FilterMap(deletes, func(d engine.Delete, _ int) (Span, bool) {
		return Span{Channels: d.Channels, TimeRange: d.TimeRange}, !d.Kept
	})
}

// save saves the progress, or deletes it when its link is gone.
func (p *progress) save(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A change during the save sets unsaved again.
	p.unsaved.Store(false)
	p.collectLocked()
	ended := false
	if err := p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// The link can go between its commit and the save.
		exists, err := p.cfg.Link.NewRetrieve().
			Where(link.MatchKeys(p.memory.Link)).
			Exists(ctx, tx)
		if err != nil {
			return err
		}
		if ended = !exists; ended {
			if err = p.cfg.Status.NewWriter(tx).Delete(
				ctx, statusKey(p.memory.Link),
			); err != nil {
				return err
			}
			return p.memories.NewDelete().
				Where(gorp.MatchKeys[uuid.UUID, *Memory](p.memory.Core)).
				Exec(ctx, tx)
		}
		return p.memories.NewCreate().Entry(&p.memory).Exec(ctx, tx)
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

// details returns how far the copy was at the last save.
func (p *progress) details() Details {
	p.mu.Lock()
	defer p.mu.Unlock()
	crossed := make(map[channel.Key]telem.TimeStamp, len(p.positions))
	for _, pos := range p.memory.Positions {
		for _, key := range pos.Channels {
			if p.copiesLocked(key) {
				crossed[key] = pos.Sent
			}
		}
	}
	owing := make(set.Set[channel.Key])
	for _, span := range p.memory.Fills {
		for _, key := range span.Channels {
			sent, ok := crossed[key]
			if !ok {
				continue
			}
			owing.Add(key)
			// A position is also past the samples that wait right before it.
			if span.TimeRange.End >= sent {
				crossed[key] = min(sent, span.TimeRange.Start)
			}
		}
	}
	d := Details{
		Channels:  uint32(len(crossed)),
		Owing:     uint32(len(owing)),
		ReadsBack: p.readsBackLocked(),
	}
	// A channel at the start has nothing sent.
	if newest := lo.Max(lo.Values(crossed)); newest > p.memory.Start {
		d.Newest = newest
	}
	return d
}

// owes reports whether the other Core misses older samples now.
func (p *progress) owes() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return lo.SomeBy(p.fills.All(), func(f late.Fill) bool {
		return p.copiesLocked(f.Channel)
	})
}

// copiesLocked reports whether the other Core has a copy of the channel with key that
// the worker keeps up to date. p.mu must be held.
func (p *progress) copiesLocked(key channel.Key) bool {
	return !p.deleted.Contains(key) && !p.lost.Contains(key) && !p.left.Contains(key)
}

// withSince returns copies with the time from which on each one holds samples in its
// detail only.
func (p *progress) withSince(
	copies map[channel.Key]engine.Copy,
) map[channel.Key]engine.Copy {
	p.mu.Lock()
	defer p.mu.Unlock()
	return lo.MapValues(copies, func(c engine.Copy, key channel.Key) engine.Copy {
		c.Since = p.copying[key].since
		return c
	})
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

// owed returns the time of each channel of here that the other Core does not have yet,
// when the copies start at start. A channel that never reached it owes everything from
// then on, and one whose copy a person deleted there owes nothing.
func (p *progress) owed(
	here channel.Keys,
	start telem.TimeStamp,
) map[channel.Key][]telem.TimeRange {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.locateLocked()
	owed := make(map[channel.Key][]telem.TimeRange, len(here))
	for _, key := range here {
		if p.deleted.Contains(key) {
			continue
		}
		sent, ok := p.positions[key]
		if !ok {
			owed[key] = []telem.TimeRange{start.Range(telem.TimeStampMax)}
			continue
		}
		// No claim has moved the start while the link is down.
		sent, missed := moveStart(sent, p.memory.Start, start)
		owed[key] = []telem.TimeRange{sent.Range(telem.TimeStampMax)}
		if missed.Start < missed.End {
			owed[key] = append(owed[key], missed)
		}
	}
	for _, fill := range p.fills.All() {
		tr := fill.TimeRange
		tr.Start = max(tr.Start, start)
		if _, ok := owed[fill.Channel]; ok && tr.Start < tr.End {
			owed[fill.Channel] = append(owed[fill.Channel], tr)
		}
	}
	return owed
}
