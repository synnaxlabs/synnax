// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// clockEntry orders the calls of the sessions on one live clock against the transfers
// of its control and the handoffs of its keys. A transfer and a handoff take mu to
// write. A Cesium call of a session holds mu to read across the call, so each call
// reads control of its channels on the clock at one state.
//
// Each session that persists and streams writes through one Cesium writer of its own,
// with one group per clock, and is a member of the entry of each of its clocks. Its
// open claims only the keys that no other writer holds. At its first write of a key
// that another member holds, the key moves to it through cesium.DB.Handoff. A key of a
// group with no index moves through cesium.DB.Takeover, also from a member of another
// entry. A transfer of control moves no key.
//
// Lock order: the entries in rising order of clock, then a Cesium writer, then a claim,
// then a gate region. The SyncClock of a group takes no entry lock, so a Cesium call
// can sync under mu. A write waits for the writes that lost control to it, and for the
// open of a member, only while it holds none of these locks.
type clockEntry struct {
	mu sync.RWMutex
	// clock is the key of the entry: the clock, or for a group with no index the first
	// channel of the group.
	clock cesium.ChannelKey
	// unindexed is true for the entry of a group with no index. Storage picks the clock
	// of each member at its open, and never one that another writer holds, so no two
	// members share a clock, and a key moves between them through cesium.DB.Takeover.
	unindexed bool
	ctl       *controlled
	// members holds the sessions with a shared writer on the clock, by the key of their
	// control subject. A member joins before its writer opens, so a write that the open
	// of the member refuses finds it.
	members map[string]*clockMember
	// holder is the member whose writer wrote the last stamps of the clock, or nil.
	holder atomic.Pointer[clockMember]
	// moves counts the handoffs of the whole clock that took records of a member that
	// no sync of the member covered. synced is the count of moves that the last sync of
	// the holder's writer covered.
	moves, synced atomic.Uint64
	// own holds the writers of the clock that sessions that only persist own. Their
	// sessions use them under mu held to read.
	own map[*clockMember]*cesium.Writer
	// syncing holds the writers that a writer of data against the stamps of the clock
	// syncs through syncClock. syncMu guards it, and nothing else is locked under it.
	syncMu  sync.Mutex
	syncing set.Set[*cesium.Writer]
	ins     alamos.Instrumentation
}

// clockMember is one session that writes the clock of an entry.
type clockMember struct {
	// subject is the control subject of the session, which names it as the holder of
	// the claims of its writer.
	subject control.Subject
	// keys are the keys of the session on the clock.
	keys []cesium.ChannelKey
	// w is the shared writer of the session, or nil until it opens. ready closes once
	// the open ends.
	w     *cesium.Writer
	ready chan struct{}
	// end is the start of the session, which a commit of an own writer that no longer
	// exists returns.
	end telem.TimeStamp
	// writes counts the writes of the session on the clock, and covered counts those
	// that a sync of its writer made durable. Both only rise, so a sync that read the
	// count before a write never covers the write.
	writes, covered atomic.Uint64
	// mark is the count of moves of the entry at the handoff that took records of the
	// session that no sync covered. Until a sync of the holder's writer covers it, the
	// sync of the session syncs that writer too. The entry's mu guards it.
	mark uint64
	// lost holds the error of a sync or close of another writer that lost samples that
	// the session wrote. Its next commit, sync, or close returns it once.
	lost atomic.Pointer[error]
	// closed is true once the own writer of the session in the entry's own closed. Its
	// close sets it under the entry's lock to read.
	closed bool
	// relaying holds the channel that closes once the running write of the session
	// relays, while that write stored samples on the clock and did not relay them. The
	// write sets it under the entry's lock to read, and clears it at its end with no
	// lock held, so a handoff that reads it late waits on a closed channel.
	relaying atomic.Pointer[chan struct{}]
	// stamping is relaying for a write that stored stamps of the clock, and nil for one
	// that stored only data on it.
	stamping atomic.Pointer[chan struct{}]
}

// dirty reports whether m wrote on the clock since a sync covered its writes.
func (m *clockMember) dirty() bool { return m.writes.Load() != m.covered.Load() }

