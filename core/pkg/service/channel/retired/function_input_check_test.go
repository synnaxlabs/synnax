// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/retired"
	. "github.com/synnaxlabs/x/testutil"
)

// The data channel of daq_time holds timestamps here, so a function that takes it has
// the same input type before and after. The compiler then finds no wrong conversion.
var _ = Describe("Check: a function that takes a time channel of timestamps", func() {
	convert := func(ctx SpecContext, text string) retired.Result {
		GinkgoHelper()
		Expect(compile(ctx, text)).To(MatchError(ContainSubstring("daq_time")))
		f := facts()
		f.Channels = map[channel.Key]retired.Channel{daqTime: {
			Key:   daqTime,
			Path:  "daq_time",
			Users: []retired.User{{Key: feedTime, Path: "feed_time"}},
			Extra: "daq_time_extra",
		}}
		return MustSucceed(retired.Convert(ctx, program(text), f))
	}

	It("Should read the time in the function", func(ctx SpecContext) {
		res := convert(ctx, "func f(c chan i64 ns, x i64 ns) {\n    if c > x {\n"+
			"        guard = 1.0\n    }\n}\n\ntrig -> f(c=daq_time, x=5ns)")
		Expect(res.Stops).To(BeEmpty())
		Expect(res.Program.Sources[0].Text).To(Equal(
			"import time\n\nfunc f(c chan i64 ns, x i64 ns) {\n" +
				"    if time.of(c) > x {\n        guard = 1.0\n    }\n}\n\n" +
				"trig -> f(c=feed_time, x=5ns)",
		))
		Expect(compile(ctx, res.Program.Sources[0].Text)).To(Succeed())
	})

	DescribeTable("Should leave a function that also takes the value of a channel",
		func(ctx SpecContext, text string, line int) {
			res := convert(ctx, text)
			Expect(res.Program.Sources[0].Text).To(Equal(text))
			Expect(res.Reads).To(BeEmpty())
			Expect(res.Stops).To(ConsistOf(SatisfyAll(
				HaveField("Line", line), HaveField("Input", true),
			)))
		},
		Entry("in another call",
			"func f(c chan i64 ns, x i64 ns) {\n    if c > x {\n"+
				"        guard = 1.0\n    }\n}\n\n"+
				"trig -> f(c=daq_time, x=5ns)\nvalve -> f(c=stamp_in, x=5ns)", 7),
		Entry("in an expression",
			"func g(c chan i64 ns, x i64 ns) f64 {\n    if c > x {\n"+
				"        return 1.0\n    }\n    return 0.0\n}\n\n"+
				"func f() {\n    guard = g(stamp_in, 5ns)\n}\n\ntrig -> f()\n"+
				"trig -> g(c=daq_time, x=5ns) -> valve", 13),
	)
})
