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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// wholeSpan is a span longer than every read of the timed specs.
const wholeSpan = telem.TimeSpan(1e6) * telem.Second

const (
	timedIdx   cesium.ChannelKey = 1
	timedData  cesium.ChannelKey = 2
	timedOther cesium.ChannelKey = 3
)

// timedTypes returns the data types of timedIdx and the two data channels it times.
func timedTypes() map[cesium.ChannelKey]telem.DataType {
	return testutil.Types(
		testutil.Channel{Key: timedIdx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: timedData, Index: timedIdx, DataType: telem.Int64T},
		testutil.Channel{Key: timedOther, Index: timedIdx, DataType: telem.Float64T},
	)
}

// createTimed creates timedIdx and the two data channels it times in db, and writes
// count samples to each, one second apart, from each start in seconds.
func createTimed(
	ctx SpecContext,
	db *cesium.DB,
	count int,
	starts ...telem.TimeStamp,
) {
	GinkgoHelper()
	types := timedTypes()
	keys := []cesium.ChannelKey{timedIdx, timedData, timedOther}
	for _, start := range starts {
		stamps := make([]telem.TimeStamp, count)
		ints := make([]int64, count)
		floats := make([]float64, count)
		for i := range count {
			stamps[i] = (start + telem.TimeStamp(i)) * telem.SecondTS
			ints[i], floats[i] = int64(i), float64(i)/2
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    timedIdx,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(ints),
			telem.NewSeries(floats),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
}

// timedFrame returns a frame of the timed channels with one sample at each of seconds.
func timedFrame(seconds ...telem.TimeStamp) cesium.Frame {
	ints := make([]int64, len(seconds))
	for j, s := range seconds {
		ints[j] = int64(s)
	}
	return telem.MultiFrame(
		[]cesium.ChannelKey{timedIdx, timedData, timedOther},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(ints),
			telem.NewSeries(make([]float64, len(seconds))),
		},
	)
}

// openTimedRead creates the timed channels in db, and commits samples at 10 and 11
// seconds through a writer that it returns open. It also returns a timed read of
// timedData that sought its first sample.
func openTimedRead(ctx SpecContext, db *cesium.DB) (*cesium.Writer, *cesium.Iterator) {
	GinkgoHelper()
	createTimed(ctx, db, 0)
	w := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
		Types:    timedTypes(),
		Channels: []cesium.ChannelKey{timedIdx, timedData, timedOther},
		Clock:    timedIdx,
		Start:    10 * telem.SecondTS,
	}))
	MustSucceed2(w.Write(ctx, timedFrame(10, 11), nil))
	MustSucceed2(w.Commit(ctx, nil))
	iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
		Bounds:   telem.TimeRangeMax,
		Channels: []cesium.ChannelKey{timedData},
		Timed:    []cesium.ChannelKey{timedData},
	}))
	Expect(iter.SeekFirst(ctx)).To(BeTrue())
	return w, iter
}

// readSpan reads cfg in one Next from the first sample, or in one Prev from the last
// when backward is set.
func readSpan(
	ctx context.Context,
	db *cesium.DB,
	cfg cesium.IteratorConfig,
	backward bool,
) cesium.Frame {
	GinkgoHelper()
	cfg.Bounds = telem.TimeRangeMax
	iter := MustSucceed(db.OpenIterator(cfg))
	if backward {
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		Expect(iter.Prev(ctx, wholeSpan)).To(BeTrue())
	} else {
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
	}
	fr := iter.Value()
	Expect(iter.Close()).To(Succeed())
	return fr
}

// expectStamps expects the series of timedIdx in timed to hold what clock, a read of
// timedIdx, holds, each with the alignment bounds of the series of key in timed at its
// position.
func expectStamps(timed cesium.Frame, key cesium.ChannelKey, clock cesium.Frame) {
	GinkgoHelper()
	got, want := timed.Get(timedIdx).Series, clock.Get(timedIdx).Series
	Expect(want).ToNot(BeEmpty())
	Expect(got).To(HaveLen(len(want)))
	data := timed.Get(key).Series
	Expect(data).To(HaveLen(len(want)))
	for i := range want {
		Expect(got[i].Data).To(Equal(want[i].Data))
		Expect(got[i].TimeRange).To(Equal(want[i].TimeRange))
		Expect(got[i].Multiple()).To(Equal(want[i].Multiple()))
		Expect(got[i].AlignmentBounds()).To(Equal(want[i].AlignmentBounds()))
		Expect(got[i].AlignmentBounds()).To(Equal(data[i].AlignmentBounds()))
	}
}

// oldPieceSamples is the number of samples in each piece of oldPieces.
const oldPieceSamples = 3

