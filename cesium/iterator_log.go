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
	"io"
	"slices"

	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// logView holds the Channels of a clock and of the keys it times, for one read. It
// loads them from one request of the state's owner, at the first seek of each step of
// the read in which the state published. A key that a load drops keeps its last Channel
// for the rest of the read, and so does every key once a load drops the clock, since
// the keys take their stamps from it. The cover of the engine keeps the segments of a
// kept Channel until the read closes.
type logView struct {
	e *engine
	// keys holds the clock and then each key of the read on it, and chs their Channels.
	// next is the array that the next load fills. live counts the keys that do not keep
	// their last Channel, whose Channels came from the load of cur.
	keys   []ChannelKey
	chs    []viewKey
	next   []*state.Channel
	live   int
	cur    uint64
	loaded bool
	fresh  bool
	// count is the publish count that the last load returned.
	count uint64
	// loads holds the registered count of each load whose Channels a key or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// readers counts the data cursors of the view. The Close of the last releases every
	// use.
	readers int
	// The arrays back keys, chs, next, and loads for a clock and one key, and two
	// loads,
	// so a view that fits allocates none of them. A view must not be copied.
	keyArr  [2]ChannelKey
	chArr   [2]viewKey
	nextArr [2]*state.Channel
	loadArr [2]viewLoad
}

// viewKey is the Channel of a key of a view, and whether the key keeps it as its last
// Channel for the rest of the read.
type viewKey struct {
	ch     *state.Channel
	frozen bool
}

// viewLoad is the registered count of a load of a view, and the uses of its Channels.
type viewLoad struct {
	count uint64
	uses  int
}

// init sets up v for e with clock as its first key, and room for n keys in all.
func (v *logView) init(e *engine, clock ChannelKey, n int) {
	v.e = e
	v.keys, v.chs, v.next = v.keyArr[:0], v.chArr[:0], v.nextArr[:0]
	if n > len(v.keyArr) {
		v.keys = make([]ChannelKey, 0, n)
		v.chs = make([]viewKey, 0, n)
		v.next = make([]*state.Channel, 0, n)
	}
	v.loads = v.loadArr[:0]
	v.add(clock)
}

// add adds key to the keys of v, and returns its index. It must come before the first
// load.
func (v *logView) add(key ChannelKey) int {
	v.keys = append(v.keys, key)
	v.chs = append(v.chs, viewKey{})
	v.live++
	return len(v.keys) - 1
}

// channel returns the Channel of the key at index i in the load of the step. For a key
// that loads on, it also returns the registered count of that load, and true.
func (v *logView) channel(i int) (*state.Channel, uint64, bool) {
	v.load()
	if v.chs[i].frozen {
		return v.chs[i].ch, 0, false
	}
	return v.chs[i].ch, v.cur, true
}

// load loads the live keys of v again when the step is new and the state published
// since the last load. It registers the count of the load first, as register says.
func (v *logView) load() {
	if v.fresh || (v.loaded && v.live == 0) {
		return
	}
	v.fresh = true
	if v.loaded && v.e.state.Count() == v.count {
		return
	}
	count := v.e.register()
	v.next = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
	v.count = v.e.state.Load(v.keys, v.next)
	if invariants.Enabled && count > v.count {
		panic(errors.Newf("cesium: a read registered %d, above its load at %d",
			count, v.count))
	}
	if v.loaded {
		v.freeze()
	}
	if v.live == 0 {
		v.e.unregister(count)
		return
	}
	for i, ch := range v.next {
		if !v.chs[i].frozen {
			v.chs[i].ch = ch
		}
	}
	v.use(count, v.live)
	if v.loaded {
		v.release(v.cur, v.live)
	}
	v.cur, v.loaded = count, true
}

