// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Spans of an iterator", func() {
	const (
		index cesium.ChannelKey = 961
		data  cesium.ChannelKey = 962
		s                       = telem.SecondTS
		ms                      = telem.MillisecondTS
		ten                     = 10 * telem.Second
	)
	// piece is one series of a read: its values, and its time range.
	type piece struct {
		values []int64
		tr     telem.TimeRange
	}
	// step is one call on an iterator, and the values it gives. A call that gives no
	// values returns false.
	type step struct {
		call func(context.Context, *cesium.Iterator) bool
		want []int64
	}
	next := func(span telem.TimeSpan, want ...int64) step {
		return step{want: want, call: func(
			ctx context.Context, i *cesium.Iterator,
		) bool {
			return i.Next(ctx, span)
		}}
	}
	prev := func(span telem.TimeSpan, want ...int64) step {
		return step{want: want, call: func(
			ctx context.Context, i *cesium.Iterator,
		) bool {
			return i.Prev(ctx, span)
		}}
	}
	setBounds := func(bounds telem.TimeRange) step {
		return step{call: func(_ context.Context, i *cesium.Iterator) bool {
			i.SetBounds(bounds)
			return i.Valid()
		}}
	}

	// play plays steps on i, and checks the values of data and, when stamped is true,
	// their stamps.
	play := func(
		ctx context.Context,
		i *cesium.Iterator,
		stamped bool,
		steps ...step,
	) {
		GinkgoHelper()
		for n, st := range steps {
			Expect(st.call(ctx, i)).To(Equal(len(st.want) > 0), "step %d", n)
			fr := i.Value()
			Expect(int64s(fr, data)).To(HaveExactElements(st.want), "step %d", n)
			if stamped {
				Expect(wholeSeconds(fr, index)).To(
					HaveExactElements(st.want), "step %d", n,
				)
			}
		}
		Expect(i.Error()).To(Succeed())
	}

	var turns []TableEntry
	// add adds an entry for each form of the read. The limit is above the number of
	// samples, so each point is one sample.
	add := func(
		name, disk string,
		bounds telem.TimeRange,
		seek func(*cesium.Iterator, context.Context) bool,
		steps ...step,
	) {
		for _, limited := range []bool{false, true} {
			for _, timed := range []bool{false, true} {
				turns = append(turns, Entry(
					fmt.Sprintf("%s, limited %t, timed %t", name, limited, timed),
					FileSystems[disk], limited, timed, bounds, seek, steps,
				))
			}
		}
	}
	for _, end := range []telem.TimeStamp{22*s + 1, 40 * s} {
		add(fmt.Sprintf("Prev after the last segment, bounds to %v", end), "memFS",
			(10 * s).Range(end), (*cesium.Iterator).SeekFirst,
			next(ten, 10, 11, 12), next(ten, 20, 21, 22), prev(ten, 10, 11, 12))
	}
	for _, start := range []telem.TimeStamp{0, 10 * s} {
		add(fmt.Sprintf("Next after the first segment, bounds from %v", start), "memFS",
			start.Range(40*s), (*cesium.Iterator).SeekLast,
			prev(ten, 20, 21, 22), prev(ten, 10, 11, 12), next(ten, 20, 21, 22))
	}
	add("Prev after a Next past the last segment, on disk", "osFS",
		(10 * s).Range(40*s), (*cesium.Iterator).SeekFirst,
		next(ten, 10, 11, 12), next(ten, 20, 21, 22), next(ten),
		prev(ten, 20, 21, 22), prev(ten, 10, 11, 12))
	add("Prev after a Next past the last segment, in automatic spans", "memFS",
		(10 * s).Range(40*s), (*cesium.Iterator).SeekFirst,
		next(cesium.AutoSpan, 10, 11, 12), next(cesium.AutoSpan, 20, 21, 22),
		next(cesium.AutoSpan),
		prev(cesium.AutoSpan, 20, 21, 22), prev(cesium.AutoSpan, 10, 11, 12))
	add("Next after a Prev past the first segment, in automatic spans", "memFS",
		(10 * s).Range(40*s), (*cesium.Iterator).SeekLast,
		prev(cesium.AutoSpan, 20, 21, 22), prev(cesium.AutoSpan, 10, 11, 12),
		prev(cesium.AutoSpan),
		next(cesium.AutoSpan, 10, 11, 12), next(cesium.AutoSpan, 20, 21, 22))
	for _, span := range []telem.TimeSpan{ten, cesium.AutoSpan} {
		add(fmt.Sprintf("Prev after SetBounds with no seek, span %v", span), "memFS",
			(10 * s).Range(40*s), (*cesium.Iterator).SeekFirst,
			next(ten, 10, 11, 12), setBounds((10 * s).Range(23*s)),
			prev(span, 20, 21, 22), prev(span, 10, 11, 12))
	}

	DescribeTable("Should turn at an end of the data", func(
		ctx SpecContext,
		openFS func() fs.FS,
		limited, timed bool,
		bounds telem.TimeRange,
		seek func(*cesium.Iterator, context.Context) bool,
		steps []step,
	) {
		db := mustOpenDBOnFS(ctx, openFS())
		store(ctx, db, index, 10, 12, data)
		store(ctx, db, index, 20, 22, data)
		cfg := cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{data},
			Bounds:        bounds,
			AutoChunkSize: 3,
		}
		if limited {
			cfg.Reduction = limitTo(100, telem.AggregationAverage)
		}
		if timed {
			cfg.Timed = cfg.Channels
		}
		i := MustOpen(db.OpenIterator(cfg))
		Expect(seek(i, ctx)).To(BeTrue())
		play(ctx, i, timed, steps...)
	}, turns)

	DescribeTable("Should turn on a channel that ends before another one",
		func(
			ctx SpecContext,
			openFS func() fs.FS,
			reduction telem.Reduction,
		) {
			const longIndex, long cesium.ChannelKey = 963, 964
			db := mustOpenDBOnFS(ctx, openFS())
			store(ctx, db, index, 10, 12, data)
			store(ctx, db, index, 20, 22, data)
			store(ctx, db, longIndex, 10, 10, long)
			store(ctx, db, longIndex, 30, 32, long)
			i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{data, long},
				Bounds:    (10 * s).Range(40 * s),
				Reduction: reduction,
			}))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			for n, st := range []struct {
				step
				long []int64
			}{
				{next(ten, 10, 11, 12), []int64{10}},
				{next(ten, 20, 21, 22), nil},
				{next(ten), []int64{30, 31, 32}},
				{prev(ten, 20, 21, 22), nil},
				{prev(ten, 10, 11, 12), []int64{10}},
			} {
				Expect(st.call(ctx, i)).To(BeTrue(), "step %d", n)
				fr := i.Value()
				Expect(int64s(fr, data)).To(HaveExactElements(st.want), "step %d", n)
				Expect(int64s(fr, long)).To(HaveExactElements(st.long), "step %d", n)
			}
			Expect(i.Error()).To(Succeed())
		},
		Entry("with no reduction, on disk", FileSystems["osFS"], telem.Reduction{}),
		Entry("under a limit", FileSystems["memFS"],
			limitTo(100, telem.AggregationAverage)),
	)

	// move is a step on an iterator of two data channels, and the series that it gives.
	type move struct {
		step
		data, other []piece
	}
	DescribeTable("Should give each channel its own series and time ranges", func(
		ctx SpecContext,
		bounds telem.TimeRange,
		seek func(*cesium.Iterator, context.Context) bool,
		moves []move,
	) {
		const otherIndex, other cesium.ChannelKey = 963, 964
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		store(ctx, db, index, 10, 14, data)
		storeAt(ctx, db, index, []int64{20, 21, 24, 26, 29}, data)
		store(ctx, db, otherIndex, 12, 16, other)
		store(ctx, db, otherIndex, 21, 22, other)
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{index, data, other},
			Bounds:        bounds,
			AutoChunkSize: 4,
		}))
		Expect(seek(i, ctx)).To(BeTrue())
		read := func(key, clock cesium.ChannelKey) []piece {
			GinkgoHelper()
			all := i.Value().Get(key).Series
			if len(all) == 0 {
				return nil
			}
			out := make([]piece, 0, len(all))
			for _, series := range all {
				Expect(series.Clock).To(Equal(clock))
				out = append(out, piece{series.Unmarshal[int64](), series.TimeRange})
			}
			return out
		}
		for n, m := range moves {
			Expect(m.call(ctx, i)).To(Equal(len(m.data)+len(m.other) > 0), "move %d", n)
			Expect(read(data, index)).To(Equal(m.data), "move %d", n)
			Expect(read(other, otherIndex)).To(Equal(m.other), "move %d", n)
			Expect(wholeSeconds(i.Value(), index)).
				To(HaveExactElements(int64s(i.Value(), data)), "move %d", n)
			for _, series := range i.Value().Get(index).Series {
				Expect(series.Clock).To(Equal(index))
			}
		}
		Expect(i.Error()).To(Succeed())
	},
		Entry("forward with no bounds", telem.TimeRangeMax,
			(*cesium.Iterator).SeekFirst,
			[]move{
				{
					next(3500 * telem.Millisecond),
					[]piece{{[]int64{10, 11, 12, 13}, (10 * s).Range(13500 * ms)}},
					[]piece{{[]int64{12, 13, 14, 15}, (12 * s).Range(15500 * ms)}},
				},
				{
					next(20 * telem.Second),
					[]piece{
						{[]int64{14}, (13500 * ms).Range(14*s + 1)},
						{[]int64{20, 21, 24, 26, 29}, (20 * s).Range(29*s + 1)},
					},
					[]piece{
						{[]int64{16}, (15500 * ms).Range(16*s + 1)},
						{[]int64{21, 22}, (21 * s).Range(22*s + 1)},
					},
				},
				{next(telem.Second), nil, nil},
			}),
		Entry("forward and back in bounds", (11*s).Range(23*s),
			(*cesium.Iterator).SeekFirst,
			[]move{
				{
					next(3 * telem.Second),
					[]piece{{[]int64{11, 12, 13}, (11 * s).Range(14 * s)}},
					[]piece{{[]int64{12, 13, 14}, (12 * s).Range(15 * s)}},
				},
				{
					next(20 * telem.Second),
					[]piece{
						{[]int64{14}, (14 * s).Range(14*s + 1)},
						{[]int64{20, 21}, (20 * s).Range(23 * s)},
					},
					[]piece{
						{[]int64{15, 16}, (15 * s).Range(16*s + 1)},
						{[]int64{21, 22}, (21 * s).Range(22*s + 1)},
					},
				},
				{next(telem.Second), nil, nil},
				{
					prev(20 * telem.Second),
					[]piece{
						{[]int64{11, 12, 13, 14}, (11 * s).Range(14*s + 1)},
						{[]int64{20, 21}, (20 * s).Range(23 * s)},
					},
					[]piece{
						{[]int64{12, 13, 14, 15, 16}, (12 * s).Range(16*s + 1)},
						{[]int64{21, 22}, (21 * s).Range(22*s + 1)},
					},
				},
			}),
		Entry("back from the last sample", telem.TimeRangeMax,
			(*cesium.Iterator).SeekLast,
			// Each channel starts at its own last sample.
			[]move{
				{
					prev(3500 * telem.Millisecond),
					[]piece{{[]int64{26, 29}, (25500*ms + 1).Range(29*s + 1)}},
					[]piece{{[]int64{21, 22}, (21 * s).Range(22*s + 1)}},
				},
				{
					prev(5 * telem.Second),
					[]piece{{[]int64{21, 24}, (20500*ms + 1).Range(25500*ms + 1)}},
					[]piece{{[]int64{14, 15, 16}, (13500*ms + 1).Range(16*s + 1)}},
				},
			}),
		Entry("forward in automatic spans", telem.TimeRangeMax,
			(*cesium.Iterator).SeekFirst,
			[]move{
				{
					next(cesium.AutoSpan),
					[]piece{{[]int64{10, 11, 12, 13}, (10 * s).Range(14 * s)}},
					[]piece{{[]int64{12, 13, 14, 15}, (12 * s).Range(16 * s)}},
				},
				{
					next(cesium.AutoSpan),
					[]piece{
						{[]int64{14}, (14 * s).Range(14*s + 1)},
						{[]int64{20, 21, 24}, (20 * s).Range(26 * s)},
					},
					[]piece{
						{[]int64{16}, (16 * s).Range(16*s + 1)},
						{[]int64{21, 22}, (21 * s).Range(22*s + 1)},
					},
				},
				{
					next(cesium.AutoSpan),
					[]piece{{[]int64{26, 29}, (26 * s).Range(29*s + 1)}},
					nil,
				},
			}),
	)

	It("Should end a full backward chunk at a segment that does not hold its cut group",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			// storeTen stores ten samples from start, a nanosecond apart.
			storeTen := func(start telem.TimeStamp, first float64) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, 10)
				values := make([]float64, 10)
				for j := range stamps {
					stamps[j] = start + telem.TimeStamp(j)
					values[j] = first + float64(j)
				}
				Expect(write(ctx, db, start, telem.MultiFrame(
					[]cesium.ChannelKey{index, data},
					[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
				), withIndex(index, data, telem.Float64T)...)).To(Succeed())
			}
			storeTen(10, 0)
			storeTen(30, 100)
			// The delete keeps the index, so the data of the second segment starts at
			// the third sample of its first group.
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{data}, nil, telem.TimeStamp(30).Range(32),
			)).To(Succeed())
			i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeStamp(10).Range(40),
				Channels:      []cesium.ChannelKey{data},
				AutoChunkSize: 3,
				Reduction:     limitTo(5, telem.AggregationAverage),
			}))
			values := func() []float64 { return valuesIn[float64](i.Value(), data) }
			// Each group holds four samples and averages to one point, and each chunk
			// holds three points. The first chunk fills on the second segment with its
			// first group cut, so it moves to the first segment to finish that group.
			Expect(i.SeekLast(ctx)).To(BeTrue())
			Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(values()).To(Equal([]float64{102.5, 105.5, 108.5}))
			Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(values()).To(Equal([]float64{1.5, 5.5, 8.5}))
			Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(i.Error()).To(Succeed())
		},
	)

	DescribeTable("Should read the same with Valid and Error between the calls", func(
		ctx SpecContext,
		openFS func() fs.FS,
		timed bool,
	) {
		const other cesium.ChannelKey = 965
		db := mustOpenDBOnFS(ctx, openFS())
		for _, first := range []int64{10, 13, 20, 23} {
			store(ctx, db, index, first, first+2, data, other)
		}
		cfg := cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{index, data, other},
		}
		if timed {
			cfg.Channels = []cesium.ChannelKey{data, other}
			cfg.Timed = cfg.Channels
		}
		type move struct {
			name string
			// read is true for a move that gives data.
			read bool
			call func(*cesium.Iterator) bool
		}
		moves := []move{
			{"SeekFirst", false, func(i *cesium.Iterator) bool {
				return i.SeekFirst(ctx)
			}},
			{"Next 2s", true, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 2*telem.Second)
			}},
			{"Next 3s", true, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 3*telem.Second)
			}},
			{"Prev 2s", true, func(i *cesium.Iterator) bool {
				return i.Prev(ctx, 2*telem.Second)
			}},
			{"SeekLE 21s", false, func(i *cesium.Iterator) bool {
				return i.SeekLE(ctx, 21*s)
			}},
			{"Next auto", true, func(i *cesium.Iterator) bool {
				return i.Next(ctx, cesium.AutoSpan)
			}},
			{"Next 10s", false, func(i *cesium.Iterator) bool {
				return i.Next(ctx, ten)
			}},
			{"SeekGE 100s", false, func(i *cesium.Iterator) bool {
				return i.SeekGE(ctx, 100*s)
			}},
			{"Next after a failed seek", false, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 5*telem.Second)
			}},
			{"SetBounds", false, func(i *cesium.Iterator) bool {
				i.SetBounds((12 * s).Range(24 * s))
				return true
			}},
			{"Next after SetBounds", false, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 5*telem.Second)
			}},
			{"SeekFirst in bounds", false, func(i *cesium.Iterator) bool {
				return i.SeekFirst(ctx)
			}},
			{"Next 4s in bounds", true, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 4*telem.Second)
			}},
			{"SeekLast in bounds", false, func(i *cesium.Iterator) bool {
				return i.SeekLast(ctx)
			}},
			{"Prev auto in bounds", true, func(i *cesium.Iterator) bool {
				return i.Prev(ctx, cesium.AutoSpan)
			}},
			{"Prev 100s in bounds", false, func(i *cesium.Iterator) bool {
				return i.Prev(ctx, 100*telem.Second)
			}},
			{"Next from the start of the bounds", true, func(i *cesium.Iterator) bool {
				return i.Next(ctx, 4*telem.Second)
			}},
			{"SetBounds after a read", false, func(i *cesium.Iterator) bool {
				i.SetBounds((12 * s).Range(24 * s))
				return true
			}},
		}
		plain, probed := MustOpen(db.OpenIterator(cfg)), MustOpen(db.OpenIterator(cfg))
		for _, m := range moves {
			Expect(m.call(probed)).To(Equal(m.call(plain)), m.name)
			Expect(probed.Valid()).To(Equal(m.read), m.name)
			Expect(probed.Error()).To(Succeed(), m.name)
			Expect(probed.Valid()).To(Equal(m.read), m.name)
			fr := plain.Value()
			Expect(fr.Empty()).To(Equal(!m.read), m.name)
			for _, key := range []cesium.ChannelKey{index, data, other} {
				Expect(probed.Value().Get(key).Series).To(
					Equal(fr.Get(key).Series), "%s of %d", m.name, key,
				)
			}
		}
		// The read holds data at its Close.
		Expect(probed.SeekFirst(ctx)).To(BeTrue())
		Expect(probed.Next(ctx, ten)).To(BeTrue())
		Expect(probed.Valid()).To(BeTrue())
		Expect(probed.Close()).To(Succeed())
		Expect(probed.Valid()).To(BeFalse())
		Expect(probed.Error()).To(MatchError(cesium.ErrIteratorClosed))
	},
		Entry("in memory", FileSystems["memFS"], false),
		Entry("in memory, timed", FileSystems["memFS"], true),
		Entry("on disk", FileSystems["osFS"], false),
	)

	DescribeTable("Should give each sample once in automatic spans", func(
		ctx SpecContext,
		openFS func() fs.FS,
		bounds telem.TimeRange,
		size int64,
		back bool,
		want [][]int64,
		ranges ...telem.TimeRange,
	) {
		db := mustOpenDBOnFS(ctx, openFS())
		// The value of a sample is the second of its stamp. The first segment starts
		// before its first sample.
		for _, segment := range []struct {
			start  telem.TimeStamp
			values []int64
		}{
			{1 * s, []int64{4, 6, 8, 10, 12}},
			{30 * s, []int64{30, 32, 34}},
			{50 * s, []int64{52}},
		} {
			stamps := make([]telem.TimeStamp, len(segment.values))
			for j, v := range segment.values {
				stamps[j] = telem.TimeStamp(v) * s
			}
			Expect(write(ctx, db, segment.start, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeries(stamps), telem.NewSeries(segment.values),
				},
			), withIndex(index, data, telem.Int64T)...)).To(Succeed())
		}
		// alignmentOf returns the alignment of each sample of data in fr, by value.
		alignmentOf := func(fr cesium.Frame) map[int64]telem.Alignment {
			out := make(map[int64]telem.Alignment)
			for _, series := range fr.Get(data).Series {
				for j, v := range series.Unmarshal[int64]() {
					out[v] = series.Alignment.AddSamples(uint32(j))
				}
			}
			return out
		}
		stored := alignmentOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)))
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        bounds,
			Channels:      []cesium.ChannelKey{data},
			AutoChunkSize: size,
		}))
		seek, read := i.SeekFirst, i.Next
		if back {
			seek, read = i.SeekLast, i.Prev
		}
		Expect(seek(ctx)).To(BeTrue())
		got := make([]telem.TimeRange, 0, len(want))
		for n, chunk := range want {
			Expect(read(ctx, cesium.AutoSpan)).To(BeTrue(), "chunk %d", n)
			Expect(int64s(i.Value(), data)).To(Equal(chunk), "chunk %d", n)
			for v, alignment := range alignmentOf(i.Value()) {
				Expect(alignment).To(Equal(stored[v]), "sample %d", v)
			}
			for _, series := range i.Value().Get(data).Series {
				got = append(got, series.TimeRange)
			}
		}
		Expect(read(ctx, cesium.AutoSpan)).To(BeFalse())
		Expect(i.Error()).To(Succeed())
		if len(ranges) > 0 {
			Expect(got).To(Equal(ranges))
		}
	},
		Entry("Next, from a sample, on disk", FileSystems["osFS"],
			(8*s).Range(60*s), int64(10), false,
			[][]int64{{8, 10, 12, 30, 32, 34, 52}}),
		Entry("Next, from between two samples", FileSystems["memFS"],
			(8*s+1).Range(60*s), int64(3), false,
			[][]int64{{10, 12, 30}, {32, 34, 52}}),
		Entry("Next, from before every sample", FileSystems["memFS"],
			(1*s).Range(60*s), int64(10), false,
			[][]int64{{4, 6, 8, 10, 12, 30, 32, 34, 52}}),
		Entry("Next, one sample in each chunk", FileSystems["memFS"],
			(4*s+1).Range(60*s), int64(1), false,
			[][]int64{{6}, {8}, {10}, {12}, {30}, {32}, {34}, {52}}),
		Entry("Next, two samples in each chunk", FileSystems["memFS"],
			(10*s+1).Range(60*s), int64(2), false,
			[][]int64{{12, 30}, {32, 34}, {52}}),
		Entry("Next, to the end of the bounds", FileSystems["memFS"],
			(1*s).Range(8*s), int64(3), false,
			[][]int64{{4, 6}}),
		// A chunk ends at the first sample that it leaves out.
		Entry("Next, with the time range of each chunk", FileSystems["memFS"],
			(1*s).Range(20*s), int64(2), false,
			[][]int64{{4, 6}, {8, 10}, {12}},
			(4*s).Range(8*s), (8*s).Range(12*s), (12*s).Range(12*s+1)),
		Entry("Prev, from between two samples, on disk", FileSystems["osFS"],
			(1*s).Range(9*s), int64(1), true,
			[][]int64{{8}, {6}, {4}}),
		Entry("Prev, to between two samples", FileSystems["memFS"],
			(4*s+1).Range(60*s), int64(2), true,
			[][]int64{{34, 52}, {30, 32}, {10, 12}, {6, 8}}),
		Entry("Prev, three samples in each chunk", FileSystems["memFS"],
			(8*s+1).Range(60*s), int64(3), true,
			[][]int64{{32, 34, 52}, {10, 12, 30}}),
		Entry("Prev, a chunk that holds every sample", FileSystems["memFS"],
			(1*s).Range(60*s), int64(10), true,
			[][]int64{{4, 6, 8, 10, 12, 30, 32, 34, 52}}),
		// A chunk starts at the first sample that it holds.
		Entry("Prev, with the time range of each chunk", FileSystems["memFS"],
			(1*s).Range(20*s), int64(2), true,
			[][]int64{{10, 12}, {6, 8}, {4}},
			(10*s).Range(12*s+1), (6*s).Range(10*s), (4*s).Range(6*s)),
	)

	// storeSparse stores 1 to 6 s on data, and 2, 4, and 6 s on sparse, which has a
	// clock of its own.
	const sparseIndex, sparse cesium.ChannelKey = 963, 964
	storeSparse := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		store(ctx, db, index, 1, 6, data)
		Expect(write(ctx, db, 2*s, telem.MultiFrame(
			[]cesium.ChannelKey{sparseIndex, sparse},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(2, 4, 6),
				telem.NewSeriesV[int64](2, 4, 6),
			},
		), withIndex(sparseIndex, sparse, telem.Int64T)...)).To(Succeed())
	}
	// chunks reads 10 s forward from the first sample, or back from the last one when
	// back is true, and returns the values of keys in each chunk.
	chunks := func(
		ctx context.Context,
		i *cesium.Iterator,
		back bool,
		keys ...cesium.ChannelKey,
	) (out [][]int64) {
		GinkgoHelper()
		seek, read := i.SeekFirst, i.NextChunks
		if back {
			seek, read = i.SeekLast, i.PrevChunks
		}
		Expect(seek(ctx)).To(BeTrue())
		Expect(read(ctx, ten, func(fr cesium.Frame) error {
			// A read that never moves on would not end.
			if len(out) == 20 {
				return errors.New("the read sent over 20 chunks")
			}
			Expect(wholeSeconds(fr, index)).To(HaveExactElements(int64s(fr, data)))
			var chunk []int64
			for _, key := range keys {
				chunk = append(chunk, int64s(fr, key)...)
			}
			out = append(out, chunk)
			return nil
		})).To(BeTrue())
		return out
	}
	stride := func(factor uint32) telem.Reduction {
		return telem.Reduction{Variant: telem.StrideReduction{Factor: factor}}
	}

	for _, back := range []bool{false, true} {
		name := "Next"
		if back {
			name = "Prev"
		}
		DescribeTable("Should send a fixed span in chunks in time order, with "+name,
			func(
				ctx SpecContext,
				size int64,
				reduction telem.Reduction,
				keys []cesium.ChannelKey,
				want [][]int64,
			) {
				db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(size))
				storeSparse(ctx, db)
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:    telem.TimeRangeMax,
					Channels:  keys,
					Reduction: reduction,
				}))
				Expect(chunks(ctx, i, back, data, sparse)).To(Equal(want))
			},
			Entry("of 8 samples over four channels", int64(8), telem.Reduction{},
				[]cesium.ChannelKey{index, data, sparseIndex, sparse},
				[][]int64{{1, 2, 2}, {3, 4, 4}, {5, 6, 6}}),
			Entry("of 100 samples, every second one", int64(100), stride(2),
				[]cesium.ChannelKey{index, data}, [][]int64{{1, 3, 5}}),
			Entry("of 100 samples, every third one", int64(100), stride(3),
				[]cesium.ChannelKey{index, data}, [][]int64{{1, 4}}),
			Entry("of 4 samples, every second one", int64(4), stride(2),
				[]cesium.ChannelKey{index, data}, [][]int64{{1}, {3}, {5}}),
			// The second chunk starts one sample before a multiple of the stride.
			Entry("of 4 samples, every third one", int64(4), stride(3),
				[]cesium.ChannelKey{index, data}, [][]int64{{1}, {4}}),
		)

		It("Should read on after a chunk that holds no sample of a channel, with "+name,
			func(ctx SpecContext) {
				db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(4))
				storeSparse(ctx, db)
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{index, data, sparseIndex, sparse},
				}))
				Expect(slices.Concat(chunks(ctx, i, back, data)...)).To(
					Equal([]int64{1, 2, 3, 4, 5, 6}),
				)
				Expect(slices.Concat(chunks(ctx, i, back, sparse)...)).To(
					Equal([]int64{2, 4, 6}),
				)
			})

		DescribeTable("Should emit nothing after an error of emit, with "+name,
			func(ctx SpecContext, span telem.TimeSpan) {
				db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(8))
				storeSparse(ctx, db)
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{index, data, sparseIndex, sparse},
				}))
				seek, read := i.SeekFirst, i.NextChunks
				if back {
					seek, read = i.SeekLast, i.PrevChunks
				}
				Expect(seek(ctx)).To(BeTrue())
				var (
					errEmit = errors.New("emit failed")
					emitted int
				)
				Expect(read(ctx, span, func(cesium.Frame) error {
					emitted++
					return errEmit
				})).Error().To(MatchError(errEmit))
				Expect(emitted).To(Equal(1))
			},
			Entry("in a fixed span", ten),
			Entry("in an automatic span", cesium.AutoSpan),
		)
	}

	It("Should go on from a chunked Prev across segments", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(2))
		store(ctx, db, index, 1, 3, data)
		store(ctx, db, index, 10, 12, data)
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{index, data},
			AutoChunkSize: 1,
		}))
		Expect(i.SeekLast(ctx)).To(BeTrue())
		play(ctx, i, true,
			prev(5*telem.Second, 10, 11, 12), prev(ten, 1, 2, 3),
			next(4*telem.Second, 10, 11), prev(cesium.AutoSpan, 3))
	})

	It("Should keep the start of the view through a chunked Next", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithChunkSize(4))
		store(ctx, db, index, 1, 6, data)
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{index, data},
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, ten)).To(BeTrue())
		Expect(i.Value().Get(data).Series).To(HaveLen(3))
		Expect(i.Prev(ctx, 5*telem.Second)).To(BeFalse())
	})

	It("Should return false for a fixed span with no channels", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax,
		}))
		Expect(i.Next(ctx, ten)).To(BeFalse())
		Expect(i.Error()).To(Succeed())
	})

	It("Should reduce the channels of each index over the groups of that index", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		// Both indexes span the same 100 seconds, at 100 and 20 samples.
		for _, clock := range []struct {
			index, data cesium.ChannelKey
			count       int
			step        telem.TimeSpan
		}{
			{index, data, 100, telem.Second},
			{sparseIndex, sparse, 20, 5 * telem.Second},
		} {
			stamps := make([]telem.TimeStamp, clock.count)
			values := make([]float32, clock.count)
			for j := range stamps {
				stamps[j] = s.Add(telem.TimeSpan(j) * clock.step)
				values[j] = float32(j)
			}
			Expect(write(ctx, db, s, telem.MultiFrame(
				[]cesium.ChannelKey{clock.index, clock.data},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			), withIndex(clock.index, clock.data, telem.Float32T)...)).To(Succeed())
		}
		i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:    telem.TimeRangeMax,
			Channels:  []cesium.ChannelKey{index, data, sparseIndex, sparse},
			Reduction: limitTo(10, telem.AggregationMinMax),
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		fr := i.Value()
		for _, want := range []struct {
			index, data cesium.ChannelKey
			multiple    uint32
		}{{index, data, 10}, {sparseIndex, sparse, 2}} {
			points := fr.Get(want.data).Series[0]
			Expect(points.Len()).To(BeEquivalentTo(10))
			Expect(points.AlignmentMultiple).To(Equal(want.multiple))
			Expect(fr.Get(want.index).Series[0].AlignmentBounds()).To(
				Equal(points.AlignmentBounds()),
			)
		}
	})

	// The pointer log refuses equal stamps in a write, so only a conversion brings
	// them.
	Describe("Of a run of equal stamps", func() {
		// openEqual opens the conversion of a store that holds values at stamps, in
		// seconds, on one pointer.
		openEqual := func(
			ctx context.Context,
			disk fs.FS,
			stamps, values telem.Series,
			opts ...cesium.Option,
		) *cesium.DB {
			GinkgoHelper()
			tr := telem.TimeRange{
				Start: stamps.ValueAt[telem.TimeStamp](0),
				End:   stamps.ValueAt[telem.TimeStamp](-1) + 1,
			}
			Expect(oldlayout.Write(
				disk,
				oldKey(oldlayout.Channel{
					Key: index, Index: index, IsIndex: true, DataType: telem.TimestampT,
				}, tr, stamps),
				oldKey(oldlayout.Channel{
					Key: data, Index: index, DataType: values.DataType,
				}, tr, values),
			)).To(Succeed())
			return mustOpenDBOnFS(ctx, disk, opts...)
		}
		// drain reads data over span, forward from the first sample or back from the
		// last one, until a read finds no sample, and returns the values of each chunk
		// that holds any, in time order.
		drain := func(
			ctx context.Context,
			i *cesium.Iterator,
			span telem.TimeSpan,
			back bool,
		) (out [][]string) {
			GinkgoHelper()
			seek, read := i.SeekFirst, i.NextChunks
			if back {
				seek, read = i.SeekLast, i.PrevChunks
			}
			Expect(seek(ctx)).To(BeTrue())
			for MustSucceed(read(ctx, span, func(fr cesium.Frame) error {
				var chunk []string
				for _, series := range fr.Get(data).Series {
					if series.DataType == telem.StringT {
						chunk = append(chunk, series.Unmarshal[string]()...)
						continue
					}
					if series.DataType == telem.Int64T {
						for _, v := range series.Unmarshal[int64]() {
							chunk = append(chunk, strconv.FormatInt(v, 10))
						}
						continue
					}
					for _, v := range series.Unmarshal[float64]() {
						chunk = append(chunk, strconv.FormatFloat(v, 'g', -1, 64))
					}
				}
				if len(chunk) > 0 {
					out = append(out, chunk)
				}
				return nil
			})) {
				// A read that never moves on would not end.
				Expect(len(out)).To(BeNumerically("<=", 5))
			}
			if back && span == cesium.AutoSpan {
				slices.Reverse(out)
			}
			return out
		}

		var (
			numbers = telem.NewSeriesV[int64](1, 2, 3, 4, 5)
			texts   = telem.NewSeriesV("1aaaaa", "2aaaaa", "3aaaaa", "4aaaaa", "5aaaaa")
		)
		for _, back := range []bool{false, true} {
			name := "Next"
			if back {
				name = "Prev"
			}
			DescribeTable(
				"Should return each sample once, and the run in one chunk, with "+name,
				func(
					ctx SpecContext,
					disk string,
					values telem.Series,
					chunk, auto int64,
					span telem.TimeSpan,
				) {
					stamps := telem.NewSeriesSecondsTSV(1, 2, 2, 2, 3)
					db := openEqual(ctx, FileSystems[disk](), stamps, values,
						cesium.WithChunkSize(chunk))
					i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{index, data},
						AutoChunkSize: auto,
					}))
					want := []string{"1", "2", "3", "4", "5"}
					if values.DataType == telem.StringT {
						want = values.Unmarshal[string]()
					}
					got := drain(ctx, i, span, back)
					Expect(slices.Concat(got...)).To(Equal(want))
					Expect(len(got)).To(BeNumerically(">", 1))
					Expect(got).To(ContainElement(ContainElements(want[1:4])))
				},
				Entry("of numbers, at most 1 sample, on disk", "osFS", numbers,
					int64(100), int64(1), cesium.AutoSpan),
				Entry("of numbers, at most 2 samples", "memFS", numbers,
					int64(100), int64(2), cesium.AutoSpan),
				Entry("of numbers, at most 3 samples", "memFS", numbers,
					int64(100), int64(3), cesium.AutoSpan),
				Entry("of numbers, in a fixed span", "memFS", numbers,
					int64(2), int64(0), telem.TimeSpanMax),
				// A text takes 10 bytes with its length, so 24 bytes hold two.
				Entry("of texts", "memFS", texts,
					int64(3), int64(0), cesium.AutoSpan),
				Entry("of texts, in a fixed span", "memFS", texts,
					int64(3), int64(0), telem.TimeSpanMax),
			)

			It("Should keep a group of a limit whole when a run crosses its edge, "+
				"with "+name, func(ctx SpecContext) {
				db := openEqual(ctx, fs.NewMem(),
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 4, 5, 6, 7),
					telem.NewSeriesV[float64](0, 1, 2, 3, 4, 5, 6, 7))
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:        telem.TimeRangeMax,
					Channels:      []cesium.ChannelKey{data},
					AutoChunkSize: 1,
					Reduction:     limitTo(4, telem.AggregationAverage),
				}))
				Expect(slices.Concat(drain(ctx, i, cesium.AutoSpan, back)...)).To(
					Equal([]string{"0.5", "2.5", "4.5", "6.5"}),
				)
			})
		}
	})
})
