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
	"cmp"
	"context"
	"encoding/binary"
	"io"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// logView is what the iterators of a read on one home clock read: the visible
// Channels of the keys of the read whose newest segment names that clock, and of every
// clock that their segments name, which the engine loads from one step of the state
// and pins together, so the samples of every key and their stamps come from one state.
// The view loads once in each step of the read in which the state published: the first
// seek of the step loads it, and the stream iterator makes it stale before the next. A
// load guesses the clocks of the last load, and loads again when a segment names
// another. A data cursor keeps the ranges of its last seek, and their segments, until
// it seeks again. So the view keeps its last load for the rest of the read once a load
// would take away stamps that such ranges can need: a key or a clock gone, as a Drop
// leaves them, or a stamp of a clock gone, as a delete of the clock leaves it. Each
// lookup of an index closes its clock cursor and reader before it returns, and the
// calls of a read never overlap, so a load never unpins what a cursor still reads.
type logView struct {
	e   *engine
	ins alamos.Instrumentation
	// keys holds the home clock, each key of the read on it, and each other clock that
	// their segments name. chs holds their Channels, and next is the array that the
	// next load fills.
	keys      []ChannelKey
	chs, next []*state.Channel
	// clocks holds the slot in keys and the index of each clock, home clock first.
	// home holds the index and the source of the home clock, found the clocks that the
	// next load names and v does not hold, and marks the clocks that a probe span
	// holds.
	clocks []viewClock
	home   clockState
	found  []ChannelKey
	marks  []bool
	// count is the publish count of the state at the last load.
	count uint64
	// parts holds the parts of the range of each Channel of chs, and nextParts the
	// array that the next load fills.
	parts, nextParts [][]checkpoint.Part
	// pinned holds the segments and parts of the last load, which the view pins until
	// the next load or the Close of its last data cursor. spare is the segment array
	// that the next load fills.
	pinned held
	spare  []uint64
	// err holds the errors of the part reads of the loads, which Close returns.
	err error
	// readers counts the data cursors of the view. The Close of the last unpins it.
	readers int32
	loaded  bool
	fresh   bool
	// frozen is true once the view keeps its last load for the rest of the read.
	frozen bool
	// failed is true when the last load failed to read the parts of a range.
	failed bool
}

// viewClock is a clock of a view: its slot in the keys of the view, and its index.
type viewClock struct {
	slot int
	idx  *index.Domain
}

// clockState is the index of a clock of a view and the source of its cursors, which a
// view allocates together.
type clockState struct {
	idx index.Domain
	src logSource
}

var _ unary.Indexes = (*logView)(nil)

func newLogView(e *engine, ins alamos.Instrumentation, clock Channel) *logView {
	v := &logView{e: e, ins: ins}
	v.addClock(&v.home, clock)
	return v
}

// add adds key to the keys of v, and returns its index.
func (v *logView) add(key ChannelKey) int {
	v.keys = append(v.keys, key)
	return len(v.keys) - 1
}

// addClock adds the clock ch to v, with st as its index and source.
func (v *logView) addClock(st *clockState, ch Channel) {
	slot := v.add(ch.Key)
	st.src = logSource{view: v, slot: slot, clock: true}
	st.idx = index.Domain{Instrumentation: v.ins, DB: &st.src, Channel: ch}
	v.clocks = append(v.clocks, viewClock{slot: slot, idx: &st.idx})
}

// clockAt returns the index in v.clocks of clock, or -1.
func (v *logView) clockAt(clock ChannelKey) int {
	return slices.IndexFunc(v.clocks, func(c viewClock) bool {
		return v.keys[c.slot] == clock
	})
}

// dataEnd returns the end of the slots of the keys of the read, which follow the home
// clock and come before every other clock.
func (v *logView) dataEnd() int {
	if len(v.clocks) > 1 {
		return v.clocks[1].slot
	}
	return len(v.keys)
}

