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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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
		idx, d1, d2 *channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		iteratorSvc, channelSvc = openServices(ctx, node)
		idx = &channel.Channel{
			Name:     "breaker_index",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, idx)
		})).To(Succeed())
		d1 = &channel.Channel{
			Name:       "breaker_d1",
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		}
		d2 = &channel.Channel{
			Name:       "breaker_d2",
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		}
		for _, ch := range []*channel.Channel{d1, d2} {
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
		}
		// d1 holds samples at 1 to 3 seconds, and d2 at 10 to 12 seconds. The index
		// holds all six stamps.
		write := func(data channel.Key, start telem.TimeStamp) {
			keys := channel.Keys{idx.Key(), data}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          start,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := start / telem.SecondTS
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(s, s+1, s+2),
				telem.NewSeriesV[float32](1, 2, 3),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		write(d1.Key(), telem.SecondTS)
		write(d2.Key(), 10*telem.SecondTS)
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
		stamps := fr.Get(idx.Key()).Series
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
		index := &channel.Channel{
			Name:     "long_index",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, index)
		})).To(Succeed())
		data := &channel.Channel{
			Name:       "long_data",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, data)
		})).To(Succeed())
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = 100*telem.SecondTS + telem.TimeStamp(i)
		}
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          stamps[0],
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(make([]float32, n)),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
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
		Expect(fr.Get(index.Key()).Len()).To(BeEquivalentTo(n))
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
		stamps := fr.Get(idx.Key()).Series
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
			stamps := fr.Get(idx.Key()).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			Expect(stamps[0].AlignmentMultiple).To(BeEquivalentTo(2))
			Expect(stamps[0]).To(MatchSeriesData(expected))
		},
		// The index's six samples set the group size, so d1's three samples reduce to
		// one group of four for min/max and to groups of two for an average.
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
		stamps := fr.Get(idx.Key()).Series
		Expect(stamps).ToNot(BeEmpty())
		bounds := make([]telem.AlignmentBounds, 0, len(stamps))
		for _, s := range stamps {
			bounds = append(bounds, s.AlignmentBounds())
		}
		Expect(bounds).To(ContainElement(values[0].AlignmentBounds()))
	})
	It("Should read the time of the latest samples when the read requests the index",
		func(ctx SpecContext) {
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      channel.Keys{idx.Key(), d1.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			values := fr.Get(d1.Key()).Series
			Expect(values).To(HaveLen(1))
			stamps := fr.Get(idx.Key()).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			Expect(stamps[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2, 3)))
		},
	)

	It("Should read the time of two clocks whose series share alignment bounds",
		func(ctx SpecContext) {
			other := &channel.Channel{
				Name:     "other_index",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, other)
			})).To(Succeed())
			data := &channel.Channel{
				Name:       "other_data",
				DataType:   telem.Float32T,
				LocalIndex: other.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, data)
			})).To(Succeed())
			keys := channel.Keys{other.Key(), data.Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          20 * telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(20, 21, 22),
				telem.NewSeriesV[float32](4, 5, 6),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      channel.Keys{d1.Key(), data.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			for clock, key := range map[channel.Key]channel.Key{
				idx.Key():   d1.Key(),
				other.Key(): data.Key(),
			} {
				values := fr.Get(key).Series
				Expect(values).To(HaveLen(1))
				stamps := fr.Get(clock).Series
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
				Name:       "long_neighbor",
				DataType:   telem.Float32T,
				LocalIndex: idx.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, d3)
			})).To(Succeed())
			// d3's 100,001 samples end the index's first auto chunk before d1's third
			// write, which d1's first auto chunk holds.
			const n = 100_001
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = 100*telem.SecondTS + telem.TimeStamp(i)
			}
			write := func(
				data channel.Key,
				start telem.TimeStamp,
				ts, values telem.Series,
			) {
				keys := channel.Keys{idx.Key(), data}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          start,
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{ts, values}))).
					To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			write(
				d3.Key(),
				stamps[0],
				telem.NewSeries(stamps),
				telem.NewSeries(make([]float32, n)),
			)
			write(
				d1.Key(),
				200*telem.SecondTS,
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
					clockSeries := fr.Get(idx.Key()).Series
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

	It("Should find no samples of a channel where only its index holds samples",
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
