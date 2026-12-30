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

var _ = Describe("Writes to a variable in one cycle", func() {
	resolver := channelSymbols(map[string]channelDef{
		"start": {types.U8(), 100},
		"x":     {types.F64(), 101},
		"y":     {types.F64(), 102},
		"out":   {types.F64(), 200},
	})
	DescribeTable("Should keep the last write in the cycles that follow",
		func(ctx SpecContext, body string, expected ...float64) {
			h := newRuntimeHarness(ctx, `
			sequence main() {
				`+body+`
			}
			start => main()
			`, resolver,
				channels.Digest{Key: 100, DataType: telem.Uint8T},
				channels.Digest{Key: 101, DataType: telem.Float64T},
				channels.Digest{Key: 102, DataType: telem.Float64T},
				channels.Digest{Key: 200, DataType: telem.Float64T},
			)
			defer h.Close(ctx)
			var written []float64
			collect := func() {
				out, _ := h.Flush()
				written = append(written, readAll[float64](out, 200)...)
			}
			h.Step(ctx, 100, telem.NewSeriesV[uint8](1))
			collect()
			h.Ingest(101, telem.NewSeriesV(10.0))
			h.Step(ctx, 102, telem.NewSeriesV(20.0))
			collect()
			for range 3 {
				h.Tick(ctx, telem.Millisecond)
				collect()
			}
			Expect(written).To(Equal(expected))
		},
		Entry("from a variable into a stateful variable", `
				n f64 := 0.0
				total f64 $= 1.0
				stage s {
					5.0 -> n
					n -> total
					total -> out
				}`, 0.0, 5.0),
		Entry("from two channels", `
				v f64 := 0.0
				stage s {
					x -> v
					y -> v
					v -> out
				}`, 0.0, 20.0),
		Entry("from two channels into a stateful variable", `
				v f64 $= 0.0
				stage s {
					y -> v
					x -> v
					v -> out
				}`, 0.0, 10.0),
		Entry("from two literals", `
				v f64 := 0.0
				stage s {
					1.0 -> v
					2.0 -> v
					v -> out
				}`, 0.0, 2.0),
	)
})
