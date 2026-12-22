// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stored samples of an input", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node, channels = openNode(ctx)
	})

	// stored returns a data channel and its index that hold n samples, the value i at
	// the stamp of i seconds.
	stored := func(ctx SpecContext, n int) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		index := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   telem.Float64T,
			LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		var (
			stamps = make([]telem.TimeStamp, n)
			values = make([]float64, n)
		)
		for i := range n {
			stamps[i], values[i] = telem.TimeStamp(i+1)*telem.SecondTS, float64(i+1)
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key(), data.Key()},
			Start:          stamps[0],
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "last_samples"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{index.Key(), data.Key()},
			[]telem.Series{telem.NewSeriesV(stamps...), telem.NewSeriesV(values...)},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return data, index
	}

	// seconds returns the stamps of i seconds for each i from first to last.
	seconds := func(first, last int) []telem.TimeStamp {
		out := make([]telem.TimeStamp, 0, last-first+1)
		for i := first; i <= last; i++ {
			out = append(out, telem.TimeStamp(i)*telem.SecondTS)
		}
		return out
	}
	// values returns the values from first to last.
	values := func(first, last int) []float64 {
		out := make([]float64, 0, last-first+1)
		for i := first; i <= last; i++ {
			out = append(out, float64(i))
		}
		return out
	}

	DescribeTable(
		"Should give the first stored stamp of a channel, or the end of time",
		func(ctx SpecContext, first func(SpecContext) (channel.Channel, telem.TimeStamp)) {
			ch, want := first(ctx)
			Expect(calculation.FirstStamp(ctx, node.Framer, ch)).To(Equal(want))
		},
		Entry("data", func(ctx SpecContext) (channel.Channel, telem.TimeStamp) {
			data, _ := stored(ctx, 40)
			return data, telem.SecondTS
		}),
		Entry("an index", func(ctx SpecContext) (channel.Channel, telem.TimeStamp) {
			_, index := stored(ctx, 40)
			return index, telem.SecondTS
		}),
		Entry(
			"a virtual channel",
			func(SpecContext) (channel.Channel, telem.TimeStamp) {
				return channel.Channel{Virtual: true}, telem.TimeStampMax
			},
		),
		Entry("a channel with no sample", func(
			ctx SpecContext,
		) (channel.Channel, telem.TimeStamp) {
			index := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			channeltestutil.Create(ctx, node.DB, channels, &index)
			return index, telem.TimeStampMax
		}),
	)

	// joined returns the samples of parts as one series, with their stamps.
	joined := func(parts []join.Part) (data, time telem.Series) {
		GinkgoHelper()
		for i, part := range parts {
			Expect(part.Time.Len()).To(Equal(part.Data.Len()))
			Expect(part.Time.Clock).To(Equal(part.Data.Clock))
			Expect(part.Time.Alignment).To(Equal(part.Data.Alignment))
			if i == 0 {
				data, time = part.Data.DeepCopy(), part.Time.DeepCopy()
				continue
			}
			data.Data = append(data.Data, part.Data.Data...)
			time.Data = append(time.Data, part.Time.Data...)
		}
		return data, time
	}

	It("Should return the last sample of a channel with the stamp of its index",
		func(ctx SpecContext) {
			data, _ := stored(ctx, 20)
			d, t := joined(MustSucceed(
				calculation.SamplesBefore(
					ctx,
					node.Framer,
					data,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(d.Unmarshal[float64]()).To(Equal(values(20, 20)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(20, 20)))
		})

	It("Should return the last sample before the end", func(ctx SpecContext) {
		data, _ := stored(ctx, 20)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, 11*telem.SecondTS, 1),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(10, 10)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(10, 10)))
	})

	It("Should return a sample from one day before the end", func(ctx SpecContext) {
		data, _ := stored(ctx, 5)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, 86_405*telem.SecondTS, 1),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(5, 5)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(5, 5)))
	})

	It("Should return no sample when all are at or after the end", func(
		ctx SpecContext,
	) {
		data, _ := stored(ctx, 5)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, telem.SecondTS, 1),
		))
		Expect(d.Len()).To(BeZero())
		Expect(t.Len()).To(BeZero())
	})

	It("Should return the stamp of an index as both its sample and its stamp",
		func(ctx SpecContext) {
			_, index := stored(ctx, 20)
			d, t := joined(MustSucceed(
				calculation.SamplesBefore(
					ctx,
					node.Framer,
					index,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(d.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(20, 20)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(20, 20)))
		})

	It("Should pair each sample with its stamp when a channel with no index moves to "+
		"another clock", func(ctx SpecContext) {
		data := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		// write stores the values from first to last, each at the stamp of its seconds,
		// through a session that stays open, and returns the clock of the session.
		write := func(name string, auth control.Authority, first, last int) channel.Key {
			GinkgoHelper()
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data.Key()},
				Start:          seconds(first, first)[0],
				Sync:           new(true),
				Authorities:    []control.Authority{auth},
				ControlSubject: control.Subject{Name: name, Key: name},
			}))
			clock := w.Clocks[data.Key()]
			Expect(w.Write(frame.NewMulti(
				channel.Keys{clock, data.Key()},
				[]telem.Series{
					telem.NewSeries(seconds(first, last)),
					telem.NewSeries(values(first, last)),
				},
			))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			return clock
		}
		Expect(write("first", 10, 1, 12)).ToNot(Equal(write("second", 200, 13, 20)))
		d, t := joined(MustSucceed(
			calculation.SamplesFrom(
				ctx,
				node.Framer,
				data,
				seconds(4, 4)[0],
				telem.TimeStampMax,
				1,
			),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(1, 20)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(1, 20)))
		d, t = joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, seconds(13, 13)[0], 1),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(12, 12)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(12, 12)))
	})

	// retyped returns a channel that stores before, one sample per second from 1 s, and
	// then changes to dataType and stores after in the seconds that follow.
	retyped := func(
		ctx SpecContext,
		before, after telem.Series,
		dataType telem.DataType,
	) channel.Channel {
		GinkgoHelper()
		index := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		data := channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   before.DataType,
			LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		// write stores samples from the stamp of start seconds, one second apart.
		write := func(start int, samples telem.Series) {
			GinkgoHelper()
			stamps := seconds(start, start+int(samples.Len())-1)
			w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{index.Key(), data.Key()},
				Start:          stamps[0],
				Sync:           new(true),
				ControlSubject: control.Subject{Name: "type_change"},
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{index.Key(), data.Key()},
				[]telem.Series{telem.NewSeries(stamps), samples},
			))).To(BeTrue())
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		write(1, before)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).
				ChangeDataType(ctx, data.Key(), dataType)
		})).To(Succeed())
		data.DataType = dataType
		if after.Len() > 0 {
			write(1+int(before.Len()), after)
		}
		return data
	}

	DescribeTable(
		"Should give a sample from before a change of the data type in the new type",
		func(
			ctx SpecContext,
			before telem.Series,
			after telem.Series,
			at int,
			want telem.Series,
		) {
			data := retyped(ctx, before, after, want.DataType)
			d, t := joined(MustSucceed(
				calculation.SamplesBefore(
					ctx,
					node.Framer,
					data,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(d.Len()).To(Equal(want.Len()))
			Expect(t.Len()).To(Equal(want.Len()))
			from, fromTime := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					telem.TimeStampMax,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(from.Data).To(Equal(d.Data))
			Expect(fromTime.Len()).To(Equal(want.Len()))
			if want.Len() == 0 {
				return
			}
			Expect(d.DataType).To(Equal(want.DataType))
			Expect(d.Data).To(Equal(want.Data))
			Expect(t.Unmarshal[telem.TimeStamp]()).
				To(Equal(seconds(at, at)))
		},
		Entry(
			"when it changed after the sample",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.Series{},
			3,
			telem.NewSeriesV[float64](3),
		),
		Entry(
			"when it changed before the sample",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesV(4.5, 5.5),
			5,
			telem.NewSeriesV(5.5),
		),
		Entry(
			"when an older sample is out of its range",
			telem.NewSeriesV[int64](300, 5),
			telem.Series{},
			2,
			telem.NewSeriesV[uint8](5),
		),
		Entry(
			"but give none for text that no number holds",
			telem.NewSeriesV("a", "b", "c"),
			telem.Series{},
			0,
			telem.Series{DataType: telem.Int64T},
		),
		Entry(
			"but give none for a number out of its range",
			telem.NewSeriesV[int64](1, 300),
			telem.Series{},
			0,
			telem.Series{DataType: telem.Uint8T},
		),
	)

	It("Should return the last sample alone when no later one follows the stamp",
		func(ctx SpecContext) {
			data, _ := stored(ctx, 20)
			d, t := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					86_400*telem.SecondTS,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(d.Unmarshal[float64]()).To(Equal(values(20, 20)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(20, 20)))
		})

	DescribeTable("Should return the samples from the one at or before the stamp",
		func(ctx SpecContext, at telem.TimeStamp, oldest int) {
			data, _ := stored(ctx, 5000)
			d, t := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					at,
					telem.TimeStampMax,
					1,
				),
			))
			first := int(t.ValueAt[telem.TimeStamp](0) / telem.SecondTS)
			Expect(first).To(BeNumerically("<=", oldest))
			Expect(d.Unmarshal[float64]()).To(Equal(values(first, 5000)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(first, 5000)))
		},
		Entry("at a sample", 4990*telem.SecondTS, 4990),
		Entry("between two samples", 4990*telem.SecondTS+1, 4990),
		Entry("several chunks back", 100*telem.SecondTS, 100),
		Entry("before each sample", telem.TimeStamp(1), 1),
	)

	DescribeTable(
		"Should return the samples around a change of the data type in the new type",
		func(ctx SpecContext, before, after telem.Series, first int, want telem.Series) {
			data := retyped(ctx, before, after, want.DataType)
			d, t := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					telem.SecondTS,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(d.DataType).To(Equal(want.DataType))
			Expect(d.Data).To(Equal(want.Data))
			Expect(t.Unmarshal[telem.TimeStamp]()).
				To(Equal(seconds(first, first+int(want.Len())-1)))
		},
		Entry(
			"when each older sample converts",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesV(4.5, 5.5),
			1,
			telem.NewSeriesV(1, 2, 3, 4.5, 5.5),
		),
		Entry(
			"but only those after text that no number holds",
			telem.NewSeriesV("a", "b", "c"),
			telem.NewSeriesV[int64](4, 5),
			4,
			telem.NewSeriesV[int64](4, 5),
		),
	)

	DescribeTable("Should return as many samples at or before the stamp as a join asks",
		func(ctx SpecContext, at telem.TimeStamp, first int) {
			data, _ := stored(ctx, 5000)
			_, t := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					at,
					telem.TimeStampMax,
					17,
				),
			))
			Expect(t.ValueAt[telem.TimeStamp](0)).
				To(BeNumerically("<=", telem.TimeStamp(first)*telem.SecondTS))
			d, _ := joined(MustSucceed(
				calculation.SamplesBefore(ctx, node.Framer, data, at+1, 17),
			))
			last := int(at / telem.SecondTS)
			Expect(d.Unmarshal[float64]()).To(Equal(values(first, last)))
		},
		Entry("in the newest chunk", 4990*telem.SecondTS, 4974),
		Entry("over two chunks", 3985*telem.SecondTS, 3969),
		Entry("with fewer samples in the store", 5*telem.SecondTS, 1),
	)

	Describe("SamplesOf", func() {
		DescribeTable("Should return what SamplesFrom does",
			func(ctx SpecContext, at telem.TimeStamp, n int64) {
				data, _ := stored(ctx, 5000)
				Expect(calculation.SamplesOf(data, at, n, func(
					chunkSize int64,
				) (calculation.SampleIterator, error) {
					return node.Framer.OpenIterator(ctx, framer.IteratorConfig{
						Keys:      channel.Keys{data.Key()},
						Bounds:    telem.TimeRangeMax,
						ChunkSize: chunkSize,
					})
				})).To(Equal(MustSucceed(
					calculation.SamplesFrom(
						ctx,
						node.Framer,
						data,
						at,
						telem.TimeStampMax,
						n,
					),
				)))
			},
			Entry("in the newest chunk", 4990*telem.SecondTS, int64(17)),
			Entry("several chunks back", 100*telem.SecondTS, int64(1)),
		)

		It("Should return the error of an iterator that does not open", func() {
			failed := errors.New("no iterator")
			Expect(calculation.SamplesOf(channel.Channel{}, 1, 1, func(
				int64,
			) (calculation.SampleIterator, error) {
				return nil, failed
			})).Error().To(MatchError(failed))
		})
	})

	It("Should return one part for each stretch of the store", func(ctx SpecContext) {
		data := retyped(
			ctx,
			telem.NewSeriesV[float32](1, 2),
			telem.NewSeriesV(3.0, 4.0),
			telem.Float64T,
		)
		parts := MustSucceed(calculation.SamplesBefore(
			ctx, node.Framer, data, telem.TimeStampMax, 17,
		))
		Expect(parts).To(HaveLen(2))
		Expect(parts[0].Data.Unmarshal[float64]()).To(Equal(values(1, 2)))
		Expect(parts[0].Time.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(1, 2)))
		Expect(parts[1].Data.Unmarshal[float64]()).To(Equal(values(3, 4)))
		Expect(parts[1].Time.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(3, 4)))
		Expect(parts[1].Data.Alignment).
			To(BeNumerically(">=", parts[0].Data.AlignmentBounds().Upper))
	})

	It("Should return at most what a live join keeps, up to the newest sample",
		func(ctx SpecContext) {
			const n = 1<<16 + 10_000
			data, _ := stored(ctx, n)
			_, t := joined(MustSucceed(
				calculation.SamplesFrom(
					ctx,
					node.Framer,
					data,
					telem.SecondTS,
					telem.TimeStampMax,
					1,
				),
			))
			Expect(t.Len()).To(BeNumerically(">=", 1<<16))
			Expect(t.Len()).To(BeNumerically("<", n))
			Expect(t.ValueAt[telem.TimeStamp](-1)).To(Equal(n * telem.SecondTS))
		})

	It("Should return the sample at a stamp that more samples than a live join keeps "+
		"follow, when the read ends before them", func(ctx SpecContext) {
		data, _ := stored(ctx, 1<<16+10_000)
		d, t := joined(MustSucceed(calculation.SamplesFrom(
			ctx, node.Framer, data, 100*telem.SecondTS, 103*telem.SecondTS, 1,
		)))
		first := int(t.ValueAt[telem.TimeStamp](0) / telem.SecondTS)
		Expect(first).To(BeNumerically("<=", 100))
		Expect(d.Unmarshal[float64]()).To(Equal(values(first, 102)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(first, 102)))
	})

	It("Should read no further back than 64 MiB of large samples", func(
		ctx SpecContext,
	) {
		large := make([]string, 70)
		for i := range large {
			large[i] = strings.Repeat("a", 1<<20)
		}
		data := retyped(ctx, telem.NewSeriesV(large...), telem.Series{}, telem.StringT)
		_, t := joined(MustSucceed(
			calculation.SamplesFrom(
				ctx,
				node.Framer,
				data,
				telem.SecondTS,
				telem.TimeStampMax,
				1,
			),
		))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(7, 70)))
	})

	It("Should return no sample for a virtual channel", func(ctx SpecContext) {
		virtual := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &virtual)
		})).To(Succeed())
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, virtual, telem.TimeStampMax, 1),
		))
		Expect(d.Len()).To(BeZero())
		Expect(t.Len()).To(BeZero())
		d, t = joined(
			MustSucceed(calculation.SamplesFrom(
				ctx, node.Framer, virtual, 1, telem.TimeStampMax, 1,
			)),
		)
		Expect(d.Len()).To(BeZero())
		Expect(t.Len()).To(BeZero())
	})
})
