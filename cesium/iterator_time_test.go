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
	"fmt"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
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

// createTimed creates timedIdx and the two data channels it times in db, and writes
// count samples to each, one second apart, from each start in seconds.
func createTimed(
	ctx SpecContext,
	db *cesium.DB,
	count int,
	starts ...telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(db.CreateChannel(
		ctx,
		cesium.Channel{Key: timedIdx, IsIndex: true, DataType: telem.TimestampT},
		cesium.Channel{Key: timedData, Index: timedIdx, DataType: telem.Int64T},
		cesium.Channel{Key: timedOther, Index: timedIdx, DataType: telem.Float64T},
	)).To(Succeed())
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
		Expect(w.Close()).To(Succeed())
	}
}

// readWhole reads cfg over every sample of db in one Next.
func readWhole(db *cesium.DB, cfg cesium.IteratorConfig) cesium.Frame {
	GinkgoHelper()
	cfg.Bounds = telem.TimeRangeMax
	iter := MustSucceed(db.OpenIterator(cfg))
	Expect(iter.SeekFirst()).To(BeTrue())
	Expect(iter.Next(wholeSpan)).To(BeTrue())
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

// limitTo returns a limit reduction to two points per channel by aggregation.
func limitTo(aggregation telem.Aggregation) telem.Reduction {
	return telem.Reduction{Variant: telem.LimitReduction{
		PointLimit:  2,
		Aggregation: aggregation,
	}}
}

var _ = Describe("Timed read", func() {
	for name, opts := range map[string][]cesium.Option{
		"old layout":  nil,
		"pointer log": {cesium.WithPointerLog()},
	} {
		Context("On the "+name, func() {
			var db *cesium.DB
			BeforeEach(func(ctx SpecContext) {
				db = mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
				createTimed(ctx, db, 10, 10, 30)
			})

			DescribeTable("Should give the stamps of each series of a timed channel "+
				"as a read of its clock gives them", func(reduction telem.Reduction) {
				expectStamps(
					readWhole(db, cesium.IteratorConfig{
						Channels:  []cesium.ChannelKey{timedData},
						Timed:     []cesium.ChannelKey{timedData},
						Reduction: reduction,
					}),
					timedData,
					readWhole(db, cesium.IteratorConfig{
						Channels:  []cesium.ChannelKey{timedIdx},
						Reduction: reduction,
					}),
				)
			},
				Entry("with no reduction", telem.Reduction{}),
				Entry("at a stride", telem.Reduction{
					Variant: telem.StrideReduction{Factor: 3},
				}),
				Entry("reduced to the minimum and maximum of each group",
					limitTo(telem.AggregationMinMax)),
				Entry("reduced to the average of each group",
					limitTo(telem.AggregationAverage)),
				Entry("decimated", limitTo(telem.AggregationDecimate)),
			)

			It("Should give the stamps of two timed channels on one clock once",
				func() {
					timed := readWhole(db, cesium.IteratorConfig{
						Channels: []cesium.ChannelKey{timedData, timedOther},
						Timed:    []cesium.ChannelKey{timedData, timedOther},
					})
					clock := readWhole(db, cesium.IteratorConfig{
						Channels: []cesium.ChannelKey{timedIdx},
					})
					expectStamps(timed, timedData, clock)
					expectStamps(timed, timedOther, clock)
				})

			It("Should give no stamps when no channel is timed", func() {
				fr := readWhole(db, cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedData},
				})
				Expect(fr.Get(timedData).Series).ToNot(BeEmpty())
				Expect(fr.Get(timedIdx).Series).To(BeEmpty())
			})

			It("Should give the stamps of the samples that a delete at the start of a "+
				"domain leaves", func(ctx SpecContext) {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{timedIdx, timedData, timedOther},
					(10 * telem.SecondTS).Range(13*telem.SecondTS),
				)).To(Succeed())
				timed := readWhole(db, cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedData},
					Timed:    []cesium.ChannelKey{timedData},
				})
				expectStamps(timed, timedData, readWhole(db, cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedIdx},
				}))
				first := timed.Get(timedIdx).Series[0]
				Expect(first.Unmarshal[telem.TimeStamp]()[0]).
					To(Equal(13 * telem.SecondTS))
				Expect(timed.Get(timedData).Series[0].Unmarshal[int64]()[0]).
					To(Equal(int64(3)))
			})

			It("Should give the stamps of each chunk of a chunked read", func() {
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:        telem.TimeRangeMax,
					Channels:      []cesium.ChannelKey{timedData},
					Timed:         []cesium.ChannelKey{timedData},
					AutoChunkSize: 4,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				var stamps []telem.TimeStamp
				for iter.Next(cesium.AutoSpan) {
					fr := iter.Value()
					data, time := fr.Get(timedData).Series, fr.Get(timedIdx).Series
					Expect(time).To(HaveLen(len(data)))
					for i := range data {
						Expect(time[i].AlignmentBounds()).
							To(Equal(data[i].AlignmentBounds()))
						stamps = append(stamps, time[i].Unmarshal[telem.TimeStamp]()...)
					}
				}
				Expect(iter.Close()).To(Succeed())
				want := make([]telem.TimeStamp, 0, 20)
				for _, s := range readWhole(db, cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedIdx},
				}).Get(timedIdx).Series {
					want = append(want, s.Unmarshal[telem.TimeStamp]()...)
				}
				Expect(want).To(HaveLen(20))
				Expect(stamps).To(Equal(want))
			})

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
				Entry("of an index", cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedIdx},
					Timed:    []cesium.ChannelKey{timedIdx},
				}, fmt.Sprintf("channel <%d>: timed channel is an index", timedIdx)),
				Entry("of a channel whose index the read reads", cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{timedIdx, timedData},
					Timed:    []cesium.ChannelKey{timedData},
				}, fmt.Sprintf(
					"channel <%d>: index <%d> of the timed channel is a channel of "+
						"the read",
					timedData,
					timedIdx,
				)),
			)
		})
	}

	It("Should fail a timed read whose stamps a delete removes during the read with "+
		"an error of the channel that holds an error of its clock", func(
		ctx SpecContext,
	) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 10, 10)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{timedData},
			Timed:    []cesium.ChannelKey{timedData},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(wholeSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			telem.TimeRangeMax,
		)).To(Succeed())
		close(fs.g.release)
		Eventually(next).Should(Receive(BeFalse()))
		msg := fmt.Sprintf(
			"channel <%d>: channel <%d>: has no stamps for the samples in %s",
			timedData,
			timedIdx,
			(10 * telem.SecondTS).Range(19*telem.SecondTS+1),
		)
		Expect(iter.Error()).To(MatchError(msg))
		dataErr := MustBeOk(errors.AsType[cesium.ChannelError](iter.Error()))
		Expect(dataErr.Key).To(Equal(timedData))
		clockErr := MustBeOk(errors.AsType[cesium.ChannelError](dataErr.Err))
		Expect(clockErr.Key).To(Equal(timedIdx))
		Expect(iter.Close()).To(MatchError(msg))
	})

	It("Should give the stamps of a timed read whose clock domain a commit extends "+
		"during the read", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 0)
		keys := []cesium.ChannelKey{timedIdx, timedData, timedOther}
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			ints := make([]int64, len(seconds))
			for j, s := range seconds {
				ints[j] = int64(s)
			}
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(ints),
				telem.NewSeries(make([]float64, len(seconds))),
			})
		}
		w := MustOpen(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    timedIdx,
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, frame(10, 11), nil))
		MustSucceed2(w.Commit(ctx, nil))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{timedData},
			Timed:    []cesium.ChannelKey{timedData},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(wholeSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		MustSucceed2(w.Write(ctx, frame(12, 13), nil))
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
			To(MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS))
		Expect(iter.Close()).To(Succeed())
	})

	It("Should fail a timed read whose clock domain a delete cuts at the start "+
		"during the read", func(ctx SpecContext) {
		fs := newReadGateFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		createTimed(ctx, db, 10, 10)
		// The cut leaves enough stamps for a chunk of 4 samples, so the size check
		// alone does not fail the read.
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{timedData},
			Timed:         []cesium.ChannelKey{timedData},
			AutoChunkSize: 4,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		fs.arm(strconv.Itoa(int(timedData)) + "/")
		next := make(chan bool, 1)
		go func() { next <- iter.Next(cesium.AutoSpan) }()
		Eventually(fs.g.entered).Should(BeClosed())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{timedIdx, timedData, timedOther},
			(10 * telem.SecondTS).Range(11*telem.SecondTS),
		)).To(Succeed())
		close(fs.g.release)
		Eventually(next).Should(Receive(BeFalse()))
		msg := fmt.Sprintf(
			"channel <%d>: channel <%d>: has no stamps for the samples in ",
			timedData,
			timedIdx,
		)
		Expect(iter.Error()).To(MatchError(ContainSubstring(msg)))
		Expect(iter.Close()).To(MatchError(ContainSubstring(msg)))
	})
})