// oldPieces returns the old layout of ch, an index or a float32 channel, with a pointer
// for each of pieces, in rising order. Each sample is the second of its stamp, and
// piece p holds the oldPieceSamples samples from second 1 + p * oldPieceSamples.
func oldPieces(ch testutil.Channel, pieces []int) oldlayout.Key {
	var (
		stamps = make([]telem.TimeStamp, 0, oldPieceSamples*len(pieces))
		values = make([]float32, 0, oldPieceSamples*len(pieces))
		ptrs   = make([]oldlayout.Pointer, len(pieces))
		size   = oldPieceSamples * uint32(ch.DataType.Density())
	)
	for i, piece := range pieces {
		first := 1 + oldPieceSamples*piece
		for second := first; second < first+oldPieceSamples; second++ {
			stamps = append(stamps, telem.TimeStamp(second)*telem.SecondTS)
			values = append(values, float32(second))
		}
		ptrs[i] = oldlayout.Pointer{
			TimeRange: stamps[len(stamps)-oldPieceSamples].
				Range(stamps[len(stamps)-1] + 1),
			File:   1,
			Offset: uint32(i) * size,
			Size:   size,
		}
	}
	data := telem.NewSeriesV(values...).Data
	if ch.IsIndex {
		data = telem.NewSeriesV(stamps...).Data
	}
	return oldlayout.Key{
		Channel:  oldChannel(ch),
		Counter:  1,
		Pointers: ptrs,
		Files:    map[uint16][]byte{1: data},
	}
}

// limitTo returns a reduction of each channel to limit points by aggregation.
func limitTo(limit uint32, aggregation telem.Aggregation) telem.Reduction {
	return telem.Reduction{Variant: telem.LimitReduction{
		PointLimit:  limit,
		Aggregation: aggregation,
	}}
}