// coverWrites records that a sync made the first n writes of m durable.
func (m *clockMember) coverWrites(n uint64) {
	covered := m.covered.Load()
	for covered < n && !m.covered.CompareAndSwap(covered, n) {
		covered = m.covered.Load()
	}
}

// errLost marks each loss that lose records.
var errLost = errors.New("lost the samples of a writer")

// lose records err as the loss of the samples that m wrote.
func (m *clockMember) lose(err error) {
	err = errors.Mark(err, errLost)
	m.lost.Store(&err)
}

// takeLost returns the loss of m and clears it, or nil when m lost no samples.
func (m *clockMember) takeLost() error {
	if err := m.lost.Swap(nil); err != nil {
		return *err
	}
	return nil
}

// syncClock is the SyncClock of a group that writes data against the stamps of the
// clock. It syncs the clock in each writer that can hold its stamps, and returns the
// errors of those syncs. The session of each writer also sees its failed sync at its
// next call. A writer that closed with no error is synced.
func (e *clockEntry) syncClock(ctx context.Context) error {
	e.syncMu.Lock()
	ws := e.syncing.Slice()
	e.syncMu.Unlock()
	var err error
	for _, w := range ws {
		err = errors.Join(
			err,
			errors.Skip(w.SyncClock(ctx, e.clock), cesium.ErrWriterClosed),
		)
	}
	return err
}

// addSyncing adds w to the writers that syncClock syncs.
func (e *clockEntry) addSyncing(w *cesium.Writer) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	e.syncing.Add(w)
}

// removeSyncing removes w from the writers that syncClock syncs.
func (e *clockEntry) removeSyncing(w *cesium.Writer) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	e.syncing.Remove(w)
}

// stamped records that the writer of m wrote stamps of the clock, so m holds it. The
// caller holds mu, to read when m writes, since only the holder of the clock's claim
// writes its stamps.
func (e *clockEntry) stamped(m *clockMember) {
	if e.holder.Swap(m) != m {
		e.addSyncing(m.w)
	}
}

// join adds m to the members of e before its writer opens.
func (e *clockEntry) join(m *clockMember) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.members[m.subject.Key] = m
}

// leave removes m, whose writer closed with closeErr, from e. The close made the
// records of the writer durable, so it covers the moves before it, as cover does. The
// caller holds mu.
func (e *clockEntry) leave(m *clockMember, closeErr error) error {
	if e.members[m.subject.Key] == m {
		delete(e.members, m.subject.Key)
	}
	if e.holder.CompareAndSwap(m, nil) {
		e.cover(m, e.moves.Load(), closeErr)
	}
	if m.w != nil {
		e.removeSyncing(m.w)
	}
	return m.takeLost()
}

// cover records a sync of the writer of the holder h that started at the count moves
// and ended with err. A sync that took back committed samples records the loss on each
// other member whose mark it covered. Any other error, such as a commit refusal that a
// close of h joins to its sync, is the error of h alone. The caller holds mu, to read
// at least.
func (e *clockEntry) cover(h *clockMember, moves uint64, err error) {
	synced := e.synced.Load()
	if errors.Is(err, cesium.ErrSamplesTakenBack) {
		for _, m := range e.members {
			if m != h && m.mark > synced && m.mark <= moves {
				m.lose(errors.Wrapf(
					err,
					"failed to make the samples of clock %d durable after its transfer",
					e.clock,
				))
			}
		}
	}
	for synced < moves && !e.synced.CompareAndSwap(synced, moves) {
		synced = e.synced.Load()
	}
}

// syncedBy records the end of a sync of the writer of m that started at the count moves
// while m held the clock, with err.
func (e *clockEntry) syncedBy(m *clockMember, moves uint64, err error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.holder.Load() == m && e.moves.Load() == moves {
		e.cover(m, moves, err)
	}
}

