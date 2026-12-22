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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("LastSamples", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = disttestutil.NewNode(ctx)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channels = channeltestutil.OpenService(ctx, node, statuses, groups)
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

	It("Should return the last 17 samples of a channel with the stamps of its index",
		func(ctx SpecContext) {
			data, _ := stored(ctx, 20)
			d, t := MustSucceed2(
				calculation.LastSamples(ctx, node.Framer, data, telem.TimeStampMax),
			)
			Expect(d.Unmarshal[float64]()).To(Equal(values(4, 20)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(4, 20)))
		})

	It("Should return only the samples before the end", func(ctx SpecContext) {
		data, _ := stored(ctx, 20)
		d, t := MustSucceed2(
			calculation.LastSamples(ctx, node.Framer, data, 11*telem.SecondTS),
		)
		Expect(d.Unmarshal[float64]()).To(Equal(values(1, 10)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(1, 10)))
	})

	It("Should return every sample of a channel with fewer than 17", func(
		ctx SpecContext,
	) {
		data, _ := stored(ctx, 5)
		d, t := MustSucceed2(
			calculation.LastSamples(ctx, node.Framer, data, telem.TimeStampMax),
		)
		Expect(d.Unmarshal[float64]()).To(Equal(values(1, 5)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(1, 5)))
	})

	It("Should return the stamps of an index as both its samples and its stamps",
		func(ctx SpecContext) {
			_, index := stored(ctx, 20)
			d, t := MustSucceed2(
				calculation.LastSamples(ctx, node.Framer, index, telem.TimeStampMax),
			)
			Expect(d.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(4, 20)))
			Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(4, 20)))
		})

	It("Should pair each sample with its stamp when a channel with no index moves to "+
		"another clock inside the last 17 samples", func(ctx SpecContext) {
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
			clock := w.Clocks()[data.Key()]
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
		d, t := MustSucceed2(
			calculation.LastSamples(ctx, node.Framer, data, telem.TimeStampMax),
		)
		Expect(d.Unmarshal[float64]()).To(Equal(values(4, 20)))
		Expect(t.Unmarshal[telem.TimeStamp]()).To(Equal(seconds(4, 20)))
	})

	DescribeTable(
		"Should give the samples from before a change of the data type in the "+
			"new type",
		func(
			ctx SpecContext,
			before telem.Series,
			after telem.Series,
			first int,
			want telem.Series,
		) {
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
					ChangeDataType(ctx, data.Key(), want.DataType)
			})).To(Succeed())
			data.DataType = want.DataType
			if after.Len() > 0 {
				write(1+int(before.Len()), after)
			}
			d, t := MustSucceed2(
				calculation.LastSamples(ctx, node.Framer, data, telem.TimeStampMax),
			)
			Expect(d.Len()).To(Equal(want.Len()))
			Expect(t.Len()).To(Equal(want.Len()))
			if want.Len() == 0 {
				return
			}
			Expect(d.DataType).To(Equal(want.DataType))
			Expect(d.Data).To(Equal(want.Data))
			Expect(t.Unmarshal[telem.TimeStamp]()).
				To(Equal(seconds(first, first+int(want.Len())-1)))
		},
		Entry(
			"when it changed inside the last 17 samples",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesV(4.5, 5.5),
			1,
			telem.NewSeriesV(1, 2, 3, 4.5, 5.5),
		),
		Entry(
			"when it changed after the last of them",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.Series{},
			1,
			telem.NewSeriesV[float64](1, 2, 3),
		),
		Entry(
			"but leave out text that no number holds",
			telem.NewSeriesV("a", "b", "c"),
			telem.NewSeriesV[int64](4, 5),
			4,
			telem.NewSeriesV[int64](4, 5),
		),
		Entry(
			"but leave out numbers out of its range",
			telem.NewSeriesV[int64](1, 300),
			telem.NewSeriesV[uint8](3, 4),
			3,
			telem.NewSeriesV[uint8](3, 4),
		),
		Entry(
			"but give none when all are text that no number holds",
			telem.NewSeriesV("a", "b", "c"),
			telem.Series{},
			0,
			telem.Series{DataType: telem.Int64T},
		),
	)

	It("Should return no samples for a virtual channel", func(ctx SpecContext) {
		virtual := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &virtual)
		})).To(Succeed())
		d, t := MustSucceed2(
			calculation.LastSamples(ctx, node.Framer, virtual, telem.TimeStampMax),
		)
		Expect(d.Len()).To(BeZero())
		Expect(t.Len()).To(BeZero())
	})
})
