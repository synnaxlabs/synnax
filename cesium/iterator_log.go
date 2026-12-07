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
	// loads holds the registered count of each load whose Channels a key or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// readers counts the data cursors of the view. The Close of the last releases every
	// use.
	readers int
	// The arrays back keys, chs, and next for a clock and one key, and loads for two
	// loads, so a view that fits allocates none of them. A view must not be copied.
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

// init sets up v for e with clock as its first key. v must be zero.
func (v *logView) init(e *engine, clock ChannelKey) {
	v.e = e
	v.keys, v.chs, v.next = v.keyArr[:0], v.chArr[:0], v.nextArr[:0]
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
// since the count that the last load registered. It registers the count of the load
// first, as register says.
func (v *logView) load() {
	if v.fresh || (v.loaded && v.live == 0) {
		return
	}
	v.fresh = true
	if v.loaded && v.e.state.Count() == v.cur {
		return
	}
	count := v.e.register()
	v.next = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
	loaded := v.e.state.Load(v.keys, v.next)
	if invariants.Enabled && count > loaded {
		panic(errors.Newf("cesium: a read registered %d, above its load at %d",
			count, loaded))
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

// logSource opens the cursors of key nth of view on the pointer log layout, for one
// read. Key 0 is the clock, whose source is that of the index.
type logSource struct {
	view *logView
	nth  int
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if s.nth != 0 {
		s.view.readers++
	}
	c, ok := s.view.e.cursors.Get().(*logCursor)
	if !ok {
		c = &logCursor{}
	}
	*c = logCursor{src: s}
	return domain.NewCursor(c, cfg.Bounds)
}

// logCursor moves over the pointers of one key in time order. Each seek loads the
// visible Channel of the key, which never changes once the state publishes it.
type logCursor struct {
	src    *logSource
	bounds telem.TimeRange
	// ch is the Channel that the last seek took from the view, or nil when it has none.
	ch    *state.Channel
	pos   int
	valid bool
	// from is the registered count of the load that the Channel of a data cursor came
	// from, while counted is true. The cursor uses that load until its next seek or
	// Close, since another cursor can load the view again before then.
	counted bool
	from    uint64
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur state.Range
	// rd is the segment reader that c lends to each of its range readers, so the block
	// that one range reader holds stays held for the next. It is nil until the first
	// checked OpenReader, and resets at Close. open counts the range readers that hold
	// it.
	rd   *segment.Reader
	open int
	// seeked is true from a seek of c until a step or the next OpenReader, so only the
	// first range reader after a seek may fill the block cache. A seek from no range,
	// or to a range more than one position away, sets it. Another seek keeps it as it
	// was, since the iterator moves each step of a fixed span with a seek.
	seeked bool
}

var _ domain.Ranges = (*logCursor)(nil)

// live panics in a build with invariants when c went back to the engine.
func (c *logCursor) live() {
	if invariants.Enabled && c.src == nil {
		panic("cesium: use of a pointer log cursor after its Close")
	}
}

// load loads the visible Channel of the key from the view. A data cursor moves its use
// to the load that the Channel came from.
func (c *logCursor) load() {
	v, nth := c.src.view, c.src.nth
	ch, from, counted := v.channel(nth)
	if nth != 0 && (counted != c.counted || from != c.from) {
		if counted {
			v.use(from, 1)
		}
		if c.counted {
			v.release(c.from, 1)
		}
		c.from, c.counted = from, counted
	}
	c.ch = ch
}

// at moves the cursor to position pos, which is valid when it holds a range that
// overlaps the bounds.
func (c *logCursor) at(pos int) bool {
	var r state.Range
	c.valid = false
	if c.ch != nil {
		r, c.valid = c.ch.At(pos)
	}
	c.valid = c.valid && r.TimeRange().OverlapsWith(c.bounds)
	if c.valid {
		c.pos, c.cur = pos, r
	}
	return c.valid
}

// seek moves the cursor to position pos of the load that a seek just made. A seek that
// finds no range leaves the cursor at pos with no range, so it never offers a range
// outside its load.
func (c *logCursor) seek(pos int) bool {
	if !c.valid || pos < c.pos-1 || pos > c.pos+1 {
		c.seeked = true
	}
	if !c.at(pos) {
		c.pos, c.cur = pos, state.Range{}
	}
	return c.valid
}

// SetBounds implements domain.Ranges.
func (c *logCursor) SetBounds(bounds telem.TimeRange) {
	c.live()
	c.bounds, c.valid = bounds, false
}

// SeekLE implements domain.Ranges.
func (c *logCursor) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	if c.load(); c.ch == nil {
		return c.seek(-1)
	}
	return c.seek(c.ch.SearchLE(stamp))
}

// SeekGE implements domain.Ranges.
func (c *logCursor) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	if c.load(); c.ch == nil {
		return c.seek(0)
	}
	return c.seek(c.ch.SearchGE(stamp))
}

// Next implements domain.Ranges.
func (c *logCursor) Next() bool {
	c.live()
	c.seeked = false
	return c.valid && c.at(c.pos+1)
}

// Prev implements domain.Ranges.
func (c *logCursor) Prev() bool {
	c.live()
	c.seeked = false
	return c.valid && c.at(c.pos-1)
}

// Valid implements domain.Ranges.
func (c *logCursor) Valid() bool {
	c.live()
	return c.valid
}

// TimeRange implements domain.Ranges.
func (c *logCursor) TimeRange() telem.TimeRange {
	c.live()
	return c.cur.TimeRange()
}

// Alignment implements domain.Ranges.
func (c *logCursor) Alignment() telem.Alignment {
	c.live()
	return c.cur.Pointer.Alignment
}

// Size implements domain.Ranges.
func (c *logCursor) Size() telem.Size {
	c.live()
	return telem.Size(c.cur.Pointer.Length)
}

// Location implements domain.Ranges.
func (c *logCursor) Location() (domain.Location, bool) {
	c.live()
	if c.cur.Segment == nil {
		return domain.Location{}, false
	}
	return domain.Location{
		Segment: c.cur.Segment.ID,
		Offset:  c.cur.Pointer.Offset,
	}, true
}

// OpenReader implements domain.Ranges.
func (c *logCursor) OpenReader(context.Context) (domain.RangeReader, error) {
	c.live()
	r, e, key := c.cur, c.src.view.e, c.src.view.keys[c.src.nth]
	hs := e.readHandles(key, r.Segment.ID)
	h := hs.take(e.budget, e.fs)
	file, err := h.Hold()
	if err != nil {
		hs.give(h)
		return nil, err
	}
	lr, ok := e.readers.Get().(*logReader)
	if !ok {
		lr = &logReader{}
	}
	var lender *logCursor
	if e.readsChecked {
		if c.rd == nil {
			c.rd = e.segmentReader()
		}
		c.rd.UseCache(c.seeked)
		lender = c
		c.open++
	}
	c.seeked = false
	*lr = logReader{
		e:      e,
		lender: lender,
		seg: segment.Committed{
			Config:  e.segmentConfig(*r.Segment),
			Key:     key,
			Length:  int64(r.Segment.Length),
			TailCRC: r.Segment.TailCRC,
		},
		hs:     hs,
		h:      h,
		file:   file,
		offset: r.Pointer.Offset,
		size:   r.Pointer.Length,
	}
	return lr, nil
}

// Close implements domain.Ranges. Each range reader of c must close before it. The
// Close of a data cursor releases its use of the view, and every use of the view after
// the last data cursor of the view. It gives c back to the engine, so c must not be
// used after it.
func (c *logCursor) Close() error {
	c.live()
	if invariants.Enabled && c.open > 0 {
		panic("cesium: close of a pointer log cursor with an open range reader")
	}
	s := c.src
	e := s.view.e
	if c.rd != nil {
		c.rd.Reset()
		e.segmentReaders.Put(c.rd)
	}
	if s.nth != 0 {
		if c.counted {
			s.view.release(c.from, 1)
		}
		s.view.close()
	}
	*c = logCursor{}
	e.cursors.Put(c)
	return nil
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It registers nothing: the use
// of its cursor or its view keeps the segment for the call that opens and closes it.
// With read checks on, it checks each block that it reads.
type logReader struct {
	e *engine
	// lender is the cursor whose segment reader r reads through, or nil when reads are
	// not checked.
	lender *logCursor
	seg    segment.Committed
	hs     *segmentHandles
	h      *segment.Handle
	file   io.ReaderAt
	offset uint32
	size   uint32
}

var _ domain.RangeReader = (*logReader)(nil)

// ReadAt implements domain.RangeReader. A read past the end of the pointer returns the
// bytes before it with io.EOF. A segment file shorter than the pointer, or a block that
// fails its check on two reads, returns an error that wraps place.ErrCorrupt.
func (r *logReader) ReadAt(p []byte, off int64) (int, error) {
	r.live()
	if off >= int64(r.size) {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), int64(r.size)-off))
	at := int64(r.offset) + off
	var err error
	if r.lender != nil {
		err = r.lender.rd.Read(r.file, r.seg, p[:n], at)
	} else if fileOff, ok := r.seg.BlockOffset(at, n); !ok {
		err = r.seg.ReadStored(r.file, p[:n], at)
	} else if _, rerr := r.file.ReadAt(p[:n], fileOff); rerr != nil {
		err = r.seg.ReadError(rerr, at)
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
func (r *logReader) Size() telem.Size {
	r.live()
	return telem.Size(r.size)
}

// Close implements domain.RangeReader. It gives r back to the engine, so r must not be
// used after it.
func (r *logReader) Close() error {
	r.live()
	if r.lender != nil {
		r.lender.open--
	}
	r.h.Release()
	r.hs.give(r.h)
	e := r.e
	*r = logReader{}
	e.readers.Put(r)
	return nil
}

// live panics in a build with invariants when r went back to the engine.
func (r *logReader) live() {
	if invariants.Enabled && r.e == nil {
		panic("cesium: use of a pointer log range reader after its Close")
	}
}