var _ = Describe("Timed read", func() {
	DescribeTable("Should give each stamp of an index once beside a timed channel "+
		"that moved from it to another clock", func(
		ctx SpecContext,
		span telem.TimeSpan,
		backward bool,
		channels ...cesium.ChannelKey,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		const moved cesium.ChannelKey = 4
		types := timedTypes()
		types[moved] = telem.TimestampT
		write := func(
			keys []cesium.ChannelKey,
			clock cesium.ChannelKey,
			seconds ...telem.TimeStamp,
		) {
			GinkgoHelper()
			samples := timedFrame(seconds...)
			series := make([]telem.Series, len(keys))
			for i, key := range keys {
				if key == clock {
					key = timedIdx
				}
				series[i] = samples.Get(key).Series[0]
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: keys,
				Clock:    clock,
				Start:    seconds[0] * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		// Each sample of timedData is the second of its stamp. The index starts before
		// timedData, so the steps of the two read different samples.
		write([]cesium.ChannelKey{timedIdx}, timedIdx, 1, 2, 3, 4, 5)
		write(
			[]cesium.ChannelKey{timedIdx, timedData},
			timedIdx,
			6,
			7,
			8,
			9,
			10,
			11,
			12,
		)
		write([]cesium.ChannelKey{moved, timedData}, moved, 50, 51, 52, 53, 54)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels:      channels,
			Timed:         []cesium.ChannelKey{timedData},
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 3,
		}))
		var fr cesium.Frame
		if backward {
			Expect(iter.SeekLast(ctx)).To(BeTrue())
			for iter.Prev(ctx, span) {
				fr = fr.Extend(iter.Value())
			}
		} else {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			for iter.Next(ctx, span) {
				fr = fr.Extend(iter.Value())
			}
		}
		Expect(iter.Error()).To(Succeed())
		var (
			index = make([]telem.TimeStamp, 0, fr.Get(timedIdx).Len())
			data  = make([]telem.TimeStamp, 0, fr.Get(timedData).Len())
			times = make([]telem.TimeStamp, 0, fr.Get(timedData).Len())
		)
		for _, s := range fr.Get(timedIdx).Series {
			index = append(index, s.Unmarshal[telem.TimeStamp]()...)
		}
		stampAt := func(clock cesium.ChannelKey, at telem.Alignment) telem.TimeStamp {
			for _, s := range fr.Get(clock).Series {
				if b := s.AlignmentBounds(); b.Lower <= at && at < b.Upper {
					return s.ValueAt[telem.TimeStamp](int(at - b.Lower))
				}
			}
			return 0
		}
		for _, s := range fr.Get(timedData).Series {
			for i, v := range s.Unmarshal[int64]() {
				data = append(data, telem.TimeStamp(v)*telem.SecondTS)
				times = append(
					times,
					stampAt(s.Clock, s.AlignmentBounds().Lower+telem.Alignment(i)),
				)
			}
		}
		seconds := func(from, to telem.TimeStamp) (stamps []telem.TimeStamp) {
			for s := from; s <= to; s++ {
				stamps = append(stamps, s*telem.SecondTS)
			}
			return stamps
		}
		Expect(index).To(ConsistOf(seconds(1, 12)))
		Expect(data).To(ConsistOf(append(seconds(6, 12), seconds(50, 54)...)))
		Expect(times).To(Equal(data))
	},
		Entry("when the read holds the index first",
			cesium.AutoSpan, false, timedIdx, timedData),
		Entry("when the read holds the index last",
			cesium.AutoSpan, false, timedData, timedIdx),
		Entry("in a backward read, index first",
			cesium.AutoSpan, true, timedIdx, timedData),
		Entry("in a backward read, index last",
			cesium.AutoSpan, true, timedData, timedIdx),
		Entry("in a read of the whole span",
			wholeSpan, false, timedIdx, timedData),
		Entry("in a backward read of the whole span",
			wholeSpan, true, timedIdx, timedData),
	)

	DescribeTable("Should give the stamps of each piece once, after the samples, in "+
		"the order of the pieces that they time", func(
		ctx SpecContext,
		span telem.TimeSpan,
		backward bool,
	) {
		const clocks, pieces = 3, 40
		mem := xfs.NewMem()
		_, chs := createIndexedChannels(clocks, 3)
		data := []cesium.ChannelKey{2, 6, 10, 3, 7, 11, 4, 8, 12}
		samples := 0
		for i, ch := range chs {
			clock, nth := i/4, i%4
			// The second and the third data channel of a clock lack some of its pieces.
			held := make([]int, 0, pieces)
			for piece := range pieces {
				if nth < 2 || piece%nth == 0 {
					held = append(held, clock+clocks*piece)
				}
			}
			if !ch.IsIndex {
				samples += oldPieceSamples * len(held)
			}
			Expect(oldlayout.Write(mem, oldPieces(ch, held))).To(Succeed())
		}
		db, _ := openConverted(ctx, mem)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels:      data,
			Timed:         data,
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 70,
		}))
		step := iter.Next
		if backward {
			step = iter.Prev
			Expect(iter.SeekLast(ctx)).To(BeTrue())
		} else {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
		}
		type entry struct {
			clock  cesium.ChannelKey
			bounds telem.AlignmentBounds
			stamps []telem.TimeStamp
		}
		most := 0
		for step(ctx, span) {
			var got, want []entry
			for key, s := range iter.Value().Entries() {
				if !slices.Contains(data, key) {
					got = append(got, entry{
						clock:  key,
						bounds: s.AlignmentBounds(),
						stamps: s.Unmarshal[telem.TimeStamp](),
					})
					continue
				}
				Expect(got).To(BeEmpty(), "samples after the stamps")
				samples -= int(s.Len())
				if slices.ContainsFunc(want, func(e entry) bool {
					return e.clock == s.Clock && e.bounds == s.AlignmentBounds()
				}) {
					continue
				}
				timing := entry{clock: s.Clock, bounds: s.AlignmentBounds()}
				// Each sample is the second of its stamp.
				for _, second := range s.Unmarshal[float32]() {
					timing.stamps = append(
						timing.stamps,
						telem.TimeStamp(second)*telem.SecondTS,
					)
				}
				want = append(want, timing)
			}
			Expect(got).To(Equal(want))
			most = max(most, len(got))
		}
		Expect(iter.Error()).To(Succeed())
		Expect(samples).To(BeZero())
		Expect(most).To(BeNumerically(">", 2*clocks), "pieces of one clock in a frame")
	},
		Entry("in a read of the whole span", wholeSpan, false),
		Entry("in a backward read of the whole span", wholeSpan, true),
		Entry("in chunks", cesium.AutoSpan, false),
		Entry("in backward chunks", cesium.AutoSpan, true),
	)

	It("Should give the stamps of a group once when two data types of one channel "+
		"each hold part of it", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		w := func(types map[cesium.ChannelKey]telem.DataType, fr cesium.Frame) {
			GinkgoHelper()
			start := fr.Get(timedIdx).Series[0].ValueAt[telem.TimeStamp](0)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    types,
				Channels: []cesium.ChannelKey{timedIdx, timedData},
				Clock:    timedIdx,
				Start:    start,
			}))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		keys := []cesium.ChannelKey{timedIdx, timedData}
		w(
			map[cesium.ChannelKey]telem.DataType{
				timedIdx: telem.TimestampT, timedData: telem.Int64T,
			},
			telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
				telem.NewSeriesV[int64](1, 2, 3, 4),
			}),
		)
		w(
			map[cesium.ChannelKey]telem.DataType{
				timedIdx: telem.TimestampT, timedData: telem.Float64T,
			},
			telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(5, 6),
				telem.NewSeriesV[float64](5, 6),
			}),
		)
		fr := readSpan(ctx, db, cesium.IteratorConfig{
			Channels:  []cesium.ChannelKey{timedData},
			Timed:     []cesium.ChannelKey{timedData},
			Reduction: limitTo(2, telem.AggregationAverage),
		}, false)
		Expect(fr.Get(timedData).Series).To(HaveLen(2))
		index := readSpan(ctx, db, cesium.IteratorConfig{
			Channels:  []cesium.ChannelKey{timedIdx},
			Reduction: limitTo(2, telem.AggregationAverage),
		}, false).Get(timedIdx).Series
		held := fr.Get(timedIdx).Series
		Expect(held).To(HaveLen(1))
		Expect(held[0].AlignmentBounds()).To(Equal(index[0].AlignmentBounds()))
		Expect(held[0].Data).To(Equal(index[0].Data))
	})

	var db *cesium.DB
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		createTimed(ctx, db, 10, 10, 30)
	})

	DescribeTable("Should give the stamps of each series of a timed channel "+
		"as a read of its clock gives them", func(
		ctx SpecContext,
		reduction telem.Reduction,
	) {
		expectStamps(
			readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedData},
				Timed:     []cesium.ChannelKey{timedData},
				Reduction: reduction,
			}, false),
			timedData,
			readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedIdx},
				Reduction: reduction,
			}, false),
		)
	},
		Entry("with no reduction", telem.Reduction{}),
		Entry("at a stride", telem.Reduction{
			Variant: telem.StrideReduction{Factor: 3},
		}),
		Entry("reduced to the minimum and maximum of each group",
			limitTo(2, telem.AggregationMinMax)),
		Entry("reduced to the average of each group",
			limitTo(2, telem.AggregationAverage)),
		Entry("decimated", limitTo(2, telem.AggregationDecimate)),
	)

	It("Should give the stamps of two timed channels on one clock once",
		func(ctx SpecContext) {
			timed := readSpan(ctx, db, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedData, timedOther},
				Timed:    []cesium.ChannelKey{timedData, timedOther},
			}, false)
			clock := readSpan(ctx, db, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedIdx},
			}, false)
			expectStamps(timed, timedData, clock)
			expectStamps(timed, timedOther, clock)
		})

	It("Should give the stamps of a timed channel after a Delete of its index",
		func(ctx SpecContext) {
			clock := readSpan(ctx, db, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedIdx},
			}, false)
			Expect(db.Delete([]cesium.ChannelKey{timedIdx})).To(Succeed())
			expectStamps(readSpan(ctx, db, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedData},
				Timed:    []cesium.ChannelKey{timedData},
			}, false), timedData, clock)
		})

	It("Should give no stamps when no channel is timed", func(ctx SpecContext) {
		fr := readSpan(ctx, db, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{timedData},
		}, false)
		Expect(fr.Get(timedData).Len()).To(Equal(int64(20)))
		Expect(fr.Get(timedIdx).Series).To(BeEmpty())
	})

	It("Should give the stamps of the samples that a delete at the start of a "+
		"domain leaves", func(ctx SpecContext) {
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			nil,
			(10 * telem.SecondTS).Range(13*telem.SecondTS),
		)).To(Succeed())
		timed := readSpan(ctx, db, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{timedData},
			Timed:    []cesium.ChannelKey{timedData},
		}, false)
		expectStamps(timed, timedData, readSpan(ctx, db, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{timedIdx},
		}, false))
		first := timed.Get(timedIdx).Series[0]
		Expect(first.Unmarshal[telem.TimeStamp]()[0]).
			To(Equal(13 * telem.SecondTS))
		Expect(timed.Get(timedData).Series[0].Unmarshal[int64]()[0]).
			To(Equal(int64(3)))
	})

	It(
		"Should give the stamps of each chunk of a chunked read",
		func(ctx SpecContext) {
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:        telem.TimeRangeMax,
				Channels:      []cesium.ChannelKey{timedData},
				Timed:         []cesium.ChannelKey{timedData},
				AutoChunkSize: 4,
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			var stamps []telem.TimeStamp
			for iter.Next(ctx, cesium.AutoSpan) {
				fr := iter.Value()
				data, time := fr.Get(timedData).Series, fr.Get(timedIdx).Series
				Expect(time).To(HaveLen(len(data)))
				for i := range data {
					Expect(time[i].AlignmentBounds()).
						To(Equal(data[i].AlignmentBounds()))
					stamps = append(
						stamps,
						time[i].Unmarshal[telem.TimeStamp]()...,
					)
				}
			}
			Expect(iter.Close()).To(Succeed())
			want := make([]telem.TimeStamp, 0, 20)
			for _, s := range readSpan(ctx, db, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedIdx},
			}, false).Get(timedIdx).Series {
				want = append(want, s.Unmarshal[telem.TimeStamp]()...)
			}
			Expect(want).To(HaveLen(20))
			Expect(stamps).To(Equal(want))
		},
	)

	DescribeTable("Should refuse to open a timed read", func(
		cfg cesium.IteratorConfig,
		reason string,
	) {
		cfg.Bounds = telem.TimeRangeMax
		Expect(db.OpenIterator(cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(reason)),
		))
	},
		Entry("of a channel that the read does not read",
			cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedData},
				Timed:    []cesium.ChannelKey{timedOther},
			},
			fmt.Sprintf(
				"channel <%d>: timed channel is not a channel of the read",
				timedOther,
			),
		),
	)

	It("Should give the stamps of the samples that a timed read loaded before a "+
		"delete removed them during the read", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 10, 10)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{timedData},
			Timed:    []cesium.ChannelKey{timedData},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(ctx, wholeSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		close(fs.g.release)
		Eventually(next).Should(Receive(BeTrue()))
		fr := iter.Value()
		Expect(iter.Error()).To(Succeed())
		Expect(fr.Get(timedData).Series).To(HaveLen(1))
		Expect(fr.Get(timedData).Series[0]).
			To(MatchSeriesDataV[int64](0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
		Expect(fr.Get(timedIdx).Series).To(HaveLen(1))
		Expect(fr.Get(timedIdx).Series[0]).To(
			MatchSeriesData(
				telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16, 17, 18, 19),
			),
		)
		Expect(iter.Close()).To(Succeed())
	})

	It("Should give the samples of the state at the start of the call when a commit "+
		"extends the clock domain during a Next of a timed read, and the new samples "+
		"at the next seek", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		w, iter := openTimedRead(ctx, db)
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(ctx, wholeSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		MustSucceed2(w.Write(ctx, timedFrame(12, 13), nil))
		MustSucceed2(w.Commit(ctx, nil))
		close(fs.g.release)
		var ok bool
		Eventually(next).Should(Receive(&ok))
		fr := iter.Value()
		Expect(iter.Error()).To(Succeed())
		Expect(ok).To(BeTrue())
		Expect(fr.Get(timedData).Series).To(HaveLen(1))
		Expect(fr.Get(timedData).Series[0]).To(MatchSeriesDataV[int64](10, 11))
		Expect(fr.Get(timedIdx).Series).To(HaveLen(1))
		Expect(fr.Get(timedIdx).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
		fr = iter.Value()
		Expect(fr.Get(timedData).Series).To(HaveLen(1))
		Expect(fr.Get(timedData).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12, 13))
		Expect(fr.Get(timedIdx).Series).To(HaveLen(1))
		Expect(fr.Get(timedIdx).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should give the samples that a commit stored between the seek and the first "+
		"Next of a timed read", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		w, iter := openTimedRead(ctx, db)
		MustSucceed2(w.Write(ctx, timedFrame(12, 13), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		fr := iter.Value()
		Expect(fr.Get(timedData).Series).To(HaveLen(1))
		Expect(fr.Get(timedData).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12, 13))
		Expect(fr.Get(timedIdx).Series).To(HaveLen(1))
		Expect(fr.Get(timedIdx).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should give the stamps of a chunk that a timed read loaded before a delete "+
		"cut the start of its clock domain during the read", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 10, 10)
		// The delete removes the stamp of the first sample of the chunk from the clock.
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{timedData},
			Timed:         []cesium.ChannelKey{timedData},
			AutoChunkSize: 4,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(ctx, cesium.AutoSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			nil,
			(10 * telem.SecondTS).Range(11*telem.SecondTS),
		)).To(Succeed())
		close(fs.g.release)
		Eventually(next).Should(Receive(BeTrue()))
		fr := iter.Value()
		Expect(iter.Error()).To(Succeed())
		Expect(fr.Get(timedData).Series).To(HaveLen(1))
		Expect(fr.Get(timedData).Series[0]).To(MatchSeriesDataV[int64](0, 1, 2, 3))
		Expect(fr.Get(timedIdx).Series).To(HaveLen(1))
		Expect(fr.Get(timedIdx).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12, 13)))
		Expect(iter.Close()).To(Succeed())
	})

	DescribeTable("Should give the stamps that a timed read loaded when a delete and "+
		"a rewrite of its clock land during the read", func(
		ctx SpecContext,
		reduction telem.Reduction,
		count int,
		step telem.TimeSpan,
	) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 10, 10)
		cfg := cesium.IteratorConfig{
			Bounds:    telem.TimeRangeMax,
			Channels:  []cesium.ChannelKey{timedData},
			Timed:     []cesium.ChannelKey{timedData},
			Reduction: reduction,
		}
		data := readSpan(ctx, db, cfg, false).Get(timedData).Series
		clock := readSpan(ctx, db, cesium.IteratorConfig{
			Channels:  []cesium.ChannelKey{timedIdx},
			Reduction: reduction,
		}, false)
		iter := MustSucceed(db.OpenIterator(cfg))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(ctx, wholeSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			nil,
			telem.TimeRangeMax,
		)).To(Succeed())
		// The rewritten domain covers the old one, so only its count of stamps differs.
		stamps := make([]telem.TimeStamp, count)
		for i := range stamps {
			stamps[i] = (10 * telem.SecondTS).Add(telem.TimeSpan(i) * step)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    timedTypes(),
			Channels: []cesium.ChannelKey{timedIdx},
			Clock:    timedIdx,
			Start:    stamps[0],
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(timedIdx, telem.NewSeries(stamps)),
			nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		close(fs.g.release)
		Eventually(next).Should(Receive(BeTrue()))
		fr := iter.Value()
		Expect(iter.Error()).To(Succeed())
		Expect(fr.Get(timedData).Series).To(HaveLen(len(data)))
		for i, s := range fr.Get(timedData).Series {
			Expect(s).To(MatchSeriesData(data[i]))
		}
		expectStamps(fr, timedData, clock)
		Expect(iter.Close()).To(Succeed())
	},
		Entry("with fewer stamps than the read", telem.Reduction{}, 3, 5*telem.Second),
		Entry("with more stamps than the read", telem.Reduction{}, 20, telem.Second/2),
		Entry("with fewer stamps than an averaged read",
			limitTo(3, telem.AggregationAverage), 3, 5*telem.Second),
		Entry("with fewer stamps than a decimated read",
			limitTo(3, telem.AggregationDecimate), 3, 5*telem.Second),
	)
})

