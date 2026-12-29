// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
)

// flushNow stands in for the cycle stamp a runtime loop passes to Flush.
const flushNow = 1000 * telem.SecondTS

// newStatHarness compiles `source -> stat() -> sink`, where source is channel 100 and
// sink is channel 200, both of data type dt.
func newStatHarness(
	ctx context.Context,
	source, stat, sink string,
	dt telem.DataType,
) *testHarness {
	GinkgoHelper()
	t := types.FromTelem(dt)
	resolver := []symbol.Symbol{
		{Name: source, Kind: symbol.KindChannel, Type: types.Chan(t), ID: 100},
		{Name: sink, Kind: symbol.KindChannel, Type: types.Chan(t), ID: 200},
	}
	return newTextHarness(
		ctx,
		source+" -> "+stat+"() -> "+sink,
		resolver,
		channels.Digest{Key: 100, DataType: dt},
		channels.Digest{Key: 200, DataType: dt},
	)
}

var _ = Describe("Stat Flow Chains", func() {
	Describe("avg", func() {
		It("Should compute the average through a flow chain", func(ctx SpecContext) {
			h := newStatHarness(
				ctx,
				"my_sensor",
				"avg",
				"output_sensor",
				telem.Float64T,
			)
			defer h.Close(ctx)

			inputData := telem.NewSeriesV(10.0, 20.0, 30.0)
			inputData.Alignment = 7
			inputData.TimeRange = telem.TimeRange{
				Start: 1 * telem.SecondTS,
				End:   3 * telem.SecondTS,
			}
			h.SetInput("on_my_sensor_0", 0,
				inputData,
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.Execute(ctx, "avg_0")

			result := h.Output("avg_0", 0)
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 20.0, 0.01))
			Expect(result.Alignment).To(Equal(telem.Alignment(7)))
			Expect(result.TimeRange.Start).To(Equal(1 * telem.SecondTS))

			resultTime := h.OutputTime("avg_0", 0)
			Expect(resultTime.Len()).To(Equal(int64(1)))
			Expect(
				resultTime.Unmarshal[telem.TimeStamp]()[0],
			).To(Equal(3 * telem.SecondTS))
		})

		It("Should compute the average with int32 type", func(ctx SpecContext) {
			h := newStatHarness(
				ctx,
				"sensor",
				"avg",
				"avg_out",
				telem.Int32T,
			)
			defer h.Close(ctx)

			h.SetInput("on_sensor_0", 0,
				telem.NewSeriesV[int32](10, 20, 30),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.Execute(ctx, "avg_0")

			result := h.Output("avg_0", 0)
			Expect(
				result.Unmarshal[int32]()[0],
			).To(BeNumerically("~", 20, 1))
		})
	})

	Describe("min", func() {
		It("Should compute the minimum through a flow chain", func(ctx SpecContext) {
			h := newStatHarness(
				ctx,
				"my_sensor",
				"min",
				"output_sensor",
				telem.Float64T,
			)
			defer h.Close(ctx)

			h.SetInput("on_my_sensor_0", 0,
				telem.NewSeriesV(50.0, 10.0, 30.0),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.Execute(ctx, "min_0")

			result := h.Output("min_0", 0)
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 10.0, 0.01))
		})
	})

	Describe("max", func() {
		It("Should compute the maximum through a flow chain", func(ctx SpecContext) {
			h := newStatHarness(
				ctx,
				"my_sensor",
				"max",
				"output_sensor",
				telem.Float64T,
			)
			defer h.Close(ctx)

			h.SetInput("on_my_sensor_0", 0,
				telem.NewSeriesV(10.0, 50.0, 30.0),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.Execute(ctx, "max_0")

			result := h.Output("max_0", 0)
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 50.0, 0.01))
		})
	})

	Describe("derivative", func() {
		It(
			"Should compute pointwise derivative through a flow chain",
			func(ctx SpecContext) {
				h := newStatHarness(
					ctx,
					"my_sensor",
					"derivative",
					"rate_out",
					telem.Float64T,
				)
				defer h.Close(ctx)

				h.SetInput("on_my_sensor_0", 0,
					telem.NewSeriesV(10.0, 20.0, 40.0),
					telem.NewSeriesSecondsTSV(1, 2, 4),
				)
				h.Execute(ctx, "derivative_0")

				result := h.Output("derivative_0", 0)
				vals := result.Unmarshal[float64]()
				Expect(vals).To(HaveLen(3))
				Expect(vals[0]).To(BeNumerically("~", 0.0, 0.01))
				Expect(vals[1]).To(BeNumerically("~", 10.0, 0.01))
				Expect(vals[2]).To(BeNumerically("~", 10.0, 0.01))
			},
		)
	})

	Describe("Full chain", func() {
		It(
			"Should execute source -> avg -> sink and flush channel writes",
			func(ctx SpecContext) {
				h := newStatHarness(
					ctx,
					"my_sensor",
					"avg",
					"output_sensor",
					telem.Float64T,
				)
				defer h.Close(ctx)

				fr := telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV(10.0, 20.0, 30.0))
				h.ChannelState().Ingest(fr)

				h.Execute(ctx, "on_my_sensor_0")
				h.Execute(ctx, "avg_0")
				h.Execute(ctx, "write_output_sensor_0")

				out, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(out.Get(200).Series).To(HaveLen(1))
				Expect(out.Get(200).Series[0]).To(MatchSeriesDataV(20.0))
			},
		)

		It(
			"Should execute source -> min -> sink and flush channel writes",
			func(ctx SpecContext) {
				h := newStatHarness(
					ctx,
					"pressure",
					"min",
					"min_psi",
					telem.Float64T,
				)
				defer h.Close(ctx)

				fr := telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV(50.0, 10.0, 30.0))
				h.ChannelState().Ingest(fr)

				h.Execute(ctx, "on_pressure_0")
				h.Execute(ctx, "min_0")
				h.Execute(ctx, "write_min_psi_0")

				out, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(out.Get(200).Series[0]).To(MatchSeriesDataV(10.0))
			},
		)
	})
})