// syncMoved syncs the writer of the holder of the clock when a handoff took records of
// m that no sync covered since. It returns the error of that sync. The caller holds no
// lock of e.
func (e *clockEntry) syncMoved(ctx context.Context, m *clockMember) error {
	e.mu.RLock()
	h, ok := e.movedTo(m)
	e.mu.RUnlock()
	if !ok {
		return nil
	}
	moves := e.moves.Load()
	err := errors.Skip(h.w.SyncClock(ctx, e.clock), cesium.ErrWriterClosed)
	e.syncedBy(h, moves, err)
	return err
}

// coverMoved is syncMoved for a caller that holds mu to write. A sync that took back
// committed samples records the loss on each member whose mark it covered, m included.
func (e *clockEntry) coverMoved(ctx context.Context, m *clockMember) {
	if h, ok := e.movedTo(m); ok {
		moves := e.moves.Load()
		e.cover(h, moves, errors.Skip(
			h.w.SyncClock(ctx, e.clock),
			cesium.ErrWriterClosed,
		))
	}
}

// movedTo returns the holder of the clock when a handoff took records of m to it that
// no sync covered since. The caller holds mu, to read at least.
func (e *clockEntry) movedTo(m *clockMember) (*clockMember, bool) {
	if m.mark <= e.synced.Load() {
		return nil, false
	}
	h := e.holder.Load()
	return h, h != nil && h != m
}

