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
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// groupEntry orders the calls of the sessions on one group of channels against the
// transfers of its control and the moves of its keys. A transfer and a move take mu to
// write. A Cesium call of a session holds mu to read across the call, so each call
// reads control of its channels in the group at one state.
//
// Each session that persists and streams writes through one Cesium writer of its own,
// with one group for each clock, and is a member of the entry of each of its groups.
// Storage picks the clock of each member at its open, and never one that another writer
// holds, so no two members share a clock. The open claims only the keys that no other
// writer holds. At the first write of a key that another member holds, also a member of
// another entry, the key moves to the session through cesium.DB.Takeover. A transfer of
// control moves no key.
//
// Lock order: the entries in rising order of first, then a Cesium writer, then a claim,
// then a gate region. The SyncClock of a group takes no entry lock, so a Cesium call
// can sync under mu. A write waits for the writes that lost control to it, and for the
// open of a member, only while it holds none of these locks.
type groupEntry struct {
	mu sync.RWMutex
	// first is the first channel of the group, the key of the entry.
	first cesium.ChannelKey
	// members holds the sessions with a shared writer on the group, by the key of their
	// control subject. A member joins before its writer opens, so a write that the open
	// of the member refuses finds it.
	members map[string]*groupMember
	ins     alamos.Instrumentation
}

// groupMember is one session that writes the group of an entry.
type groupMember struct {
	// subject is the control subject of the session, which names it as the holder of
	// the claims of its writer.
	subject control.Subject
	// keys are the keys of the session in the group.
	keys []cesium.ChannelKey
	// w is the shared writer of the session, or nil until it opens. ready closes once
	// the open ends.
	w     *cesium.Writer
	ready chan struct{}
	// lost holds the error of the close of a writer that refused to give its keys. The
	// next commit, sync, or close of its session returns it once.
	lost atomic.Pointer[error]
	// relaying holds the channel that closes once the running write of the session
	// relays, while that write stored samples of the group and did not relay them. The
	// write sets it under the entry's lock to read, and clears it at its end with no
	// lock held, so a move that reads it late waits on a closed channel.
	relaying atomic.Pointer[chan struct{}]
}

// errLost marks each loss that lose records.
var errLost = errors.New("lost the samples of a writer")

// lose records err as the loss of the samples that m wrote.
func (m *groupMember) lose(err error) {
	err = errors.Mark(err, errLost)
	m.lost.Store(&err)
}

// takeLost returns the loss of m and clears it, or nil when m lost no samples.
func (m *groupMember) takeLost() error {
	if err := m.lost.Swap(nil); err != nil {
		return *err
	}
	return nil
}

// join adds m to the members of e before its writer opens.
func (e *groupEntry) join(m *groupMember) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.members[m.subject.Key] = m
}

// leave removes m, whose writer closed, from e, and returns the loss of m. The caller
// holds mu.
func (e *groupEntry) leave(m *groupMember) error {
	if e.members[m.subject.Key] == m {
		delete(e.members, m.subject.Key)
	}
	return m.takeLost()
}

// closeRefused closes the writer of from, which refused with err to give keys, so that
// its claims are free. The session of from then fails. The caller holds mu.
func (e *groupEntry) closeRefused(ctx context.Context, from *groupMember, err error) {
	e.ins.L.Warn(
		"closed a writer that refused to give its keys",
		zap.Uint32("channel", e.first),
		zap.Error(err),
	)
	if cErr := from.w.Close(ctx); cErr != nil {
		from.lose(cErr)
	}
}

