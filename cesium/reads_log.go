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

// keyReads holds the Reads of each key, from the first lookup that finds a segment of
// the key to its delete. A key that segments name again after a delete gets new Reads,
// so a read that opened before the delete can tell.
type keyReads struct {
	mu sync.Mutex
	m  map[ChannelKey]*unary.Reads
}

// newestSegment returns the segment of the last visible sample of key, else its newest
// open segment, else the segment of the pointer that ends last in the parts of key. It
// returns false when key holds no segment, and the error of a part that it cannot read.
func (e *engine) newestSegment(key ChannelKey) (state.Segment, bool, error) {
	ch := e.state.Channel(key)
	if ch == nil {
		return state.Segment{}, false, nil
	}
	if clock, ok := ch.NewestClock(); ok {
		var newest state.Segment
		for seg := range ch.All() {
			if seg.Clock == clock {
				newest = *seg
			}
		}
		return newest, true, nil
	}
	if ch.Oldest == 0 {
		return state.Segment{}, false, nil
	}
	count := e.register()
	defer e.unregister(count)
	if ch = e.loadChannel(key); ch == nil || ch.Oldest == 0 {
		return state.Segment{}, false, nil
	}
	r, ok, err := e.ckpt.Cache().Newest(ch)
	return r.Segment, ok, err
}

// readsAt returns the Reads of key and its home clock, the clock of its newest segment.
// It returns nil Reads when the state holds no segment of key or a delete of key runs,
// and the error of a part that it cannot read. The first call that finds a segment
// makes the Reads from the newest one: the type of the key is that of its segments,
// which a writer keeps to one, and the key is an index when the segment names it as
// its clock. The caller holds db.mu.
func (db *DB) readsAt(key ChannelKey) (*unary.Reads, ChannelKey, error) {
	if db.deleteRunning(key) {
		return nil, 0, nil
	}
	seg, ok, err := db.engine.newestSegment(key)
	if !ok || err != nil {
		return nil, 0, err
	}
	e := db.engine
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	if r, held := e.reads.m[key]; held {
		return r, seg.Clock, nil
	}
	if e.reads.m == nil {
		e.reads.m = make(map[ChannelKey]*unary.Reads)
	}
	r := unary.NewReads(e.Instrumentation, channel.Channel{
		Key:      key,
		DataType: telem.DataTypeCode(seg.DataType).DataType(),
		IsIndex:  seg.Clock == key,
		Index:    seg.Clock,
	})
	e.reads.m[key] = r
	return r, seg.Clock, nil
}

// heldReads returns the Reads of key that the engine holds, or nil.
func (e *engine) heldReads(key ChannelKey) *unary.Reads {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	return e.reads.m[key]
}

// dropReads removes the Reads of key at its delete. The caller holds db.mu.
func (e *engine) dropReads(key ChannelKey) {
	e.reads.mu.Lock()
	defer e.reads.mu.Unlock()
	delete(e.reads.m, key)
}
