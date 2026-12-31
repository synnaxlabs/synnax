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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Batches of a channel with no clock", func() {
	resolver := channelSymbols(map[string]channelDef{
		"start": {types.F64(), 100},
		"x":     {types.F64(), 101},
		"out":   {types.F64(), 200},
	})
	// run sends each value of batches as its own batch of x in one frame, and returns
	// the values that source writes.
	run := func(ctx SpecContext, source string, batches ...float64) []float64 {
		GinkgoHelper()
		h := newRuntimeHarness(ctx, source, resolver,
			channels.Digest{Key: 100, DataType: telem.Float64T},
			channels.Digest{Key: 101, DataType: telem.Float64T},
			channels.Digest{Key: 200, DataType: telem.Float64T},
		)
		defer h.Close(ctx)
		h.Step(ctx, 100, telem.NewSeriesV(1.0))
		h.Flush()
		var fr telem.Frame[uint32]
		for _, v := range batches {
			ser := telem.NewSeriesV(v)
			ser.Alignment = h.alignment
			h.alignment++
			fr = fr.Append(101, ser)
		}
		var written []float64
		h.channelState.IngestArrival(fr)
		for {
			h.Tick(ctx, telem.Millisecond)
			h.channelState.ClearReads()
			out, _ := h.Flush()
			written = append(written, readAll[float64](out, 200)...)
			if !h.channelState.IngestHeld() {
				return written
			}
		}
	}

	DescribeTable("Should give each batch to the flow",
		func(ctx SpecContext, source string) {
			Expect(run(ctx, source, 1, 2, 3, 4)).To(Equal([]float64{1, 2, 3, 4}))
		},
		Entry("through an expression", "x * 1.0 -> out"),
		Entry("through a function that names the channel", `
			func same() f64 {
				return x
			}
			x -> same() -> out`),
		Entry("from a channel", "x -> out"),
		Entry("through a function", `
			func same() {v f64} f64 {
				return v
			}
			x -> same() -> out`),
		Entry("in a stage", `
			sequence main() {
				stage s {
					x -> out
				}
			}
			start => main()`),
	)

	DescribeTable("Should fire a transition on a value that a later batch clears",
		func(ctx SpecContext, condition string) {
			Expect(run(ctx, `
				sequence main() {
					stage wait {
						`+condition+` => next
					}
					stage done {
						5.0 -> out
					}
				}
				start => main()`, 1, 0)).To(Equal([]float64{5}))
		},
		Entry("of the channel", "x"),
		Entry("of a comparison", "x == 1.0"),
	)
})
