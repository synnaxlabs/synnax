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

var _ = Describe("Check: a peak inside one series", func() {
	DescribeTable("Should reach each node of a stage",
		func(ctx SpecContext, function, line string, samples []float64, want bool) {
			digests := []channels.Digest{
				{Key: 100, DataType: telem.Float64T},
				{Key: 101, DataType: telem.Uint8T},
				{Key: 102, DataType: telem.Uint8T},
			}
			prog := compileWithModules(ctx, function+`
			sequence main() {
			    stage watch {
			        `+line+`
			    }
			    stage abort {
			        1 -> out
			    }
			}
			start => main()`, nil, channelSymbols(map[string]channelDef{
				"p":     {types.F64(), 100},
				"out":   {types.U8(), 101},
				"start": {types.U8(), 102},
			}))
			h := newProgramHarness(ctx, prog, digests...)
			defer h.Close(ctx)
			h.Step(ctx, 102, telem.NewSeriesV[uint8](1))
			h.Ingest(100, telem.NewSeries(samples))
			h.Tick(ctx, telem.Millisecond)
			for _, n := range prog.IR.Nodes {
				text := fmt.Sprintf("NODE %s of type %s:", n.Key, n.Type)
				for _, in := range n.Inputs {
					text += fmt.Sprintf(" in %s %s", in.Name, in.Type)
				}
				for i, o := range n.Outputs {
					text += fmt.Sprintf(" | out %s %v", o.Name, h.Output(n.Key, i))
				}
				GinkgoWriter.Println(text, "| reads", n.Channels.Read)
			}
			fr, _ := h.Flush()
			fired := len(readAll[uint8](fr, 101)) > 0
			GinkgoWriter.Printf("PEAK %q with %v fired %v\n", line, samples, fired)
			Expect(fired).To(Equal(want))
		},
		Entry("=>, 490 and 510", "", "p > 500 => abort", []float64{490, 510}, true),
		Entry("=>, 510 and 490", "", "p > 500 => abort", []float64{510, 490}, true),
		Entry("select, 490 and 510", "",
			"p > 500 -> select() -> { true: abort }", []float64{490, 510}, true),
		Entry("select, 510 and 490", "",
			"p > 500 -> select() -> { true: abort }", []float64{510, 490}, true),
		Entry("a function that compares, then select, 510 and 490",
			"func over() {v f64} bool { return v > 500.0 }",
			"p -> over() -> select() -> { true: abort }", []float64{510, 490}, true),
		Entry("a function that compares, 510 and 490",
			"func over() {v f64} bool { return v > 500.0 }",
			"p -> over() => abort", []float64{510, 490}, true),
		Entry("a function that remembers, 510 and 490", `
			func over() {v f64} bool {
			    hit bool $= false
			    if v > 500.0 { hit = true }
			    return hit
			}`, "p -> over() => abort", []float64{510, 490}, true),
	)
})
