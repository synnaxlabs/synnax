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
	"bytes"
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// MovedSamples counts the samples of a channel that a Writer stored later than the
// stamps that its caller sent.
type MovedSamples struct {
	// Key is the key of the channel.
	Key ChannelKey
	// Count is the number of moved samples.
	Count uint64
	// Largest is the largest move of one of them.
	Largest telem.TimeSpan
}

// add counts n more samples, the largest move of which is largest.
func (m *MovedSamples) add(n uint64, largest telem.TimeSpan) {
	m.Count += n
	m.Largest = max(m.Largest, largest)
}

// TakeMoved returns the samples of each data channel that the commits since the last
// TakeMoved stored later than their stamps, or nil with none, and whether the next
// sample of the writer can move. A sample moves only after the writer took each data
// channel of its group from one other writer, by DB.Handoff of the whole clock, by
// DB.Takeover, or by a Write after that writer closed. That writer was open at the same
// time, and its last commit stored stamps of its own. Until the stamps of the writer
// pass the last stamp of that writer, each sample takes the next free nanosecond after
// it. Write returns the frame with the stamps that it stores.
func (w *Writer) TakeMoved() (moved []MovedSamples, moving bool) {
	w.guard.check()
	w.lock.Lock()
	defer w.lock.Unlock()
	for _, g := range w.groups {
		moved = g.takeMoved(moved)
		moving = moving || g.floor != 0
	}
	return moved, moving
}

// takeMoved appends the moved samples of each key of w to moved, and starts their count
// again.
func (w *logWriter) takeMoved(moved []MovedSamples) []MovedSamples {
	if !w.raised {
		return moved
	}
	w.raised = false
	for _, lk := range w.keys {
		if lk.moved.Count > 0 {
			lk.moved.Key = lk.ch.Key
			moved = append(moved, lk.moved)
			lk.moved = MovedSamples{}
		}
	}
	return moved
}

// storeMoved counts the uncommitted moved samples of lk as stored, and returns whether
// there are any.
func (lk *logKey) storeMoved() bool {
	if lk.moving.Count == 0 {
		return false
	}
	lk.moved.add(lk.moving.Count, lk.moving.Largest)
	lk.moving = MovedSamples{}
	return true
}

// setFloor gives w a floor at the end of the last commit of the session that gave it
// gained, the keys that one handoff, or one claim of free keys, moved to w. It gives
// none unless that session wrote every data key of w, since the floor moves the samples
// of all of them. A writer of data against stored stamps and an adaptive group get
// none. With no new floor, w keeps the one that it has until a gained key holds a
// sample past it: a move would then store samples before that one.
func (w *logWriter) setFloor(gained []ChannelKey) {
	if w.stamps != nil || w.adapt != nil || w.unstored {
		return
	}
	if end := w.gainedEnd(gained); end != 0 {
		w.floor, w.judge = max(w.floor, end), w.mayMove != nil
	} else if slices.ContainsFunc(gained, func(k ChannelKey) bool {
		return w.st.Gained(k).End > w.floor
	}) {
		w.floor = 0
	}
}

// judgeFloor drops the floor of w when first, the first stamp that the caller sent
// since the handoff, is not movable. Call it before checkOrder, which reads the floor.
func (w *logWriter) judgeFloor(first telem.TimeStamp) {
	if w.judge && !w.mayMove(first) {
		w.floor = 0
	}
	w.judge = false
}

// gainedEnd returns the end of the last commit of the session that gave w gained, or
// zero unless it wrote every data key of w.
func (w *logWriter) gainedEnd(gained []ChannelKey) telem.TimeStamp {
	var from state.Gain
	keys := set.New(gained...)
	for _, lk := range w.keys {
		k := lk.ch.Key
		if !keys.Contains(k) {
			// A takeover across two clocks leaves w the clock that it had.
			if k == w.clock {
				continue
			}
			return 0
		}
		g := w.st.Gained(k)
		if g.Session == 0 || (from.Session != 0 && g.Session != from.Session) {
			return 0
		}
		from.Session, from.End = g.Session, max(from.End, g.End)
	}
	return from.End
}

// raise moves each stamp of fr, the checked frame, that lies before the floor of w to
// the next free nanosecond from the floor on, in a copy of the series of the clock. The
// first stamp that lies past them ends the floor. Call it once for each Write, before
// claim.
func (w *logWriter) raise(fr Frame) Frame {
	if w.in.n == 0 || w.in.held {
		return fr
	}
	w.sent = w.in.last
	if w.floor == 0 {
		return fr
	}
	at := max(w.floor, w.last+1)
	if w.in.first >= at {
		w.floor = 0
		return fr
	}
	fr = fr.ShallowCopy()
	for i, k := range fr.RawKeys() {
		if k != w.clock || fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		s.Data = bytes.Clone(s.Data)
		w.floor = w.in.raise(s, at)
		fr.SetRawSeriesAt(i, s)
		break
	}
	return fr
}

// raise moves the first stamps of s, the clock series of in, that lie before at, each
// to the next nanosecond from at on, and sets the fields of in to the new stamps. It
// returns the next stamp when it moved all of them, or zero.
func (in *logFrame) raise(s telem.Series, at telem.TimeStamp) telem.TimeStamp {
	n := int(in.n)
	stamp := func(i int) telem.TimeStamp { return s.ValueAt[telem.TimeStamp](i) }
	i := 0
	for ; i < n && stamp(i) < at; i++ {
		in.largest = max(in.largest, telem.TimeSpan(at-stamp(i)))
		s.SetValueAt(i, at)
		at++
	}
	in.moved, in.step = int64(i), 0
	in.first, in.last = stamp(0), stamp(n-1)
	if i == n {
		return at
	}
	for i++; i < n; i++ {
		in.step = smallerStep(in.step, telem.TimeSpan(stamp(i)-stamp(i-1)))
	}
	return 0
}
