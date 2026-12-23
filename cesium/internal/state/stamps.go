// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// ErrStampsNotDurable is the error of StampsDurable when a sync of the clock can still
// make the stamps that the commits need durable.
var ErrStampsNotDurable = errors.Wrap(index.ErrDiscontinuous, "stamps not durable")

// stampNeed is the samples of one commit against the stored stamps of a clock, whose
// stamps the clock must hold.
type stampNeed struct {
	alignment   telem.Alignment
	samples     uint32
	first, last telem.TimeStamp
}

// stampWaitRequest waits until the durable pointers of its clock hold the stamps of
// each need. It answers on done, which only it writes, so an abandoned wait answers no
// other call.
type stampWaitRequest struct {
	w *Writer
	// on is the clock of the needs, or zero for the clock of w.
	on    uint32
	needs []stampNeed
	// first and last are the first and last stamps that needs name.
	first, last telem.TimeStamp
	// pre holds the part records of the clock. The owner reads it until it answers.
	pre  preloads
	park bool
	done chan error
	// abandoned is true once the caller stopped waiting, and the owner then drops it.
	abandoned atomic.Bool
}

func (r *stampWaitRequest) fail(err error) { r.done <- err }

// clock returns the clock whose stamps r waits for.
func (r *stampWaitRequest) clock() uint32 {
	if r.on != 0 {
		return r.on
	}
	return r.w.cfg.Clock
}

func (r *stampWaitRequest) run(s *State) {
	done, err := s.stampsDurable(r)
	switch {
	case done:
		r.done <- err
	case !r.park:
		r.done <- r.undurable(ErrStampsNotDurable)
	default:
		s.stampWaits = append(s.stampWaits, r)
	}
}

// undurable returns the error of a wait that ends before the stamps of r are durable,
// which wraps cause.
func (r *stampWaitRequest) undurable(cause error) error {
	return errors.Wrapf(
		cause,
		"clock %d has not made the stamps from %d to %d durable",
		r.clock(),
		r.first,
		r.last,
	)
}

// stampsDurable returns true and nil when the durable pointers of the clock of r hold
// the stamps of each need, and true and an error when the visible pointers lack one,
// since no later entry can make it durable. It returns true and errMissing when r lacks
// part records, and false otherwise.
func (s *State) stampsDurable(r *stampWaitRequest) (bool, error) {
	clock := r.clock()
	ch := s.core.channels[clock]
	var pl *Preload
	if ch != nil {
		// A parked wait comes here again after each durable entry.
		r.pre.needs.Keys = r.pre.needs.Keys[:0]
		var loaded bool
		if pl, loaded = r.pre.of(ch, r.first, r.last); !loaded {
			return true, errMissing
		}
	}
	held := func(n stampNeed, durableView bool) bool {
		if ch == nil {
			return false
		}
		ok, _ := ch.holds(
			s.core.segments,
			n.alignment,
			n.samples,
			n.first,
			n.last,
			durableView,
			pl,
		)
		return ok
	}
	for _, n := range r.needs {
		if held(n, true) {
			continue
		}
		if held(n, false) {
			return false, nil
		}
		return true, errors.Wrapf(
			index.ErrDiscontinuous,
			"clock %d took back the stamps from %d to %d",
			clock,
			n.first,
			n.last,
		)
	}
	return true, nil
}

// checkStampWaits answers each parked wait whose stamps are durable or gone, or which
// lacks part records, and drops the abandoned ones.
func (s *State) checkStampWaits() {
	waits := s.stampWaits[:0]
	for _, r := range s.stampWaits {
		if r.abandoned.Load() {
			continue
		}
		if done, err := s.stampsDurable(r); done {
			r.done <- err
			continue
		}
		waits = append(waits, r)
	}
	clear(s.stampWaits[len(waits):])
	s.stampWaits = waits
}

// WaitStamps waits until the durable pointers of the clock of w hold the stamps of the
// samples of each of commits. Each is a commit of w against the stored stamps of the
// clock, before TakeClock or with no TakeClock. It returns an error that wraps
// ctx.Err() when ctx ends first, and the commits then stay visible. It returns an error
// when the clock took back a stamp that commits need, after the owner took back in the
// same step the visible data of w that needed it.
func (w *Writer) WaitStamps(ctx context.Context, commits ...*log.Commit) error {
	return w.waitStamps(ctx, 0, commits)
}