// Of implements unary.Indexes. It panics when no segment of the loads of v names
// clock, since every range of a cursor of v comes from those loads.
func (v *logView) Of(clock uint32) *index.Domain {
	for _, c := range v.clocks {
		if v.keys[c.slot] == clock {
			return c.idx
		}
	}
	panic(errors.Newf("clock <%d> is not a clock of the view", clock))
}

// channel returns the Channel of the key at index i in the load of the step, and the
// parts of its range.
func (v *logView) channel(i int) (*state.Channel, []checkpoint.Part) {
	v.load()
	return v.chs[i], v.parts[i]
}

// load loads v again when it is stale and not frozen. It keeps the last load, and
// freezes v, when the new one would take away stamps of the last.
func (v *logView) load() {
	if v.fresh || v.frozen {
		return
	}
	v.fresh = true
	if v.loaded && !v.failed && v.e.state.Unchanged(v.count) {
		return
	}
	slots := len(v.keys)
	for {
		v.next = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
		v.nextParts = slices.Grow(v.nextParts[:0], len(v.keys))[:len(v.keys)]
		count, h, err := v.e.loadView(v.keys, v.next, v.nextParts, held{}, v.spare)
		added, clockErr := v.addClocks()
		if added {
			v.e.unpin(h)
			v.spare = h.segments[:0]
			continue
		}
		err = errors.Join(err, clockErr)
		if v.loaded && (gone(v.chs, v.next) || v.cut()) {
			v.e.unpin(h)
			v.spare, v.frozen = h.segments[:0], true
			v.keys, v.clocks = v.keys[:slots], v.clocks[:len(v.clocks)-(len(v.keys)-slots)]
			return
		}
		v.e.unpin(v.pinned)
		v.err = errors.Join(v.err, err)
		v.chs, v.next = v.next, v.chs
		v.parts, v.nextParts = v.nextParts, v.parts
		v.pinned, v.spare = h, v.pinned.segments[:0]
		v.loaded, v.failed, v.count = true, err != nil, count
		return
	}
}

// addClocks adds to v each clock that a segment of a key of the next load names, all in
// one allocation, and reports whether it added one. Clocks of segments that only a part
// holds come from the records of the part.
func (v *logView) addClocks() (added bool, err error) {
	v.found = v.found[:0]
	note := func(clock ChannelKey) {
		if v.clockAt(clock) < 0 && !slices.Contains(v.found, clock) {
			v.found = append(v.found, clock)
		}
	}
	for i := 1; i < v.dataEnd(); i++ {
		ch := v.next[i]
		if ch == nil {
			continue
		}
		for _, seg := range ch.Segments {
			note(seg.Clock)
		}
		for _, p := range v.nextParts[i] {
			r, recErr := v.e.cache.Records(p, v.keys[i])
			if recErr != nil {
				err = errors.Join(err, recErr)
				continue
			}
			for _, clock := range r.Clocks {
				note(clock)
			}
		}
	}
	if len(v.found) == 0 {
		return false, err
	}
	block := make([]clockState, len(v.found))
	for k, clock := range v.found {
		v.addClock(
			&block[k],
			Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
		)
	}
	return true, err
}

// clocksIn marks in the returned slice, for each clock of v, whether a segment of a key
// of the read names it within tr in the last load. A part marks each clock of its
// records, and a part whose records the cache does not hold marks every clock.
func (v *logView) clocksIn(tr telem.TimeRange) []bool {
	v.marks = slices.Grow(v.marks[:0], len(v.clocks))[:len(v.clocks)]
	clear(v.marks)
	mark := func(clock ChannelKey) {
		if k := v.clockAt(clock); k >= 0 {
			v.marks[k] = true
		}
	}
	for i := 1; i < min(v.dataEnd(), len(v.chs)); i++ {
		ch := v.chs[i]
		if ch == nil {
			continue
		}
		for _, seg := range ch.Segments {
			if overlaps(seg.Pointers, tr) {
				mark(seg.Clock)
			}
		}
		for _, p := range v.parts[i] {
			r, ok := v.e.cache.Cached(p, v.keys[i])
			if !ok {
				for k := range v.marks {
					v.marks[k] = true
				}
				return v.marks
			}
			for _, clock := range r.Clocks {
				mark(clock)
			}
		}
	}
	return v.marks
}