// freeze freezes each live key that the load in next drops, and every live key when the
// load drops the clock. Cover holds the segments of a frozen key in place of its use of
// the last load.
func (v *logView) freeze() {
	all := v.chs[0].ch != nil && v.next[0] == nil
	n := 0
	for i, k := range v.chs {
		if !k.frozen && (all || (k.ch != nil && v.next[i] == nil)) {
			if k.ch != nil {
				v.e.hold(k.ch)
			}
			v.chs[i].frozen = true
			n++
		}
	}
	if n > 0 {
		v.release(v.cur, n)
		v.live -= n
	}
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
func (v *logView) close() {
	if v.readers--; v.readers > 0 {
		return
	}
	if v.loaded && v.live > 0 {
		v.release(v.cur, v.live)
	}
	for _, k := range v.chs {
		if k.frozen && k.ch != nil {
			v.e.unhold(k.ch)
		}
	}
	v.fresh, v.loaded, v.live = false, false, len(v.keys)
	clear(v.chs)
}

// logSource opens the cursors of key nth of view on the pointer log layout. Key 0 is
// the clock, whose source is that of the index. The calls of a read never overlap, so
// the source gives the cursor and range reader that a call closed to the next call.
type logSource struct {
	view *logView
	nth  int
	// closed is the cursor that the last Close gave back, or nil.
	closed *logCursor
	// spare is the range reader that the last reader Close gave back, or nil.
	spare *logReader
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if s.nth != 0 {
		s.view.readers++
	}
	c := s.closed
	s.closed = nil
	if c == nil {
		c = &logCursor{}
	}
	*c = logCursor{
		e:      s.view.e,
		key:    s.view.keys[s.nth],
		src:    s,
		view:   s.view,
		nth:    s.nth,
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
	nth  int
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
}

var _ domain.Ranges = (*logCursor)(nil)

// load loads the visible pointers of the key in time order, from the view. A data
// cursor moves its use to the load that they came from.
func (c *logCursor) load() {
	c.ranges = c.ranges[:0]
	ch, from, counted := c.view.channel(c.nth)
	if c.nth != 0 && (counted != c.counted || from != c.from) {
		if counted {
			c.view.use(from, 1)
		}
		if c.counted {
			c.view.release(c.from, 1)
		}
		c.from, c.counted = from, counted
	}
	if ch == nil {
		return
	}
	for seg := range ch.All() {
		for _, ptr := range seg.Pointers {
			c.ranges = append(c.ranges, logRange{seg: seg, ptr: ptr, start: ptr.First})
		}
	}
	slices.SortFunc(c.ranges, func(a, b logRange) int {
		return cmp.Compare(a.ptr.First, b.ptr.First)
	})
	for i := 1; i < len(c.ranges); i++ {
		prev, r := c.ranges[i-1].ptr, &c.ranges[i]
		if prev.Alignment.AddSamples(prev.Samples) == r.ptr.Alignment {
			r.start = prev.Last + 1
		}
	}
}

// at moves the cursor to position pos, which is valid when it holds a range that
// overlaps the bounds.
func (c *logCursor) at(pos int) bool {
	c.valid = pos >= 0 && pos < len(c.ranges) &&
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

// Size implements domain.Ranges.
func (c *logCursor) Size() telem.Size { return telem.Size(c.cur.ptr.Length) }

// OpenReader implements domain.Ranges.
func (c *logCursor) OpenReader(context.Context) (domain.RangeReader, error) {
	r := c.cur
	cfg := c.e.segmentConfig(*r.seg)
	hs := c.e.readHandles(c.key, r.seg.ID)
	h := hs.take(c.e.budget, c.e.fs)
	file, err := h.Hold()
	if err != nil {
		hs.give(h)
		return nil, err
	}
	var rd *segment.Reader
	if c.e.readsChecked {
		rd = c.e.reader()
	}
	lr := c.src.spare
	c.src.spare = nil
	if lr == nil {
		lr = &logReader{}
	}
	*lr = logReader{
		src: c.src,
		rd:  rd,
		seg: segment.Committed{
			Config:  cfg,
			Key:     c.key,
			Length:  int64(r.seg.Length),
			TailCRC: r.seg.TailCRC,
		},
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
	if c.nth == 0 {
		return nil
	}
	if c.counted {
		c.view.release(c.from, 1)
		c.counted = false
	}
	c.view.close()
	return nil
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It registers nothing: the use
// of its cursor or its view keeps the segment for the call that opens and closes it.
// With read checks on, it checks each block that it reads.
type logReader struct {
	src    *logSource
	rd     *segment.Reader
	seg    segment.Committed
	hs     *segmentHandles
	h      *segment.Handle
	file   io.ReaderAt
	offset uint32
	size   uint32
}

var _ domain.RangeReader = (*logReader)(nil)

// ReadAt implements domain.RangeReader. A read past the end of the pointer returns the
// bytes before it with io.EOF. A block that fails its check on two reads returns an
// error that wraps place.ErrCorrupt.
func (r *logReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(r.size) {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), int64(r.size)-off))
	at := int64(r.offset) + off
	var err error
	if r.rd == nil {
		err = r.seg.ReadStored(r.file, p[:n], at)
	} else {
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

// Size implements domain.RangeReader.
func (r *logReader) Size() telem.Size { return telem.Size(r.size) }

// Close implements domain.RangeReader. It gives r back to its source, so r must not be
// used after it.
func (r *logReader) Close() error {
	if r.rd != nil {
		r.src.view.e.readers.Put(r.rd)
	}
	r.h.Release()
	r.hs.give(r.h)
	r.src.spare = r
	return nil
}