// handOff moves to the shared writer of to the keys of the clock that the claims of
// held, a refusal of a write of to, hold, as far as keys hold them. keys are the keys
// of to on the clock that the write holds and does not skip. It moves them from each
// member that holds them, the clock's holder first. A part move first commits the
// stamps of the clock's holder, so that the commit of the move stores the data against
// them. It returns false when a holder is no member, such as a writer that only
// persists, and the write keeps its refusal. It returns the ready channel of a member
// whose writer did not open yet, and the channel of a write that stored samples through
// a writer that the handoff commits and did not relay them, so the caller waits for it
// with no lock held and writes again. A handoff that the writer from refuses closes
// from, whose session then fails, and the next write of to claims the keys. The caller
// holds mu.
func (e *clockEntry) handOff(
	ctx context.Context,
	ts *cesium.DB,
	to *clockMember,
	held cesium.HeldError,
	keys []cesium.ChannelKey,
) (<-chan struct{}, bool, error) {
	froms, wait, members := e.holders(held, to)
	if wait != nil || !members {
		return wait, members, nil
	}
	whole := slices.Contains(keys, e.clock)
	if wait = e.unrelayed(froms, to, whole); wait != nil {
		return wait, true, nil
	}
	for _, from := range froms {
		holder := e.holder.Load()
		if !whole && holder != nil && holder != from && holder != to {
			_, _, err := holder.w.Commit(ctx, func(k cesium.ChannelKey) bool {
				return k != e.clock
			})
			e.warn(err, "failed to commit the stamps of a clock before a handoff")
		}
		dirty := from.dirty()
		err := ts.Handoff(ctx, e.clock, from.w, to.w, keys...)
		if errors.Is(err, cesium.ErrHandoffRefused) {
			e.closeRefused(ctx, from, err)
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if !whole {
			continue
		}
		if dirty {
			from.mark = e.moves.Add(1)
		}
		from.coverWrites(from.writes.Load())
		if e.holder.CompareAndSwap(from, nil) {
			e.stamped(to)
		}
	}
	return nil, true, nil
}

// closeRefused closes the writer of from, which refused with err to give keys, so that
// its claims are free. The session of from then fails. The caller holds mu.
func (e *clockEntry) closeRefused(ctx context.Context, from *clockMember, err error) {
	key := "clock"
	if e.unindexed {
		key = "channel"
	}
	e.ins.L.Warn(
		"closed a writer that refused a handoff of its keys",
		zap.Uint32(key, e.clock),
		zap.Error(err),
	)
	if cErr := from.w.Close(ctx); cErr != nil {
		from.lose(cErr)
	}
}

// takeOver moves to the shared writer of to, a member of a group with no index, each of
// keys that the claims of held hold. The holders are members of entries, the entries of
// every group that holds a key of to. A holder of none of keys keeps its claims, since
// the write leaves its keys out. It returns false when a holder is no member, and the
// ready channel or the relay channel that the caller waits for, as handOff does. A
// holder that refuses closes, and the next write of to claims its keys. The caller
// holds the locks of entries.
func takeOver(
	ctx context.Context,
	ts *cesium.DB,
	entries []*clockEntry,
	to *clockMember,
	held cesium.HeldError,
	keys []cesium.ChannelKey,
) (<-chan struct{}, bool, error) {
	type holding struct {
		e    *clockEntry
		from *clockMember
	}
	var froms []holding
	for _, h := range held.Holders {
		s, ok := h.(control.Subject)
		if !ok {
			return nil, false, nil
		}
		if s.Key == to.subject.Key {
			continue
		}
		found := false
		for _, e := range entries {
			from := e.members[s.Key]
			if from == nil || !sharesAny(from.keys, to.keys) {
				continue
			}
			found = true
			if !sharesAny(from.keys, keys) {
				continue
			}
			if from.w == nil {
				return from.ready, true, nil
			}
			froms = append(froms, holding{e: e, from: from})
		}
		if !found {
			return nil, false, nil
		}
	}
	for _, h := range froms {
		if relayed := h.from.relaying.Load(); relayed != nil {
			return *relayed, true, nil
		}
	}
	for _, h := range froms {
		err := ts.Takeover(ctx, h.from.w, to.w, keys...)
		if errors.Is(err, cesium.ErrHandoffRefused) {
			h.e.closeRefused(ctx, h.from, err)
		} else if err != nil {
			return nil, false, err
		}
	}
	return nil, true, nil
}

// sharesAny reports whether a and b hold one key.
func sharesAny(a, b []cesium.ChannelKey) bool {
	return slices.ContainsFunc(a, func(k cesium.ChannelKey) bool {
		return slices.Contains(b, k)
	})
}

// unrelayed returns the channel of a write in flight that stored samples through the
// writer of a member that a handoff to to commits, and did not relay them yet: each of
// froms, whose writer the move commits, and for a part move the clock's holder, whose
// stamps it commits. After a commit of those samples, to could relay later samples of a
// key, or data on those stamps, before the write that stored them relays. It returns
// nil when no such write is in flight. The caller holds mu.
func (e *clockEntry) unrelayed(
	froms []*clockMember,
	to *clockMember,
	whole bool,
) <-chan struct{} {
	for _, from := range froms {
		if relayed := from.relaying.Load(); relayed != nil {
			return *relayed
		}
	}
	if holder := e.holder.Load(); !whole && holder != nil && holder != to {
		if relayed := holder.stamping.Load(); relayed != nil {
			return *relayed
		}
	}
	return nil
}

// othersStamping returns the channel of the running write of each member other than m
// that stored stamps of the clock and did not relay them yet.
func (e *clockEntry) othersStamping(m *clockMember) []<-chan struct{} {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var stamping []<-chan struct{}
	for _, other := range e.members {
		if other == m {
			continue
		}
		if relayed := other.stamping.Load(); relayed != nil {
			stamping = append(stamping, *relayed)
		}
	}
	return stamping
}

// holders returns the members other than to whose claims held names, the clock's
// holder first, then in order of subject. It returns false when a holder is no member,
// and the ready channel of a member whose writer did not open yet.
func (e *clockEntry) holders(
	held cesium.HeldError,
	to *clockMember,
) ([]*clockMember, <-chan struct{}, bool) {
	froms := make([]*clockMember, 0, len(held.Holders))
	for _, h := range held.Holders {
		s, ok := h.(control.Subject)
		if !ok {
			return nil, nil, false
		}
		from := e.members[s.Key]
		switch {
		case from == nil:
			return nil, nil, false
		case from == to:
			continue
		case from.w == nil:
			return nil, from.ready, true
		}
		froms = append(froms, from)
	}
	holder := e.holder.Load()
	slices.SortFunc(froms, func(a, b *clockMember) int {
		if a == holder || b == holder {
			return boolOrder(b == holder) - boolOrder(a == holder)
		}
		return strings.Compare(a.subject.Key, b.subject.Key)
	})
	return froms, nil, true
}

// boolOrder returns 1 for true and 0 for false.
func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// warn logs err with msg when err is not nil.
func (e *clockEntry) warn(err error, msg string) {
	if err != nil {
		e.ins.L.Warn(msg, zap.Uint32("clock", e.clock), zap.Error(err))
	}
}

// leads reports whether the session of m leads the control of the clock of e. The
// caller holds e.mu.
func (e *clockEntry) leads(m *clockMember) bool {
	st := e.ctl.c.LeadingState()
	return st != nil && st.Subject.Key == m.subject.Key
}

// ledByOther reports whether a session other than the session of m leads the control of
// the clock of e. The caller holds e.mu.
func (e *clockEntry) ledByOther(m *clockMember) bool {
	st := e.ctl.c.LeadingState()
	return st != nil && st.Subject.Key != m.subject.Key
}

// clockWriter is the handle of a session on one clock. A session with a shared writer
// writes every clock through that writer, and the handle only reads control and holds
// the session's member of the clock's entry. Any other session writes the clock
// through an own writer of the handle. A session that holds gates follows the entry
// even with an own writer: it reads control under the entry's lock.
type clockWriter struct {
	clock  cesium.ChannelKey
	own    *cesium.Writer
	entry  *clockEntry
	member *clockMember
	// shares is true when the session writes through its shared writer.
	shares bool
	// synced is true when own writes the clock and is in the entry's own.
	synced bool
	// lacked holds the keys of member that the session lacked control of when the
	// running call read control.
	lacked []cesium.ChannelKey
	// skipLacked reports from lacked. It is nil unless the handle follows an entry.
	skipLacked func(cesium.ChannelKey) bool
	// types holds the data type of the clock and of each key of member.
	types map[cesium.ChannelKey]telem.DataType
	// deferred is the index of the clock while the session writes data against the
	// clock's stamps, and nil once the session writes the clock too.
	deferred *channel.Channel
	// took is true once the session took the clock at its first frame that held it.
	took bool
	// unindexed is the group of a handle whose keys have no index, or nil.
	unindexed *unindexedGroup
}

// lock locks the entry of an own writer in the entry's own to read.
func (c *clockWriter) lock() {
	if c.synced {
		c.entry.mu.RLock()
	}
}

func (c *clockWriter) unlock() {
	if c.synced {
		c.entry.mu.RUnlock()
	}
}

// readControl returns the skip of a Cesium call. For a handle that follows an entry, it
// reads skip for each key of the session on the clock under the entry's read lock, and
// returns skipLacked, which reports what it read. Otherwise it returns skip.
func (c *clockWriter) readControl(
	skip func(cesium.ChannelKey) bool,
) func(cesium.ChannelKey) bool {
	if c.skipLacked == nil {
		return skip
	}
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	c.lacked = c.lacked[:0]
	for _, key := range c.member.keys {
		if skip(key) {
			c.lacked = append(c.lacked, key)
		}
	}
	return c.skipLacked
}

// lackedAtRead reports whether the session lacked control of key when the running call
// read control. It lacked the clock when it lacked each of its channels on it, so a
// call stores and sends no time without data.
func (c *clockWriter) lackedAtRead(key cesium.ChannelKey) bool {
	if key == c.clock {
		return len(c.lacked) == len(c.member.keys)
	}
	return slices.Contains(c.lacked, key)
}

// readWrite reads control for a write of the clock, as readControl does. A handle that
// follows an entry then waits with drain, with no lock held, and reads the whole clock
// again when drain dropped one of its channels.
func (c *clockWriter) readWrite(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
	drain func(context.Context, []cesium.ChannelKey) (bool, error),
) (func(cesium.ChannelKey) bool, error) {
	for {
		read := c.readControl(skip)
		if c.skipLacked == nil {
			return read, nil
		}
		again, err := drain(ctx, c.member.keys)
		if err != nil || !again {
			return read, err
		}
	}
}

// Write writes fr through the own writer of the clock. It reads control and waits as
// readWrite does.
func (c *clockWriter) Write(
	ctx context.Context,
	fr cesium.Frame,
	skip func(cesium.ChannelKey) bool,
	drain func(context.Context, []cesium.ChannelKey) (bool, error),
) (cesium.Frame, bool, error) {
	skip, err := c.readWrite(ctx, skip, drain)
	if err != nil {
		return fr, false, err
	}
	c.lock()
	defer c.unlock()
	if c.own == nil {
		return refuse(fr, c.member.keys)
	}
	written, skipped, err := c.own.Write(ctx, fr, skip)
	return written, skipped, c.explain(fr, err)
}

// explain explains a refusal err of a write of fr after the session took the clock.
func (c *clockWriter) explain(fr cesium.Frame, err error) error {
	if !c.took || !errors.Is(err, validate.ErrValidation) ||
		!holds(fr, c.member.keys) || holdsAll(fr, c.member.keys) {
		return err
	}
	// The session never opened the clock, so a refusal of a frame that leaves out the
	// clock or a data channel says why the frame needs it. The cause names the index as
	// a channel error, which the API names by record.
	return errors.Wrap(
		err,
		"the writer writes the index since its first frame that held it, so each "+
			"frame must hold the index and each of its data channels in the writer",
	)
}

// takeClock writes fr, which holds samples of the deferred clock of c, through the own
// writer of c, which takes the clock. A session with gates that does not lead the
// clock, or that lacked control of it when the write read control, is refused as skip
// refuses a take in Cesium. A session that only persists syncs the writers of the clock
// first. Once the clock is taken, a session that only persists adds its writer to the
// own writers of the clock. A write that is late leaves the clock as it was, and a
// later write takes it. A write that returns no error and no series of the clock
// breaks the take, and takeClock returns an error. The caller holds the entry's lock to
// write.
func (c *clockWriter) takeClock(
	ctx context.Context,
	mode Mode,
	fr cesium.Frame,
	skip func(cesium.ChannelKey) bool,
) (cesium.Frame, bool, error) {
	e := c.entry
	if c.lackedAtRead(c.clock) || (mode != ModePersistOnly && !e.leads(c.member)) {
		return refuse(fr, c.member.keys)
	}
	if mode == ModePersistOnly {
		if err := e.syncClock(ctx); err != nil {
			return fr, false, err
		}
	}
	written, skipped, err := c.own.Write(ctx, fr, skip)
	if _, late := errors.AsType[cesium.LateError](err); late {
		return written, skipped, err
	} else if err != nil {
		// A failed write can keep the claim of the clock, which the next leader needs
		// at the close of the session.
		err = errors.Join(err, c.own.Close(ctx))
		c.own = nil
		return written, skipped, err
	}
	// Skip reads the control that the refusal above read, so Cesium does not refuse.
	if !holds(written, []cesium.ChannelKey{c.clock}) {
		return fr, false, errors.Newf(
			"the writer of clock %d neither took the clock nor refused it",
			c.clock,
		)
	}
	c.deferred, c.took = nil, true
	if mode == ModePersistOnly {
		e.own[c.member] = c.own
		e.addSyncing(c.own)
		c.synced = true
	}
	return written, skipped, nil
}

// holds reports whether fr holds a series of one of keys.
func holds(fr cesium.Frame, keys []cesium.ChannelKey) bool {
	for i, k := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(i) && slices.Contains(keys, k) {
			return true
		}
	}
	return false
}