// cutTimed deletes from each channel of cuts the time range in seconds that it maps to.
func cutTimed(
	ctx SpecContext,
	db *cesium.DB,
	cuts map[cesium.ChannelKey][2]telem.TimeStamp,
) {
	GinkgoHelper()
	for key, tr := range cuts {
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{key},
			nil,
			(tr[0] * telem.SecondTS).Range(tr[1]*telem.SecondTS),
		)).To(Succeed())
	}
}

// expectClockStamps expects each stamp in fr to equal the stamp that clock, a reduced
// read of timedIdx alone, holds at the same alignment, and a series of stamps in fr to
// cover each series of keys.
func expectClockStamps(fr, clock cesium.Frame, keys ...cesium.ChannelKey) {
	GinkgoHelper()
	want := make(map[telem.Alignment]telem.TimeStamp)
	for _, s := range clock.Get(timedIdx).Series {
		for j, stamp := range s.Unmarshal[telem.TimeStamp]() {
			want[s.Alignment.AddSamples(uint32(j)*s.Multiple())] = stamp
		}
	}
	held := fr.Get(timedIdx).Series
	for _, s := range held {
		for j, stamp := range s.Unmarshal[telem.TimeStamp]() {
			at := s.Alignment.AddSamples(uint32(j) * s.Multiple())
			Expect(want).To(HaveKeyWithValue(at, stamp))
		}
	}
	for _, key := range keys {
		for _, s := range fr.Get(key).Series {
			Expect(held).To(ContainElement(Satisfy(func(h telem.Series) bool {
				hb, sb := h.AlignmentBounds(), s.AlignmentBounds()
				return h.Multiple() == s.Multiple() &&
					hb.Lower <= sb.Lower && hb.Upper >= sb.Upper
			})))
		}
	}
}

