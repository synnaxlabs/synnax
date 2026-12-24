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
	"context"
	"encoding/binary"
	"math"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// holds reports whether p holds the stamp of the sample at alignment a.
func holds(p state.Pointer, a telem.Alignment) bool {
	return a.DomainIndex() == p.Alignment.DomainIndex() &&
		a.SampleIndex() >= p.Alignment.SampleIndex() &&
		a.SampleIndex()-p.Alignment.SampleIndex() < p.Samples
}

// placer places the samples of a writer that does not write its clock on the stored
// stamps of the clock, one per sample, from the stamp that equals start on. Samples
// that reach the end of a run of stamps go on in the next run in time. Those of a
// stored writer do so only once the clock can stamp nothing between the runs, and until
// then go on where the writer of the clock stamps next.
type placer struct {
	e     *engine
	clock ChannelKey
	start telem.TimeStamp
	// source is the key whose stored pointers the samples follow, or zero when they
	// follow the stamps of clock. The samples of a source then take the clock of each
	// pointer of the source, which sets clock, and opened is the clock at start.
	// deleted returns the error of a source that the DB deleted, or nil.
	source  ChannelKey
	opened  ChannelKey
	deleted func() error
	// st reads the Cursor of the writer of the clock for a stored writer.
	st *state.Writer
	// cur is the pointer that holds the stamp of the next sample, next the alignment of
	// that stamp, and placed the number of samples placed. started is false until the
	// first sample has a place. from is the first stamp of cur, or start when the first
	// sample took an alignment of the writer of the clock that it did not commit.
	cur     state.Ref
	next    telem.Alignment
	from    telem.TimeStamp
	placed  int64
	started bool
	// ahead is true while the samples go past the visible stamps of the clock, on the
	// alignments that follow next in its stretch. waits is the alignment of the first
	// of them.
	ahead bool
	waits telem.Alignment
	// anchor is the alignment of the first sample when it took an alignment of the
	// writer of the clock that it did not commit, until a write or a commit finds start
	// there. misplaced is true once one found another stamp there, so no sample of the
	// writer stores.
	anchor    telem.Alignment
	misplaced bool
	// unplaced counts the samples of a stored writer that it wrote before its first
	// sample had an alignment. They stream on a number that is never stored. early is
	// the number of them that the call that placed the first sample placed, at the
	// start of its pieces.
	unplaced, early uint32
	// stored is true for a writer that stores its samples.
	stored bool
	// stopped is true once a sample can have no place on the stamps of the clock, and
	// no later sample gets one. For a stored writer, err is the error of that sample.
	// The samples with no place stream with alignment number unstored, from the numbers
	// of data that is not stored, and unstamped counts those in that number.
	stopped             bool
	err                 error
	unstored, unstamped uint32
	pieces              []piece
	// unsent is the samples of a streamed writer that went ahead and streamed with no
	// stamps, at most one piece per clock and domain. A later write streams their
	// stamps once the clock stores them.
	unsent []piece
}

// piece is the samples of a write whose stamps touch, and from is the first stamp of
// the stored pointer that holds the stamp of its first sample.
type piece struct {
	alignment telem.Alignment
	samples   uint32
	from      telem.TimeStamp
	clock     ChannelKey
}

// place places n samples, and returns the pieces of those that have a place, in order.
// When the pieces hold fewer than n samples, the rest have none. Until its first sample
// has a place, a stored writer tries to locate start again at each call. The call that
// places it places the samples of earlier calls first, and sets early to their number.
func (p *placer) place(ctx context.Context, n uint32) ([]piece, error) {
	p.pieces = p.pieces[:0]
	p.checkSource()
	if !p.started && !p.stopped {
		if err := p.begin(ctx); err != nil {
			return nil, err
		}
	}
	if !p.started && !p.stopped {
		p.unplaced += n
		return p.pieces, nil
	}
	if err := p.rejoin(); err != nil {
		return nil, err
	}
	if err := p.fill(n); err != nil {
		return nil, err
	}
	return p.pieces, nil
}

// begin locates start, and then places the samples of earlier calls.
func (p *placer) begin(ctx context.Context) error {
	if err := p.locate(ctx); err != nil || !p.started {
		return err
	}
	placed := p.placed
	err := p.fill(p.unplaced)
	p.early = uint32(p.placed - placed)
	p.unplaced -= p.early
	return err
}

// rejoin moves cur to the last visible pointer of the stretch of samples that are
// ahead. Once the stamp of the last sample is visible, the samples are no longer ahead,
// and the next one can go on in the next stretch of the clock. Samples that the source
// passed stay ahead.
func (p *placer) rejoin() error {
	if !p.ahead {
		return nil
	}
	need := p.waits
	for from := p.from; ; {
		r, ok, err := p.e.nextPointer(p.walked(), from)
		if err != nil || !ok || !p.onClock(r) ||
			r.Pointer.Alignment.DomainIndex() != p.next.DomainIndex() ||
			(p.source != 0 && r.Pointer.Alignment > need) {
			return err
		}
		need = max(need, r.Pointer.Alignment.AddSamples(r.Pointer.Samples))
		p.cur, p.from = r, r.Pointer.First
		if holds(r.Pointer, p.next-1) {
			anchored, err := p.anchored()
			p.ahead = !anchored
			return err
		}
		from = r.Pointer.Last + 1
	}
}

// fill places n samples from next on.
func (p *placer) fill(n uint32) error {
	for n > 0 && !p.stopped {
		left := p.left()
		if left == 0 {
			if err := p.advance(); err != nil {
				return err
			}
			continue
		}
		k := min(n, left)
		p.extend(k)
		p.next = p.next.AddSamples(k)
		p.placed += int64(k)
		n -= k
	}
	return nil
}

