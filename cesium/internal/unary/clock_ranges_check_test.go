// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// ckRange is a committed range of a fake source: its time range, the alignment of its
// first sample, the clock that its segment names, the identity of that segment, which
// no other range of a spec has, and its bytes.
type ckRange struct {
	tr      telem.TimeRange
	align   telem.Alignment
	clock   uint32
	segment uint64
	data    []byte
}

// ckRanges implements domain.Cursor over a fixed list of ranges in time order. Like
// the domain iterator, a move that fails keeps the last range it reached.
type ckRanges struct {
	all, in []ckRange
	pos     int
	valid   bool
}

var _ domain.Cursor = (*ckRanges)(nil)

func (r *ckRanges) SetBounds(b telem.TimeRange) {
	r.in = r.in[:0]
	for _, x := range r.all {
		if x.tr.OverlapsWith(b) {
			r.in = append(r.in, x)
		}
	}
	r.pos, r.valid = 0, false
}

func (r *ckRanges) load(pos int) bool {
	r.valid = pos >= 0 && pos < len(r.in)
	if r.valid {
		r.pos = pos
	}
	return r.valid
}

func (r *ckRanges) SeekFirst(context.Context) bool { return r.load(0) }

func (r *ckRanges) SeekLast(context.Context) bool { return r.load(len(r.in) - 1) }

func (r *ckRanges) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	for i, x := range r.in {
		if x.tr.End > stamp {
			return r.load(i)
		}
	}
	return r.load(len(r.in))
}

func (r *ckRanges) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	for i, x := range slices.Backward(r.in) {
		if x.tr.Start <= stamp {
			return r.load(i)
		}
	}
	return r.load(-1)
}

func (r *ckRanges) Next() bool { return r.valid && r.load(r.pos+1) }

func (r *ckRanges) Prev() bool { return r.valid && r.load(r.pos-1) }

func (r *ckRanges) Valid() bool { return r.valid }

func (r *ckRanges) Current() bool { return r.valid }

func (r *ckRanges) TimeRange() telem.TimeRange { return r.in[r.pos].tr }

func (r *ckRanges) First() telem.TimeStamp { return r.in[r.pos].tr.Start }

func (r *ckRanges) Alignment() telem.Alignment { return r.in[r.pos].align }

func (r *ckRanges) Size() telem.Size { return telem.Size(len(r.in[r.pos].data)) }

// Samples returns 0, as the fake stores no count of samples.
func (r *ckRanges) Samples() int64 { return 0 }

// Seekable returns false, as the fake finds no sample by its position.
func (r *ckRanges) Seekable() bool { return false }

// DataType returns the empty type, so the iterator takes the type of its channel.
func (r *ckRanges) DataType() telem.DataType { return "" }

func (r *ckRanges) Clock() uint32 {
	if !r.valid {
		return 0
	}
	return r.in[r.pos].clock
}

func (r *ckRanges) Location() domain.Location {
	return domain.Location{Segment: r.in[r.pos].segment}
}

func (r *ckRanges) OpenReader(context.Context) (domain.RangeReader, error) {
	return ckReader(r.in[r.pos].data), nil
}

func (*ckRanges) Error() error { return nil }

func (*ckRanges) Close() error { return nil }

type ckReader []byte

