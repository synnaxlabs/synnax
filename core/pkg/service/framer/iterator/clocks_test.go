// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The clocks that storage picks", func() {
	const count = 100
	// clock is the first clock that storage picks, the clock of the sensor.
	clock := firstClock
	var (
		node        testutil.Node
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
		sensor      channel.Channel
		values      []float32
	)
	// write stores samples to each of chs at stamps in one session, and returns the
	// clock that storage picks for them.
	write := func(
		ctx SpecContext,
		stamps []telem.TimeStamp,
		samples []float32,
		chs ...channel.Channel,
	) cesium.ChannelKey {
		GinkgoHelper()
		keys := make([]cesium.ChannelKey, len(chs))
		types := make(map[cesium.ChannelKey]telem.DataType, len(chs))
		for i, ch := range chs {
			keys[i] = uint32(ch.Key())
			types[keys[i]] = telem.Float32T
		}
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Start:  stamps[0],
			Types:  types,
		}))
		Expect(w.Clocks()).To(HaveLen(1))
		on := w.Clocks()[0]
		fr := telem.UnaryFrame(on, telem.NewSeries(stamps))
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeries(samples))
		}
		MustSucceed2(w.Write(ctx, fr, nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		return on
	}
	// store creates the channel name, and writes samples to it at stamps on a clock
	// that storage picks.
	store := func(
		ctx SpecContext,
		name string,
		stamps []telem.TimeStamp,
		samples []float32,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Handle: name, DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
		write(ctx, stamps, samples, ch)
		return ch
	}
	BeforeEach(func(ctx SpecContext) {
		layer := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{ClockKeys: newClockKeys()},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer.Layer})
		iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
		creator.DB, creator.Channel = node.DB, channelSvc
		stamps := make([]telem.TimeStamp, count)
		values = make([]float32, count)
		for i := range count {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			values[i] = float32(i + 1)
		}
		sensor = store(ctx, "clocked_sensor", stamps, values)
	})
	// readAll reads cfg in Next calls of span until none is left, and returns the
	// frames of the read in one frame.
	readAll := func(
		ctx SpecContext,
		cfg iterator.Config,
		span telem.TimeSpan,
	) framer.Frame {
		GinkgoHelper()
		iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
		var fr framer.Frame
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(span) {
			fr = fr.Extend(iter.Value())
		}
		Expect(iter.Close()).To(Succeed())
		return fr
	}
	// doubled creates a calculation that doubles the sensor.
	doubled := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "doubled_clocked_sensor",
			DataType:   telem.Float32T,
			Expression: "return clocked_sensor * 2",
		}))
	}
	// twice returns each value of values times 2.
	twice := func() []float32 {
		out := make([]float32, len(values))
		for i, v := range values {
			out[i] = 2 * v
		}
		return out
	}

	It("Should read its series with the stamps of its clock", func(ctx SpecContext) {
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{sensor.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(
			merged(fr.Get(sensor.Key()).Series).Unmarshal[float32](),
		).To(Equal(values))
		stamps := fr.TimeOf(sensor.Key())
		Expect(stamps.Len()).To(Equal(int64(count)))
		Expect(stamps.Series[0].ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
	})

	It("Should run a calculation on its history", func(ctx SpecContext) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal(twice()))
		stamps := fr.TimeOf(calc.Key())
		Expect(stamps.Len()).To(Equal(int64(count)))
		Expect(stamps.Series[0].Clock).To(Equal(uint32(clock)))
		Expect(stamps.Series[0].ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
	})

	It("Should pace a calculation on its history in chunks", func(ctx SpecContext) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:      channel.Keys{calc.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 7,
		}, iterator.AutoSpan)
		Expect(len(fr.Get(calc.Key()).Series)).To(BeNumerically(">", 1))
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal(twice()))
	})

	It("Should reduce it beside a calculation in a limited read", func(
		ctx SpecContext,
	) {
		calc := doubled(ctx)
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{sensor.Key(), calc.Key()},
			Bounds: telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationMinMax,
				PointLimit:  10,
			}},
		}, telem.TimeSpanMax)
		reduced := fr.Get(sensor.Key())
		Expect(reduced.Len()).To(BeNumerically("<", count))
		Expect(reduced.Series[0].Multiple()).To(BeNumerically(">", 1))
		Expect(fr.TimeOf(sensor.Key()).Len()).To(Equal(reduced.Len()))
		Expect(fr.Get(calc.Key()).Len()).To(BeNumerically("<", count))
	})

	It("Should send the time of two calculations on its history once", func(
		ctx SpecContext,
	) {
		calc := doubled(ctx)
		tripled := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "tripled_clocked_sensor",
			Expression: "return clocked_sensor * 3",
		}))
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key(), tripled.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(fr.Get(calc.Key()).Len()).To(Equal(int64(count)))
		Expect(fr.Get(tripled.Key()).Len()).To(Equal(int64(count)))
		Expect(fr.Get(clock).Len()).To(Equal(int64(count)))
	})

	It("Should hold the sample before the start of a read of a calculation joined on "+
		"another clock", func(ctx SpecContext) {
		store(ctx, "clocked_slow", stampsAt(2, 5, 8), []float32{20, 50, 80})
		MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "clocked_scaled",
			Expression: "return clocked_slow * 2",
		}))
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "clocked_joined",
			Expression: "return clocked_sensor + clocked_scaled",
			Primary:    new(sensor.Key()),
		}))
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key()},
			Bounds: telem.TimeRange{Start: secs(3), End: secs(10)},
		}, iterator.AutoSpan)
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal([]float32{43, 44, 105, 106, 107, 168, 169}))
		Expect(
			merged(fr.TimeOf(calc.Key()).Series).Unmarshal[telem.TimeStamp](),
		).To(Equal(stampsAt(span(3, 9)...)))
	})

	It(
		"Should hold the newest sample before the start of a read of an input that moved "+
			"to another clock",
		func(ctx SpecContext) {
			// The samples before the start of the read lie on both clocks. beside goes
			// on with the first clock past the start of the second session of moved, so
			// that session cannot continue it.
			moved := channel.Channel{Handle: "clocked_moved", DataType: telem.Float32T}
			channeltestutil.Create(ctx, node.DB, channelSvc, &moved)
			beside := channel.Channel{
				Handle:   "clocked_beside",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &beside)
			before := write(ctx, stampsAt(span(1.5, 5.5)...),
				[]float32{100, 200, 300, 400, 500}, moved, beside)
			Expect(write(ctx, stampsAt(20), []float32{1}, beside)).To(Equal(before))
			Expect(
				write(ctx, stampsAt(6.5, 7.5, 10.5), []float32{600, 700, 1000}, moved),
			).
				ToNot(Equal(before))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "clocked_across",
				Expression: "return clocked_sensor + clocked_moved",
				Primary:    new(sensor.Key()),
			}))
			fr := readAll(ctx, iterator.Config{
				Keys:   channel.Keys{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(8), End: secs(13)},
			}, iterator.AutoSpan)
			Expect(
				merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
			).To(Equal([]float32{708, 709, 710, 1011, 1012}))
			Expect(
				merged(fr.TimeOf(calc.Key()).Series).Unmarshal[telem.TimeStamp](),
			).To(Equal(stampsAt(span(8, 12)...)))
		},
	)

	It("Should give an output for each sample of two channels of one session", func(
		ctx SpecContext,
	) {
		pair := []channel.Channel{
			{Handle: "clocked_pair_a", DataType: telem.Float32T},
			{Handle: "clocked_pair_b", DataType: telem.Float32T},
		}
		for i := range pair {
			channeltestutil.Create(ctx, node.DB, channelSvc, &pair[i])
		}
		write(ctx, stampsAt(1, 2, 3, 4), []float32{1, 2, 3, 4}, pair...)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "clocked_pair_sum",
			Expression: "return clocked_pair_a + clocked_pair_b * 10",
		}))
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key()},
			Bounds: telem.TimeRangeMax,
		}, telem.TimeSpanMax)
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal([]float32{11, 22, 33, 44}))
		Expect(
			merged(fr.TimeOf(calc.Key()).Series).Unmarshal[telem.TimeStamp](),
		).To(Equal(stampsAt(1, 2, 3, 4)))
	})

	It("Should give each stamp once to a calculation joined on its own input", func(
		ctx SpecContext,
	) {
		calc := doubled(ctx)
		nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "clocked_nested",
			Expression: "return doubled_clocked_sensor + clocked_sensor",
			Primary:    new(calc.Key()),
		}))
		fr := readAll(ctx, iterator.Config{
			Keys:      channel.Keys{calc.Key(), nested.Key()},
			Bounds:    telem.TimeRange{Start: secs(50), End: secs(56)},
			ChunkSize: 2,
		}, iterator.AutoSpan)
		Expect(
			merged(fr.Get(nested.Key()).Series).Unmarshal[float32](),
		).To(Equal([]float32{150, 153, 156, 159, 162, 165}))
		Expect(
			merged(fr.Get(clock).Series).Unmarshal[telem.TimeStamp](),
		).To(Equal(stampsAt(span(50, 55)...)))
		for _, s := range fr.Entries() {
			Expect(s.Clock).To(Equal(uint32(clock)))
		}
	})

	It(
		"Should follow its input to another clock in a calculation of a calculation",
		func(
			ctx SpecContext,
		) {
			// beside goes on with the first clock past the start of the second session
			// of moved, so that session cannot continue it.
			moved := channel.Channel{
				Handle:   "clocked_nested_moved",
				DataType: telem.Float32T,
			}
			beside := channel.Channel{
				Handle:   "clocked_nested_beside",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &moved)
			channeltestutil.Create(ctx, node.DB, channelSvc, &beside)
			before := write(ctx, stampsAt(1, 2, 3), []float32{1, 2, 3}, moved, beside)
			Expect(write(ctx, stampsAt(20), []float32{1}, beside)).To(Equal(before))
			after := write(ctx, stampsAt(4, 5), []float32{4, 5}, moved)
			Expect(after).ToNot(Equal(before))
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "clocked_moved_doubled",
				Expression: "return clocked_nested_moved * 2",
			}))
			nested := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "clocked_moved_nested",
				Expression: "return clocked_moved_doubled + 1",
			}))
			fr := readAll(ctx, iterator.Config{
				Keys:   channel.Keys{nested.Key()},
				Bounds: telem.TimeRangeMax,
			}, telem.TimeSpanMax)
			Expect(fr.Get(nested.Key()).Series).To(HaveExactElements(
				MatchSeriesDataV[float32](3, 5, 7),
				MatchSeriesDataV[float32](9, 11),
			))
			Expect(fr.Get(channel.Key(before)).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeries(stampsAt(1, 2, 3)))))
			Expect(fr.Get(channel.Key(after)).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeries(stampsAt(4, 5)))))
		},
	)

	It("Should reduce a calculation and its time by the groups of its primary", func(
		ctx SpecContext,
	) {
		// The dense input has ten times the samples of the sensor, so its groups are
		// larger.
		stamps := make([]telem.TimeStamp, 10*count)
		for i := range stamps {
			stamps[i] = telem.SecondTS + telem.TimeStamp(i)*100*telem.MillisecondTS
		}
		store(ctx, "clocked_dense", stamps, make([]float32, len(stamps)))
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     "clocked_reduced",
			Expression: "return clocked_sensor + clocked_dense",
			Primary:    new(sensor.Key()),
		}))
		fr := readAll(ctx, iterator.Config{
			Keys:   channel.Keys{calc.Key()},
			Bounds: telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.LimitReduction{
				Aggregation: telem.AggregationMinMax,
				PointLimit:  10,
			}},
		}, telem.TimeSpanMax)
		reduced, time := fr.Get(calc.Key()), fr.Get(clock)
		Expect(reduced.Len()).To(BeNumerically("<", count))
		Expect(time.Len()).To(Equal(reduced.Len()))
		Expect(time.Series[0].Multiple()).To(Equal(reduced.Series[0].Multiple()))
	})

	// pairSum creates two channels and a calculation of the first plus ten times the
	// second.
	pairSum := func(
		ctx SpecContext,
		prefix string,
	) (a, b, calc channel.Channel) {
		GinkgoHelper()
		a = channel.Channel{Handle: prefix + "_a", DataType: telem.Float32T}
		b = channel.Channel{Handle: prefix + "_b", DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, &a)
		channeltestutil.Create(ctx, node.DB, channelSvc, &b)
		calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Handle:     prefix + "_sum",
			Expression: fmt.Sprintf("return %s_a + %s_b * 10", prefix, prefix),
		}))
		return a, b, calc
	}
	// expectOutputs reads all of calc in chunks of chunk and expects values at stamps.
	expectOutputs := func(
		ctx SpecContext,
		calc channel.Channel,
		chunk int64,
		stamps []telem.TimeStamp,
		values []float32,
	) {
		GinkgoHelper()
		fr := readAll(ctx, iterator.Config{
			Keys:      channel.Keys{calc.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: chunk,
		}, iterator.AutoSpan)
		Expect(
			merged(fr.Get(calc.Key()).Series).Unmarshal[float32](),
		).To(Equal(values))
		Expect(
			merged(fr.TimeOf(calc.Key()).Series).Unmarshal[telem.TimeStamp](),
		).To(Equal(stamps))
	}

	DescribeTable(
		"Should give an output for each stamp of two inputs that move to another clock "+
			"together",
		func(ctx SpecContext, chunk int64) {
			a, b, calc := pairSum(ctx, "together")
			beside := channel.Channel{
				Handle:   "together_beside",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &beside)
			// beside goes on with the first clock past the start of the second session
			// of the inputs, so that session cannot continue it.
			before := write(ctx, stampsAt(1, 2, 3), []float32{1, 2, 3}, a, b, beside)
			Expect(write(ctx, stampsAt(20), []float32{1}, beside)).To(Equal(before))
			Expect(write(ctx, stampsAt(4, 5, 6), []float32{4, 5, 6}, a, b)).
				ToNot(Equal(before))
			expectOutputs(
				ctx,
				calc,
				chunk,
				stampsAt(span(1, 6)...),
				[]float32{11, 22, 33, 44, 55, 66},
			)
		},
		Entry("in one chunk", int64(100)),
		Entry("in chunks", int64(2)),
	)

	DescribeTable(
		"Should hold the last sample of an input where only the other one on its clock "+
			"has samples",
		func(ctx SpecContext, chunk int64) {
			a, b, calc := pairSum(ctx, "sparse")
			on := write(ctx, stampsAt(1, 2), []float32{1, 2}, a, b)
			Expect(write(ctx, stampsAt(3, 4, 5), []float32{3, 4, 5}, a)).To(Equal(on))
			Expect(write(ctx, stampsAt(6), []float32{6}, a, b)).To(Equal(on))
			expectOutputs(
				ctx,
				calc,
				chunk,
				stampsAt(span(1, 6)...),
				[]float32{11, 22, 23, 24, 25, 66},
			)
		},
		Entry("in one chunk", int64(100)),
		Entry("in chunks", int64(2)),
	)

	DescribeTable(
		"Should send each sample of a timestamp channel once in a read with a "+
			"calculation whose primary it is, and the calculation at its times",
		func(ctx SpecContext, chunk int64, ownClock bool) {
			ch := channel.Channel{Handle: "timestamps", DataType: telem.TimestampT}
			channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
			samples := stampsAt(span(1, 6)...)
			at := samples
			if ownClock {
				storeOnIndex(
					ctx,
					node,
					ch,
					at[0],
					[]channel.Channel{ch},
					telem.NewSeries(samples),
				)
			} else {
				at = stampsAt(span(11, 16)...)
				writeSamples(
					ctx,
					node,
					channel.Keys{ch.Key()},
					telem.NewSeries(at),
					telem.NewSeries(samples),
				)
			}
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "timestamp_seconds",
				Expression: "return f32(timestamps) / 1000000000.0",
				Primary:    new(ch.Key()),
			}))
			fr := readAll(ctx, iterator.Config{
				Keys:      channel.Keys{ch.Key(), calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: chunk,
			}, iterator.AutoSpan)
			Expect(merged(fr.Get(ch.Key()).Series).Unmarshal[telem.TimeStamp]()).
				To(Equal(samples))
			Expect(merged(fr.Get(calc.Key()).Series).Unmarshal[float32]()).
				To(Equal([]float32{1, 2, 3, 4, 5, 6}))
			Expect(merged(fr.TimeOf(calc.Key()).Series).Unmarshal[telem.TimeStamp]()).
				To(Equal(at))
		},
		Entry("samples that are their own clock, in one chunk", int64(100), true),
		Entry("samples that are their own clock, in chunks", int64(2), true),
		Entry("samples on a clock that storage picks, in one chunk", int64(100), false),
		Entry("samples on a clock that storage picks, in chunks", int64(2), false),
	)

	DescribeTable(
		"Should return true from each Next over samples of the primary, with no output "+
			"before the other input has a sample",
		func(ctx SpecContext, clocks int) {
			a := channel.Channel{Handle: "waiting_a", DataType: telem.Float32T}
			b := channel.Channel{Handle: "waiting_b", DataType: telem.Float32T}
			beside := channel.Channel{
				Handle:   "waiting_beside",
				DataType: telem.Float32T,
			}
			for _, ch := range []*channel.Channel{&a, &b, &beside} {
				channeltestutil.Create(ctx, node.DB, channelSvc, ch)
			}
			first := write(ctx, stampsAt(1, 2), []float32{1, 2}, a, beside)
			if clocks > 1 {
				Expect(write(ctx, stampsAt(20), []float32{1}, beside)).To(Equal(first))
			}
			second := write(ctx, stampsAt(4), []float32{4}, a)
			Expect(channel.Keys{channel.Key(first), channel.Key(second)}.Unique()).
				To(HaveLen(clocks))
			Expect(write(ctx, stampsAt(6), []float32{6}, a, b)).To(Equal(second))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "waiting_sum",
				Expression: "return waiting_a + waiting_b * 10",
				Primary:    new(a.Key()),
			}))
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   channel.Keys{calc.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			sampled := make([]bool, 6)
			outputs := make([]telem.Series, 0, 1)
			for i := range sampled {
				sampled[i] = iter.Next(telem.Second)
				outputs = append(outputs, iter.Value().Get(calc.Key()).Series...)
			}
			Expect(iter.Close()).To(Succeed())
			Expect(sampled).To(Equal([]bool{true, true, false, true, false, true}))
			Expect(outputs).To(ConsistOf(MatchSeriesDataV[float32](66)))
		},
		Entry("on one clock", 1),
		Entry("on a clock that changes", 2),
	)

	Describe("Group sizes of a limited read beside a calculation", func() {
		const limit = 10
		// readLimited reads ch beside a calculation in an average of about limit
		// points, and returns the series of ch.
		readLimited := func(ctx SpecContext, ch channel.Channel) []telem.Series {
			GinkgoHelper()
			return readAll(ctx, iterator.Config{
				Keys:   channel.Keys{ch.Key(), doubled(ctx).Key()},
				Bounds: telem.TimeRangeMax,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationAverage,
					PointLimit:  limit,
				}},
			}, telem.TimeSpanMax).Get(ch.Key()).Series
		}

		It(
			"Should count the samples of the channel, not those of the index that it had "+
				"in v0.62",
			func(ctx SpecContext) {
				index, data := createIndexedPair(ctx, node, channelSvc, "limited_old")
				node.Storage.TS.SetRecordedClocks(
					[]cesium.ChannelKey{uint32(index.Key())},
				)
				DeferCleanup(func() { node.Storage.TS.SetRecordedClocks(nil) })
				storeOnIndex(
					ctx,
					node,
					index,
					telem.SecondTS,
					[]channel.Channel{index, data},
					telem.NewSeriesSecondsTSV(1, 2),
					telem.NewSeriesV[float32](1, 2),
				)
				write(ctx, stampsAt(span(10, 109)...), make([]float32, 100), data)
				series := readLimited(ctx, data)
				Expect(series).ToNot(BeEmpty())
				Expect(series).To(HaveEach(HaveField("AlignmentMultiple", uint32(10))))
			},
		)

		DescribeTable("Should count the samples on the busiest clock of the channel",
			func(ctx SpecContext, first, second int) {
				ch := channel.Channel{Handle: "limited_moved", DataType: telem.Float32T}
				beside := channel.Channel{
					Handle:   "limited_beside",
					DataType: telem.Float32T,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
				channeltestutil.Create(ctx, node.DB, channelSvc, &beside)
				before := write(
					ctx,
					stampsAt(span(1, float64(first))...),
					make([]float32, first),
					ch,
					beside,
				)
				Expect(write(ctx, stampsAt(1000), []float32{1}, beside)).
					To(Equal(before))
				Expect(write(
					ctx,
					stampsAt(span(200, float64(199+second))...),
					make([]float32, second),
					ch,
				)).ToNot(Equal(before))
				series := readLimited(ctx, ch)
				Expect(series).ToNot(BeEmpty())
				Expect(series).To(HaveEach(HaveField("AlignmentMultiple", uint32(10))))
			},
			Entry("its last one", 20, 100),
			Entry("its first one", 99, 20),
		)
	})
})
