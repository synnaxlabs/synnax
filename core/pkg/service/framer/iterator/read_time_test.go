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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Read time", func() {
	var (
		node        testutil.Node
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		// clock is the clock of d1 and d2.
		clock          channel.Key
		beside, d1, d2 *channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		iteratorSvc, channelSvc, _ = openServices(ctx, node)
		d1 = &channel.Channel{
			Handle:     "breaker_d1",
			DataType: telem.Float32T,
		}
		d2 = &channel.Channel{
			Handle:     "breaker_d2",
			DataType: telem.Float32T,
		}
		beside = &channel.Channel{
			Handle:     "breaker_beside",
			DataType: telem.Float32T,
		}
		for _, ch := range []*channel.Channel{beside, d1, d2} {
			channeltestutil.Create(ctx, node.DB, channelSvc, ch)
		}
		// d1 holds samples at 1 to 3 seconds, and d2 at 10 to 12 seconds. Each session
		// also writes beside, so one clock holds all six stamps.
		write := func(data channel.Key, s telem.TimeStamp) channel.Key {
			GinkgoHelper()
			return writeSamples(
				ctx,
				node,
				channel.Keys{beside.Key(), data},
				telem.NewSeriesSecondsTSV(s, s+1, s+2),
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			)
		}
		clock = write(d1.Key(), 1)
		Expect(write(d2.Key(), 10)).To(Equal(clock))
	})

	It("Should read the time of the latest samples of a data channel", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:      channel.Keys{d1.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 3,
		}))
		Expect(iter.SeekLast()).To(BeTrue())
		Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		values := fr.Get(d1.Key()).Series
		Expect(values).To(HaveLen(1))
		stamps := fr.Get(clock).Series
		Expect(stamps).ToNot(BeEmpty())
		bounds := make([]telem.AlignmentBounds, 0, len(stamps))
		for _, s := range stamps {
			bounds = append(bounds, s.AlignmentBounds())
		}
		Expect(bounds).To(ContainElement(values[0].AlignmentBounds()))
	})

	It("Should read the time of a chunk past Cesium's default chunk of stamps", func(
		ctx SpecContext,
	) {
		const n = 100_001
		data := &channel.Channel{
			Handle:     "long_data",
			DataType: telem.Float32T,
		}
		channeltestutil.Create(ctx, node.DB, channelSvc, data)
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = 100*telem.SecondTS + telem.TimeStamp(i)
		}
		keys := channel.Keys{data.Key()}
		long := writeSamples(
			ctx,
			node,
			keys,
			telem.NewSeries(stamps),
			telem.NewSeries(make([]float32, n)),
		)
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:      channel.Keys{data.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 2 * n,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(data.Key()).Len()).To(BeEquivalentTo(n))
		Expect(fr.Get(long).Len()).To(BeEquivalentTo(n))
	})

	It("Should read the time of a strided chunk at the stride of its data", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:      channel.Keys{d1.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 3,
			Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: 2}},
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		values := fr.Get(d1.Key()).Series
		Expect(values).To(HaveLen(1))
		Expect(values[0].AlignmentMultiple).To(BeEquivalentTo(2))
		stamps := fr.Get(clock).Series
		Expect(stamps).To(HaveLen(1))
		Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
		Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 3)))
	})

	DescribeTable("Should read the time of a limited read that sends a chunk size",
		func(ctx SpecContext, agg telem.Aggregation, expected telem.Series) {
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      channel.Keys{d1.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: agg,
					PointLimit:  4,
				}},
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			values := fr.Get(d1.Key()).Series
			Expect(values).To(HaveLen(1))
			Expect(values[0].AlignmentMultiple).To(BeEquivalentTo(2))
			stamps := fr.Get(clock).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			Expect(stamps[0].AlignmentMultiple).To(BeEquivalentTo(2))
			Expect(stamps[0]).To(MatchSeriesData(expected))
		},
		// The six stamps of its clock set the group size, so d1's three samples make
		// one group of four for min/max and groups of two for an average.
		Entry(
			"min/max",
			telem.AggregationMinMax,
			telem.NewSeriesSecondsTSV(1, 3),
		),
		Entry(
			"average",
			telem.AggregationAverage,
			telem.NewSeries([]telem.TimeStamp{
				1500 * telem.MillisecondTS,
				3 * telem.SecondTS,
			}),
		),
	)

	It("Should read the time of the earliest samples of a data channel", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
			Keys:      channel.Keys{d2.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 3,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		values := fr.Get(d2.Key()).Series
		Expect(values).To(HaveLen(1))
		stamps := fr.Get(clock).Series
		Expect(stamps).ToNot(BeEmpty())
		bounds := make([]telem.AlignmentBounds, 0, len(stamps))
		for _, s := range stamps {
			bounds = append(bounds, s.AlignmentBounds())
		}
		Expect(bounds).To(ContainElement(values[0].AlignmentBounds()))
	})

	It(
		"Should read the latest samples of a requested index beside a key it times, for "+
			"samples that v0.62 stored",
		func(ctx SpecContext) {
			index, old := createIndexedPair(ctx, node, channelSvc, "breaker_old")
			storeOnIndex(
				ctx,
				node,
				index,
				telem.SecondTS,
				[]channel.Channel{index, old},
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			)
			storeOnIndex(
				ctx,
				node,
				index,
				10*telem.SecondTS,
				[]channel.Channel{index},
				telem.NewSeriesSecondsTSV(10, 11, 12),
			)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      channel.Keys{index.Key(), old.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			values := fr.Get(old.Key()).Series
			Expect(values).To(HaveLen(1))
			Expect(values[0]).To(MatchSeriesDataV[float32](1, 2, 3))
			stamps := fr.Get(index.Key()).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
		},
	)

	It("Should read the time of two clocks whose series share alignment bounds",
		func(ctx SpecContext) {
			data := &channel.Channel{
				Handle:     "other_data",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, data)
			keys := channel.Keys{data.Key()}
			other := writeSamples(
				ctx,
				node,
				keys,
				telem.NewSeriesSecondsTSV(20, 21, 22),
				telem.NewSeriesV[float32](4, 5, 6),
			)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      channel.Keys{d1.Key(), data.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			Expect(other).ToNot(Equal(clock))
			for on, key := range map[channel.Key]channel.Key{
				clock: d1.Key(),
				other: data.Key(),
			} {
				values := fr.Get(key).Series
				Expect(values).To(HaveLen(1))
				stamps := fr.Get(on).Series
				bounds := make([]telem.AlignmentBounds, 0, len(stamps))
				for _, s := range stamps {
					bounds = append(bounds, s.AlignmentBounds())
				}
				Expect(bounds).To(ContainElement(values[0].AlignmentBounds()))
			}
		},
	)

	It("Should read the time of each series of a channel beside a long write",
		func(ctx SpecContext) {
			d3 := &channel.Channel{
				Handle:     "long_neighbor",
				DataType: telem.Float32T,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, d3)
			// d3's 100,001 samples end the clock's first auto chunk before d1's second
			// write, which d1's first auto chunk holds.
			const n = 100_001
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = 100*telem.SecondTS + telem.TimeStamp(i)
			}
			write := func(data channel.Key, ts, values telem.Series) {
				GinkgoHelper()
				Expect(writeSamples(
					ctx,
					node,
					channel.Keys{beside.Key(), data},
					ts,
					values,
					values,
				)).To(Equal(clock))
			}
			write(
				d3.Key(),
				telem.NewSeries(stamps),
				telem.NewSeries(make([]float32, n)),
			)
			write(
				d1.Key(),
				telem.NewSeriesSecondsTSV(200, 201, 202),
				telem.NewSeriesV[float32](4, 5, 6),
			)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   channel.Keys{d1.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			var times []telem.TimeStamp
			ok := iter.SeekFirst() && iter.Next(iterator.AutoSpan)
			for ; ok; ok = iter.Next(iterator.AutoSpan) {
				fr := iter.Value()
				for _, v := range fr.Get(d1.Key()).Series {
					clockSeries := fr.Get(clock).Series
					held := make([]telem.AlignmentBounds, 0, len(clockSeries))
					for _, s := range clockSeries {
						held = append(held, s.AlignmentBounds())
						if s.AlignmentBounds() == v.AlignmentBounds() {
							times = append(times, s.Unmarshal[telem.TimeStamp]()...)
						}
					}
					Expect(held).To(ContainElement(v.AlignmentBounds()))
				}
			}
			Expect(iter.Close()).To(Succeed())
			Expect(times).To(Equal([]telem.TimeStamp{
				telem.SecondTS, 2 * telem.SecondTS, 3 * telem.SecondTS,
				200 * telem.SecondTS, 201 * telem.SecondTS, 202 * telem.SecondTS,
			}))
		},
	)

	It("Should find no samples of a channel where only another channel on its clock "+
		"holds samples",
		func(ctx SpecContext) {
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: channel.Keys{d1.Key()},
				Bounds: telem.TimeRange{
					Start: 5 * telem.SecondTS,
					End:   telem.TimeStampMax,
				},
			}))
			Expect(iter.SeekFirst()).To(BeFalse())
			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		},
	)
})
