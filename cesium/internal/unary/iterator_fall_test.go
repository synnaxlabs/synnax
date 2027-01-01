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
	"fmt"
	"slices"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// fall is a clock whose stamps fall, and an int64 channel on it whose sample i is i+1.
type fall struct {
	// stamps are the seconds of the stamps of the clock, in one range.
	stamps []telem.TimeStamp
	// ranges bound the samples of each range of the channel, from the first number up
	// to the second.
	ranges [][2]int
}

// open opens an iterator of cfg over the clock of f, or over its channel, stored as a
// conversion of an old database stores them. A range starts at its first stamp, or past
// the last stamp of the range before it when that is later.
func (f fall) open(onClock bool, cfg unary.IteratorConfig) *unary.Iterator {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, len(f.stamps))
	for i, s := range f.stamps {
		stamps[i] = s * telem.SecondTS
	}
	clock := newClock(1)
	clock.write(stamps, telem.NewSeries(stamps))
	if onClock {
		return MustSucceed(clock.OpenIterator(cfg))
	}
	data := newData(2, telem.Int64T, clock)
	start := stamps[0]
	for _, r := range f.ranges {
		data.writeFrom(start, stamps[r[0]:r[1]], counted(int64(r[0])+1, r[1]-r[0]))
		start = stamps[r[1]-1] + 1
	}
	return MustSucceed(data.OpenIterator(cfg))
}

// fallRead is a read of a fall.
type fallRead struct {
	bounds telem.TimeRange
	// span is the span of each Next or Prev. With unary.AutoSpan, the read goes in
	// chunks of chunk samples, or points under a limit, to its end. With a fixed span,
	// the read goes until its view reaches its bounds, which must be finite.
	span  telem.TimeSpan
	chunk int64
	// limit is the point limit of a read that decimates, or zero for no limit.
	limit uint32
}

// String names r in the description of an entry.
func (r fallRead) String() string {
	s := "chunks of " + strconv.FormatInt(r.chunk, 10)
	if r.span != unary.AutoSpan {
		s = "spans of " + r.span.String()
	}
	if r.bounds != telem.TimeRangeMax {
		s += " in " + r.bounds.String()
	}
	if r.limit > 0 {
		s += fmt.Sprintf(", limit %d", r.limit)
	}
	return s
}

// config returns the configuration of an iterator that reads r. A zero chunk takes the
// chunk size of a whole read.
func (r fallRead) config(chunk int64) unary.IteratorConfig {
	cfg := unary.IteratorConfig{Bounds: r.bounds, AutoChunkSize: chunk}
	if r.limit > 0 {
		cfg.Reduction.Variant = telem.LimitReduction{
			Aggregation: telem.AggregationDecimate,
			PointLimit:  r.limit,
		}
	}
	return cfg
}

// read reads it as r, forward or backward, and returns the values it gave, with stamps
// in seconds, and the error that stopped it.
func (r fallRead) read(
	ctx SpecContext,
	it *unary.Iterator,
	forward bool,
) ([]int64, error) {
	GinkgoHelper()
	var values []int64
	seek, move := it.SeekFirst, it.Next
	more := func() bool { return it.View().End < it.Bounds().End }
	if !forward {
		seek, move = it.SeekLast, it.Prev
		more = func() bool { return it.View().Start > it.Bounds().Start }
	}
	add := func() {
		for s := range it.Value().Series() {
			for i := range int(s.Len()) {
				if s.DataType == telem.TimestampT {
					v := s.ValueAt[telem.TimeStamp](i) / telem.SecondTS
					values = append(values, int64(v))
				} else {
					values = append(values, s.ValueAt[int64](i))
				}
			}
		}
	}
	if !seek(ctx) {
		return values, it.Close()
	}
	if r.span == unary.AutoSpan {
		for move(ctx, unary.AutoSpan) {
			add()
		}
		return values, it.Close()
	}
	for more() && it.Error() == nil {
		move(ctx, r.span)
		add()
	}
	return values, it.Close()
}

// beOnce matches values that hold no value twice.
func beOnce() OmegaMatcher {
	return WithTransform(
		func(values []int64) int { return len(values) - len(set.New(values...)) },
		BeZero(),
	)
}