// takeOver moves to the shared writer of to each of keys that the claims of held, a
// refusal of a write of to, hold. The holders are members of entries, the entries of
// every group that holds a key of to. A holder of none of keys keeps its claims, since
// the write leaves its keys out. It returns false when a holder is no member, such as a
// writer that only persists, and the write keeps its refusal. It returns the ready
// channel of a member whose writer did not open yet, and the channel of a write that
// stored samples through the writer of a holder and did not relay them, so the caller
// waits for it with no lock held and writes again. A holder that refuses closes, its
// session then fails, and the next write of to claims its keys. The caller holds the
// locks of entries.
func takeOver(
	ctx context.Context,
	ts *cesium.DB,
	entries []*groupEntry,
	to *groupMember,
	held cesium.HeldError,
	keys []cesium.ChannelKey,
) (<-chan struct{}, bool, error) {
	type holding struct {
		e    *groupEntry
		from *groupMember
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
		if errors.Is(err, cesium.ErrTakeoverRefused) {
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

// clockWriter is the handle of a session on one group of channels, which share the
// clock that storage picked for them. A session with a shared writer writes every group
// through that writer, and the handle only reads control and holds the session's member
// of the group's entry. Any other session writes the group through an own writer of the
// handle. A session that holds gates follows the entry even with an own writer: it
// reads control under the entry's lock.
type clockWriter struct {
	// clock is the clock of the group, or zero until the open ends.
	clock  cesium.ChannelKey
	own    *cesium.Writer
	entry  *groupEntry
	member *groupMember
	group  *group
	// shares is true when the session writes through its shared writer.
	shares bool
	// lacked holds the keys of member that the session lacked control of when the
	// running call read control.
	lacked []cesium.ChannelKey
	// skipLacked reports from lacked. It is nil for a session with no gates.
	skipLacked func(cesium.ChannelKey) bool
	// types holds the data type of each key of member.
	types map[cesium.ChannelKey]telem.DataType
	// watched holds the controller of each key of member, in their order, and seen its
	// turns at the last write of the group. ended is true from the end of the domain
	// for a turn on the key until the session writes the key. All are empty for a
	// session with no gates.
	watched []*controlled
	seen    []uint64
	ended   []bool
}

// watchTurns starts to watch the turns of each key of the group, from those that the
// last session on its clock had seen.
func (cs *controls) watchTurns(c *clockWriter, g *gates) {
	if c.skipLacked == nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, key := range c.member.keys {
		ctl := g.controlled[channel.Key(key)]
		c.watched, c.seen = append(c.watched, ctl), append(c.seen, ctl.left[c.clock])
		if c.shares {
			ctl.source.Store(c.group.followed)
		}
	}
	c.ended = make([]bool, len(c.watched))
}

// leaveTurns records the turns that the session of c has seen, for the next session on
// its clock.
func (cs *controls) leaveTurns(c *clockWriter) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for i, ctl := range c.watched {
		if c.seen[i] == 0 {
			continue
		}
		if ctl.left == nil {
			ctl.left = make(map[cesium.ChannelKey]uint64)
		}
		ctl.left[c.clock] = c.seen[i]
	}
}

// takeTurn counts a move of key i of the group to the session, while key i has
// followers.
func (c *clockWriter) takeTurn(i int) {
	if c.watched[i].followers.Load() > 0 {
		c.seen[i] = c.watched[i].turns.Add(1)
	}
}

// lostTurn reports whether the domain of the group must end before the write of fr: a
// channel with followers lost a turn to another session since the last write of the
// group, or the session lacks it and fr stamps others of the group. While the session
// writes none of that channel after an end, the domain holds none of its samples, so it
// needs no other end until its next sample, which starts a domain of its own.
func (c *clockWriter) lostTurn(fr cesium.Frame) bool {
	lost, refused := false, c.lackedAtRead(c.clock)
	for i, ctl := range c.watched {
		key := c.member.keys[i]
		turns, lacked := ctl.turns.Load(), c.lackedAtRead(key)
		turned := turns != c.seen[i] || (lacked && !refused)
		c.seen[i] = turns
		if turned && !c.ended[i] && ctl.followers.Load() > 0 {
			lost, c.ended[i] = true, true
		}
		if c.ended[i] && !lacked && holdsSamples(fr, key) {
			lost, c.ended[i] = true, false
		}
	}
	return lost
}

// readControl returns the skip of a Cesium call. For a session with gates, it reads
// skip for each key of the session in the group under the entry's read lock, and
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
// read control. It lacked the clock when it lacked each of its channels in the group,
// so a call stores and sends no time without data.
func (c *clockWriter) lackedAtRead(key cesium.ChannelKey) bool {
	if key == c.clock {
		return len(c.lacked) == len(c.member.keys)
	}
	return slices.Contains(c.lacked, key)
}

// readWrite reads control for a write of the group, as readControl does. A session with
// gates then waits with drain, with no lock held, and reads the whole group again when
// drain dropped one of its channels.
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

// Write writes fr through the own writer of the group. It reads control and waits as
// readWrite does. A session with gates and an own writer only streams, so the write
// loses the samples of each channel with followers that it streams.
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
	written, refused, err := c.own.Write(ctx, fr, skip)
	if err != nil {
		return written, refused, err
	}
	for i, ctl := range c.watched {
		if ctl.followers.Load() > 0 && holdsSamples(written, c.member.keys[i]) {
			ctl.lose()
		}
	}
	return written, refused, nil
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

// holdsSamples reports whether fr holds a series of key with samples.
func holdsSamples(fr cesium.Frame, key cesium.ChannelKey) bool {
	for i, k := range fr.RawKeys() {
		if k == key && !fr.ShouldExcludeRaw(i) && fr.RawSeriesAt(i).Len() > 0 {
			return true
		}
	}
	return false
}

// Commit commits the own writer of the group.
func (c *clockWriter) Commit(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	return c.own.Commit(ctx, c.readControl(skip))
}

// commitWrite commits the own writer of the group with the control that the last write
// read, or with skip for a session with no gates.
func (c *clockWriter) commitWrite(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if c.skipLacked != nil {
		skip = c.skipLacked
	}
	return c.own.Commit(ctx, skip)
}

// EndDomain ends the domain of the clock as cesium.Writer.EndDomain does. When the
// session lacks control of one of its channels in the group, EndDomain commits the
// group and returns false. It also returns false when the clock keeps its domain for
// skip. The read of control and the call share one hold of the entry's read lock, so no
// transfer in the group lands between them.
func (c *clockWriter) EndDomain(
	ctx context.Context,
	skip func(cesium.ChannelKey) bool,
) (bool, error) {
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	if slices.ContainsFunc(c.member.keys, skip) {
		_, _, err := c.own.Commit(ctx, skip)
		return false, err
	}
	kept, err := c.own.EndDomain(ctx, skip)
	return err == nil && !kept, err
}

// lockEntries locks the entries of ws, which clockWriters returns in rising order of
// the key of their entries, and returns the function that unlocks them.
func lockEntries(ws []*clockWriter) func() {
	entries := make([]*groupEntry, 0, len(ws))
	for _, c := range ws {
		entries = append(entries, c.entry)
	}
	return lockAll(entries)
}

// lockAll locks entries, which are in rising order of their keys, and returns the
// function that unlocks them.
func lockAll(entries []*groupEntry) func() {
	for _, e := range entries {
		e.mu.Lock()
	}
	return func() {
		for _, e := range entries {
			e.mu.Unlock()
		}
	}
}