var _ = Describe("Timed read of a group that two channels hold in part", func() {
	// cut maps a channel to the time range in seconds that a delete removes from it.
	type cut map[cesium.ChannelKey][2]telem.TimeStamp
	DescribeTable(
		"Should stamp each point as a reduced read of the clock does, whatever the "+
			"order of the channels",
		func(
			ctx SpecContext,
			keys []cesium.ChannelKey,
			cuts cut,
			bounds telem.TimeRange,
			seek telem.TimeStamp,
			backward bool,
		) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			createTimed(ctx, db, 12, 10)
			for key, tr := range cuts {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{key},
					(tr[0] * telem.SecondTS).Range(tr[1]*telem.SecondTS),
				)).To(Succeed())
			}
			read := func(cfg cesium.IteratorConfig) cesium.Frame {
				cfg.Bounds = bounds
				cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
					PointLimit:  3,
					Aggregation: telem.AggregationAverage,
				}}
				iter := MustSucceed(db.OpenIterator(cfg))
				switch {
				case backward:
					Expect(iter.SeekLE(seek * telem.SecondTS)).To(BeTrue())
					Expect(iter.Prev(wholeSpan)).To(BeTrue())
				case seek > 0:
					Expect(iter.SeekGE(seek * telem.SecondTS)).To(BeTrue())
					Expect(iter.Next(wholeSpan)).To(BeTrue())
				default:
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(wholeSpan)).To(BeTrue())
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
			Expect(other[0].AlignmentBounds()).To(Equal(data[0].AlignmentBounds()))
			held := fr.Get(timedIdx).Series
			Expect(held).To(HaveLen(1))
			Expect(held[0].AlignmentBounds()).To(Equal(data[0].AlignmentBounds()))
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
			"when each channel holds a different part of a group, in the other order",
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

	DescribeTable(
		"Should stamp a group that two reads of a channel each hold part of once",
		func(ctx SpecContext, backward bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			createTimed(ctx, db, 12, 10)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{timedData},
				(15 * telem.SecondTS).Range(16*telem.SecondTS),
			)).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{timedData},
				Timed:    []cesium.ChannelKey{timedData},
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					PointLimit:  3,
					Aggregation: telem.AggregationAverage,
				}},
			}))
			if backward {
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(wholeSpan)).To(BeTrue())
			} else {
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(wholeSpan)).To(BeTrue())
			}
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			data, held := fr.Get(timedData).Series, fr.Get(timedIdx).Series
			Expect(data).To(HaveLen(2))
			Expect(held).To(HaveLen(2))
			var stamps []telem.TimeStamp
			for j := range data {
				Expect(held[j].AlignmentBounds()).To(Equal(data[j].AlignmentBounds()))
				stamps = append(stamps, held[j].Unmarshal[telem.TimeStamp]()...)
			}
			Expect(stamps).To(Equal([]telem.TimeStamp{
				11500 * telem.MillisecondTS,
				15500 * telem.MillisecondTS,
				19500 * telem.MillisecondTS,
			}))
		},
		Entry("in a forward read", false),
		Entry("in a backward read", true),
	)
})