var _ = Describe("Chunked reads of a clock whose stamps fall", func() {
	var (
		falls = map[string]fall{
			// A forward read of the clock in chunks of 1 hung on its second chunk.
			"hang": {
				stamps: []telem.TimeStamp{1, 3, 2, 4},
				ranges: [][2]int{{0, 3}, {3, 4}},
			},
			// A forward read of the clock in chunks asked for a slice of negative
			// length.
			"slice": {
				stamps: []telem.TimeStamp{2, 4, 6, 8, 10, 12, 5, 16},
				ranges: [][2]int{{0, 2}, {2, 7}, {7, 8}},
			},
			// A backward read in chunks of 2 gave samples again and again, and a
			// forward read stopped after its first sample.
			"smallest": {stamps: []telem.TimeStamp{1, 3, 2}, ranges: [][2]int{{0, 3}}},
			// A backward read in chunks of 1 with groups of 3 hung on its second chunk.
			"group": {
				stamps: []telem.TimeStamp{1, 2, 3, 10, 4, 11, 12, 13, 14},
				ranges: [][2]int{{0, 9}},
			},
		}
		// cuts are bounds that end or start inside the domain of each fall.
		cuts = map[string][]telem.TimeRange{
			"hang": {
				(0 * telem.SecondTS).Range(3500 * telem.MillisecondTS),
				(1500 * telem.MillisecondTS).Range(5 * telem.SecondTS),
			},
			"slice": {
				(0 * telem.SecondTS).Range(9 * telem.SecondTS),
				(3 * telem.SecondTS).Range(13 * telem.SecondTS),
			},
			"smallest": {
				(0 * telem.SecondTS).Range(2500 * telem.MillisecondTS),
				(1500 * telem.MillisecondTS).Range(4 * telem.SecondTS),
			},
			"group": {
				(0 * telem.SecondTS).Range(11500 * telem.MillisecondTS),
				(2500 * telem.MillisecondTS).Range(15 * telem.SecondTS),
			},
		}
		entries []TableEntry
	)
	for _, name := range []string{"hang", "slice", "smallest", "group"} {
		var reads []fallRead
		for chunk := int64(1); chunk <= 3; chunk++ {
			reads = append(reads, fallRead{
				bounds: telem.TimeRangeMax,
				span:   unary.AutoSpan,
				chunk:  chunk,
			})
		}
		for _, cut := range cuts[name] {
			for chunk := int64(1); chunk <= 2; chunk++ {
				reads = append(reads, fallRead{
					bounds: cut,
					span:   unary.AutoSpan,
					chunk:  chunk,
				})
			}
			for _, span := range []telem.TimeSpan{telem.Second, 2 * telem.Second} {
				reads = append(reads, fallRead{bounds: cut, span: span})
			}
		}
		limited := append([]telem.TimeRange{telem.TimeRangeMax}, cuts[name]...)
		for _, bounds := range limited {
			for _, limit := range []uint32{2, 3} {
				for chunk := int64(1); chunk <= 2; chunk++ {
					reads = append(reads, fallRead{
						bounds: bounds,
						span:   unary.AutoSpan,
						chunk:  chunk,
						limit:  limit,
					})
				}
			}
		}
		entries = slices.Grow(entries, 2*2*len(reads))
		for _, onClock := range []bool{true, false} {
			for _, forward := range []bool{true, false} {
				for _, r := range reads {
					entries = append(entries, Entry(
						fmt.Sprintf(
							"%s, clock %t, forward %t, %s", name, onClock, forward, r,
						),
						falls[name], onClock, forward, r,
						SpecTimeout(10*time.Second),
					))
				}
			}
		}
	}
	DescribeTable(
		"Should end, and give each sample of a whole read once or fail",
		func(
			ctx SpecContext,
			f fall,
			onClock bool,
			forward bool,
			r fallRead,
		) {
			whole := MustSucceed(fallRead{
				bounds: r.bounds,
				span:   unary.AutoSpan,
				limit:  r.limit,
			}.read(ctx, f.open(onClock, r.config(0)), true))
			values, err := r.read(ctx, f.open(onClock, r.config(r.chunk)), forward)
			Expect(values).To(beOnce())
			if err != nil {
				Expect(err).To(MatchError(index.ErrDiscontinuous))
			} else {
				Expect(values).To(ConsistOf(whole))
			}
		},
		entries,
	)

	// The search for 3 s falls on the sample at 4 s, past the first range, though the
	// range ends after 3 s.
	It("Should seek past a range that ends after the bounds start and gives no sample",
		func(ctx SpecContext) {
			it := fall{
				stamps: []telem.TimeStamp{1, 3, 2, 4},
				ranges: [][2]int{{0, 2}, {2, 4}},
			}.open(false, unary.IteratorConfig{
				Bounds: (3 * telem.SecondTS).Range(5 * telem.SecondTS),
			})
			Expect(it.SeekFirst(ctx)).To(BeTrue())
			Expect(it.SeekGE(ctx, 3*telem.SecondTS)).To(BeTrue())
			Expect(it.Next(ctx, unary.AutoSpan)).To(BeTrue())
			Expect(it.Value().Get(2).Series[0].Data).To(
				Equal(telem.NewSeriesV[int64](4).Data),
			)
			Expect(it.Close()).To(Succeed())
		},
	)
})

var _ = Describe("Chunked reads of a clock that fails", func() {
	DescribeTable("Should stop each read with the fault of the clock",
		func(ctx SpecContext, forward bool) {
			r := fallRead{bounds: telem.TimeRangeMax, span: unary.AutoSpan, limit: 4}
			stamps := seconds(telem.SecondTS, 16)
			failed := 0
			for fault := 1; ; fault++ {
				clock := newClock(1)
				clock.write(stamps, telem.NewSeries(stamps))
				data := newData(2, telem.Int64T, clock)
				data.write(stamps, counted(1, len(stamps)))
				clock.src.FailRead = fault
				it := MustSucceed(data.OpenIterator(r.config(2)))
				values, err := r.read(ctx, it, forward)
				Expect(values).To(beOnce())
				if clock.src.Reads < fault {
					Expect(err).ToNot(HaveOccurred())
					break
				}
				Expect(err).To(MatchError(fstestutil.ErrFault))
				failed++
			}
			Expect(failed).To(BeNumerically(">", 0))
		},
		Entry("forward", true),
		Entry("backward", false),
	)
})
