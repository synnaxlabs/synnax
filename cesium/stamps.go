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
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// stampSpan is the run of stamps of a stampReader that one pointer of the clock holds:
// those of samples lo to below hi of the reader. The pointer starts at stream offset
// off of seg, and its first sample has index start in the domain.
type stampSpan struct {
	seg    state.Segment
	lo, hi int
	off    int64
	start  uint32
}

// stampReader reads the stamps of samples of a clock for a search by time, through rd.
type stampReader struct {
	e     *engine
	rd    *segment.Reader
	clock ChannelKey
	// from is the index in the domain of the first sample.
	from    uint32
	samples int
	spans   []stampSpan
	// h is the handle of segment hSeg, whose committed part is com, or nil.
	h    *segment.Handle
	hSeg uint64
	com  segment.Committed
	// own is the reader that r takes to decode a version 2 segment when rd is nil.
	own *segment.Reader
}

// openStamps returns the reader of the stamps of the samples of the pointer of edge,
// which the pointers in edge.Stamps of clock hold, through rd. The caller closes it.
func openStamps(
	e *engine,
	rd *segment.Reader,
	clock ChannelKey,
	edge *state.Edge,
) *stampReader {
	p := edge.Pointer
	r := &stampReader{
		e:       e,
		rd:      rd,
		clock:   clock,
		from:    p.Alignment.SampleIndex(),
		samples: int(p.Samples),
		spans:   make([]stampSpan, 0, len(edge.Stamps)),
	}
	for _, q := range edge.Stamps {
		start := q.Pointer.Alignment.SampleIndex()
		lo := max(r.from, start)
		hi := min(r.from+p.Samples, start+q.Pointer.Samples)
		r.spans = append(r.spans, stampSpan{
			seg:   q.Segment,
			lo:    int(lo - r.from),
			hi:    int(hi - r.from),
			off:   int64(q.Pointer.Offset),
			start: start,
		})
	}
	return r
}

// search returns k, the index of the first stamp at or after at, by a binary search
// that reads one stamp at each step. It also returns the stamp at k-1 when left is
// true, and the stamp at k otherwise, or zero when that index holds no stamp.
func (r *stampReader) search(
	at telem.TimeStamp,
	left bool,
) (int, telem.TimeStamp, error) {
	var err error
	n := r.samples
	k := sort.Search(n, func(i int) bool {
		if err != nil {
			return true
		}
		var stamp telem.TimeStamp
		stamp, err = r.at(i)
		return err != nil || stamp >= at
	})
	if err != nil {
		return 0, 0, err
	}
	i := k
	if left {
		i = k - 1
	}
	if i < 0 || i >= n {
		return k, 0, nil
	}
	stamp, err := r.at(i)
	if err != nil {
		return 0, 0, err
	}
	return k, stamp, nil
}

// at returns the stamp of sample i.
func (r *stampReader) at(i int) (telem.TimeStamp, error) {
	s, _ := slices.BinarySearchFunc(r.spans, i, func(sp stampSpan, i int) int {
		if i >= sp.hi {
			return -1
		}
		if i < sp.lo {
			return 1
		}
		return 0
	})
	sp := r.spans[s]
	rd, err := r.open(sp)
	if err != nil {
		return 0, err
	}
	stamp, err := r.com.Stamp(rd, r.h, sp.off, int(r.from+uint32(i)-sp.start))
	return telem.TimeStamp(stamp), err
}

// read reads the stamps of every sample into dst, each an int64, little-endian, in one
// read for each stored pointer.
func (r *stampReader) read(dst []byte) error {
	for _, sp := range r.spans {
		rd, err := r.open(sp)
		if err != nil {
			return err
		}
		to := dst[sp.lo*stampSize : sp.hi*stampSize]
		i := int(r.from + uint32(sp.lo) - sp.start)
		if err = r.com.Stamps(rd, r.h, to, sp.off, i); err != nil {
			return err
		}
	}
	return nil
}

// open makes r hold the handle of the segment of sp, and returns the reader that
// decodes it.
func (r *stampReader) open(sp stampSpan) (*segment.Reader, error) {
	if r.h == nil || r.hSeg != sp.seg.ID {
		if err := r.closeHandle(); err != nil {
			return nil, err
		}
		com, err := r.e.files.readCommitted(r.clock, sp.seg)
		if err != nil {
			return nil, err
		}
		r.h = r.e.files.open(r.clock, sp.seg)
		r.hSeg, r.com = sp.seg.ID, com
	}
	rd := r.rd
	if rd == nil && sp.seg.Version == segment.ProgressionVersion {
		if r.own == nil {
			r.own = r.e.files.decoder()
		}
		rd = r.own
	}
	return rd, nil
}

// close closes the handle of the segment that r reads, and gives back the reader that r
// took to decode a version 2 segment.
func (r *stampReader) close() error {
	r.e.files.giveReader(r.own)
	r.own = nil
	return r.closeHandle()
}

func (r *stampReader) closeHandle() error {
	if r.h == nil {
		return nil
	}
	h := r.h
	r.h = nil
	return h.Close()
}

// stampSeries returns the stamps of clock of the first of the n samples from alignment
// a whose stamps the visible pointers hold, as a series at a. Their stamps lie at or
// after from. It reads them in one read for each stored pointer. The series is empty
// when no sample has a stamp.
func stampSeries(
	e *engine,
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (telem.Series, error) {
	s := telem.Series{DataType: telem.TimestampT, Alignment: a, Clock: clock}
	edge, err := stampEdge(e, clock, a, n, from)
	if err != nil {
		return telem.Series{}, err
	}
	if edge.Pointer.Samples == 0 {
		return s, nil
	}
	s.Data = make([]byte, int(edge.Pointer.Samples)*stampSize)
	rd := e.files.reader()
	defer e.files.giveReader(rd)
	sr := openStamps(e, rd, clock, edge)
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
func stampEdge(
	e *engine,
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
