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

// logView holds the Channels of a home clock, of the keys of a read whose newest
// segment names it, and of each other clock that their segments name. It loads them
// from one request of the state's owner at the first seek of each step in which the
// state published, and loads again when a segment names a clock that it lacks. A key
// that a load drops keeps its last Channel for the rest of the read, and so does every
// key once a load drops a clock or cuts its stamps. The cover of the engine keeps the
// segments of a kept Channel until the read closes.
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
	// frozen is true for each slot that keeps its last Channel, and live counts the
	// other slots, whose Channels came from the load of cur.
	frozen []bool
	live   int
	cur    uint64
	loaded bool
	fresh  bool
	// count is the publish count that the last load returned.
	count uint64
	// loads holds the registered count of each load whose Channels a slot or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// readers counts the data cursors of the view. The Close of the last releases every
	// use.
	readers int
	// parts holds the parts of the range of each Channel of chs, and nextParts those of
	// next. held holds the names of the files that cover holds for each frozen slot
	// until close.
	parts, nextParts [][]checkpoint.Part
	held             [][]string
	// failed is true when the last load failed to read the parts of a range.
	failed bool
	// err holds the errors of the part reads of the loads, which Close returns.
	err error
}

// viewLoad is the registered count of a load of a view, and the uses of its Channels.
type viewLoad struct {
	count uint64
	uses  int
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

// add adds key to the keys of v as a live slot, and returns its index. A key of the
// read must come before the first load.
func (v *logView) add(key ChannelKey) int {
	v.keys = append(v.keys, key)
	v.chs = append(v.chs, nil)
	v.frozen = append(v.frozen, false)
	v.parts = append(v.parts, nil)
	v.held = append(v.held, nil)
	v.live++
	return len(v.keys) - 1
}

// addClock adds the clock ch to v, with st as its index and source.
func (v *logView) addClock(st *clockState, ch Channel) {
	slot := v.add(ch.Key)
	st.src = logSource{view: v, slot: slot}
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

// data reports whether slot holds a key of the read, not a clock.
func (v *logView) data(slot int) bool { return slot > 0 && slot < v.dataEnd() }

// Of implements unary.Indexes. It panics when no segment of the loads of v names
// clock, since every range of a cursor of v comes from those loads.
func (v *logView) Of(clock uint32) *index.Domain {
	if k := v.clockAt(clock); k >= 0 {
		return v.clocks[k].idx
	}
	panic(errors.Newf("clock <%d> is not a clock of the view", clock))
}

// channel returns the Channel of the key at index i in the load of the step, and the
// parts of its range. For a key that loads on, it also returns the registered count of
// that load, and true.
func (v *logView) channel(i int) (*state.Channel, []checkpoint.Part, uint64, bool) {
	v.load()
	if v.frozen[i] {
		return v.chs[i], v.parts[i], 0, false
	}
	return v.chs[i], v.parts[i], v.cur, true
}

// load loads the live slots of v again when the step is new and the state published
// since the last load. It registers the count of each load first, as register says, and
// loads again when a segment names a clock that v does not hold.
func (v *logView) load() {
	if v.fresh || (v.loaded && v.live == 0) {
		return
	}
	v.fresh = true
	if v.loaded && !v.failed && v.e.state.Count() == v.count {
		return
	}
	// prev counts the uses of the load of cur that the slots of v hold.
	prev, count := v.live, v.e.register()
	err := v.loadNext()
	for {
		added, clockErr := v.addClocks()
		if !added {
			err = errors.Join(err, clockErr)
			break
		}
		again := v.e.register()
		v.e.unregister(count)
		count, err = again, v.loadNext()
	}
	if v.loaded {
		v.freeze()
	}
	if v.live == 0 {
		v.release(v.cur, prev)
		v.e.unregister(count)
		return
	}
	for i, ch := range v.next {
		if !v.frozen[i] {
			v.chs[i], v.parts[i] = ch, v.nextParts[i]
		}
	}
	v.failed, v.err = err != nil, errors.Join(v.err, err)
	v.use(count, v.live)
	if v.loaded {
		v.release(v.cur, prev)
	}
	v.cur, v.loaded = count, true
}

// loadNext loads the Channel of each slot of v into next, and the parts of the range of
// each live one into nextParts.
func (v *logView) loadNext() error {
	n := len(v.keys)
	v.next = slices.Grow(v.next[:0], n)[:n]
	v.nextParts = slices.Grow(v.nextParts[:0], n)[:n]
	v.count = v.e.state.Load(v.keys, v.next)
	var err error
	for i, ch := range v.next {
		v.nextParts[i] = nil
		if ch != nil && !v.frozen[i] {
			var partErr error
			v.nextParts[i], partErr = v.e.partsOf(v.keys[i], ch.Parts)
			err = errors.Join(err, partErr)
		}
	}
	return err
}

// addClocks adds to v each clock that a segment of a live key of the next load names,
// all in one allocation, and reports whether it added one. Clocks of segments that only
// a part holds come from the records of the part.
func (v *logView) addClocks() (added bool, err error) {
	v.found = v.found[:0]
	note := func(clock ChannelKey) {
		if v.clockAt(clock) < 0 && !slices.Contains(v.found, clock) {
			v.found = append(v.found, clock)
		}
	}
	for i := 1; i < v.dataEnd(); i++ {
		ch := v.next[i]
		if ch == nil || v.frozen[i] {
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
	for i := 1; i < v.dataEnd(); i++ {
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

// freeze freezes each live slot that the load in next drops, and every live slot when
// the load drops a clock or cuts its stamps. Cover holds the segment and part files of
// a frozen slot in place of its use of the last load.
func (v *logView) freeze() {
	all := slices.ContainsFunc(v.clocks, func(c viewClock) bool {
		last, next := v.chs[c.slot], v.next[c.slot]
		return last != nil && (next == nil || next.Cuts != last.Cuts)
	})
	for i, ch := range v.chs {
		if !v.frozen[i] && (all || (ch != nil && v.next[i] == nil)) {
			if ch != nil {
				v.held[i] = v.files(i)
				v.e.hold(v.held[i])
			}
			v.frozen[i] = true
			v.live--
		}
	}
}

// files returns the names of the files of the key at index i that a read of its last
// load may use: its segment files, its part files, and the segment file of each record
// that those parts hold of the key. The error of a record read goes to v.err.
func (v *logView) files(i int) []string {
	key, ch, parts := v.keys[i], v.chs[i], v.parts[i]
	names := make([]string, 0, len(ch.Segments)+len(parts))
	for _, seg := range ch.Segments {
		names = append(names, segmentName(key, seg.ID))
	}
	for _, p := range parts {
		names = append(names, p.Name())
		r, err := v.e.cache.Records(p, key)
		if err != nil {
			v.err = errors.Join(v.err, err)
			continue
		}
		for _, seg := range r.Segments {
			names = append(names, segmentName(key, seg.ID))
		}
	}
	return names
}

// use adds n uses of the load of count.
func (v *logView) use(count uint64, n int) {
	for i := range v.loads {
		if v.loads[i].count == count {
			v.loads[i].uses += n
			return
		}
	}
	v.loads = append(v.loads, viewLoad{count: count, uses: n})
}

// release drops n uses of the load of count, and unregisters the count after its last
// use. It panics when v holds no use of count.
func (v *logView) release(count uint64, n int) {
	for i := range v.loads {
		if v.loads[i].count != count {
			continue
		}
		if v.loads[i].uses -= n; v.loads[i].uses == 0 {
			v.loads = slices.Delete(v.loads, i, i+1)
			v.e.unregister(count)
		}
		return
	}
	panic(errors.Newf("cesium: release of count %d, which the view does not use",
		count))
}

// stale makes the next seek load v again.
func (v *logView) stale() { v.fresh = false }

// close drops a data cursor of v. The close of the last releases every use of v, and
// makes the next seek load v anew.
func (v *logView) close() error {
	if v.readers--; v.readers > 0 {
		return nil
	}
	if v.loaded && v.live > 0 {
		v.release(v.cur, v.live)
	}
	for _, names := range v.held {
		v.e.unhold(names)
	}
	clear(v.held)
	err := v.err
	v.err, v.failed = nil, false
	v.fresh, v.loaded, v.live = false, false, len(v.keys)
	clear(v.chs)
	clear(v.parts)
	clear(v.frozen)
	return err
}

// logSource opens the cursors of the key at index slot of view on the pointer log
// layout. The source of a clock is that of its index. The calls of a read never
// overlap, so the source gives the cursor and range reader that a call closed to the
// next call.
type logSource struct {
	view *logView
	slot int
	// closed is the cursor that the last Close gave back, or nil.
	closed *logCursor
	// spare is the range reader that the last reader Close gave back, or nil.
	spare *logReader
	// stored reads version 2 segments with read checks off, or is nil until the first.
	stored *segment.Reader
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if s.view.data(s.slot) {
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
	key  ChannelKey
	view *logView
	slot int
	src  *logSource
	// from is the registered count of the load that the ranges of a data cursor came
	// from, while counted is true. The cursor uses that load until its next seek or
	// Close, since another cursor can load the view again before then.
	from    uint64
	counted bool
	bounds  telem.TimeRange
	ranges  []logRange
	pos     int
	valid   bool
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur logRange
	// err holds the errors of the part record reads, which Close returns. broken is
	// true once a load failed to read a part, which ends the cursor.
	err    error
	broken bool
}

var _ domain.Ranges = (*logCursor)(nil)

// load loads the visible pointers of the key in time order, from the view: the live
// records of the parts of its range, through the part cache, then the segments of the
// state that no part holds. A data cursor moves its use to the load that they came
// from.
func (c *logCursor) load() {
	c.ranges = c.ranges[:0]
	ch, parts, from, counted := c.view.channel(c.slot)
	if c.view.data(c.slot) && (counted != c.counted || from != c.from) {
		if counted {
			c.view.use(from, 1)
		}
		if c.counted {
			c.view.release(c.from, 1)
		}
		c.from, c.counted = from, counted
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
	switch {
	case c.e.readsChecked:
		rd = c.e.reader()
	case r.seg.Version == segment.ProgressionVersion:
		if c.src.stored == nil {
			c.src.stored = segment.NewReader(nil, false)
		}
		rd = c.src.stored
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

// Close implements domain.Ranges. The Close of a data cursor releases its use of the
// view, and every use of the view after the last data cursor of the view. It gives c
// back to its source, so c must not be used after it.
func (c *logCursor) Close() error {
	c.valid = false
	c.src.closed = c
	err := c.err
	c.err = nil
	if !c.view.data(c.slot) {
		return err
	}
	if c.counted {
		c.view.release(c.from, 1)
		c.counted = false
	}
	return errors.Join(err, c.view.close())
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It registers nothing: the use
// of its cursor or its view keeps the segment for the call that opens and closes it.
// With read checks on, it checks each block that it reads with a segment reader from
// the pool of the engine. Otherwise it reads the bytes as stored, through an unchecked
// segment reader of its source for a version 2 segment.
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
		if r.rd != r.src.stored {
			r.src.view.e.readers.Put(r.rd)
		}
	}
	r.h.Release()
	r.hs.give(r.h)
	r.src.spare = r
	return nil
}
