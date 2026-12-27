// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"sync"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/telem"
)

// keyReads holds the Reads of each key and its home clock, from the first lookup that
// finds a segment of the key to its delete. A key that segments name again after a
// delete gets new Reads, so a read that opened before the delete can tell.
type keyReads struct {
	mu sync.Mutex
	m  map[ChannelKey]clockedReads
}

// clockedReads is the Reads of a key and its home clock.
type clockedReads struct {
	reads *unary.Reads
	clock ChannelKey
}

// stateSegment returns the newest segment of ch, which can be nil, on the clock of its
// last visible sample. Without a visible sample it returns false, with parted true when
// parts hold ch. An open segment with no sample does not count alone: a first write
// makes the segment of each key on its own, but a commit shows the samples of all its
// keys at once. stateSegment reads no part.
func stateSegment(ch *state.Channel) (seg state.Segment, ok, parted bool) {
	if ch == nil {
		return state.Segment{}, false, false
	}
	// Last cannot tell this: a sample can have the stamp telem.TimeStampMin.
	if _, ok = ch.At(0); !ok {
		return state.Segment{}, false, ch.Oldest != 0
	}
	clock, _ := ch.NewestClock()
	for s := range ch.All() {
		if s.Clock == clock {
			seg = *s
		}
	}
	return seg, true, false
}

// partSegment returns the record of the pointer that ends last in the parts of key,
// when only parts hold key and one of them holds a stamp in bounds. It returns false
// otherwise, and the error of a part that it cannot read. It reads parts, so the
// caller must not hold the lock of the keys.
func (e *engine) partSegment(
	key ChannelKey,
	bounds telem.TimeRange,
) (state.Segment, bool, error) {
	_, _, parted := stateSegment(e.state.Channel(key))
	if !parted || bounds.Span() <= 0 {
		return state.Segment{}, false, nil
	}
	count := e.register()
	defer e.unregister(count)
	ch := e.loadChannel(key)
	if ch == nil || ch.Oldest == 0 || bounds.Start > ch.PartedLast {
		return state.Segment{}, false, nil
	}
	if before, err := e.ckpt.Cache().Before(ch, bounds.End); before || err != nil {
		return state.Segment{}, false, err
	}
	r, ok, err := e.ckpt.Cache().Newest(ch)
	return r.Segment, ok, err
}

// readsAt returns the Reads of key and its home clock, the clock of its last sample in
// ch, which a load of the state gave key. A read of several keys takes each ch from one
// load, so keys that got their first samples from one commit join together. readsAt
// returns nil Reads when a delete of key runs or ch holds no sample, with parted true
// when only parts hold key and the engine holds no Reads of it yet. The caller then
// finds the newest record with partSegment and gives it to readsOfSegment. readsAt
// reads no part. The caller holds the lock of the keys since before the load.
func (db *DB) readsAt(
	key ChannelKey,
	ch *state.Channel,
) (_ *unary.Reads, _ ChannelKey, parted bool) {
	if db.engine.deleteRunning(key) {
		return nil, 0, false
	}
	seg, ok, parted := stateSegment(ch)
	if ok {
		return db.engine.readsOfSegment(key, seg), seg.Clock, false
	}
	if !parted {
		return nil, 0, false
	}
	e := db.engine
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	if h, held := e.reads.m[key]; held {
		return h.reads, h.clock, false
	}
	return nil, 0, true
}

// readsOfSegment returns the Reads of key that the engine holds, else makes them from
// seg, the newest segment of key: the key is an index when the segment names it as its
// clock. Each read takes the type of its own segment. The caller holds the lock of the
// keys.
func (e *engine) readsOfSegment(key ChannelKey, seg state.Segment) *unary.Reads {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	if h, held := e.reads.m[key]; held {
		return h.reads
	}
	if e.reads.m == nil {
		e.reads.m = make(map[ChannelKey]clockedReads)
	}
	r := unary.NewReads(e.Instrumentation, channel.Channel{
		Key:      key,
		DataType: telem.DataTypeCode(seg.DataType).DataType(),
		IsIndex:  seg.Clock == key,
		Index:    seg.Clock,
	})
	e.reads.m[key] = clockedReads{reads: r, clock: seg.Clock}
	return r
}

// heldReads returns the Reads of key that the engine holds, or nil.
func (e *engine) heldReads(key ChannelKey) *unary.Reads {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	return e.reads.m[key].reads
}

// dropReads removes the Reads of key at its delete. The caller holds the lock of the
// keys.
func (e *engine) dropReads(key ChannelKey) {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	delete(e.reads.m, key)
}
