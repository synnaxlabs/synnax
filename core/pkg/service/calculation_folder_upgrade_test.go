// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation in a folder upgrade", func() {
	// The names of the stored channels. The first two index the others.
	names := []string{"input_time", "sum_time", "sum", "a", "b", "c"}

	// live writes frames of inputs, with the values 1, 2, 4, and so on, until a stream
	// of output gives samples, and returns them.
	live := func(
		ctx SpecContext,
		l *service.Layer,
		output channel.Key,
		inputs channel.Keys,
	) telem.Series {
		GinkgoHelper()
		responses := svctestutil.OpenStreamer(ctx, l.Framer, output)

		w := DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           inputs,
			Start:          telem.Now(),
			ControlSubject: control.Subject{Name: "input"},
		})))
		var res framer.StreamerResponse
		// A virtual channel stores no sample, so a sample from before the calculation
		// reads its inputs is lost.
		Eventually(func(g Gomega) {
			series := make([]telem.Series, 0, len(inputs))
			for i := range inputs {
				series = append(series, telem.NewSeriesV(float32(int(1)<<i)))
			}
			g.Expect(w.Write(frame.NewMulti(inputs, series))).To(BeTrue())
			g.Eventually(responses.Outlet(), 200*time.Millisecond).
				Should(Receive(&res))
		}, 10*time.Second).Should(Succeed())
		values := res.Frame.Get(output).Series
		Expect(values).ToNot(BeEmpty())
		return values[0]
	}

	DescribeTable("Should give live values after the upgrade", func(
		ctx SpecContext,
		inputs, folded int,
		stored, upgraded string,
		sum float32,
	) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		chs := storeV062(ctx, n, names[:3+inputs], func(cs []channelv1.Channel) {
			for i := range cs[:2] {
				cs[i].DataType = telem.TimestampT
				cs[i].IsIndex = true
				cs[i].LocalIndex = cs[i].LocalKey
			}
			cs[2].LocalIndex = cs[1].LocalKey
			cs[2].Expression = stored
			for i := range cs[3:] {
				cs[3+i].LocalIndex = cs[0].LocalKey
				if i < folded {
					cs[3+i].Group = &plant.Key
				}
			}
		}, plant)
		l := MustOpenContext(layer.Open(ctx, n))
		StartRun(l.Run)
		output := chs[2].Key()
		c := calculationOf(ctx, n, l.Calculation, output)
		Expect(c.Expression).To(Equal(upgraded))
		Expect(c.Primary).To(BeNil())

		keys := make(channel.Keys, 0, len(chs)-3)
		for _, ch := range chs[3:] {
			keys = append(keys, ch.Key())
		}
		Expect(live(ctx, l, output, keys).Unmarshal[float32]()).To(HaveEach(sum))
	},
		Entry(
			"with one input in the folder",
			1, 1, "return a * 2", "return plant.a * 2", float32(2),
		),
		Entry(
			"with two inputs in the folder",
			2, 2, "return a + b", "return plant.a + plant.b", float32(3),
		),
		Entry(
			"with three inputs in the folder",
			3, 3, "return a + b + c", "return plant.a + plant.b + plant.c", float32(7),
		),
		Entry(
			"with one of two inputs in the folder",
			2, 1, "return a + b", "return plant.a + b", float32(3),
		),
	)

	It("Should give live values of a calculation that reads another one, in a folder",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			chs := storeV062(ctx, n, []string{
				"input_time", "sum_time", "total_time", "sum", "total", "a", "b", "c",
			}, func(cs []channelv1.Channel) {
				for i := range cs[:3] {
					cs[i].DataType = telem.TimestampT
					cs[i].IsIndex = true
					cs[i].LocalIndex = cs[i].LocalKey
				}
				cs[3].LocalIndex, cs[3].Expression = cs[1].LocalKey, "return a + b"
				cs[4].LocalIndex, cs[4].Expression = cs[2].LocalKey, "return sum + c"
				for i := range cs[5:] {
					cs[5+i].LocalIndex = cs[0].LocalKey
				}
				for i := range cs[3:] {
					cs[3+i].Group = &plant.Key
				}
			}, plant)
			l := MustOpenContext(layer.Open(ctx, n))
			StartRun(l.Run)
			total := chs[4].Key()
			Expect(calculationOf(ctx, n, l.Calculation, total).Expression).
				To(Equal("return plant.sum + plant.c"))
			Expect(live(ctx, l, total, channel.Keys{
				chs[5].Key(), chs[6].Key(), chs[7].Key(),
			}).Unmarshal[float32]()).To(HaveEach(float32(7)))
		})

	DescribeTable("Should give live values of two statements that were on one line",
		func(ctx SpecContext, limit string, result float64) {
			n := testutil.NewNode(ctx)
			chs := storeV062(ctx, n, names[:4], func(cs []channelv1.Channel) {
				for i := range cs[:2] {
					cs[i].DataType = telem.TimestampT
					cs[i].IsIndex = true
					cs[i].LocalIndex = cs[i].LocalKey
				}
				cs[2].DataType = telem.Float64T
				cs[2].LocalIndex = cs[1].LocalKey
				cs[2].Expression = "if a > " + limit + " { return 1.0 } return 0.5"
				cs[3].LocalIndex = cs[0].LocalKey
			})
			l := MustOpenContext(layer.Open(ctx, n))
			StartRun(l.Run)
			output := chs[2].Key()
			Expect(calculationOf(ctx, n, l.Calculation, output).Expression).
				To(Equal("if a > " + limit + " { return 1.0 }\nreturn 0.5"))
			got := live(ctx, l, output, channel.Keys{chs[3].Key()})
			Expect(got.DataType).To(Equal(telem.Float64T))
			Expect(got.Unmarshal[float64]()).To(HaveEach(result))
		},
		Entry("where the first one returns", "0.5", 1.0),
		Entry("where the second one returns", "50", 0.5),
	)
})
