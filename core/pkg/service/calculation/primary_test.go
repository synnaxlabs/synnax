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
	"github.com/synnaxlabs/cesium"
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

	// create creates a channel of dataType.
	create := func(ctx SpecContext, dataType telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: dataType,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	// write stores samples of ch at stamps.
	write := func(
		ctx SpecContext,
		ch channel.Channel,
		stamps []telem.TimeStamp,
		samples telem.Series,
	) {
		GinkgoHelper()
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{ch.Key()},
			Start:          stamps[0],
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "stored_samples"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeries(stamps), samples},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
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

	// stored returns a channel that holds n samples, the value i at the stamp of i
	// seconds.
	stored := func(ctx SpecContext, n int) channel.Channel {
		GinkgoHelper()
		data := create(ctx, telem.Float64T)
		write(ctx, data, seconds(1, n), telem.NewSeries(values(1, n)))
		return data
	}

	// storedIndex returns an index channel of v0.62 that holds n stamps, one second
	// apart from 1 s, which are the clock of a data channel.
	storedIndex := func(ctx SpecContext, n int) channel.Channel {
		GinkgoHelper()
		index := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channeltestutil.Create(ctx, node.DB, channels, &index)
		data := channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   telem.Float64T,
			LocalIndex: index.LocalKey,
		}
		channeltestutil.Create(ctx, node.DB, channels, &data)
		keys := []cesium.ChannelKey{uint32(index.Key()), uint32(data.Key())}
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    uint32(index.Key()),
			Types: map[cesium.ChannelKey]telem.DataType{
				uint32(index.Key()): telem.TimestampT,
				uint32(data.Key()):  telem.Float64T,
			},
			Start: telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(seconds(1, n)),
			telem.NewSeries(values(1, n)),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		return index
	}

	DescribeTable(
		"Should give the first stored stamp of a channel, or the end of time",
		func(ctx SpecContext, first func(SpecContext) (channel.Channel, telem.TimeStamp)) {
			ch, want := first(ctx)
			Expect(calculation.FirstStamp(ctx, node.Framer, ch)).To(Equal(want))
		},
		Entry("data", func(ctx SpecContext) (channel.Channel, telem.TimeStamp) {
			return stored(ctx, 40), telem.SecondTS
		}),
		Entry(
			"an index of v0.62",
			func(ctx SpecContext) (channel.Channel, telem.TimeStamp) {
				return storedIndex(ctx, 40), telem.SecondTS
			},
		),
		Entry(
			"a virtual channel",
			func(SpecContext) (channel.Channel, telem.TimeStamp) {
				return channel.Channel{Virtual: true}, telem.TimeStampMax
			},
		),
		Entry("a channel with no sample", func(
			ctx SpecContext,
		) (channel.Channel, telem.TimeStamp) {
			return create(ctx, telem.Float64T), telem.TimeStampMax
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

	It("Should return the last sample of a channel with its stamp",
		func(ctx SpecContext) {
			data := stored(ctx, 20)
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
		data := stored(ctx, 20)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, 11*telem.SecondTS, 1),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(10, 10)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(10, 10)))
	})

	It("Should return a sample from one day before the end", func(ctx SpecContext) {
		data := stored(ctx, 5)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, 86_405*telem.SecondTS, 1),
		))
		Expect(d.Unmarshal[float64]()).To(Equal(values(5, 5)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(5, 5)))
	})

	It("Should return no sample when all are at or after the end", func(
		ctx SpecContext,
	) {
		data := stored(ctx, 5)
		d, t := joined(MustSucceed(
			calculation.SamplesBefore(ctx, node.Framer, data, telem.SecondTS, 1),
		))
		Expect(d.Len()).To(BeZero())
		Expect(t.Len()).To(BeZero())
	})

	It("Should return the stamp of an index of v0.62 as both its sample and its stamp",
		func(ctx SpecContext) {
			index := storedIndex(ctx, 20)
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

	It("Should pair each sample with its stamp when a channel moves to another "+
		"clock", func(ctx SpecContext) {
		data := create(ctx, telem.Float64T)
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
		data := create(ctx, before.DataType)
		n := int(before.Len())
		write(ctx, data, seconds(1, n), before)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).
				ChangeDataType(ctx, data.Key(), dataType)
		})).To(Succeed())
		data.DataType = dataType
		if after.Len() > 0 {
			write(ctx, data, seconds(n+1, n+int(after.Len())), after)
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
			data := stored(ctx, 20)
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
			data := stored(ctx, 5000)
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
			data := stored(ctx, 5000)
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
				data := stored(ctx, 5000)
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
			data := stored(ctx, n)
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
		data := stored(ctx, 1<<16+10_000)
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