// WaitStampsOn waits as WaitStamps does, for the stamps of clock, which can be another
// clock than that of w. Each of commits is then a commit against the stored stamps of
// clock that w has not made yet.
func (w *Writer) WaitStampsOn(
	ctx context.Context,
	clock uint32,
	commits ...*log.Commit,
) error {
	return w.waitStamps(ctx, clock, commits)
}

// waitStamps waits for the stamps of commits on clock, or on the clock of w when clock
// is zero.
func (w *Writer) waitStamps(
	ctx context.Context,
	clock uint32,
	commits []*log.Commit,
) error {
	if len(commits) == 0 {
		return nil
	}
	return w.askStamps(true, clock, commits, func(r *stampWaitRequest) error {
		select {
		case err := <-r.done:
			return err
		case <-w.s.exit:
			return wait(w.s, r.done)
		case <-ctx.Done():
			r.abandoned.Store(true)
			return r.undurable(ctx.Err())
		}
	})
}

// StampsDurable returns nil when the durable pointers of the clock of w hold the stamps
// of the samples of each of commits. It returns an error that wraps ErrStampsNotDurable
// when only the visible pointers hold them, and the error of WaitStamps when the clock
// took one back. It does not wait.
func (w *Writer) StampsDurable(commits ...*log.Commit) error {
	if len(commits) == 0 {
		return nil
	}
	return w.askStamps(false, 0, commits, func(r *stampWaitRequest) error {
		return wait(w.s, r.done)
	})
}

// askStamps asks the owner if the stamps of commits on clock, or on the clock of w when
// clock is zero, are durable, and returns what await gets for the request. When park is
// true, the owner answers once they are.
func (w *Writer) askStamps(
	park bool,
	clock uint32,
	commits []*log.Commit,
	await func(*stampWaitRequest) error,
) error {
	r := &stampWaitRequest{
		pre:   preloads{ordered: true},
		w:     w,
		on:    clock,
		needs: make([]stampNeed, len(commits)),
		first: telem.TimeStampMax,
		last:  telem.TimeStampMin,
		park:  park,
		done:  make(chan error, 1),
	}
	for i, c := range commits {
		n := stampNeed{
			alignment: telem.Alignment(c.Alignment),
			samples:   c.Samples,
			first:     telem.TimeStamp(c.First),
			last:      telem.TimeStamp(c.Last),
		}
		r.needs[i] = n
		r.first, r.last = min(r.first, n.first), max(r.last, n.last)
	}
	return w.s.preloaded(&r.pre, func() error {
		if err := w.s.enqueue(r); err != nil {
			return err
		}
		return await(r)
	})
}

// pullBack cuts back to its durable view the visible data of each writer that pins the
// clock of w, the stamps of which w took back in taken, so no reader finds data without
// its stamps. It then fails the waits that need those stamps, and returns the samples
// that it cut.
func (s *State) pullBack(w *Writer, taken []Taken) []Taken {
	clock := w.cfg.Clock
	if _, written := w.types[clock]; !written {
		return nil
	}
	// A take back gives a range of the clock for each segment, with gaps between them.
	var trs []telem.TimeRange
	for _, t := range taken {
		if t.Key == clock && !t.TimeRange.IsZero() {
			trs = append(trs, t.TimeRange)
		}
	}
	ch := s.core.channels[clock]
	if len(trs) == 0 || ch == nil {
		return nil
	}
	var pulled []Taken
	pull := func(holder *Writer, seg *segEntry) {
		if t, ok := undurable(seg); ok && slices.ContainsFunc(trs, t.OverlapsWith) {
			s.cutToDurable(holder, seg)
			pulled = append(pulled, Taken{Key: seg.key, TimeRange: t})
		}
	}
	for _, cl := range ch.claims {
		if !cl.pinned || cl.w == nil || cl.w == w {
			continue
		}
		for _, seg := range cl.w.sealing {
			if s.sealPending(seg) {
				pull(cl.w, seg)
			}
		}
		for _, seg := range cl.w.held {
			pull(cl.w, seg)
		}
	}
	s.checkStampWaits()
	return pulled
}

// cutToDurable takes the visible view of seg, which w holds or sealed in view, back to
// its durable view. w takes seg back at its next sync, and then logs the Seal of a
// sealed seg at its durable length.
func (s *State) cutToDurable(w *Writer, seg *segEntry) {
	ch := s.core.channels[seg.key]
	gone := seg.vis.Length > seg.dur.length
	ch.toDurable(seg)
	if seg.vis.Sealed {
		resealDurable(w, ch, seg)
	}
	ch.checkViews()
	if gone {
		ch.publishCut()
	} else {
		ch.publish()
	}
}