// overlaps reports whether a pointer of ptrs holds a stamp in tr.
func overlaps(ptrs []state.Pointer, tr telem.TimeRange) bool {
	return slices.ContainsFunc(ptrs, func(p state.Pointer) bool {
		return p.First < tr.End && p.Last >= tr.Start
	})
}

// gone reports whether a Channel that last holds is missing from next.
func gone(last, next []*state.Channel) bool {
	for i, ch := range last {
		if ch != nil && next[i] == nil {
			return true
		}
	}
	return false
}

// cut reports whether the next load of a clock of v leaves out a stamp range of a
// pointer of the last.
func (v *logView) cut() bool {
	return slices.ContainsFunc(v.clocks, func(c viewClock) bool {
		return c.slot < len(v.chs) && cutStamps(v.chs[c.slot], v.next[c.slot])
	})
}

// cutStamps reports whether the pointers of next leave out a stamp range of a pointer
// of last, as a delete of the clock leaves them. A rewrite that keeps every stamp cuts
// nothing.
func cutStamps(last, next *state.Channel) bool {
	if last == nil || next == nil {
		return false
	}
	var spans []telem.TimeRange
	for _, seg := range next.Segments {
		for _, p := range seg.Pointers {
			spans = append(spans, telem.TimeRange{Start: p.First, End: p.Last})
		}
	}
	slices.SortFunc(spans, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	// The union of the spans, each end inclusive.
	union := spans[:0]
	for _, sp := range spans {
		if n := len(union); n > 0 && sp.Start <= union[n-1].End+1 {
			union[n-1].End = max(union[n-1].End, sp.End)
			continue
		}
		union = append(union, sp)
	}
	for _, seg := range last.Segments {
		for _, p := range seg.Pointers {
			i, _ := slices.BinarySearchFunc(union, p.First,
				func(sp telem.TimeRange, t telem.TimeStamp) int {
					return cmp.Compare(sp.End, t)
				})
			if i == len(union) || union[i].Start > p.First || union[i].End < p.Last {
				return true
			}
		}
	}
	return false
}

// stale makes the next seek load v again.
func (v *logView) stale() { v.fresh = false }

// close drops a data cursor of v, and unpins v after the last one.
func (v *logView) close() error {
	if v.readers--; v.readers > 0 {
		return nil
	}
	v.e.unpin(v.pinned)
	err := v.err
	v.err, v.fresh, v.loaded, v.frozen, v.failed = nil, false, false, false, false
	clear(v.chs)
	clear(v.parts)
	v.pinned, v.spare = held{}, v.pinned.segments[:0]
	return err
}

// logSource opens the cursors of the key at index slot of view on the pointer log
// layout. clock is true for the source of the index, whose slot is 0. The calls of a
// read never overlap, so the source gives the cursor and range reader that a call
// closed to the next call.
type logSource struct {
	view  *logView
	slot  int
	clock bool
	// closed is the cursor that the last Close gave back, or nil.
	closed *logCursor
	// spare is the range reader that the last reader Close gave back, or nil.
	spare *logReader
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if !s.clock {
		s.view.readers++
	}
	c := s.closed
	s.closed = nil
	if c == nil {
		c = &logCursor{}
	}
	*c = logCursor{
		e:      s.view.e,
		key:    s.view.keys[s.slot],
		src:    s,
		view:   s.view,
		slot:   s.slot,
		clock:  s.clock,
		held:   held{segments: c.held.segments[:0], parts: c.held.parts[:0]},
		spare:  c.spare[:0],
		bounds: cfg.Bounds,
		ranges: c.ranges[:0],
	}
	return domain.NewCursor(c)
}

// logRange is one committed pointer of a key, with the record of the segment that holds
// it in a published Channel, which never changes. Its time range starts at start, which
// is the end of the pointer before it when the pointer goes on with that pointer's
// stretch in a new segment.
type logRange struct {
	seg   *state.Segment
	ptr   state.Pointer
	start telem.TimeStamp
}

// timeRange returns the time range of r, or the zero range when r holds no pointer, as
// for a cursor that never held a range.
func (r logRange) timeRange() telem.TimeRange {
	if r.ptr.Samples == 0 {
		return telem.TimeRange{}
	}
	return telem.TimeRange{Start: r.start, End: r.ptr.Last + 1}
}

// logCursor moves over the pointers of one key in time order. Each seek loads the
// visible pointers of the key, which never change once the state publishes them.
type logCursor struct {
	e    *engine
	view *logView
	slot int
	src  *logSource
	// held holds the segments of the ranges of a data cursor and the parts that its
	// ranges come from, which it pins until its next load or Close, since a seek of
	// another cursor of the view can load the view again while the ranges of this one
	// still name them. spare is the segment array that the next load fills.
	held   held
	spare  []uint64
	bounds telem.TimeRange
	ranges []logRange
	pos    int
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur logRange
	// err holds the errors of the part record reads, which Close returns. broken is
	// true once a load failed to read a part, which ends the cursor.
	err    error
	broken bool
	valid  bool
	clock  bool
	key    ChannelKey
}

var _ domain.Ranges = (*logCursor)(nil)

// load loads the visible pointers of the key in time order, from the view: the live
// records of the parts of its range, through the part cache, then the segments of the
// state that no part holds. A data cursor pins their segments and parts.
func (c *logCursor) load() {
	c.ranges = c.ranges[:0]
	ch, parts := c.view.channel(c.slot)
	if !c.clock {
		next := held{segments: c.spare[:0], parts: parts}
		if len(parts) > 0 {
			next.keys = []ChannelKey{c.key}
		}
		if ch != nil {
			for _, seg := range ch.Segments {
				next.segments = append(next.segments, seg.ID)
			}
		}
		c.e.repin(c.held, next)
		c.held, c.spare = next, c.held.segments[:0]
	}
	if c.view.failed {
		c.broken = true
		return
	}
	if ch == nil {
		return
	}
	for _, p := range parts {
		r, err := c.e.cache.Records(p, c.key)
		if err != nil {
			c.err, c.broken = errors.Join(c.err, err), true
			c.ranges = c.ranges[:0]
			return
		}
		c.ranges = slices.Grow(c.ranges, len(r.Segments))
		for i := range r.Segments {
			if seg := &r.Segments[i]; p.Live(r.First+i) &&
				!killed(ch.Parts.Kills, p, seg.ID) {
				c.add(seg)
			}
		}
	}
	c.ranges = slices.Grow(c.ranges, len(ch.Segments))
	for i := range ch.Segments {
		if seg := &ch.Segments[i]; seg.Part == 0 {
			c.add(seg)
		}
	}
	slices.SortFunc(c.ranges, func(a, b logRange) int {
		return cmp.Compare(a.ptr.First, b.ptr.First)
	})
	for i := 1; i < len(c.ranges); i++ {
		prev, r := c.ranges[i-1], &c.ranges[i]
		if prev.seg.Clock == r.seg.Clock &&
			prev.ptr.Alignment.AddSamples(prev.ptr.Samples) == r.ptr.Alignment {
			r.start = prev.ptr.Last + 1
		}
	}
}

// add adds the pointers of seg to the ranges of c.
func (c *logCursor) add(seg *state.Segment) {
	for _, ptr := range seg.Pointers {
		c.ranges = append(c.ranges, logRange{seg: seg, ptr: ptr, start: ptr.First})
	}
}

// killed reports whether a kill in kills marks the record of segment id in p dead.
func killed(kills []state.Kill, p checkpoint.Part, id uint64) bool {
	return slices.ContainsFunc(kills, func(k state.Kill) bool {
		return k.Segment == id && k.Generation >= p.Generation
	})
}

// at moves the cursor to position pos, which is valid when it holds a range that
// overlaps the bounds. A cursor that failed to read a part is never valid.
func (c *logCursor) at(pos int) bool {
	c.valid = !c.broken && pos >= 0 && pos < len(c.ranges) &&
		c.ranges[pos].timeRange().OverlapsWith(c.bounds)
	if c.valid {
		c.pos, c.cur = pos, c.ranges[pos]
	}
	return c.valid
}

// seek moves the cursor to position pos of the load that a seek just made. A seek that
// finds no range leaves the cursor at pos with no range, so it never offers a range
// outside its load.
func (c *logCursor) seek(pos int) bool {
	if !c.at(pos) {
		c.pos, c.cur = pos, logRange{}
	}
	return c.valid
}

// SetBounds implements domain.Ranges.
func (c *logCursor) SetBounds(bounds telem.TimeRange) {
	c.bounds, c.valid = bounds, false
}

// SeekFirst implements domain.Ranges.
func (c *logCursor) SeekFirst(ctx context.Context) bool {
	return c.SeekGE(ctx, c.bounds.Start)
}

// SeekLast implements domain.Ranges.
func (c *logCursor) SeekLast(ctx context.Context) bool {
	return c.SeekLE(ctx, c.bounds.End-1)
}

// SeekLE implements domain.Ranges.
func (c *logCursor) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	c.load()
	pos, _ := slices.BinarySearchFunc(
		c.ranges,
		stamp,
		func(r logRange, t telem.TimeStamp) int {
			if r.start <= t {
				return -1
			}
			return 1
		},
	)
	return c.seek(pos - 1)
}

