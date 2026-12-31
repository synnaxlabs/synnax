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
	"math"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each case writes parts one after the other, one sample per second from 1 s, and gives
// the channel the data type of each part before it writes the part. It then gives the
// channel the data type of want, the sample that SamplesBefore returns before end, or
// no sample.
var _ = Describe("Check: the last sample of a channel of several data types", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node, channels = openNode(ctx)
	})

	create := func(ctx SpecContext, ch *channel.Channel) {
		GinkgoHelper()
		ch.Handle = channeltestutil.UniqueChannelName()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
	}
	retype := func(ctx SpecContext, ch *channel.Channel, dt telem.DataType) {
		GinkgoHelper()
		if ch.DataType == dt {
			return
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).ChangeDataType(ctx, ch.Key(), dt)
		})).To(Succeed())
		ch.DataType = dt
	}
	seconds := func(first, n int) []telem.TimeStamp {
		out := make([]telem.TimeStamp, n)
		for i := range out {
			out[i] = telem.TimeStamp(first+i) * telem.SecondTS
		}
		return out
	}

	DescribeTable("Should give the sample in the type of the channel at its own stamp",
		func(
			ctx SpecContext,
			end telem.TimeStamp,
			parts []telem.Series,
			at int,
			want telem.Series,
		) {
			data := channel.Channel{DataType: parts[0].DataType}
			create(ctx, &data)
			// clocks holds the clock of each sample, by its second.
			clocks := make(map[int]channel.Key)
			next := 1
			for _, part := range parts {
				retype(ctx, &data, part.DataType)
				stamps := seconds(next, int(part.Len()))
				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           channel.Keys{data.Key()},
					Start:          stamps[0],
					Sync:           new(true),
					ControlSubject: control.Subject{Name: "last_types_check"},
				}))
				clock := w.Clocks()[data.Key()]
				Expect(w.Write(frame.NewMulti(
					channel.Keys{clock, data.Key()},
					[]telem.Series{telem.NewSeries(stamps), part},
				))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				for range part.Len() {
					clocks[next] = clock
					next++
				}
			}
			retype(ctx, &data, want.DataType)
			got := MustSucceed(
				calculation.SamplesBefore(ctx, node.Framer, data, end, 1),
			)
			Expect(want.Len()).To(BeNumerically("<=", 1))
			Expect(got).To(HaveLen(int(want.Len())))
			for _, p := range got {
				Expect(p.Data.DataType).To(Equal(want.DataType))
				Expect(p.Data.Data).To(Equal(want.Data))
				Expect(p.Time.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(at, 1)))
				Expect(channel.Key(p.Data.Clock)).To(Equal(clocks[at]))
				Expect(p.Time.Alignment).To(Equal(p.Data.Alignment))
			}
		},
		Entry(
			"three number types",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int8](1, 2, 3, 4, 5, 6, 7, 8),
				telem.NewSeriesV[float32](9, 10, 11, 12, 13, 14, 15),
				telem.NewSeriesV[float64](16, 17, 18, 19, 20),
			},
			20,
			telem.NewSeriesV[float64](20),
		),
		Entry(
			"three types and none in the type of the channel",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int8](1, 2),
				telem.NewSeriesV[float32](3, 4),
				telem.NewSeriesV[uint16](5, 6),
			},
			6,
			telem.NewSeriesV[int64](6),
		),
		Entry(
			"numbers on both sides of text",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV("3", "4"),
				telem.NewSeriesV[float64](5, 6),
			},
			6,
			telem.NewSeriesV[float64](6),
		),
		Entry(
			"one sample of the channel type after text",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV("1", "2"),
				telem.NewSeriesV[float64](3),
			},
			3,
			telem.NewSeriesV[float64](3),
		),
		Entry(
			"digits as text, with nothing after them",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV("1", "2"),
			},
			0,
			telem.Series{DataType: telem.Float64T},
		),
		Entry(
			"an empty text after numbers and long text",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV("c", "long text", ""),
			},
			5,
			telem.NewSeriesV(""),
		),
		Entry(
			"a long text after a short one",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV("", "c", "long text"),
			},
			3,
			telem.NewSeriesV("long text"),
		),
		Entry(
			"a value out of bounds before one that fits",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int16](1, 2),
				telem.NewSeriesV[int64](3, 300, 5),
			},
			5,
			telem.NewSeriesV[uint8](5),
		),
		Entry(
			"a value out of bounds, with nothing after it",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](5, 300),
			},
			0,
			telem.Series{DataType: telem.Uint8T},
		),
		Entry(
			"a NaN for an integer, with nothing after it",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV(1, math.NaN()),
			},
			0,
			telem.Series{DataType: telem.Int32T},
		),
		Entry(
			"a float for a float of another size",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[float64](1, 2.5),
			},
			2,
			telem.NewSeriesV[float32](2.5),
		),
		Entry(
			"an end inside the samples of the older type",
			4*telem.SecondTS,
			[]telem.Series{
				telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				telem.NewSeriesV[float64](6, 7),
			},
			3,
			telem.NewSeriesV[float64](3),
		),
		Entry(
			"an end before the first sample",
			telem.SecondTS,
			[]telem.Series{
				telem.NewSeriesV[float64](1, 2),
			},
			0,
			telem.Series{DataType: telem.Float64T},
		),
		Entry(
			"a change to another type and back",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[float64](1.5, 2.5),
				telem.NewSeriesV[int32](3, 4),
			},
			4,
			telem.NewSeriesV[float64](4),
		),
	)

	// Input samples of types that all hold each value, in parts of random sizes. The
	// oracle is the stored list, and SamplesFrom can return more than it needs.
	It("Should load each sample that a live join needs from a random stamp on, over "+
		"changes of the data type", func(ctx SpecContext) {
		data := channel.Channel{DataType: telem.Int16T}
		create(ctx, &data)
		var (
			random = rand.New(rand.NewPCG(8205, 1))
			// clocks holds the clock of each sample.
			clocks = make([]channel.Key, 0, 12*700)
			next   int
		)
		for part := range 12 {
			n := 1 + random.IntN(700)
			values := make([]float64, n)
			for i := range values {
				values[i] = float64((next + i) % 30_000)
			}
			dt := []telem.DataType{
				telem.Int16T, telem.Float32T, telem.Int64T, telem.Float64T,
			}[part%4]
			retype(ctx, &data, dt)
			stamps := seconds(next, n)
			w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{data.Key()},
				Start:          stamps[0],
				Sync:           new(true),
				ControlSubject: control.Subject{Name: "last_types_check"},
			}))
			clock := w.Clocks()[data.Key()]
			clocks = append(clocks, slices.Repeat([]channel.Key{clock}, n)...)
			Expect(
				w.Write(frame.NewMulti(channel.Keys{clock, data.Key()}, []telem.Series{
					telem.NewSeries(stamps),
					MustSucceed(telem.Convert(telem.NewSeries(values), dt)),
				})),
			).To(BeTrue())
			MustSucceed2(w.Commit())
			Expect(w.Close()).To(Succeed())
			next += n
		}
		for i := range 200 {
			at, n := random.IntN(next), []int{1, join.LookBack}[i%2]
			parts := MustSucceed(calculation.SamplesFrom(
				ctx,
				node.Framer,
				data,
				telem.TimeStamp(at)*telem.SecondTS+500*telem.MillisecondTS,
				telem.TimeStampMax,
				int64(n),
			))
			var (
				stamps = make([]telem.TimeStamp, 0, next)
				values = make([]float64, 0, next)
			)
			for _, p := range parts {
				Expect(p.Data.DataType).To(Equal(telem.Float64T))
				Expect(p.Data.Len()).To(Equal(p.Time.Len()))
				Expect(p.Time.Alignment).To(Equal(p.Data.Alignment))
				for _, stamp := range p.Time.Unmarshal[telem.TimeStamp]() {
					Expect(channel.Key(p.Data.Clock)).
						To(Equal(clocks[stamp/telem.SecondTS]), "at %v", stamp)
				}
				stamps = append(stamps, p.Time.Unmarshal[telem.TimeStamp]()...)
				values = append(values, p.Data.Unmarshal[float64]()...)
			}
			first := next - len(stamps)
			Expect(first).To(BeNumerically("<=", max(0, at-n+1)))
			Expect(stamps).To(Equal(seconds(first, next-first)), "from %d s", at)
			for i, v := range values {
				Expect(v).To(BeEquivalentTo((first+i)%30_000), "from %d s", at)
			}
		}
	})
})
