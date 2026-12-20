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
	"encoding/binary"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

// rise checks that the stamps of each pointer of a clock segment do not fall and stay
// inside the range of the pointer. A stamp may repeat the one before it, except right
// after a span that it cuts, so that the pointers that the cut leaves never share a
// stamp. It takes the bytes of the segment in stream order.
//
// The last stamp of a pointer can be a stamp that fell, so from the first stamp of a
// pointer above its last one, rise checks two tracks: one that bounds the stamps by
// that last stamp, and one that bounds them below the first stamp of the next pointer
// in time, or by none when the pointer is the last one of the clock. At the end of the
// pointer it keeps the second track only when it cuts fewer samples.
type rise struct {
	ptrs state.Pointers
	// next returns the first stamp of the first pointer of the clock that ends at or
	// after a stamp, and false when there is none.
	next func(telem.TimeStamp) (telem.TimeStamp, bool, error)
	// p is the pointer of the next stamp, and i its sample in p.
	p int
	i uint32
	// low is the track that bounds the stamps of p by its last stamp. high is the
	// other one, with its bound, when split is true. mark is the length of low.bad
	// at the split.
	low, high track
	bound     telem.TimeStamp
	split     bool
	mark      int
	// part holds the bytes of a stamp that a block end split.
	part []byte
}

// track is one reading of the stamps of a pointer.
type track struct {
	// prev is the last kept stamp of the pointer when kept is true.
	prev telem.TimeStamp
	kept bool
	// span is the span in progress when open is true.
	span badSpan
	open bool
	bad  []badSpan
	// cuts is the number of samples that the track cut since the split.
	cuts uint32
}

// check checks stamp, sample i of ptr, with last as the greatest stamp in range.
func (t *track) check(ptr state.Pointer, i uint32, stamp, last telem.TimeStamp) {
	if stamp < ptr.First || stamp > last ||
		(t.kept && (stamp < t.prev || t.open && stamp == t.prev)) {
		t.cuts++
		if t.open {
			t.span.n++
		} else {
			t.span, t.open = badSpan{p: ptr, i: i, n: 1, prev: t.prev}, true
		}
		return
	}
	if t.open {
		t.span.next = stamp
		t.bad, t.open = append(t.bad, t.span), false
	}
	t.prev, t.kept = stamp, true
}

// end ends the pointer of t.
func (t *track) end() {
	if t.open {
		t.bad, t.open = append(t.bad, t.span), false
	}
	t.kept = false
}

// feed checks the stamps in b, the bytes of the segment from stream offset from.
func (r *rise) feed(b []byte, from int64) error {
	size := int64(telem.TimestampT.Density())
	to := from + int64(len(b))
	for r.p < r.ptrs.Len() {
		ptr := r.ptrs.At(r.p)
		at := int64(ptr.Offset) + size*int64(r.i) + int64(len(r.part))
		if at >= to {
			return nil
		}
		n := min(size-int64(len(r.part)), to-at)
		r.part = append(r.part, b[at-from:at-from+n]...)
		if int64(len(r.part)) < size {
			return nil
		}
		if err := r.check(
			telem.TimeStamp(binary.LittleEndian.Uint64(r.part)),
		); err != nil {
			return err
		}
		r.part = r.part[:0]
	}
	return nil
}

// check checks stamp, sample i of pointer p.
func (r *rise) check(stamp telem.TimeStamp) error {
	ptr := r.ptrs.At(r.p)
	if !r.split && stamp > ptr.Last {
		first, ok, err := r.next(ptr.Last + 1)
		if err != nil {
			return err
		}
		bound := telem.TimeStampMax
		if ok {
			bound = first - 1
		}
		if bound > ptr.Last {
			r.high, r.bound, r.split, r.mark = r.low, bound, true, len(r.low.bad)
			r.high.bad, r.high.cuts, r.low.cuts = nil, 0, 0
		}
	}
	r.low.check(ptr, r.i, stamp, ptr.Last)
	if r.split {
		r.high.check(ptr, r.i, stamp, r.bound)
	}
	if r.i++; r.i < ptr.Samples {
		return nil
	}
	r.low.end()
	if r.split {
		r.high.end()
		if r.high.cuts < r.low.cuts {
			r.low.bad = append(r.low.bad[:r.mark], r.high.bad...)
		}
		r.split = false
	}
	r.p, r.i = r.p+1, 0
	return nil
}

// bad returns the spans that the check cut.
func (r *rise) bad() []badSpan { return r.low.bad }
