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

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// groupEntry orders the calls of the sessions on one group of channels against the
// transfers of its control and the moves of its keys. A transfer and a move take mu to
// write. A Cesium call of a session holds mu to read across the call, so each call
// reads control of its channels in the group at one state.
//
// Each session writes through one Cesium writer of its own, with one group for each
// clock. A session that persists and streams is a member of the entry of each of its
// groups. A session that only persists has entries of its own, since it holds no
// control, so a transfer never waits for its writes.
//
// Storage picks the clock of each member at its open, and never one that another writer
// holds, so no two members share a clock. The open claims only the keys that no other
// writer holds. At the first write of a key that another member holds, also a member of
// another entry, the key moves to the session through cesium.DB.Takeover. A transfer of
// control moves no key.
//
// Lock order: the entries in rising order of first, then a Cesium writer, then a claim,
// then a controller. The SyncClock of a group takes no entry lock, so a Cesium call can
// sync under mu. A write waits for the writes that lost control to it, and for the open
// of a member, only while it holds none of these locks.
type groupEntry struct {
	mu sync.RWMutex
	// first is the first channel of the group, the key of the entry.
	first cesium.ChannelKey
	// members holds the sessions on the group that take keys. A member joins before its
	// writer opens, so a write that the open of the member refuses finds it. Until its
	// open fails, a session can share the control subject of another member.
	members set.Set[*groupMember]
	ins     alamos.Instrumentation
}

// groupMember is one session that writes the group of an entry.
type groupMember struct {
	// subject is the control subject of the session, which names it as the holder of
	// the claims of its writer.
	subject control.Subject
	// keys are the keys of the session in the group.
	keys []cesium.ChannelKey
	// w is the Cesium writer of the session, or nil until it opens. ready closes once
	// the open ends.
	w     *cesium.Writer
	ready chan struct{}
	// relaying holds the channel that closes once the running write of the session
	// relays, while that write stored samples of the group and did not relay them. The
	// write sets it under the entry's lock to read, and clears it at its end with no
	// lock held, so a move that reads it late waits on a closed channel.
	relaying atomic.Pointer[chan struct{}]
}

// join adds m to the members of e before its writer opens.
func (e *groupEntry) join(m *groupMember) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.members.Add(m)
}

// leave removes m, whose writer closed, from e. The caller holds mu.
func (e *groupEntry) leave(m *groupMember) {
	e.members.Remove(m)
}

// membersOf returns the members of e other than to that have the control subject s and
// write a key of to. Another session with the subject of to can hold a key until its
// open is refused. The caller holds mu.
func (e *groupEntry) membersOf(s control.Subject, to *groupMember) []*groupMember {
	return lo.Filter(e.members.Slice(), func(m *groupMember, _ int) bool {
		return m != to && m.subject.Key == s.Key && sharesAny(m.keys, to.keys)
	})
}

// closeRefused closes the writer of from, which refused with err to give keys, so that
// its claims are free. The session of from then fails. The caller holds mu.
func (e *groupEntry) closeRefused(ctx context.Context, from *groupMember, err error) {
	e.ins.L.Warn(
		"closed a writer that refused to give its keys",
		zap.Uint32("channel", e.first),
		zap.Error(errors.Combine(err, from.w.Close(ctx))),
	)
}

// takeOver moves to the Cesium writer of to each of keys that the claims of held, a
// refusal of a write of to, hold. The holders are members of entries, the entries of
// every group that holds a key of to. A holder of none of keys keeps its claims, since
// the write leaves its keys out. It returns false when a holder is no member, such as a
// writer that only persists, and the write keeps its refusal, or a session that left
// since the refusal. It returns the ready channel of a member whose writer did not open
// yet, and the channel of a write that stored samples through the writer of a holder
// and did not relay them, so the caller waits for it with no lock held and writes
// again. A holder that refuses closes, its session then fails, and the next write of to
// claims its keys. The caller holds the locks of entries.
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
		found := false
		for _, e := range entries {
			for _, from := range e.membersOf(s, to) {
				found = true
				if !sharesAny(from.keys, keys) {
					continue
				}
				if from.w == nil {
					return from.ready, true, nil
				}
				froms = append(froms, holding{e: e, from: from})
			}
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
// clock that storage picked for them. It reads control of the group under the lock of
// its entry, and holds the session's member of that entry.
type clockWriter struct {
	// clock is the clock of the group, or zero until the open ends.
	clock  cesium.ChannelKey
	entry  *groupEntry
	member *groupMember
	group  *group
	// lacked holds the keys of member that the session lacked control of when the
	// running call read control.
	lacked []cesium.ChannelKey
	// units holds the key of the unit of each key of member that has one.
	units map[cesium.ChannelKey]uint16
	// uncommitted holds every sample that the session stored in the group since its
	// last commit. It stays zero when the session auto commits.
	uncommitted telem.TimeRange
	// withheld holds the samples of each key that the last commit skipped.
	withheld map[cesium.ChannelKey]telem.TimeRange
}

// readControl reads skip for each key of the session in the group under the entry's
// read lock. lackedAtRead then reports what it read.
func (c *clockWriter) readControl(skip func(cesium.ChannelKey) bool) {
	c.entry.mu.RLock()
	defer c.entry.mu.RUnlock()
	c.lacked = c.lacked[:0]
	for _, key := range c.member.keys {
		if skip(key) {
			c.lacked = append(c.lacked, key)
		}
	}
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

// readWrite reads the control that g holds for a write of the group, as readControl
// does. It then waits with g.drain, with no lock held, and reads the whole group again
// when drain dropped one of its channels.
func (c *clockWriter) readWrite(ctx context.Context, g *gates) error {
	for {
		c.readControl(g.skipWrite)
		if again, err := g.drain(ctx, c.member.keys); err != nil || !again {
			return err
		}
	}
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