// holdsSamples reports whether fr holds a series of key with samples. A Cesium writer
// takes its clock only at a write with samples, so an empty series of the clock
// switches nothing.
func holdsSamples(fr cesium.Frame, key cesium.ChannelKey) bool {
	for i, k := range fr.RawKeys() {
		if k == key && !fr.ShouldExcludeRaw(i) && fr.RawSeriesAt(i).Len() > 0 {
			return true
		}
	}
	return false
}

func holdsAll(fr cesium.Frame, keys []cesium.ChannelKey) bool {
	for _, k := range keys {
		if !holds(fr, []cesium.ChannelKey{k}) {
			return false
		}
	}
	return true
}

// refuse returns fr without keys, and true when fr held a series of one of them.
func refuse(fr cesium.Frame, keys []cesium.ChannelKey) (cesium.Frame, bool, error) {
	if !holds(fr, keys) {
		return fr, false, nil
	}
	return fr.ExcludeKeys(keys), true, nil
}

// Commit commits the own writer of the clock. With no writer, it commits nothing and
// returns the start of the session.
func (c *clockWriter) Commit(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	skip = c.readControl(skip)
	c.lock()
	defer c.unlock()
	return c.commitLocked(ctx, skip)
}

// commitWrite commits the own writer of the clock with the control that the last write
// read, or with skip when the handle follows no entry.
func (c *clockWriter) commitWrite(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if c.skipLacked != nil {
		skip = c.skipLacked
	}
	c.lock()
	defer c.unlock()
	return c.commitLocked(ctx, skip)
}