// holds reports whether the pointers of c, a clock, in the durable view or the visible
// one, hold a stamp for each of the n samples from alignment a, with first and last as
// the stamps of the first and last. It reads, in time order, only the pointers from the
// one that can hold first up to last. segs holds the segments of c. With pre, the
// records of pre stand for the segments that a part holds. It also returns the span of
// the pointers that hold the samples in unchecked segments, or an empty span.
func (c *keyEntry) holds(
	segs map[uint64]*segEntry,
	a telem.Alignment,
	n uint32,
	first, last telem.TimeStamp,
	durableView bool,
	pre *Preload,
) (bool, span) {
	// need is the sample index of the first sample that no pointer holds yet.
	need, hi := a.SampleIndex(), a.SampleIndex()+n-1
	old := noSpan()
	i, found := slices.BinarySearchFunc(c.order, first, byFirst)
	if !found && i > 0 {
		i--
	}
	var parts Channel
	j := 0
	if pre != nil {
		parts = pre.ordered()
		j = parts.SearchGE(first)
	}
	for {
		// The pointers of a domain rise in time and in sample index, so the first one
		// in time order that ends at or after need holds need, or none does.
		var p Pointer
		ok, fallible := false, false
		for ; i < len(c.order) && c.order[i].first <= last; i++ {
			s := segs[c.order[i].seg]
			if pre != nil && s.vis.Part != 0 {
				continue
			}
			q, has := pointerOf(s, c.order[i].ptr, durableView)
			if has && q.Alignment.DomainIndex() == a.DomainIndex() && q.end() >= need {
				p, ok, fallible = q, true, unchecked(s.vis)
				break
			}
		}
		var (
			q   Pointer
			seg *Segment
			has bool
		)
		j, seg, q, has = parts.holderFrom(j, a, need, last)
		if has && (!ok || q.Alignment < p.Alignment) {
			p, ok, fallible = q, true, unchecked(*seg)
		}
		if !ok || p.Alignment.SampleIndex() > need ||
			(need == a.SampleIndex() && !stampAt(p, need, first)) {
			return false, old
		}
		if fallible {
			old = old.cover(p)
		}
		if hi <= p.end() {
			return stampAt(p, hi, last), old
		}
		need = p.end() + 1
	}
}

// holderFrom returns the first pointer of c in time order from index j, up to the
// pointer that starts after last, that holds sample index need of the domain of a. It
// also returns the index and segment of that pointer, and false when no pointer holds
// need.
func (c *Channel) holderFrom(
	j int,
	a telem.Alignment,
	need uint32,
	last telem.TimeStamp,
) (int, *Segment, Pointer, bool) {
	for ; j < len(c.order) && c.order[j].first <= last; j++ {
		seg, q := c.pointer(j)
		if q.Alignment.DomainIndex() == a.DomainIndex() && q.end() >= need {
			return j, seg, q, true
		}
	}
	return j, nil, Pointer{}, false
}

// unchecked reports whether seg is a version 0 segment with no check yet. The stamps of
// such a clock can fall below the last stamp of their pointer.
func unchecked(seg Segment) bool { return seg.Version == 0 && !seg.Checked }

// pointerOf returns pointer i of s in the durable view or the visible one, and false
// when the durable view lacks it. The durable pointers of a segment are its first
// visible pointers, each with the index and the First of its visible pointer.
func pointerOf(s *segEntry, i uint32, durableView bool) (Pointer, bool) {
	ptrs := s.vis.Pointers
	if durableView {
		ptrs = s.dur.pointers
	}
	if int(i) >= ptrs.Len() {
		return Pointer{}, false
	}
	return ptrs.At(int(i)), true
}

// end returns the sample index of the last sample of p.
func (p Pointer) end() uint32 { return p.Alignment.SampleIndex() + p.Samples - 1 }

// stampAt reports whether stamp can be the stamp of sample index i of p: its first or
// last stamp at an end, and from the first to the last inside, since a converted clock
// can repeat a stamp.
func stampAt(p Pointer, i uint32, stamp telem.TimeStamp) bool {
	switch i {
	case p.Alignment.SampleIndex():
		return stamp == p.First
	case p.end():
		return stamp == p.Last
	}
	return p.First <= stamp && stamp <= p.Last
}
