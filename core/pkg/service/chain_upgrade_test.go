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
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Upgrade by several passes", func() {
	DescribeTable(
		"Should keep the value of an Arc that several passes rewrite",
		func(ctx SpecContext, raw, expected string, value float32) {
			n := testutil.NewNode(ctx)
			plant := folder("plant")
			stored := storeV062(
				ctx,
				n,
				[]string{"trig", "temp-01", "cmd-out", "limit"},
				func(cs []channelv1.Channel) {
					cs[0].DataType = telem.Uint8T
					cs[1].Group = &plant.Key
					cs[3].Group = &plant.Key
				},
				plant,
			)
			key := storeArcV062(ctx, n, raw)
			l := layer.Start(ctx, n)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))

			trig, temp := stored[0].Key(), stored[1].Key()
			out, limit := stored[2].Key(), stored[3].Key()
			responses := svctestutil.OpenStreamer(ctx, l.Framer, out)
			stop := startArc(ctx, n, l, key)
			w := DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{trig, temp, limit},
				Start:          telem.Now(),
				ControlSubject: control.Subject{Name: "person"},
			})))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{trig, limit},
				[]telem.Series{
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesV[float32](1.5),
				},
			))).To(BeTrue())
			var got []float32
			Eventually(func(g Gomega) {
				g.Expect(w.Write(frame.NewUnary(temp, telem.NewSeriesV[float32](5)))).
					To(BeTrue())
				var res framer.StreamerResponse
				g.Expect(responses.Outlet()).To(Receive(&res))
				for _, series := range res.Frame.Get(out).Series {
					got = append(got, series.Unmarshal[float32]()...)
				}
				g.Expect(got).ToNot(BeEmpty())
			}, 5*time.Second).Should(Succeed())
			Expect(got).To(HaveEach(value))
			stop()
		},
		Entry(
			"a space before inputs, a dashed stage, and a late variable",
			"func half (d f32) {v f32} f32 {\n    return v / d\n}\n"+
				"stage vent-hold {\n    temp-01 -> half(2) -> cmd-out\n"+
				"    ratio := 5\n}\ntrig => vent-hold",
			"func half(d f32) {v f32} f32 {\n    return v / d\n}\n"+
				"vent_hold := stage {\n    ratio := 5\n"+
				"    'plant.temp-01' -> half(2) -> 'cmd-out'\n}\ntrig => vent_hold",
			float32(2.5),
		),
		Entry(
			"a dashed variable in a function that reads a channel in a folder",
			"func low (g f32) {v f32} f32 {\n    my-limit := limit * g\n"+
				"    return v - my-limit\n}\ntemp-01 -> low(2) -> cmd-out",
			"func low(g f32) {v f32} f32 {\n    my_limit := plant.limit * g\n"+
				"    return v - my_limit\n}\n'plant.temp-01' -> low(2) -> 'cmd-out'",
			float32(2),
		),
		Entry(
			"a late dashed variable in a stage of a sequence",
			"sequence main {\n    stage first {\n        temp-01 -> cmd-out\n"+
				"        my-limit := 2\n    }\n}\ntrig => main",
			"main := sequence {\n    stage first {\n        my_limit := 2\n"+
				"        'plant.temp-01' -> 'cmd-out'\n    }\n}\ntrig => main",
			float32(5),
		),
	)
})