// extend adds k samples from next to the last piece when they touch it, as after the
// writer of the clock extended cur, and otherwise starts a piece.
func (p *placer) extend(k uint32) {
	if n := len(p.pieces); n > 0 {
		last := &p.pieces[n-1]
		if last.clock == p.clock && last.alignment.AddSamples(last.samples) == p.next {
			last.samples += k
			return
		}
	}
	p.pieces = append(p.pieces, piece{
		alignment: p.next,
		samples:   k,
		from:      p.from,
		clock:     p.clock,
	})
}

// left returns the number of stamps of cur from next on, or the room left in the
// stretch of next once the samples are ahead.
func (p *placer) left() uint32 {
	switch {
	case !p.started:
		return 0
	case p.ahead:
		return math.MaxUint32 - p.next.SampleIndex()
	}
	cur := p.cur.Pointer
	return cur.Alignment.SampleIndex() + cur.Samples - p.next.SampleIndex()
}

// advance moves cur to the pointer that holds the next stamp: cur again when its writer
// extended it, and otherwise the next pointer in time. A stored writer goes ahead in
// the stretch of cur when there is no such pointer. It also does when that pointer is
// in another stretch, and the clock can still stamp the stretch of cur or a time before
// the pointer. advance stops the samples when they cannot go on.
func (p *placer) advance() error {
	if p.ahead {
		p.stop(index.NewDiscontinuousOffsetError(p.placed, p.placed))
		return nil
	}
	r, ok, err := p.following()
	if err != nil {
		return err
	}
	if ok && p.stored && (!p.onClock(r) ||
		r.Pointer.Alignment.DomainIndex() != p.next.DomainIndex()) {
		ended, err := p.endedBefore(p.cur, r)
		if err != nil {
			return err
		}
		if !ended {
			p.ahead, p.waits = true, p.next
			return nil
		}
		// The clock can stamp next and end the stretch between the read of r and the
		// answer of Ended. Without this second read, the sample at next would go to a
		// later stamp, with no error.
		r, ok, err = p.following()
		if err != nil {
			return err
		}
	}
	switch {
	case ok:
		p.cur, p.from = r, r.Pointer.First
		if !p.onClock(r) || !holds(r.Pointer, p.next) {
			p.clock, p.next = r.Segment.Clock, r.Pointer.Alignment
		}
	case p.stored:
		p.ahead, p.waits = true, p.next
	default:
		p.stop(index.NewDiscontinuousOffsetError(p.placed, p.placed))
	}
	return nil
}

// endedBefore reports whether the source, or the clock, can write no sample between cur
// and r, the pointer after it. When r is on another clock, the source left the clock of
// cur, or its writer there fills in old data in front of r. In the first case, its
// claim on the source moved to the other writer. A bounded writer claims no time after
// its last commit, so the samples do not wait for it.
func (p *placer) endedBefore(cur, r state.Ref) (bool, error) {
	if r.Pointer.First == cur.Pointer.Last+1 {
		return true, nil
	}
	if !p.onClock(r) {
		holder, err := p.e.state.HolderClock(
			p.source, cur.Pointer.Last+1, r.Pointer.First-1,
		)
		return holder != p.clock, err
	}
	return p.st.EndedOn(p.clock, p.next.DomainIndex(), telem.TimeRange{
		Start: cur.Pointer.Last + 1,
		End:   r.Pointer.First,
	})
}

// sourceLeft reports whether the source moved to another clock than the one on which
// the samples that are ahead wait, so it writes no sample there.
func (p *placer) sourceLeft() (bool, error) {
	if p.source == 0 || p.cur.Pointer.Samples == 0 {
		return false, nil
	}
	for cur := p.cur; ; {
		r, ok, err := p.e.nextPointer(p.source, cur.Pointer.Last+1)
		if err != nil || !ok {
			return false, err
		}
		if !p.onClock(r) {
			return p.endedBefore(cur, r)
		}
		if r.Pointer.Alignment.DomainIndex() != p.next.DomainIndex() {
			return false, nil
		}
		cur = r
	}
}

// following returns the visible pointer of the clock that holds next, and otherwise the
// first one after cur in time.
func (p *placer) following() (state.Ref, bool, error) {
	for from := p.cur.Pointer.Last; ; {
		r, ok, err := p.e.nextPointer(p.walked(), from)
		if err != nil || !ok || (p.onClock(r) && holds(r.Pointer, p.next)) ||
			r.Pointer.First > p.cur.Pointer.Last {
			return r, ok, err
		}
		from = r.Pointer.Last + 1
	}
}

// owe adds to unsent the samples of pc past the first k, whose stamps did not stream
// with pc. A piece of unsent on the same clock and domain grows to hold them, so no
// sample loses its stamps. That can stream again the stamps of the samples between.
func (p *placer) owe(pc piece, k uint32) {
	if k >= pc.samples {
		return
	}
	tail := piece{
		alignment: pc.alignment.AddSamples(k),
		samples:   pc.samples - k,
		from:      pc.from,
		clock:     pc.clock,
	}
	for i := range p.unsent {
		u := &p.unsent[i]
		if u.clock != tail.clock ||
			u.alignment.DomainIndex() != tail.alignment.DomainIndex() {
			continue
		}
		end := tail.alignment.AddSamples(tail.samples)
		if end > u.alignment.AddSamples(u.samples) {
			u.samples = end.SampleIndex() - u.alignment.SampleIndex()
		}
		return
	}
	p.unsent = append(p.unsent, tail)
}

// stop places no later sample on a stamp. It records err for a stored writer, whose
// commits then fail, since its samples need stored stamps.
func (p *placer) stop(err error) {
	p.stopped = true
	if p.stored {
		p.err = err
	}
}