// commitLocked is Commit for a caller that holds the entry's lock of an own writer in
// the entry's own.
func (c *clockWriter) commitLocked(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if c.own == nil {
		return c.member.end, false, nil
	}
	return c.own.Commit(ctx, skip)
}

// Sync syncs the own writer of the clock.
func (c *clockWriter) Sync(ctx context.Context) error {
	c.lock()
	defer c.unlock()
	if c.own == nil {
		return nil
	}
	return c.own.Sync(ctx)
}

// EndDomain ends the domain of the clock as cesium.Writer.EndDomain does, when decide
// reports that the session writes the clock and does not refuse the end. It commits the
// clock when decide refuses the end. The decision and the call run under one hold of
// the entry's read lock, so no transfer on the clock lands between them. EndDomain
// returns false when decide refuses the end, when the session lacks control of one of
// its channels on the clock, or when the clock keeps its domain for skip. A refusal for
// a lacked channel commits as a refusal by decide does. A session that does not write
// the clock ends nothing, and returns false while it lacks control of one of its
// channels on the clock or while another session leads the control of the clock. A
// session that joined the clock but did not take it yet also ends nothing, and returns
// false while another session leads.
func (c *clockWriter) EndDomain(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
	decide func(cesium.ChannelKey) (writes, refused bool),
) (bool, error) {
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	writes, refused := c.decideEnd(decide)
	lacks := slices.ContainsFunc(c.member.keys, skip)
	if !writes {
		return !lacks && c.entry.ctl.c.LeadingState() == nil, nil
	}
	// The own writer writes the clock only once it takes it, so a skip of the clock
	// cannot keep the domain before then.
	if c.deferred != nil && c.entry.ledByOther(c.member) {
		return false, nil
	}
	if refused || lacks {
		_, _, err := c.commitLocked(ctx, skip)
		return false, err
	}
	if c.own == nil {
		return false, nil
	}
	kept, err := c.own.EndDomain(ctx, skip)
	if err != nil {
		return false, err
	}
	return !kept, nil
}

// decideEnd returns decide for the clock of c. For the clock of a group, which storage
// picked for it or which is the clock of its source, decideEnd reports that the session
// writes it, and refuses nothing. Cesium ends no domain on the clock of a source.
func (c *clockWriter) decideEnd(
	decide func(cesium.ChannelKey) (writes, refused bool),
) (writes, refused bool) {
	if c.unindexed != nil {
		return true, false
	}
	return decide(c.clock)
}

// lockEntries locks the entries of ws, which clockWriters returns in rising order of
// the key of their entries, and returns the function that unlocks them.
func lockEntries(ws []*clockWriter) func() {
	entries := make([]*clockEntry, 0, len(ws))
	for _, c := range ws {
		entries = append(entries, c.entry)
	}
	return lockAll(entries)
}

// lockAll locks entries, which are in rising order of their keys, and returns the
// function that unlocks them.
func lockAll(entries []*clockEntry) func() {
	for _, e := range entries {
		e.mu.Lock()
	}
	return func() {
		for _, e := range entries {
			e.mu.Unlock()
		}
	}
}
