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

	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// logSource opens the cursors of one key on the pointer log layout. It lives as long as
// the channel of the key.
type logSource struct {
	e   *engine
	key ChannelKey
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	c, ok := s.e.cursors.Get().(*logCursor)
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
	// ch is the Channel of the last seek, or nil when the key had no segment.
	ch    *state.Channel
	pos   int
	valid bool
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur state.Range
	// rd is the segment reader that c lends to one range reader at a time, so a read
	// that goes on from the last read of an earlier range reads past the block cache.
	// It is nil until the first checked OpenReader. lent is true while a range reader
	// holds rd.
	rd   *segment.Reader
	lent bool
}

var _ domain.Ranges = (*logCursor)(nil)

// live panics in a build with invariants when c went back to the engine.
func (c *logCursor) live() {
	if invariants.Enabled && c.src == nil {
		panic("cesium: use of a pointer log cursor after its Close")
	}
}

// load loads the visible Channel of the key.
func (c *logCursor) load() { c.ch = c.src.e.state.Channel(c.src.key) }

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
	return c.valid && c.at(c.pos+1)
}

// Prev implements domain.Ranges.
func (c *logCursor) Prev() bool {
	c.live()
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
	r, e := c.cur, c.src.e
	hs := e.readHandles(c.src.key, r.Segment.ID)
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
	var (
		rd     *segment.Reader
		lender *logCursor
	)
	if e.readsChecked && !c.lent {
		if c.rd == nil {
			c.rd = e.segmentReader()
		}
		rd, lender, c.lent = c.rd, c, true
	} else if e.readsChecked {
		rd = e.segmentReader()
	}
	*lr = logReader{
		e:      e,
		rd:     rd,
		lender: lender,
		seg: segment.Committed{
			Config:  e.segmentConfig(*r.Segment),
			Key:     c.src.key,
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

// Close implements domain.Ranges. Each range reader of c must close before it. It gives
// c back to the engine, so c must not be used after it.
func (c *logCursor) Close() error {
	c.live()
	if invariants.Enabled && c.lent {
		panic("cesium: close of a pointer log cursor with an open range reader")
	}
	e := c.src.e
	if c.rd != nil {
		c.rd.Reset()
		e.segmentReaders.Put(c.rd)
	}
	*c = logCursor{}
	e.cursors.Put(c)
	return nil
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. With read checks on, it checks
// each block that it reads.
type logReader struct {
	e  *engine
	rd *segment.Reader
	// lender is the cursor that lent rd, or nil when r took rd from the pool.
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
	if r.rd != nil {
		err = r.rd.Read(r.file, r.seg, p[:n], at)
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
		r.lender.lent = false
	} else if r.rd != nil {
		r.rd.Reset()
		r.e.segmentReaders.Put(r.rd)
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