func (b ckReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(b)) {
		return 0, io.EOF
	}
	n := copy(p, b[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (ckReader) SampleOffset(int64) (int64, error) {
	return 0, errors.New("a ckReader finds no sample by its position")
}

func (ckReader) CountWithin(int64, telem.Size) (int64, error) {
	return 0, errors.New("a ckReader finds no sample by its position")
}

func (b ckReader) Search(stamp telem.TimeStamp) (lower, upper int64, err error) {
	return domain.SearchStamps(b, b.Size(), stamp)
}

func (b ckReader) Size() telem.Size { return telem.Size(len(b)) }

func (ckReader) Close() error { return nil }

// ckSource implements domain.Source over a fixed list of ranges.
type ckSource []ckRange

func (s ckSource) OpenCursor(bounds telem.TimeRange) domain.Cursor {
	r := &ckRanges{all: s}
	r.SetBounds(bounds)
	return r
}

// ckIndexes gives the index of each clock, and fails the spec on any other clock.
type ckIndexes map[uint32]*index.Domain

func (x ckIndexes) Of(clock uint32) *index.Domain {
	GinkgoHelper()
	defer GinkgoRecover()
	idx, ok := x[clock]
	Expect(ok).To(BeTrue(), "the read asked for the index of clock %d", clock)
	return idx
}

func ckStamps(stamps ...telem.TimeStamp) []byte {
	b := make([]byte, 8*len(stamps))
	for i, s := range stamps {
		binary.LittleEndian.PutUint64(b[8*i:], uint64(s))
	}
	return b
}

func ckSpaced(first, step telem.TimeStamp, n int) []telem.TimeStamp {
	out := make([]telem.TimeStamp, n)
	for i := range out {
		out[i] = first + step*telem.TimeStamp(i)
	}
	return out
}

func ckValues(first float64, n int) []byte {
	b := make([]byte, 8*n)
	for i := range n {
		binary.LittleEndian.PutUint64(b[8*i:], math.Float64bits(first+float64(i)))
	}
	return b
}

// ckIndex returns the index of clock key over one range of stamps, in segment key.
func ckIndex(
	key uint32,
	align telem.Alignment,
	stamps []telem.TimeStamp,
) *index.Domain {
	return &index.Domain{
		DB: ckSource{{
			tr:      stamps[0].Range(stamps[len(stamps)-1] + 1),
			align:   align,
			clock:   key,
			segment: uint64(key),
			data:    ckStamps(stamps...),
		}},
		Channel: channel.Channel{
			Key:      key,
			IsIndex:  true,
			Index:    key,
			DataType: telem.TimestampT,
		},
	}
}

type ckSeries struct {
	Clock    uint32
	TR       telem.TimeRange
	Values   []float64
	Multiple uint32
}

func ckFrame(it *unary.Iterator) []ckSeries {
	var out []ckSeries
	for s := range it.Value().Series() {
		out = append(out, ckSeries{
			Clock:    s.Clock,
			TR:       s.TimeRange,
			Values:   slices.Clone(s.Unmarshal[float64]()),
			Multiple: s.Multiple(),
		})
	}
	return out
}

const (
	ckClockA    uint32 = 1
	ckClockB    uint32 = 2
	ckData      uint32 = 3
	ckEverAfter        = telem.TimeStamp(1000)
)

var _ = Describe("Ranges on two clocks", func() {
	var (
		ctx   = context.Background()
		ch    = channel.Channel{Key: ckData, Index: ckClockA, DataType: telem.Float64T}
		every = telem.TimeRange{Start: 0, End: ckEverAfter}
		idxA  *index.Domain
		idxB  *index.Domain
		src   ckSource
		open  func(cfg unary.IteratorConfig) *unary.Iterator
	)
	BeforeEach(func() {
		// Clock A times one sample each nanosecond from 10, and clock B one each two
		// nanoseconds from 20, so the index of the wrong clock gives other offsets.
		idxA = ckIndex(ckClockA, telem.NewAlignment(0, 0), ckSpaced(10, 1, 10))
		idxB = ckIndex(ckClockB, telem.NewAlignment(0, 10), ckSpaced(20, 2, 10))
		src = ckSource{
			{
				tr:      telem.TimeRange{Start: 10, End: 20},
				align:   telem.NewAlignment(0, 0),
				clock:   ckClockA,
				segment: 3,
				data:    ckValues(0, 10),
			},
			{
				tr:      telem.TimeRange{Start: 20, End: 39},
				align:   telem.NewAlignment(0, 10),
				clock:   ckClockB,
				segment: 4,
				data:    ckValues(100, 10),
			},
		}
		open = func(cfg unary.IteratorConfig) *unary.Iterator {
			GinkgoHelper()
			cfg.Bounds = every
			if cfg.Index == nil {
				cfg.Index = ckIndexes{ckClockA: idxA, ckClockB: idxB}
			}
			it := MustSucceed(unary.NewReads(alamos.Instrumentation{}, ch).OpenIterator(
				src,
				idxA,
				cfg,
			))
			DeferCleanup(func() { Expect(it.Close()).To(Succeed()) })
			return it
		}
	})

	DescribeTable("Should keep the view in the bounds on the move after a seek, also "+
		"after a seek that fails",
		func(
			seek func(*unary.Iterator, context.Context, telem.TimeStamp) bool,
			ts telem.TimeStamp,
			found bool,
			move func(*unary.Iterator, context.Context, telem.TimeSpan) bool,
			view telem.TimeRange,
			values []float64,
		) {
			it := open(unary.IteratorConfig{})
			it.SetBounds(telem.TimeRange{Start: 12, End: 17})
			Expect(it.SeekFirst(ctx)).To(BeTrue())
			Expect(seek(it, ctx, ts)).To(Equal(found))
			move(it, ctx, 2*telem.Nanosecond)
			Expect(it.Error()).To(Succeed())
			Expect(it.View()).To(Equal(view))
			var read []float64
			for _, s := range ckFrame(it) {
				read = append(read, s.Values...)
			}
			Expect(read).To(Equal(values))
		},
		Entry(
			"SeekGE before the bounds, then Next",
			(*unary.Iterator).SeekGE,
			telem.TimeStamp(5),
			true,
			(*unary.Iterator).Next,
			telem.TimeRange{Start: 12, End: 14},
			[]float64{2, 3},
		),
		Entry(
			"SeekLE after the bounds, then Prev",
			(*unary.Iterator).SeekLE,
			telem.TimeStamp(30),
			true,
			(*unary.Iterator).Prev,
			telem.TimeRange{Start: 15, End: 17},
			[]float64{5, 6},
		),
		Entry(
			"SeekGE after the bounds, then Next",
			(*unary.Iterator).SeekGE,
			telem.TimeStamp(30),
			false,
			(*unary.Iterator).Next,
			telem.TimeRange{Start: 17, End: 17},
			nil,
		),
		Entry(
			"SeekLE before the bounds, then Prev",
			(*unary.Iterator).SeekLE,
			telem.TimeStamp(5),
			false,
			(*unary.Iterator).Prev,
			telem.TimeRange{Start: 12, End: 12},
			nil,
		),
	)

	Describe("Spans", func() {
		It(
			"Should read each range through the index of its own clock, forward",
			func() {
				it := open(unary.IteratorConfig{})
				Expect(it.SeekFirst(ctx)).To(BeTrue())
				Expect(it.Next(ctx, 15*telem.Nanosecond)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{
					{
						Clock:    ckClockA,
						TR:       telem.TimeRange{Start: 10, End: 20},
						Values:   []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
						Multiple: 1,
					},
					{
						Clock:    ckClockB,
						TR:       telem.TimeRange{Start: 20, End: 25},
						Values:   []float64{100, 101, 102},
						Multiple: 1,
					},
				}))
				Expect(it.Next(ctx, 10*telem.Nanosecond)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{{
					Clock:    ckClockB,
					TR:       telem.TimeRange{Start: 25, End: 35},
					Values:   []float64{103, 104, 105, 106, 107},
					Multiple: 1,
				}}))
				Expect(it.Error()).To(Succeed())
			},
		)

		It(
			"Should read each range through the index of its own clock, backward",
			func() {
				it := open(unary.IteratorConfig{})
				Expect(it.SeekLast(ctx)).To(BeTrue())
				Expect(it.Prev(ctx, 9*telem.Nanosecond)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{{
					Clock:    ckClockB,
					TR:       telem.TimeRange{Start: 30, End: 39},
					Values:   []float64{105, 106, 107, 108, 109},
					Multiple: 1,
				}}))
				Expect(it.Prev(ctx, 15*telem.Nanosecond)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{
					{
						Clock:    ckClockA,
						TR:       telem.TimeRange{Start: 15, End: 20},
						Values:   []float64{5, 6, 7, 8, 9},
						Multiple: 1,
					},
					{
						Clock:    ckClockB,
						TR:       telem.TimeRange{Start: 20, End: 30},
						Values:   []float64{100, 101, 102, 103, 104},
						Multiple: 1,
					},
				}))
				Expect(it.Error()).To(Succeed())
			},
		)

		It("Should seek into the range of the second clock", func() {
			it := open(unary.IteratorConfig{})
			Expect(it.SeekGE(ctx, 23)).To(BeTrue())
			Expect(it.Next(ctx, 6*telem.Nanosecond)).To(BeTrue())
			Expect(ckFrame(it)).To(Equal([]ckSeries{{
				Clock:    ckClockB,
				TR:       telem.TimeRange{Start: 23, End: 29},
				Values:   []float64{102, 103, 104},
				Multiple: 1,
			}}))
			Expect(it.SeekLE(ctx, 27)).To(BeTrue())
			Expect(it.Prev(ctx, 4*telem.Nanosecond)).To(BeTrue())
			Expect(ckFrame(it)).To(Equal([]ckSeries{{
				Clock:    ckClockB,
				TR:       telem.TimeRange{Start: 23, End: 27},
				Values:   []float64{102, 103},
				Multiple: 1,
			}}))
		})

		It("Should read the whole bounds in one chunk with a series per clock", func() {
			it := open(unary.IteratorConfig{})
			Expect(it.SeekFirst(ctx)).To(BeTrue())
			Expect(it.Next(ctx, unary.AutoSpan)).To(BeTrue())
			Expect(ckFrame(it)).To(Equal([]ckSeries{
				{
					Clock:    ckClockA,
					TR:       telem.TimeRange{Start: 10, End: 20},
					Values:   []float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
					Multiple: 1,
				},
				{
					Clock: ckClockB,
					TR:    telem.TimeRange{Start: 20, End: 39},
					Values: []float64{
						100,
						101,
						102,
						103,
						104,
						105,
						106,
						107,
						108,
						109,
					},
					Multiple: 1,
				},
			}))
		})

		It(
			"Should read two ranges of one clock through its index in one chunk",
			func() {
				for i := range src {
					src[i].clock = ckClockA
					src[i].tr = telem.TimeRange{
						Start: 10 + telem.TimeStamp(5*i),
						End:   15 + telem.TimeStamp(5*i),
					}
					src[i].data = ckValues(float64(100*i), 5)
					src[i].align = telem.NewAlignment(0, uint32(5*i))
				}
				it := open(unary.IteratorConfig{Index: ckIndexes{ckClockA: idxA}})
				Expect(it.SeekFirst(ctx)).To(BeTrue())
				Expect(it.Next(ctx, 7*telem.Nanosecond)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{
					{
						Clock:    ckClockA,
						TR:       telem.TimeRange{Start: 10, End: 15},
						Values:   []float64{0, 1, 2, 3, 4},
						Multiple: 1,
					},
					{
						Clock:    ckClockA,
						TR:       telem.TimeRange{Start: 15, End: 17},
						Values:   []float64{100, 101},
						Multiple: 1,
					},
				}))
			},
		)
	})

	Describe("Reduced reads", func() {
		limit := func() unary.IteratorConfig {
			return unary.IteratorConfig{Reduction: telem.Reduction{
				Variant: telem.LimitReduction{
					Aggregation: telem.AggregationAverage,
					PointLimit:  3,
				},
			}}
		}

		// move seeks to the first sample when forward, or the last when backward, and
		// returns the call that moves the iterator in that direction.
		move := func(
			it *unary.Iterator,
			forward bool,
		) func(context.Context, telem.TimeSpan) bool {
			GinkgoHelper()
			if forward {
				Expect(it.SeekFirst(ctx)).To(BeTrue())
				return it.Next
			}
			Expect(it.SeekLast(ctx)).To(BeTrue())
			return it.Prev
		}

		DescribeTable(
			"Should not merge the cut group of one clock into the group of the other "+
				"clock",
			func(forward bool) {
				it := open(limit())
				Expect(move(it, forward)(ctx, unary.AutoSpan)).To(BeTrue())
				Expect(ckFrame(it)).To(Equal([]ckSeries{
					{
						Clock:    ckClockA,
						TR:       telem.TimeRange{Start: 10, End: 20},
						Values:   []float64{1.5, 5.5, 8.5},
						Multiple: 4,
					},
					{
						Clock:    ckClockB,
						TR:       telem.TimeRange{Start: 20, End: 39},
						Values:   []float64{100.5, 103.5, 107.5},
						Multiple: 4,
					},
				}))
			},
			Entry("when the read moves forward", true),
			Entry("when the read moves backward", false),
		)

		DescribeTable(
			"Should end a full chunk at the clock change",
			func(forward bool) {
				cfg := limit()
				cfg.AutoChunkSize = 3
				it := open(cfg)
				next := move(it, forward)
				chunks := []ckSeries{
					{Clock: ckClockA, Values: []float64{1.5, 5.5, 8.5}},
					{Clock: ckClockB, Values: []float64{100.5, 103.5, 107.5}},
				}
				if !forward {
					slices.Reverse(chunks)
				}
				for _, want := range chunks {
					Expect(next(ctx, unary.AutoSpan)).To(BeTrue())
					got := ckFrame(it)
					Expect(got).To(HaveLen(1))
					Expect(got[0].Clock).To(Equal(want.Clock))
					Expect(got[0].Values).To(Equal(want.Values))
				}
			},
			Entry("when the read moves forward", true),
			Entry("when the read moves backward", false),
		)

		It(
			"Should size the groups of each clock from its own index over the bounds",
			func() {
				idxB = ckIndex(ckClockB, telem.NewAlignment(0, 10), ckSpaced(20, 1, 20))
				src[1].tr = telem.TimeRange{Start: 20, End: 40}
				src[1].data = ckValues(100, 20)
				it := open(limit())
				Expect(it.SeekFirst(ctx)).To(BeTrue())
				Expect(it.Next(ctx, unary.AutoSpan)).To(BeTrue())
				multiples := func() []uint32 {
					frame := ckFrame(it)
					out := make([]uint32, 0, len(frame))
					for _, s := range frame {
						out = append(out, s.Multiple)
					}
					return out
				}
				Expect(multiples()).To(Equal([]uint32{4, 7}))
				it.SetBounds(telem.TimeRange{Start: 15, End: ckEverAfter})
				Expect(it.SeekFirst(ctx)).To(BeTrue())
				Expect(it.Next(ctx, unary.AutoSpan)).To(BeTrue())
				Expect(multiples()).To(Equal([]uint32{2, 7}))
			},
		)
	})

	Describe("EndAfter", func() {
		It("Should count the next samples on the index of the current range", func() {
			it := open(unary.IteratorConfig{})
			Expect(it.SeekFirst(ctx)).To(BeTrue())
			Expect(it.Next(ctx, 15*telem.Nanosecond)).To(BeTrue())
			Expect(it.EndAfter(ctx, 3)).To(Equal(telem.TimeStamp(32)))
		})
	})
})
