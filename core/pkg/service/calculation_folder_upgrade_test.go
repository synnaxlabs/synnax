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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation in a folder upgrade", func() {
	// The names of the stored channels. The first two index the others.
	names := []string{"input_time", "sum_time", "sum", "a", "b", "c"}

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
		read := make([]channel.Key, inputs)
		for i := range read {
			read[i] = chs[3+i].Key()
		}
		Expect(c.Primary).To(HaveValue(BeElementOf(read)))

		streamer := MustSucceed(l.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{output},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())

		keys := append(channel.Keys{chs[0].Key()}, read...)
		w := DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           keys,
			Start:          telem.Now(),
			ControlSubject: control.Subject{Name: "input"},
		})))
		var res framer.StreamerResponse
		// A virtual channel stores no sample, so a sample from before the calculation
		// reads its inputs is lost.
		Eventually(func(g Gomega) {
			series := make([]telem.Series, 0, 1+inputs)
			series = append(series, telem.NewSeriesV(telem.Now()))
			for i := range inputs {
				series = append(series, telem.NewSeriesV(float32(int(1)<<i)))
			}
			g.Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
			g.Eventually(responses.Outlet(), 200*time.Millisecond).
				Should(Receive(&res))
		}, 10*time.Second).Should(Succeed())
		values := res.Frame.Get(output).Series
		Expect(values).ToNot(BeEmpty())
		Expect(values[0].Unmarshal[float32]()).To(HaveEach(sum))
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
})