// SeekGE implements domain.Ranges.
func (c *logCursor) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	c.load()
	pos, _ := slices.BinarySearchFunc(
		c.ranges,
		stamp,
		func(r logRange, t telem.TimeStamp) int {
			return cmp.Compare(r.ptr.Last, t)
		},
	)
	return c.seek(pos)
}

// Next implements domain.Ranges.
func (c *logCursor) Next() bool { return c.valid && c.at(c.pos+1) }

// Prev implements domain.Ranges.
func (c *logCursor) Prev() bool { return c.valid && c.at(c.pos-1) }

// Valid implements domain.Ranges.
func (c *logCursor) Valid() bool { return c.valid }

// TimeRange implements domain.Ranges.
func (c *logCursor) TimeRange() telem.TimeRange { return c.cur.timeRange() }

// Alignment implements domain.Ranges.
func (c *logCursor) Alignment() telem.Alignment { return c.cur.ptr.Alignment }

// Clock implements domain.Ranges.
func (c *logCursor) Clock() uint32 {
	if c.cur.seg == nil {
		return 0
	}
	return c.cur.seg.Clock
}

// Size implements domain.Ranges.
func (c *logCursor) Size() telem.Size { return telem.Size(c.cur.ptr.Length) }

// OpenReader implements domain.Ranges.
func (c *logCursor) OpenReader(context.Context) (domain.RangeReader, error) {
	r := c.cur
	hs := c.e.readHandles(c.key, r.seg.ID)
	h := hs.take(c.e.budget, c.e.fs)
	file, err := h.Hold()
	if err != nil {
		hs.give(h)
		return nil, err
	}
	// Stamps and Search of a version 2 segment read through a segment reader.
	var rd *segment.Reader
	if c.e.readsChecked || r.seg.Version == segment.ProgressionVersion {
		rd = c.e.reader()
	}
	lr := c.src.spare
	c.src.spare = nil
	if lr == nil {
		lr = &logReader{}
	}
	*lr = logReader{
		src:    c.src,
		rd:     rd,
		seg:    c.e.committed(c.key, *r.seg),
		hs:     hs,
		h:      h,
		file:   file,
		offset: r.ptr.Offset,
		size:   r.ptr.Length,
	}
	return lr, nil
}

