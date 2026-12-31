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

// A task still writes daq_time here, so a function that takes it must go on with the
// channel itself: only it has the times of the task.
var _ = Describe("Check: a function that takes a time channel that stays", func() {
	// convert converts text while daq_time stays and gets the path newPath.
	convert := func(ctx SpecContext, text, newPath string) retired.Result {
		GinkgoHelper()
		f := facts()
		stays := daq
		stays.Stays, stays.Extra = true, newPath
		f.Channels = map[channel.Key]retired.Channel{daqTime: stays}
		return MustSucceed(retired.Convert(ctx, program(text), f))
	}
	DescribeTable("Should go on with the channel",
		func(ctx SpecContext, newPath, want string) {
			const text = "func f(c chan i64 ns) {\n    stamp_in = c\n}\n\n" +
				"trig -> f(c=daq_time)"
			res := convert(ctx, text, newPath)
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(res.Stops).To(BeEmpty())
			Expect(res.Reads).To(BeEmpty())
			Expect(res.Stays).To(HaveLen(1))
		},
		Entry("under its name", "",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time)"),
		Entry("under a new name", "daq_time_2",
			"func f(c chan i64 ns) {\n    stamp_in = c\n}\n\ntrig -> f(c=daq_time_2)"),
	)
	DescribeTable("Should go on with the channel when the function writes it",
		func(ctx SpecContext, newPath, want string) {
			const text = "func f(c chan i64 ns) {\n    c = stamp_in\n}\n\n" +
				"trig -> f(c=daq_time)"
			res := convert(ctx, text, newPath)
			Expect(res.Program.Sources[0].Text).To(Equal(want))
			Expect(res.Stops).To(BeEmpty())
		},
		Entry("under its name", "",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time)"),
		Entry("under a new name", "daq_time_2",
			"func f(c chan i64 ns) {\n    c = stamp_in\n}\n\ntrig -> f(c=daq_time_2)"),
	)
})