// clockAt returns the pointer whose stretch holds at, including the time before its
// first stamp when it continues the preceding pointer.
func (e *engine) clockAt(key ChannelKey, at telem.TimeStamp) (state.Ref, bool, error) {
	ch := e.state.Channel(key)
	if ch == nil || ch.Last() < at {
		return state.Ref{}, false, nil
	}
	if ch.Oldest == 0 || ch.PartedLast < at {
		r, ok := ch.At(ch.SearchGE(at))
		if !ok {
			return state.Ref{}, false, nil
		}
		if ch.Oldest == 0 || r.Pointer.First <= at ||
			r.Pointer.Alignment.SampleIndex() == 0 {
			return state.Ref{
				Segment: *r.Segment,
				Pointer: r.Pointer,
			}, r.Start <= at, nil
		}
	}
	count := e.register()
	defer e.unregister(count)
	ch, next, found, err := e.loadNext(key, at)
	if err != nil {
		return state.Ref{}, false, err
	}
	if !found || next.Pointer.First <= at {
		return next, found, nil
	}
	if next.Pointer.Alignment.SampleIndex() == 0 {
		return state.Ref{}, false, nil
	}
	prev, _ := ch.At(ch.SearchGE(at) - 1)
	p := state.Preload{Neighbors: true, Before: prev.Pointer, After: next.Pointer}
	if ch.Oldest != 0 &&
		(prev.Pointer.Samples == 0 || prev.Pointer.Last < ch.PartedLast) {
		if _, err := e.ckpt.Cache().Reaching(&p, ch, at, at, false); err != nil {
			return state.Ref{}, false, err
		}
	}
	return next, p.Before.Samples != 0 && next.Pointer.Follows(p.Before), nil
}

// locate places the first sample on the stored stamp of the clock that equals start. It
// stops the samples when a visible stretch spans start with no such stamp. When the
// clock has not stamped start yet, a stored writer places the first sample on the stamp
// that equals start among those that the writer of the clock whose claim reaches start
// wrote and did not commit, or else on the next alignment of that writer, as the old
// layout does. With no such writer, it leaves the sample with no place.
func (p *placer) locate(ctx context.Context) error {
	var readErr error
	for range maxLocates {
		var before state.Cursor
		live := false
		if p.stored {
			var err error
			if before, live, err = p.st.Cursor(p.start); err != nil {
				return err
			}
		}
		placed, spans, err := p.visible(ctx)
		if err != nil || placed {
			return err
		}
		if spans || !p.stored {
			p.stop(p.noSample())
			return nil
		}
		if !live {
			return nil
		}
		at, found, err := p.e.uncommittedStamp(p.clock, before, p.start)
		readErr = err
		after, live, err := p.st.Cursor(p.start)
		if err != nil {
			return err
		}
		if !live || !after.Same(before) || readErr != nil {
			continue
		}
		if !found {
			at = after.Next
		}
		p.ahead, p.waits, p.anchor = true, at, at
		p.started, p.next, p.from = true, at, p.start
		return nil
	}
	if readErr != nil {
		p.e.errorHandler(channel.Wrap(p.clock, errors.Wrap(
			readErr,
			"failed to read the stamps that the writer of the clock did not commit",
		)))
	}
	cursor, live, err := p.st.Cursor(p.start)
	if err != nil || !live {
		return err
	}
	p.ahead, p.waits, p.anchor = true, cursor.Next, cursor.Next
	p.started, p.next, p.from = true, cursor.Next, p.start
	return nil
}

// walked returns the key whose pointers place the samples: the source, or else the
// clock.
func (p *placer) walked() ChannelKey {
	if p.source != 0 {
		return p.source
	}
	return p.clock
}

// onClock reports whether the segment of r is on the clock of the next sample.
func (p *placer) onClock(r state.Ref) bool {
	return r.Segment.Clock == p.clock
}

// noSample returns the error of a start that is not a stamp of the clock, or not a
// sample of the source.
func (p *placer) noSample() error {
	if p.source != 0 {
		return channel.Wrap(p.source, ErrNoSampleAtStart)
	}
	return index.NewDiscontinuousStampError(p.start)
}

// orphaned returns true when the samples are ahead of the stamps of the source, and no
// open writer of the source claims start, so none can write the sample there.
func (p *placer) orphaned() (bool, error) {
	if p.source == 0 || !p.ahead || p.misplaced {
		return false, nil
	}
	clock, err := p.e.state.HolderClock(p.source, p.start, p.start)
	return clock == 0, err
}

// elsewhere returns true when the source holds its sample at start on another clock
// than the one that the held samples wait on.
func (p *placer) elsewhere() (bool, error) {
	r, _, found, _, err := p.e.sourceSample(p.source, p.start)
	return found && r.Segment.Clock != p.clock, err
}

// checkSource stops the samples of a source that the DB deleted.
func (p *placer) checkSource() {
	if p.deleted != nil && !p.stopped {
		if err := p.deleted(); err != nil {
			p.stop(err)
		}
	}
}

// maxLocates bounds the tries of locate that a commit or a new segment of the writer
// of the clock makes stale, or that fail to read its uncommitted stamps while it copies
// them to a new segment, before the first sample takes the next alignment of that
// writer. locate reports a read failure of its last try to the error handler. The first
// commit of the samples checks the stamp there, so a stale try never
// stores a sample under another stamp.
const maxLocates = 5

// visible places the first sample on the visible stamp of the clock that equals start,
// and returns true. spans is true when a visible stretch spans start with no such
// stamp.
func (p *placer) visible(ctx context.Context) (placed, spans bool, err error) {
	if p.source != 0 {
		r, k, found, spans, err := p.e.sourceSample(p.source, p.start)
		if err != nil || !found {
			return false, spans, err
		}
		p.clock = r.Segment.Clock
		p.cur, p.started, p.from = r, true, r.Pointer.First
		p.next = r.Pointer.Alignment.AddSamples(uint32(k))
		return true, false, nil
	}
	ref, spans, err := p.e.clockAt(p.clock, p.start)
	if err != nil || !spans || ref.Pointer.First > p.start {
		return false, spans, err
	}
	k, stamp, err := p.e.searchStamps(ctx, p.clock, ref, p.start)
	if err != nil || stamp != p.start {
		return false, err == nil, err
	}
	p.cur, p.started, p.from = ref, true, ref.Pointer.First
	p.next = ref.Pointer.Alignment.AddSamples(uint32(k))
	return true, false, nil
}