var _ = Describe("Timed read of a group that two channels hold in part", func() {
	type cut = map[cesium.ChannelKey][2]telem.TimeStamp
	var db *cesium.DB
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		createTimed(ctx, db, 12, 10)
	})

	DescribeTable(
		"Should stamp each point as a reduced read of the clock does, "+
			"whatever the order of the channels",
		func(
			ctx SpecContext,
			keys []cesium.ChannelKey,
			cuts cut,
			bounds telem.TimeRange,
			seek telem.TimeStamp,
			backward bool,
		) {
			cutTimed(ctx, db, cuts)
			read := func(cfg cesium.IteratorConfig) cesium.Frame {
				GinkgoHelper()
				cfg.Bounds = bounds
				cfg.Reduction = limitTo(3, telem.AggregationAverage)
				iter := MustSucceed(db.OpenIterator(cfg))
				switch {
				case backward:
					Expect(iter.SeekLE(ctx, seek*telem.SecondTS)).To(BeTrue())
					Expect(iter.Prev(ctx, wholeSpan)).To(BeTrue())
				case seek > 0:
					Expect(iter.SeekGE(ctx, seek*telem.SecondTS)).To(BeTrue())
					Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
				default:
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
				}
				fr := iter.Value()
				Expect(iter.Close()).To(Succeed())
				return fr
			}
			fr := read(cesium.IteratorConfig{Channels: keys, Timed: keys})
			clock := read(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedIdx},
			}).Get(timedIdx).Series
			Expect(clock).To(HaveLen(1))
			data, other := fr.Get(timedData).Series, fr.Get(timedOther).Series
			Expect(data).To(HaveLen(1))
			Expect(other).To(HaveLen(1))
			Expect(other[0].AlignmentBounds()).
				To(Equal(data[0].AlignmentBounds()))
			held := fr.Get(timedIdx).Series
			Expect(held).To(HaveLen(1))
			Expect(held[0].AlignmentBounds()).
				To(Equal(data[0].AlignmentBounds()))
			Expect(held[0].Unmarshal[telem.TimeStamp]()).
				To(Equal(clock[0].Unmarshal[telem.TimeStamp]()))
		},
		Entry(
			"with the channel that holds the whole group first",
			[]cesium.ChannelKey{timedData, timedOther},
			cut{timedOther: {10, 13}},
			telem.TimeRangeMax,
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"with the channel that holds part of the group first",
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {10, 13}},
			telem.TimeRangeMax,
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"when each channel holds a different part of a group",
			[]cesium.ChannelKey{timedData, timedOther},
			cut{timedOther: {10, 13}, timedData: {19, 22}},
			telem.TimeRangeMax,
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"when each channel holds a different part of a group, in the "+
				"other order",
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {10, 13}, timedData: {19, 22}},
			telem.TimeRangeMax,
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"when the bounds of the read cut the start of the group",
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {10, 13}},
			(12*telem.SecondTS).Range(telem.TimeStampMax),
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"when the bounds of the read cut the end of the group",
			[]cesium.ChannelKey{timedData, timedOther},
			cut{timedData: {19, 22}},
			telem.TimeStamp(0).Range(20*telem.SecondTS),
			telem.TimeStamp(0),
			false,
		),
		Entry(
			"when a seek cuts the start of the group",
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {10, 13}},
			telem.TimeRangeMax,
			telem.TimeStamp(12),
			false,
		),
		Entry(
			"when a seek cuts the end of the group in a backward read",
			[]cesium.ChannelKey{timedData, timedOther},
			cut{timedData: {19, 22}},
			telem.TimeRangeMax,
			telem.TimeStamp(20),
			true,
		),
	)

	It("Should pair a whole and a late channel with the one series of their "+
		"index in a read that holds the index", func(ctx SpecContext) {
		cutTimed(ctx, db, cut{timedOther: {10, 13}})
		keys := []cesium.ChannelKey{timedOther, timedData}
		reduction := limitTo(3, telem.AggregationAverage)
		fr := readSpan(ctx, db, cesium.IteratorConfig{
			Channels:  []cesium.ChannelKey{timedOther, timedData, timedIdx},
			Reduction: reduction,
		}, false)
		index := fr.Get(timedIdx).Series
		Expect(index).To(HaveLen(1))
		for _, key := range keys {
			s := fr.Get(key).Series
			Expect(s).To(HaveLen(1))
			Expect(s[0].AlignmentBounds()).To(Equal(index[0].AlignmentBounds()))
		}
		timed := readSpan(ctx, db, cesium.IteratorConfig{
			Channels:  keys,
			Timed:     keys,
			Reduction: reduction,
		}, false)
		Expect(timed.Get(timedIdx).Series).To(HaveLen(1))
		Expect(timed.Get(timedIdx).Series[0].Unmarshal[telem.TimeStamp]()).
			To(Equal(index[0].Unmarshal[telem.TimeStamp]()))
	})

	DescribeTable(
		"Should stamp a group that two reads of a channel each hold part of "+
			"once",
		func(
			ctx SpecContext,
			aggregation telem.Aggregation,
			backward bool,
			count int,
		) {
			cutTimed(ctx, db, cut{timedData: {15, 16}})
			fr := readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedData},
				Timed:     []cesium.ChannelKey{timedData},
				Reduction: limitTo(3, aggregation),
			}, backward)
			data, held := fr.Get(timedData).Series, fr.Get(timedIdx).Series
			Expect(data).To(HaveLen(count))
			Expect(held).To(HaveLen(count))
			for j := range data {
				Expect(held[j].AlignmentBounds()).
					To(Equal(data[j].AlignmentBounds()))
			}
			expectClockStamps(fr, readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedIdx},
				Reduction: limitTo(3, aggregation),
			}, false), timedData)
		},
		Entry("in a forward read", telem.AggregationAverage, false, 2),
		Entry("in a backward read", telem.AggregationAverage, true, 2),
		Entry("with min and max", telem.AggregationMinMax, false, 2),
		Entry(
			"with min and max, read backward, where the earlier read holds "+
				"only part of the group",
			telem.AggregationMinMax,
			true,
			1,
		),
		Entry("with decimation", telem.AggregationDecimate, false, 2),
		Entry(
			"with decimation, read backward",
			telem.AggregationDecimate,
			true,
			2,
		),
	)

	DescribeTable(
		"Should stamp a group that a delete of the clock cuts as a reduced "+
			"read of the clock does",
		func(ctx SpecContext, backward bool) {
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{timedIdx, timedData, timedOther},
				nil,
				(15 * telem.SecondTS).Range(17*telem.SecondTS),
			)).To(Succeed())
			reduction := limitTo(3, telem.AggregationAverage)
			expectClockStamps(readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedData},
				Timed:     []cesium.ChannelKey{timedData},
				Reduction: reduction,
			}, backward), readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedIdx},
				Reduction: reduction,
			}, false), timedData)
		},
		Entry("in a forward read", false),
		Entry("in a backward read", true),
	)
})

