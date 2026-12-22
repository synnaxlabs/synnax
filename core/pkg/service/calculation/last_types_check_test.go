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

// Each case writes parts one after the other, one sample per second from 1 s, and gives
// the channel the data type of each part before it writes the part. It then gives the
// channel the data type of want, the samples that LastSamples returns before end.
var _ = Describe("Check: the last samples of a channel of several data types", func() {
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

	create := func(ctx SpecContext, ch *channel.Channel) {
		GinkgoHelper()
		ch.Name = channeltestutil.UniqueChannelName()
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

	DescribeTable("Should give each sample in the type of the channel at its own stamp",
		func(
			ctx SpecContext,
			end telem.TimeStamp,
			parts []telem.Series,
			first int,
			want telem.Series,
		) {
			index := channel.Channel{DataType: telem.TimestampT, IsIndex: true}
			create(ctx, &index)
			data := channel.Channel{
				DataType:   parts[0].DataType,
				LocalIndex: index.LocalKey,
			}
			create(ctx, &data)
			next := 1
			for _, part := range parts {
				retype(ctx, &data, part.DataType)
				stamps := seconds(next, int(part.Len()))
				keys := channel.Keys{index.Key(), data.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          stamps[0],
					Sync:           new(true),
					ControlSubject: control.Subject{Name: "last_types_check"},
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeries(stamps), part},
				))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				next += int(part.Len())
			}
			retype(ctx, &data, want.DataType)
			d, t := MustSucceed2(calculation.LastSamples(ctx, node.Framer, data, end))
			Expect(d.Len()).To(Equal(want.Len()))
			Expect(t.Len()).To(Equal(want.Len()))
			if want.Len() == 0 {
				return
			}
			Expect(d.DataType).To(Equal(want.DataType))
			Expect(d.Data).To(Equal(want.Data))
			Expect(t.Unmarshal[telem.TimeStamp]()).
				To(Equal(seconds(first, int(want.Len()))))
		},
		Entry(
			"17 samples over three number types",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int8](1, 2, 3, 4, 5, 6, 7, 8),
				telem.NewSeriesV[float32](9, 10, 11, 12, 13, 14, 15),
				telem.NewSeriesV[float64](16, 17, 18, 19, 20),
			},
			4,
			telem.NewSeriesV[float64](
				4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
			),
		),
		Entry(
			"three types and none in the type of the channel",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int8](1, 2),
				telem.NewSeriesV[float32](3, 4),
				telem.NewSeriesV[uint16](5, 6),
			},
			1,
			telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6),
		),
		Entry(
			"numbers on both sides of text",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV("3", "4"),
				telem.NewSeriesV[float64](5, 6),
			},
			5,
			telem.NewSeriesV[float64](5, 6),
		),
		Entry(
			"digits as text, with nothing after them",
			telem.TimeStampMax,
			[]telem.Series{telem.NewSeriesV("1", "2")},
			0,
			telem.Series{DataType: telem.Float64T},
		),
		Entry(
			"numbers for a channel of text",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV("c", "long text", ""),
			},
			3,
			telem.NewSeriesV("c", "long text", ""),
		),
		Entry(
			"a value out of bounds between values that fit",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int16](1, 2),
				telem.NewSeriesV[int64](3, 300, 5),
				telem.NewSeriesV[uint8](6, 7),
			},
			6,
			telem.NewSeriesV[uint8](6, 7),
		),
		Entry(
			"a value out of bounds before the last 17",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[int64](300, 2, 3, 4, 5, 6, 7, 8, 9, 10),
				telem.NewSeriesV[uint8](11, 12, 13, 14, 15, 16, 17, 18),
			},
			2,
			telem.NewSeriesV[uint8](
				2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18,
			),
		),
		Entry(
			"a NaN for an integer, with nothing after it",
			telem.TimeStampMax,
			[]telem.Series{telem.NewSeriesV(1, math.NaN())},
			0,
			telem.Series{DataType: telem.Int32T},
		),
		Entry(
			"an end inside the samples of the older type",
			4*telem.SecondTS,
			[]telem.Series{
				telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				telem.NewSeriesV[float64](6, 7),
			},
			1,
			telem.NewSeriesV[float64](1, 2, 3),
		),
		Entry(
			"a change to another type and back",
			telem.TimeStampMax,
			[]telem.Series{
				telem.NewSeriesV[float64](1.5, 2.5),
				telem.NewSeriesV[int32](3, 4),
			},
			1,
			telem.NewSeriesV(1.5, 2.5, 3, 4),
		),
	)
})
