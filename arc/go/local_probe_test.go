// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Local probe", func() {
	DescribeTable("Should send",
		func(ctx SpecContext, src, name string, want float64) {
			h := newRuntimeHarness(ctx, src, channelSymbols(map[string]channelDef{
				name:   {types.F64(), 100},
				"trig": {types.U8(), 101},
				"out":  {types.F64(), 102},
			}),
				channels.Digest{Key: 100, DataType: telem.Float64T},
				channels.Digest{Key: 101, DataType: telem.Uint8T},
				channels.Digest{Key: 102, DataType: telem.Float64T},
			)
			defer h.Close(ctx)
			var got []float64
			for i := range 6 {
				if i == 1 {
					h.Ingest(101, telem.NewSeriesV[uint8](1))
				}
				h.Ingest(100, telem.NewSeriesV(7.0))
				h.Tick(ctx, telem.Millisecond)
				h.channelState.ClearReads()
				out, _ := h.Flush()
				for _, s := range out.Get(102).Series {
					for j := range int(s.Len()) {
						got = append(got, telem.ValueAt[float64](s, j))
					}
				}
			}
			AddReportEntry("out", fmt.Sprint(got))
			Expect(got).ToNot(BeEmpty())
			Expect(got).To(HaveEach(want))
		},
		Entry("this branch: the kept text",
			"main := sequence {\n\tstage a {\n\t\tpt := 2.0\n\t\tpt -> out\n\t}\n}\ntrig => main",
			"pt", 2.0),
		Entry("this branch: the text that the faulty upgrade wrote",
			"main := sequence {\n\tstage a {\n\t\tpt := 2.0\n\t\tplant.pt -> out\n\t}\n}\ntrig => main",
			"plant.pt", 7.0),
	)
})