// ended returns true when the samples are ahead on a stretch that no writer of the
// clock can stamp again, or that the source left for another clock. Every stamp of that
// stretch that the samples can take is then visible.
func (p *placer) ended() (bool, error) {
	if !p.ahead || p.misplaced {
		return false, nil
	}
	if left, err := p.sourceLeft(); err != nil || left {
		return left, err
	}
	return p.st.Ended(p.next.DomainIndex(), telem.TimeRangeZero)
}

// anchored reports whether the clock stamps start at the anchor of the first sample,
// and the source holds a sample there, once both are visible. A sample with no anchor
// is anchored unless misplaced.
func (p *placer) anchored() (bool, error) {
	if p.anchor == 0 {
		return !p.misplaced, nil
	}
	k, stamp, _, err := p.e.stampedPrefix(p.clock, p.anchor, 1, p.start)
	if err != nil || k == 0 {
		return false, err
	}
	passed := false
	if stamp == p.start && p.source != 0 {
		k, passed, err = p.sourced(p.clock, p.anchor, 1, p.start, stamp)
		if err != nil || (k == 0 && !passed) {
			return false, err
		}
	}
	p.misplaced, p.anchor = stamp != p.start || passed, 0
	return !p.misplaced, nil
}

// sourced returns how many of the first n samples from alignment a of clock the visible
// pointers of the source hold. The clock stamps the n samples from from to last. passed
// is true when the source has a later sample in that stretch than the first one that
// it does not hold, since the source then never writes a sample there.
func (p *placer) sourced(
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from, last telem.TimeStamp,
) (k uint32, passed bool, err error) {
	need, end := a, a.AddSamples(n)
	for need < end {
		r, ok, err := p.e.nextPointer(p.source, from)
		if err != nil {
			return 0, false, err
		}
		if !ok {
			break
		}
		ptr := r.Pointer
		from = ptr.Last + 1
		if r.Segment.Clock != clock ||
			ptr.Alignment.DomainIndex() != a.DomainIndex() {
			// Another stretch can lie between two samples of this one, and says nothing
			// of the samples that the source can still write.
			if ptr.First > last {
				break
			}
			continue
		}
		if ptr.Alignment > need {
			passed = true
			break
		}
		need = max(need, ptr.Alignment.AddSamples(ptr.Samples))
	}
	return min(need.SampleIndex(), end.SampleIndex()) - a.SampleIndex(), passed, nil
}

// unstoredAt returns the alignment of the next k samples that have no place on the
// stamps of the clock, in a number of data that is not stored. It takes a new number
// when k samples would pass the 2^32 - 1 samples of one, as stretch does.
func (p *placer) unstoredAt(k uint32) (telem.Alignment, error) {
	if p.unstored == 0 || uint64(p.unstamped)+uint64(k) > math.MaxUint32 {
		a, err := p.e.unstored.Next()
		if err != nil {
			return 0, err
		}
		p.unstored, p.unstamped = a.DomainIndex(), 0
	}
	a := telem.NewAlignment(p.unstored, p.unstamped)
	p.unstamped += k
	return a, nil
}

// uncommittedStamp returns the alignment of the stamp of clock that equals at among the
// stamps from cursor.Uncommitted to cursor.Next, which the writer of the clock wrote in
// its open segment and did not commit, and true. It returns false when none equals at,
// or when the cursor does not place those stamps in one segment and stretch. The stamps
// have no checksum yet, so it reads them as stored, with no check.
func (e *engine) uncommittedStamp(
	clock ChannelKey,
	cursor state.Cursor,
	at telem.TimeStamp,
) (telem.Alignment, bool, error) {
	from, next := cursor.Uncommitted, cursor.Next
	if cursor.Segment.ID == 0 || from == 0 ||
		from.DomainIndex() != next.DomainIndex() || from >= next {
		return 0, false, nil
	}
	n := int(next.SampleIndex() - from.SampleIndex())
	com := e.committed(clock, cursor.Segment)
	h := e.budget.Open(e.fs, segmentName(clock, cursor.Segment.ID))
	var err error
	stamp := func(i int) telem.TimeStamp {
		s, sErr := com.Stamp(nil, h, com.Length, i)
		err = errors.Join(err, sErr)
		return telem.TimeStamp(s)
	}
	k := sort.Search(n, func(i int) bool { return err != nil || stamp(i) >= at })
	found := err == nil && k < n && stamp(k) == at
	if err = errors.Join(err, h.Close()); err != nil {
		return 0, false, err
	}
	return from.AddSamples(uint32(k)), found, nil
}

// sourceSample returns the visible pointer of source that holds the sample stamped
// at, the index of that sample in the pointer, and true. spans is true when a visible
// pointer of source spans at with no such sample.
func (e *engine) sourceSample(
	source ChannelKey,
	at telem.TimeStamp,
) (r state.Ref, k int, found, spans bool, err error) {
	r, spans, err = e.clockAt(source, at)
	if err != nil || !spans {
		return state.Ref{}, 0, false, false, err
	}
	for ok := true; ok && r.Pointer.First <= at; {
		var stamp telem.TimeStamp
		if k, stamp, err = e.searchDataStamps(
			r.Segment.Clock,
			r.Pointer,
			at,
		); err != nil {
			return state.Ref{}, 0, false, false, err
		}
		if stamp == at {
			return r, k, true, false, nil
		}
		if r, ok, err = e.nextPointer(source, r.Pointer.Last+1); err != nil {
			return state.Ref{}, 0, false, false, err
		}
	}
	return state.Ref{}, 0, false, true, nil
}

