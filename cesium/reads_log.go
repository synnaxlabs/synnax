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

// reads holds what the reads of a database share.
type reads struct {
	e *engine
	// cursors, readers, and views pool the *logCursor, *logReader, and *logView
	// values that a Close gave back, for the reads of every key. A Close clears each
	// value first, so a pooled value holds nothing of its key or its read, and no value
	// that a cursor, a reader, or an iterator returned holds pooled memory.
	cursors, readers, views sync.Pool
	// mu guards keys.
	mu sync.Mutex
	// keys holds the Reads of each key and its home clock, from the first lookup that
	// finds a segment of the key to its delete. A key that segments name again after a
	// delete gets new Reads, so a read that opened before the delete can tell.
	keys map[ChannelKey]clockedReads
	// scan holds a value while a call of eachRecord scans whole parts.
	scan chan struct{}
}

func newReads(e *engine) *reads {
	return &reads{
		e:    e,
		keys: make(map[ChannelKey]clockedReads),
		scan: make(chan struct{}, 1),
	}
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

// segmentInParts returns the record of the pointer that ends last in the parts of key,
// when only parts hold key and one of them holds a stamp in bounds. It returns false
// otherwise, and the error of a part that it cannot read. It reads parts, so the caller
// must not hold the lock of the keys.
func segmentInParts(
	e *engine,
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

// at returns the Reads of key and its home clock, the clock of its last sample in ch,
// which a load of the state gave key. A read of several keys takes each ch from one
// load, so keys that got their first samples from one commit join together. at returns
// nil Reads when a delete of key runs or ch holds no sample, with parted true when only
// parts hold key and r holds no Reads of it yet. The caller then finds the newest
// record with segmentInParts and gives it to ofSegment. at reads no part. The caller
// holds the lock of the keys since before the load.
func (r *reads) at(
	key ChannelKey,
	ch *state.Channel,
) (_ *unary.Reads, _ ChannelKey, parted bool) {
	if r.e.deleteRunning(key) {
		return nil, 0, false
	}
	seg, ok, parted := stateSegment(ch)
	if ok {
		return r.ofSegment(key, seg), seg.Clock, false
	}
	if !parted {
		return nil, 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, held := r.keys[key]; held {
		return h.reads, h.clock, false
	}
	return nil, 0, true
}

// ofSegment returns the Reads of key that r holds, else makes them from seg, the newest
// segment of key: the key is an index when the segment names it as its clock. Each read
// takes the type of its own segment. The caller holds the lock of the keys.
func (r *reads) ofSegment(key ChannelKey, seg state.Segment) *unary.Reads {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, held := r.keys[key]; held {
		return h.reads
	}
	made := unary.NewReads(r.e.Instrumentation, channel.Channel{
		Key:      key,
		DataType: telem.DataTypeCode(seg.DataType).DataType(),
		IsIndex:  seg.Clock == key,
		Index:    seg.Clock,
	})
	r.keys[key] = clockedReads{reads: made, clock: seg.Clock}
	return made
}

// held returns the Reads of key that r holds, or nil.
func (r *reads) held(key ChannelKey) *unary.Reads {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.keys[key].reads
}

// drop removes the Reads of key at its delete. The caller holds the lock of the keys.
func (r *reads) drop(key ChannelKey) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.keys, key)
}
