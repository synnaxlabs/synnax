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
	"fmt"
	"strings"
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
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the upgrade of a subtraction from a module", func() {
	// Each text compiles on v0.62.1.
	DescribeTable(
		"Should keep a text that compiles",
		func(ctx SpecContext, src string) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
			storeModule(ctx, n, "export limit := i64(5)")
			spaced := strings.ReplaceAll(src, "-", " - ")
			arcs := storeArcs(ctx, n, []string{src, spaced}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			upgraded := sourceOf(ctx, n, arcs[0])
			_, err := l.Arc.CompileProgram(ctx, arcs[0])
			AddReportEntry(
				"upgraded",
				fmt.Sprintf("%q, compile error: %v", upgraded, err),
			)
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal(spaced))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[1]))
			Expect(upgraded).To(Equal(src))
			Expect(err).ToNot(HaveOccurred())
		},
		Entry("of a module of the user in a function",
			"import m\nfunc f(n f32) i64 {\n    return m.limit-i64(n)\n}"),
		Entry("of a module of the user, with a use of the function",
			"import m\nfunc f(n f32) i64 {\n    return m.limit-i64(n)\n}\nx := f(2)"),
		Entry(
			"a length",
			"import m\nfunc f(s series f64) i64 {\n    return m.limit-len(s)\n}",
		),
		Entry("a parameter", "import m\nfunc f(n i64) i64 {\n    return m.limit-n\n}"),
		Entry(
			"a loop variable",
			"import m\nfunc f() i64 {\n    t := i64(0)\n    for i := range(3) {\n        t = m.limit-i\n    }\n    return t\n}",
		),
		Entry(
			"another member",
			"import m\nfunc f() i64 {\n    return m.limit-m.limit\n}",
		),
		Entry("of the math module",
			"import math\nfunc f(n f32) f64 {\n    return math.inf-f64(n)\n}"),
	)

	It(
		"Should give a calculation the value of its subtractions, beside a channel that "+
			"has the name of one",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			const expression = "return a-b + a-f32(b)"
			stored := storeV062(
				ctx,
				n,
				[]string{"a", "b", "a-b", "calc"},
				func(cs []channelv1.Channel) { cs[3].Expression = expression },
			)
			l := MustOpenContext(layer.Open(ctx, n))
			StartRun(l.Run)
			out := stored[3].Key()
			Expect(expressionOf(ctx, n, out)).To(Equal(expression))
			keys := channel.Keys{stored[0].Key(), stored[1].Key(), stored[2].Key()}
			w := MustOpen(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, Start: telem.SecondTS, ControlSubject: testSubject,
			}))
			streamer := MustSucceed(l.Framer.NewStreamer(ctx, framer.StreamerConfig{
				Keys: channel.Keys{out}, SendOpenAck: true,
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
			var res framer.StreamerResponse
			Eventually(func(g Gomega) {
				g.Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[float32](10),
					telem.NewSeriesV[float32](3),
					telem.NewSeriesV[float32](100),
				}))).To(BeTrue())
				g.Expect(responses.Outlet()).To(Receive(&res))
			}).WithTimeout(10 * time.Second).WithPolling(5 * time.Millisecond).
				Should(Succeed())
			Expect(res.Frame.Get(out).Series).ToNot(BeEmpty())
			Expect(res.Frame.Get(out).Series[0].Unmarshal[float32]()).
				To(HaveEach(float32(14)))
		},
	)
})