// searchDataStamps returns the index in p, a pointer of data on clock, of the first
// sample whose stamp is at or after at, and that stamp. The stamp is zero when no
// sample of p has one at or after at.
func (e *engine) searchDataStamps(
	clock ChannelKey,
	p state.Pointer,
	at telem.TimeStamp,
) (int, telem.TimeStamp, error) {
	var err error
	stamp := func(i int) telem.TimeStamp {
		_, s, _, sErr := e.stampedPrefix(
			clock,
			p.Alignment.AddSamples(uint32(i)),
			1,
			p.First,
		)
		err = errors.Join(err, sErr)
		return s
	}
	n := int(p.Samples)
	k := sort.Search(n, func(i int) bool { return err != nil || stamp(i) >= at })
	if err != nil || k == n {
		return k, 0, err
	}
	s := stamp(k)
	return k, s, err
}

// searchStamps returns the index in ref's pointer of the first stamp of clock at or
// after at, and that stamp.
func (e *engine) searchStamps(
	ctx context.Context,
	clock ChannelKey,
	ref state.Ref,
	at telem.TimeStamp,
) (int, telem.TimeStamp, error) {
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	sr := e.openStamps(rd, clock, &state.Edge{Ref: ref, Stamps: []state.Ref{ref}})
	k, stamp, err := sr.search(at, false)
	return k, stamp, errors.Join(err, sr.close(), ctx.Err())
}

// stampedPrefix returns the count k of the first of the n samples from alignment a
// whose stamps of clock the visible pointers hold, with the stamps of the first and the
// kth. Their stamps lie at or after from.
func (e *engine) stampedPrefix(
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (k uint32, first, last telem.TimeStamp, err error) {
	edge, err := e.stampEdge(clock, a, n, from)
	if err != nil || edge.Pointer.Samples == 0 {
		return 0, 0, 0, err
	}
	k = edge.Pointer.Samples
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	sr := e.openStamps(rd, clock, edge)
	first, err = sr.at(0)
	if err == nil {
		last, err = sr.at(int(k) - 1)
	}
	if err = errors.Join(err, sr.close()); err != nil {
		return 0, 0, 0, err
	}
	return k, first, last, nil
}

// stampSeries returns the stamps of clock of the stamped prefix of the n samples from
// alignment a, as stampedPrefix finds it, as a series at a. It reads them in one read
// for each stored pointer. The series is empty when no sample has a stamp.
func (e *engine) stampSeries(
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (telem.Series, error) {
	s := telem.Series{DataType: telem.TimestampT, Alignment: a, Clock: clock}
	edge, err := e.stampEdge(clock, a, n, from)
	if err != nil {
		return telem.Series{}, err
	}
	if edge.Pointer.Samples == 0 {
		return s, nil
	}
	s.Data = make([]byte, int(edge.Pointer.Samples)*stampSize)
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	sr := e.openStamps(rd, clock, edge)
	if err = errors.Join(sr.read(s.Data), sr.close()); err != nil {
		return telem.Series{}, err
	}
	first := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data))
	last := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data[len(s.Data)-stampSize:]))
	s.TimeRange = telem.TimeRange{Start: first, End: last + 1}
	return s, nil
}