// openSealed opens a DB on the pointer log with a file size cap of size, and writes 12
// samples to timedIdx and its two data channels, one second apart from 10s, in four
// commits of three samples.
func openSealed(ctx SpecContext, size telem.Size) *cesium.DB {
	GinkgoHelper()
	db := mustOpenDBOnFS(
		ctx,
		xfs.NewMem(),
		cesium.WithFileSizeCap(size),
	)
	createTimed(ctx, db, 0)
	all := []cesium.ChannelKey{timedIdx, timedData, timedOther}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Types:    timedTypes(),
		Channels: all,
		Clock:    timedIdx,
		Start:    10 * telem.SecondTS,
	}))
	for i := range int64(4) {
		stamps := make([]telem.TimeStamp, 3)
		for j := range stamps {
			stamps[j] = telem.TimeStamp(10+3*i+int64(j)) * telem.SecondTS
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(all, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries([]int64{3 * i, 3*i + 1, 3*i + 2}),
			telem.NewSeries([]float64{float64(i), float64(i), float64(i)}),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
	return db
}

var _ = Describe("Timed read of a group that a seal of the pointer log cuts", func() {
	type cut = map[cesium.ChannelKey][2]telem.TimeStamp
	DescribeTable(
		"Should stamp each point as a reduced read of the clock does",
		func(
			ctx SpecContext,
			size telem.Size,
			keys []cesium.ChannelKey,
			cuts cut,
			aggregation telem.Aggregation,
			backward bool,
		) {
			db := openSealed(ctx, size)
			cutTimed(ctx, db, cuts)
			clock := readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  []cesium.ChannelKey{timedIdx},
				Reduction: limitTo(3, aggregation),
			}, false)
			Expect(len(clock.Get(timedIdx).Series)).To(BeNumerically(">", 1))
			expectClockStamps(readSpan(ctx, db, cesium.IteratorConfig{
				Channels:  keys,
				Timed:     keys,
				Reduction: limitTo(3, aggregation),
			}, backward), clock, keys...)
		},
		Entry(
			"for one channel across the seal",
			40*telem.Byte,
			[]cesium.ChannelKey{timedData},
			cut{},
			telem.AggregationAverage,
			false,
		),
		Entry(
			"for one channel across the seal, read backward",
			40*telem.Byte,
			[]cesium.ChannelKey{timedData},
			cut{},
			telem.AggregationAverage,
			true,
		),
		Entry(
			"for one channel across the seal, with min and max",
			40*telem.Byte,
			[]cesium.ChannelKey{timedData},
			cut{},
			telem.AggregationMinMax,
			false,
		),
		Entry(
			"for one channel across the seal, with decimation",
			40*telem.Byte,
			[]cesium.ChannelKey{timedData},
			cut{},
			telem.AggregationDecimate,
			false,
		),
		Entry(
			"when the first channel holds the group only after the seal",
			40*telem.Byte,
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {10, 16}},
			telem.AggregationAverage,
			false,
		),
		Entry(
			"when the second channel holds the group only after the seal",
			40*telem.Byte,
			[]cesium.ChannelKey{timedData, timedOther},
			cut{timedOther: {10, 16}},
			telem.AggregationAverage,
			false,
		),
		Entry(
			"when the first channel holds the group only before the seal, read "+
				"backward",
			40*telem.Byte,
			[]cesium.ChannelKey{timedOther, timedData},
			cut{timedOther: {16, 22}},
			telem.AggregationAverage,
			true,
		),
		Entry(
			"when a channel holds a group only from a range that two seals bound",
			20*telem.Byte,
			[]cesium.ChannelKey{timedOther},
			cut{timedOther: {10, 13}},
			telem.AggregationMinMax,
			false,
		),
		Entry(
			"when a channel holds a group only up to a range that two seals bound, "+
				"read backward",
			20*telem.Byte,
			[]cesium.ChannelKey{timedOther},
			cut{timedOther: {16, 22}},
			telem.AggregationMinMax,
			true,
		),
	)

	It("Should cut the stamps of a group across a seal at the last seek", func(
		ctx SpecContext,
	) {
		db := openSealed(ctx, 40*telem.Byte)
		cutTimed(ctx, db, cut{timedOther: {10, 16}})
		read := func(cfg cesium.IteratorConfig) cesium.Frame {
			GinkgoHelper()
			cfg.Bounds = telem.TimeRangeMax
			cfg.Reduction = limitTo(3, telem.AggregationAverage)
			iter := MustSucceed(db.OpenIterator(cfg))
			Expect(iter.SeekGE(ctx, 15*telem.SecondTS)).To(BeTrue())
			Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			return fr
		}
		expectClockStamps(
			read(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{timedOther},
				Timed:    []cesium.ChannelKey{timedOther},
			}),
			read(cesium.IteratorConfig{Channels: []cesium.ChannelKey{timedIdx}}),
			timedOther,
		)
	})
})
