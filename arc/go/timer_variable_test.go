// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Timers with a variable that has no unit", func() {
	DescribeTable("Should take the variable as nanoseconds",
		func(ctx SpecContext, source string) {
			h := newRuntimeHarness(ctx, "import time\n"+source, channelSymbols(
				map[string]channelDef{"flag": {types.U8(), 100}},
			), channels.Digest{Key: 100, DataType: telem.Uint8T})
			defer h.Close(ctx)
			fires := func(elapsed telem.TimeSpan) int {
				h.Tick(ctx, elapsed)
				out, _ := h.Flush()
				return len(readAll[uint8](out, 100))
			}
			first := fires(0)
			Expect(first + fires(9)).To(Equal(first))
			Expect(fires(20)).To(Equal(1))
		},
		Entry("in a wait", "p := 10\ntime.wait(duration=p) -> flag"),
		Entry("in a wait with no parameter name", "p := 10\ntime.wait(p) -> flag"),
		Entry("in a bare wait", "p := 10\nwait(duration=p) -> flag"),
		Entry("in an interval", "p := 10\ntime.interval(period=p) -> flag"),
		Entry("in a stage parameter",
			"stage s(d i64) {\ntime.wait(duration=d) -> flag\n}\ntrue => s(d=10)"),
		Entry("in a sequence variable",
			"sequence s() {\np := 10\nstage a {\ntime.wait(duration=p) -> flag\n}\n}\n"+
				"true => s()"),
		Entry("with a declared type", "p i64 := 10\ntime.wait(duration=p) -> flag"),
	)
})
