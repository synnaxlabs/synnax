// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"encoding/binary"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// stampSpan is the run of stamps of a StampReader that one pointer of the clock holds:
// those of samples lo to below hi of the reader. The pointer starts at stream offset
// off of seg, and its first sample has index start in the domain.
type stampSpan struct {
	seg    state.Segment
	lo, hi int
	off    int64
	start  uint32
}

// StampReader reads the stamps of samples of a clock for a search by time, through rd.
type StampReader struct {
	e     *store.Engine
	rd    *segment.Reader
	clock channel.Key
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

// OpenStamps returns the reader of the stamps of the samples of the pointer of edge,
// which the pointers in edge.Stamps of clock hold, through rd. The caller closes it.
func OpenStamps(
	e *store.Engine,
	rd *segment.Reader,
	clock channel.Key,
	edge *state.Edge,
) *StampReader {
	p := edge.Pointer
	r := &StampReader{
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

// Search returns k, the index of the first stamp at or after at, by a binary search
// that reads one stamp at each step. It also returns the stamp at k-1 when left is
// true, and the stamp at k otherwise, or zero when that index holds no stamp.
func (r *StampReader) Search(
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
		stamp, err = r.At(i)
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
	stamp, err := r.At(i)
	if err != nil {
		return 0, 0, err
	}
	return k, stamp, nil
}

// At returns the stamp of sample i.
func (r *StampReader) At(i int) (telem.TimeStamp, error) {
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
func (r *StampReader) read(dst []byte) error {
	for _, sp := range r.spans {
		rd, err := r.open(sp)
		if err != nil {
			return err
		}
		to := dst[sp.lo*segment.StampSize : sp.hi*segment.StampSize]
		i := int(r.from + uint32(sp.lo) - sp.start)
		if err = r.com.Stamps(rd, r.h, to, sp.off, i); err != nil {
			return err
		}
	}
	return nil
}

// open makes r hold the handle of the segment of sp, and returns the reader that
// decodes it.
func (r *StampReader) open(sp stampSpan) (*segment.Reader, error) {
	if r.h == nil || r.hSeg != sp.seg.ID {
		if err := r.closeHandle(); err != nil {
			return nil, err
		}
		com, err := r.e.Files.ReadCommitted(r.clock, sp.seg)
		if err != nil {
			return nil, err
		}
		r.h = r.e.Files.Open(r.clock, sp.seg)
		r.hSeg, r.com = sp.seg.ID, com
	}
	rd := r.rd
	if rd == nil && sp.seg.Version == segment.ProgressionVersion {
		if r.own == nil {
			r.own = r.e.Files.Decoder()
		}
		rd = r.own
	}
	return rd, nil
}

// Close closes the handle of the segment that r reads, and gives back the reader that r
// took to decode a version 2 segment.
func (r *StampReader) Close() error {
	r.e.Files.GiveReader(r.own)
	r.own = nil
	return r.closeHandle()
}

func (r *StampReader) closeHandle() error {
	if r.h == nil {
		return nil
	}
	h := r.h
	r.h = nil
	return h.Close()
}

// StampSeries returns the stamps of clock of the first of the n samples from alignment
// a whose stamps the visible pointers hold, as a series at a. Their stamps lie at or
// after from. It reads them in one read for each stored pointer. The series is empty
// when no sample has a stamp.
func StampSeries(
	e *store.Engine,
	clock channel.Key,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (telem.Series, error) {
	s := telem.Series{DataType: telem.TimestampT, Alignment: a, Clock: clock}
	edge, err := StampEdge(e, clock, a, n, from)
	if err != nil {
		return telem.Series{}, err
	}
	if edge.Pointer.Samples == 0 {
		return s, nil
	}
	s.Data = make([]byte, int(edge.Pointer.Samples)*segment.StampSize)
	rd := e.Files.Reader()
	defer e.Files.GiveReader(rd)
	sr := OpenStamps(e, rd, clock, edge)
	if err = errors.Join(sr.read(s.Data), sr.Close()); err != nil {
		return telem.Series{}, err
	}
	first := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data))
	last := telem.TimeStamp(
		binary.LittleEndian.Uint64(s.Data[len(s.Data)-segment.StampSize:]),
	)
	s.TimeRange = telem.TimeRange{Start: first, End: last + 1}
	return s, nil
}

// StampEdge returns the edge of the stamped prefix of the n samples from alignment a:
// its pointer holds the k samples whose stamps of clock the visible pointers hold, and
// its stamps those pointers. Their stamps lie at or after from.
func StampEdge(
	e *store.Engine,
	clock channel.Key,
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
		ref, ok, err := e.NextPointer(clock, from)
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
		if !p.Holds(need) {
			break
		}
		edge.Stamps = append(edge.Stamps, ref)
		need = p.Alignment.AddSamples(p.Samples)
	}
	edge.Pointer.Samples = min(need.SampleIndex(), end.SampleIndex()) - a.SampleIndex()
	return edge, nil
}