// Close implements domain.Ranges. The Close of a data cursor unpins its segments, and
// the view after the last data cursor of the view. It gives c back to its source, so c
// must not be used after it.
func (c *logCursor) Close() error {
	defer func() { c.src.closed = c }()
	c.valid = false
	err := c.err
	c.err = nil
	if c.clock {
		return err
	}
	c.e.unpin(c.held)
	c.held, c.spare = held{}, c.held.segments[:0]
	return errors.Join(err, c.view.close())
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It takes no pin: its cursor's
// pins and its view's pins keep the segment for the call that opens and closes it. When
// data reads are checked, or the segment is version 2, it reads through a segment
// reader from the pool of the engine, which checks each block when reads are checked.
// Otherwise it reads the bytes as stored.
type logReader struct {
	src    *logSource
	rd     *segment.Reader
	seg    segment.Committed
	hs     *segmentHandles
	h      *segment.Handle
	file   io.ReaderAt
	offset uint32
	size   uint32
	// stamp holds the stamp that a search reads straight from the file.
	stamp [stampSize]byte
}

var _ domain.RangeReader = (*logReader)(nil)

// ReadAt implements domain.RangeReader. A read past the end of the pointer returns the
// bytes before it with io.EOF. A block that fails its check on two reads returns an
// error that wraps place.ErrCorrupt. A read of a version 2 segment decodes its stamps,
// so it must cover whole stamps.
func (r *logReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(r.size) {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), int64(r.size)-off))
	at := int64(r.offset) + off
	var err error
	switch {
	case r.seg.Version == segment.ProgressionVersion:
		if at%stampSize != 0 || n%stampSize != 0 {
			return 0, errors.Newf("read of %d bytes at offset %d of a version 2 "+
				"segment holds no whole stamps", n, at)
		}
		err = r.rd.Stamps(r.file, r.seg, p[:n], at/stampSize)
	case r.rd == nil:
		err = r.seg.ReadStored(r.file, p[:n], at)
	default:
		err = r.rd.Read(r.file, r.seg, p[:n], at)
	}
	if err != nil {
		return 0, err
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Search implements domain.RangeReader. A version 2 segment answers from one block of
// its table.
func (r *logReader) Search(stamp telem.TimeStamp) (domain.Approximation[int64], error) {
	if r.seg.Version != segment.ProgressionVersion {
		if r.rd != nil {
			return domain.SearchStamps(r, telem.Size(r.size), stamp)
		}
		// With read checks off, each stamp comes straight from its place in the file.
		return domain.SearchStampsAt(
			int64(r.size)/stampSize,
			func(i int64) (telem.TimeStamp, error) {
				off := r.seg.FileOffset(int64(r.offset) + i*stampSize)
				if _, err := r.file.ReadAt(r.stamp[:], off); err != nil {
					return 0, err
				}
				return telem.TimeStamp(binary.LittleEndian.Uint64(r.stamp[:])), nil
			},
			stamp,
		)
	}
	lower, upper, err := r.rd.Search(
		r.h,
		r.seg,
		int64(stamp),
		int64(r.offset)/stampSize,
		int64(r.size)/stampSize,
	)
	return domain.Between(lower, upper), err
}

// Size implements domain.RangeReader.
func (r *logReader) Size() telem.Size { return telem.Size(r.size) }

// Close implements domain.RangeReader. It gives r back to its source, so r must not be
// used after it.
func (r *logReader) Close() error {
	if r.rd != nil {
		r.rd.Reset()
		r.src.view.e.readers.Put(r.rd)
	}
	r.h.Release()
	r.hs.give(r.h)
	r.src.spare = r
	return nil
}