// stampEdge returns the edge of the stamped prefix of the n samples from alignment a:
// its pointer holds the k samples whose stamps of clock the visible pointers hold, and
// its stamps those pointers. Their stamps lie at or after from.
func (e *engine) stampEdge(
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (*state.Edge, error) {
	edge := &state.Edge{
		Pointer: state.Pointer{Alignment: a, Samples: n},
	}
	// need is the alignment of the first sample that no pointer in edge holds yet. The
	// pointers must touch, from a to the last sample.
	need, end := a, a.AddSamples(n)
	for need < end {
		ref, ok, err := e.nextPointer(clock, from)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		p := ref.Pointer
		from = p.Last + 1
		if p.Alignment.DomainIndex() != a.DomainIndex() ||
			p.Alignment.AddSamples(p.Samples) <= need {
			continue
		}
		if !holds(p, need) {
			break
		}
		edge.Stamps = append(edge.Stamps, ref)
		need = p.Alignment.AddSamples(p.Samples)
	}
	edge.Pointer.Samples = min(need.SampleIndex(), end.SampleIndex()) - a.SampleIndex()
	return edge, nil
}

// writeData writes the n samples of each series of fr, from a writer that does not
// write its clock, on the stored stamps of the clock, except the keys for which skip
// returns true. Each piece of a series that lies on one run of stamps streams as its
// own series with the alignment of its first stamp. A streamed writer follows the
// series of each piece with the stamps of its stamped prefix. The samples with no place
// stream with one alignment number of data that is not stored. The writer keeps them,
// and stores them once the clock stores their stamps.
func (w *logWriter) writeData(
	ctx context.Context,
	fr Frame,
	n uint32,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	pieces, err := w.placed(ctx, n)
	if err != nil {
		return fr, false, err
	}
	if pieces, err = w.landEarly(ctx, pieces); err != nil {
		return fr, false, err
	}
	// The unsent stamps go in before cut, since an append can compact a filtered frame
	// and move the raw indices that split sets. cut skips them, as the writer does not
	// write its clock.
	if fr, err = w.sendUnsent(fr); err != nil {
		return fr, false, err
	}
	keys, whole := fr.RawKeys(), w.cut(fr, skip)
	count := len(keys)
	split := func(j, i, to int, a telem.Alignment, clock ChannelKey) {
		s := whole[i]
		s.Data, s.Alignment = s.Data[w.cuts[i]:to], a
		if w.stamps.source != 0 || (w.streamed && clock != 0) {
			s.Clock = clock
		}
		if j == 0 {
			fr.SetRawSeriesAt(i, s)
		} else {
			fr = fr.Append(keys[i], s)
		}
		w.cuts[i] = to
	}
	left := n
	for j, p := range pieces {
		if p.clock != w.clock {
			if err = w.moveClock(ctx, p.clock, p.from); err != nil {
				return fr, false, err
			}
		}
		left -= p.samples
		wrote := false
		for i := range count {
			if w.cuts[i] < 0 {
				continue
			}
			lk, s := w.byKey[keys[i]], whole[i]
			to := w.cuts[i] + sampleBytes(s, w.cuts[i], p.samples)
			w.track(lk, p.alignment, p.samples, 0, 0, p.from)
			if !w.unstored {
				if err = w.append(ctx, lk, s.Data[w.cuts[i]:to]); err != nil {
					w.putBack()
					return fr, false, err
				}
			}
			split(j, i, to, p.alignment, p.clock)
			wrote = true
		}
		w.samples += p.samples
		if w.streamed && wrote {
			stamps, err := w.streamStamps(p)
			if err != nil {
				return fr, false, err
			}
			if stamps.Len() > 0 {
				// The clock stores the stamps of the samples before p too, and can
				// have stored them after sendUnsent read them.
				if fr, err = w.sendUnsent(fr); err != nil {
					return fr, false, err
				}
				fr = fr.Append(p.clock, stamps)
			}
			w.stamps.owe(p, uint32(stamps.Len()))
		}
	}
	if left > 0 {
		if !w.stamps.started && !w.stamps.stopped && !w.unstored {
			w.keepEarly(keys, whole, left)
		}
		a, err := w.stamps.unstoredAt(left)
		if err != nil {
			return fr, false, err
		}
		for i := range count {
			if w.cuts[i] >= 0 {
				split(len(pieces), i, len(whole[i].Data), a, 0)
			}
		}
	}
	return fr.ExcludeKeys(w.excluded), len(w.excluded) > 0, nil
}

// earlyWrite is the bytes of the samples of one write that came before the first
// sample of the writer had a place, and left the number of those samples that no piece
// placed yet.
type earlyWrite struct {
	keys []earlyKey
	left uint32
}

// earlyKey is the bytes of one key of an earlyWrite. off is the offset of the bytes
// that no piece placed yet.
type earlyKey struct {
	lk     *logKey
	series telem.Series
	off    int
}

// keepEarly keeps a copy of the bytes of the n samples of each series of whole that w
// writes, until the clock stamps start.
func (w *logWriter) keepEarly(keys []ChannelKey, whole []telem.Series, n uint32) {
	ew := earlyWrite{left: n}
	for i, k := range keys {
		if w.cuts[i] < 0 {
			continue
		}
		s := whole[i]
		s.Data = slices.Clone(s.Data[w.cuts[i]:])
		w.earlySize += int64(len(s.Data))
		ew.keys = append(ew.keys, earlyKey{lk: w.byKey[k], series: s})
	}
	w.early = append(w.early, ew)
}

// refuse refuses fr, the checked frame, for refusePassed and for refuseEarly.
func (w *logWriter) refuse(ctx context.Context, fr Frame) error {
	if err := w.refusePassed(fr); err != nil {
		return err
	}
	return w.refuseEarly(ctx, fr)
}

// refuseEarly refuses fr, the checked frame, when w would keep it as early samples and
// the bytes that w keeps would then pass the entry limit. It first places the early
// samples on the stamps that the clock has now. The error wraps ErrSamplesDropped with
// the count of samples of fr for each key, and w keeps the early samples that it holds.
// Any other error is an error of the placement.
func (w *logWriter) refuseEarly(ctx context.Context, fr Frame) error {
	if w.stamps == nil || w.unstored || w.in.n == 0 || w.in.held || w.in.taking {
		return nil
	}
	if err := w.placeEarly(ctx); err != nil {
		return err
	}
	if w.stamps.started || w.stamps.stopped {
		return nil
	}
	size := w.earlySize
	for i, k := range fr.RawKeys() {
		if w.writes(fr, i, k) {
			size += int64(len(fr.RawSeriesAt(i).Data))
		}
	}
	if size <= w.e.entryLimit {
		return nil
	}
	return w.refused(fr, "the writer keeps no more such samples; write and commit its "+
		"samples before you write more")
}

// landEarly appends the bytes of the early samples that the first pieces place, and
// returns the pieces of the samples after them. Once the first sample of w has a place,
// an early sample that no piece placed never gets one, and w drops its bytes.
func (w *logWriter) landEarly(ctx context.Context, pieces []piece) ([]piece, error) {
	n := w.stamps.early
	w.stamps.early = 0
	// An unstored writer keeps no bytes: its early samples streamed, and their pieces
	// go unused.
	for n > 0 {
		p := &pieces[0]
		k := min(n, p.samples)
		if len(w.early) > 0 {
			ew := &w.early[0]
			k = min(k, ew.left)
			if err := w.landWrite(ctx, ew, *p, k); err != nil {
				return nil, err
			}
			if ew.left == 0 {
				w.early = w.early[1:]
			}
		}
		n -= k
		p.alignment, p.samples = p.alignment.AddSamples(k), p.samples-k
		if p.samples == 0 {
			pieces = pieces[1:]
		}
	}
	if w.stamps.started || w.stamps.stopped {
		w.early, w.earlySize = nil, 0
	}
	return pieces, nil
}

// landWrite appends the bytes of the next k samples of ew at the start of p.
func (w *logWriter) landWrite(
	ctx context.Context,
	ew *earlyWrite,
	p piece,
	k uint32,
) error {
	if p.clock != w.clock {
		if err := w.moveClock(ctx, p.clock, p.from); err != nil {
			return err
		}
	}
	for i := range ew.keys {
		ek := &ew.keys[i]
		lk := ek.lk
		// The samples that a commit asked to store come first, and stay asked.
		asked := min(k, lk.unplaced)
		if err := w.landKey(ctx, ek, p, asked); err != nil {
			return err
		}
		if asked > 0 {
			lk.closeRange()
			lk.asked, lk.unplaced = len(lk.ranges), lk.unplaced-asked
		}
		rest := p
		rest.alignment = p.alignment.AddSamples(asked)
		if err := w.landKey(ctx, ek, rest, k-asked); err != nil {
			return err
		}
	}
	w.samples += k
	ew.left -= k
	return nil
}

// landKey appends the bytes of the next n samples of ek at the start of p.
func (w *logWriter) landKey(
	ctx context.Context,
	ek *earlyKey,
	p piece,
	n uint32,
) error {
	if n == 0 {
		return nil
	}
	to := ek.off + sampleBytes(ek.series, ek.off, n)
	w.track(ek.lk, p.alignment, n, 0, 0, p.from)
	if err := w.append(ctx, ek.lk, ek.series.Data[ek.off:to]); err != nil {
		w.putBack()
		return err
	}
	ek.off = to
	return nil
}

// takeEarly takes the bytes of lk out of the early samples of w, and returns the count
// of its samples that w kept.
func (w *logWriter) takeEarly(lk *logKey) uint32 {
	var n uint32
	for j := range w.early {
		ew := &w.early[j]
		i := slices.IndexFunc(ew.keys, func(ek earlyKey) bool { return ek.lk == lk })
		if i < 0 {
			continue
		}
		n += ew.left
		ek := ew.keys[i]
		w.earlySize -= int64(len(ek.series.Data) - ek.off)
		ew.keys = slices.Delete(ew.keys, i, i+1)
	}
	return n
}

// placeEarly places the early samples of w for a commit, once the clock stamps start.
func (w *logWriter) placeEarly(ctx context.Context) error {
	if len(w.early) == 0 || w.stamps.started || w.stamps.stopped {
		return nil
	}
	pieces, err := w.stamps.place(ctx, 0)
	if err == nil {
		_, err = w.landEarly(ctx, pieces)
	}
	return err
}

// streamStamps returns the visible stamps of the first samples of p, up to the first
// one that has none, or for a writer with a source, that has no sample of the source.
func (w *logWriter) streamStamps(p piece) (telem.Series, error) {
	s, err := w.e.stampSeries(p.clock, p.alignment, p.samples, p.from)
	n := uint32(s.Len())
	if err != nil || n == 0 || w.stamps.source == 0 {
		return s, err
	}
	k, _, err := w.stamps.sourced(
		p.clock, p.alignment, n, p.from, s.TimeRange.End-1,
	)
	if err != nil || k == n {
		return s, err
	}
	s.Data = s.Data[:int(k)*stampSize]
	s.TimeRange = telem.TimeRangeZero
	if k > 0 {
		last := binary.LittleEndian.Uint64(s.Data[len(s.Data)-stampSize:])
		s.TimeRange = telem.TimeRange{
			Start: telem.TimeStamp(binary.LittleEndian.Uint64(s.Data)),
			End:   telem.TimeStamp(last) + 1,
		}
	}
	return s, nil
}

// refusePassed refuses fr, the checked frame, of a writer with a source once one of its
// samples has no time: the source went on without a sample there, or its stretch ended.
// A later sample would take the time of another one. The error wraps ErrSamplesDropped
// with the count of samples of fr for each key, and w keeps the samples that it holds.
func (w *logWriter) refusePassed(fr Frame) error {
	if w.stamps == nil || w.stamps.source == 0 || w.in.n == 0 || w.in.held {
		return nil
	}
	if !w.passed && w.stamps.ahead && !w.unstored {
		read := w.read[:0]
		for _, lk := range w.keys {
			for i := range lk.ranges {
				var (
					o   keyRange
					err error
				)
				read, o, err = w.readStamps(read, &lk.ranges[i])
				w.read = read
				if err != nil {
					return err
				}
				if o.stamped < lk.ranges[i].samples {
					break
				}
			}
		}
	}
	if !w.passed {
		return nil
	}
	return w.refused(fr, "an earlier sample of this writer has no sample of the "+
		"other channel to take its time from; open a new writer")
}

// refused returns an ErrSamplesDropped for the samples of each key of fr that w writes.
// remedy says what the caller must do.
func (w *logWriter) refused(fr Frame, remedy string) error {
	var refused []error
	for i, k := range fr.RawKeys() {
		if !w.writes(fr, i, k) {
			continue
		}
		refused = append(refused, newUnstamped(
			k,
			w.stamps.walked(),
			"refused samples with no timestamps",
			uint32(w.in.n),
			remedy,
		))
	}
	return errors.Join(refused...)
}

// writes reports whether the write in progress writes the series of key k at raw index
// i of fr.
func (w *logWriter) writes(fr Frame, i int, k ChannelKey) bool {
	_, ok := w.byKey[k]
	return ok && !fr.ShouldExcludeRaw(i) && (w.in.skip == nil || !w.in.skip(k))
}

// sendUnsent appends to fr the stored stamps of the unsent samples of a streamed
// writer, as one series per piece at its alignment, and keeps in unsent the samples
// whose stamps the clock does not store yet. The writer of the clock can stream those
// stamps before the samples go ahead of them, and a reader of the data alone drops that
// frame.
func (w *logWriter) sendUnsent(fr Frame) (Frame, error) {
	if !w.streamed || len(w.stamps.unsent) == 0 {
		return fr, nil
	}
	if w.stamps.misplaced {
		w.stamps.unsent = w.stamps.unsent[:0]
		return fr, nil
	}
	// kept is a new slice, so a failed read leaves unsent as it was.
	kept := make([]piece, 0, len(w.stamps.unsent))
	for _, u := range w.stamps.unsent {
		stamps, err := w.streamStamps(u)
		if err != nil {
			return fr, err
		}
		k := uint32(stamps.Len())
		if k > 0 {
			fr = fr.Append(u.clock, stamps)
		}
		u.alignment, u.samples = u.alignment.AddSamples(k), u.samples-k
		// A sample that is not ahead has a visible stamp, and so do the samples
		// before it on its clock.
		if u.samples > 0 && (w.stamps.ahead || u.clock != w.clock) {
			kept = append(kept, u)
		}
	}
	w.stamps.unsent = kept
	return fr, nil
}

// cut sets cuts to 0 for each series of fr that the writer writes, and to -1 for the
// others and for the keys for which skip returns true, which it excludes and whose open
// range it closes. It returns the series of fr.
func (w *logWriter) cut(fr Frame, skip func(ChannelKey) bool) []telem.Series {
	w.cuts, w.whole = w.cuts[:0], w.whole[:0]
	for i, k := range fr.RawKeys() {
		w.whole = append(w.whole, fr.RawSeriesAt(i))
		lk, ok := w.byKey[k]
		switch {
		case !ok || fr.ShouldExcludeRaw(i):
			w.cuts = append(w.cuts, -1)
		case skip != nil && skip(k):
			lk.closeRange()
			w.excluded = append(w.excluded, k)
			w.cuts = append(w.cuts, -1)
		default:
			w.cuts = append(w.cuts, 0)
		}
	}
	return w.whole
}

// stampBatch reads the first and last stamps of each range of the keys of batch, for a
// writer that does not write its clock, and sets end to the last of them. Ranges of
// several keys with the same samples read their stamps once. For a stored writer, it
// sets the stamped prefix of each key: the ranges that the clock stamps whole, and the
// count of the stamped samples of the next range. It holds every sample until the clock
// stamps start at the anchor of the first sample, and for good when the clock stamps
// another time there, when no open writer of the source of the samples can stamp it,
// or when the source holds its sample at start on another clock. An unstored writer
// skips a range that the clock does not stamp whole, as it stores nothing that needs
// its stamps. stampBatch returns true when no later commit can store the samples that
// it finds no stamp for.
func (w *logWriter) stampBatch() (final bool, err error) {
	if w.stamps == nil {
		return false, nil
	}
	ended, hold := false, false
	if !w.unstored {
		// The end comes before every read of a stamp: a stretch gets no stamp after it,
		// so a sample with no stamp in those reads never gets one.
		if ended, err = w.stamps.ended(); err != nil {
			return false, err
		}
		// orphaned reads before anchored, so a source that stamps start and then closes
		// between the two reads counts as anchored.
		orphaned, err := w.stamps.orphaned()
		if err != nil {
			return false, err
		}
		anchored, err := w.stamps.anchored()
		if err != nil {
			return false, err
		}
		hold = !anchored
		ended = ended || (orphaned && hold)
		if w.stamps.source != 0 {
			elsewhere := false
			if hold {
				if elsewhere, err = w.stamps.elsewhere(); err != nil {
					return false, err
				}
			}
			if elsewhere || w.stamps.misplaced || (ended && hold) {
				w.stamps.stop(w.stamps.noSample())
			}
			w.stamps.checkSource()
			if w.stamps.err != nil {
				return false, w.stamps.err
			}
		}
	}
	read := w.read[:0]
	for _, lk := range w.batch {
		if !w.unstored {
			lk.whole, lk.split = 0, 0
		}
		if hold {
			continue
		}
		for i := range lk.ranges {
			r := &lk.ranges[i]
			var o keyRange
			if read, o, err = w.readStamps(read, r); err != nil {
				w.read = read
				return false, err
			}
			if w.unstored {
				if o.stamped == r.samples {
					r.first, r.last = o.first, o.last
					w.end = max(w.end, o.last)
				}
				continue
			}
			if o.stamped == 0 {
				break
			}
			r.first, r.last = o.first, o.last
			w.end = max(w.end, o.last)
			if o.stamped < r.samples {
				lk.split = o.stamped
				break
			}
			lk.whole = i + 1
		}
	}
	w.read = read
	return ended || w.stamps.misplaced || w.passed, nil
}

// readStamps returns the stamps of r from read, which holds the ranges whose stamps
// stampBatch read so far. When read holds no range with the samples of r, it reads the
// stamps from the clock and returns read with the new range.
func (w *logWriter) readStamps(
	read []keyRange,
	r *keyRange,
) ([]keyRange, keyRange, error) {
	j := slices.IndexFunc(read, func(o keyRange) bool {
		return o.alignment == r.alignment && o.samples == r.samples
	})
	if j >= 0 {
		return read, read[j], nil
	}
	o, err := w.stampsOf(r)
	if err != nil {
		return read, keyRange{}, err
	}
	return append(read, o), o, nil
}

// stampsOf reads the stamps of r from the clock. For a writer with a source, a sample
// takes a stamp only where the source holds a sample, and stampsOf sets passed when the
// source went on without one.
func (w *logWriter) stampsOf(r *keyRange) (keyRange, error) {
	k, first, last, err := w.e.stampedPrefix(w.clock, r.alignment, r.samples, r.from)
	if err != nil {
		return keyRange{}, err
	}
	if k > 0 && w.stamps.source != 0 {
		n, passed, err := w.stamps.sourced(w.clock, r.alignment, k, r.from, last)
		if err != nil {
			return keyRange{}, err
		}
		w.passed = w.passed || passed
		if n < k {
			if k, first, last, err = w.e.stampedPrefix(
				w.clock, r.alignment, n, r.from,
			); err != nil {
				return keyRange{}, err
			}
		}
	}
	return keyRange{
		alignment: r.alignment,
		samples:   r.samples,
		stamped:   k,
		first:     first,
		last:      last,
	}, nil
}

// sampleBytes returns the number of bytes of the n samples of s that start at byte
// offset from.
func sampleBytes(s telem.Series, from int, n uint32) int {
	if !s.DataType.IsVariable() {
		return int(n) * int(s.DataType.Density())
	}
	at := from
	for range n {
		_, size := telem.UnmarshalVariableSample(s.Data[at:])
		at += size
	}
	return at - from
}
