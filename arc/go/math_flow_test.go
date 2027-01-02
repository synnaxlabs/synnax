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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
)

const (
	absSensorKey = 100
	absOutKey    = 200
)

func absChannels(dt types.Type) []symbol.Symbol {
	return channelSymbols(map[string]channelDef{
		"sensor": {dt, absSensorKey},
		"out":    {dt, absOutKey},
	})
}

// runAbs sends each value on sensor in its own cycle, idles once, and returns out.
func runAbs[T telem.NumericSample](
	ctx SpecContext,
	dt types.Type,
	source string,
	values ...T,
) []T {
	GinkgoHelper()
	dataType := telem.InferDataType[T]()
	h := newRuntimeHarness(ctx, "import math\n"+source, absChannels(dt),
		channels.Digest{Key: absSensorKey, DataType: dataType},
		channels.Digest{Key: absOutKey, DataType: dataType},
	)
	defer h.Close(ctx)
	for _, v := range values {
		h.Step(ctx, absSensorKey, telem.NewSeriesV(v))
	}
	h.Tick(ctx, telem.Millisecond)
	fr, _ := h.Flush()
	written := make([]T, 0, len(values))
	written = append(written, readAll[T](fr, absOutKey)...)
	return written
}

// avgStepper runs program from sensor to avg_out and returns a function that sends one
// sample in its own cycle and returns the latest average.
func avgStepper(ctx SpecContext, program string) func(float64) float64 {
	GinkgoHelper()
	resolver := channelSymbols(map[string]channelDef{
		"sensor":  {types.F64(), 100},
		"avg_out": {types.F64(), 200},
	})
	h := newRuntimeHarness(ctx, program, resolver,
		channels.Digest{Key: 100, DataType: telem.Float64T},
		channels.Digest{Key: 200, DataType: telem.Float64T},
	)
	DeferCleanup(h.Close)
	return func(v float64) float64 {
		GinkgoHelper()
		h.Step(ctx, 100, telem.NewSeriesV(v))
		out, _ := h.Flush()
		series := out.Get(200).Series
		Expect(series).ToNot(BeEmpty(), "avg_out should have been written")
		return series[len(series)-1].Unmarshal[float64]()[0]
	}
}

// runDerivative sends three indexed samples from my_sensor through program in one
// cycle.
func runDerivative(ctx SpecContext, program string) *runtimeHarness {
	GinkgoHelper()
	resolver := channelSymbols(map[string]channelDef{
		"my_sensor": {types.F64(), 100},
		"rate_out":  {types.F64(), 200},
	})
	h := newRuntimeHarness(ctx, program, resolver,
		channels.Digest{Key: 100, DataType: telem.Float64T},
		channels.Digest{Key: 200, DataType: telem.Float64T},
	)
	DeferCleanup(h.Close)
	h.IngestIndexed(
		99,
		telem.NewSeriesSecondsTSV(1, 2, 4),
		100,
		telem.NewSeriesV(10.0, 20.0, 40.0),
	)
	h.Tick(ctx, telem.Millisecond)
	h.channelState.ClearReads()
	return h
}

func absTypeEntry[T telem.NumericSample](
	dt types.Type,
	values, expected []T,
) TableEntry {
	return Entry(dt.String(), func(ctx SpecContext) {
		source := "func magnitude(x chan " + dt.String() + ") " + dt.String() +
			" {\n    return math.abs(x)\n}\nmagnitude(sensor) -> out"
		Expect(runAbs(ctx, dt, source, values...)).To(Equal(expected))
	})
}

var _ = Describe("Math Flow Chains", func() {
	Describe("avg", func() {
		It("Should compute the average through a flow chain", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"my_sensor":     {types.F64(), 100},
				"output_sensor": {types.F64(), 200},
			})
			h := newRuntimeHarness(ctx, `my_sensor -> avg() -> output_sensor`, resolver,
				channels.Digest{Key: 100, DataType: telem.Float64T},
				channels.Digest{Key: 200, DataType: telem.Float64T},
			)
			defer h.Close(ctx)

			h.Step(ctx, 100, telem.NewSeriesV(10.0, 20.0, 30.0))

			result := h.Output("avg_0", 0)
			Expect(result.Len()).To(Equal(int64(1)))
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 20.0, 0.01))

			resultTime := h.OutputTime("avg_0", 0)
			Expect(resultTime.Len()).To(Equal(int64(1)))

			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(out.Get(200).Series).To(HaveLen(1))
			Expect(
				out.Get(200).Series[0].Unmarshal[float64]()[0],
			).To(BeNumerically("~", 20.0, 0.01))
		})

		It("Should compute the average with int32 type", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"sensor":  {types.I32(), 100},
				"avg_out": {types.I32(), 200},
			})
			h := newRuntimeHarness(ctx, `sensor -> avg() -> avg_out`, resolver,
				channels.Digest{Key: 100, DataType: telem.Int32T},
				channels.Digest{Key: 200, DataType: telem.Int32T},
			)
			defer h.Close(ctx)

			h.Step(ctx, 100, telem.NewSeriesV[int32](10, 20, 30))

			result := h.Output("avg_0", 0)
			Expect(result.Len()).To(Equal(int64(1)))
			Expect(
				result.Unmarshal[int32]()[0],
			).To(BeNumerically("~", 20, 1))

			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(
				out.Get(200).Series[0].Unmarshal[int32]()[0],
			).To(BeNumerically("~", 20, 1))
		})

		It(
			"Should compute the average using qualified math.avg name",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"my_sensor":     {types.F64(), 100},
					"output_sensor": {types.F64(), 200},
				})
				h := newRuntimeHarness(ctx, `import math
my_sensor -> math.avg() -> output_sensor`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float64T},
					channels.Digest{Key: 200, DataType: telem.Float64T},
				)
				defer h.Close(ctx)

				h.Step(ctx, 100, telem.NewSeriesV(10.0, 20.0, 30.0))

				result := h.Output("math.avg_0", 0)
				Expect(result.Len()).To(Equal(int64(1)))
				Expect(
					result.Unmarshal[float64]()[0],
				).To(BeNumerically("~", 20.0, 0.01))
			},
		)

		It(
			"avg(count=N) resets the window when sampleCount reaches N",
			func(ctx SpecContext) {
				step := avgStepper(ctx, `sensor -> avg(count=3) -> avg_out`)
				Expect(
					step(10.0),
				).To(BeNumerically("~", 10.0, 0.001), "first sample; window has 1 sample")
				Expect(
					step(20.0),
				).To(BeNumerically("~", 15.0, 0.001), "second sample; avg(10, 20)")
				Expect(
					step(30.0),
				).To(BeNumerically("~", 20.0, 0.001), "third sample; avg(10, 20, 30); sampleCount is now 3")
				Expect(step(1000.0)).To(BeNumerically("~", 1000.0, 0.001),
					"fourth sample should trigger reset (sampleCount>=3) and average only [1000]; "+
						"a broken reset would give (10+20+30+1000)/4 = 265")
			},
		)

		It(
			"avg() with no window input accumulates indefinitely",
			func(ctx SpecContext) {
				step := avgStepper(ctx, `sensor -> avg() -> avg_out`)
				Expect(step(10.0)).To(BeNumerically("~", 10.0, 0.001))
				Expect(step(20.0)).To(BeNumerically("~", 15.0, 0.001))
				Expect(step(30.0)).To(BeNumerically("~", 20.0, 0.001))
				Expect(step(1000.0)).To(BeNumerically("~", 265.0, 0.001),
					"no input → no reset → running avg over all four samples = 265; "+
						"a reset here would give 1000 (only the fresh sample)")
			},
		)
	})

	Describe("min", func() {
		It("Should compute the minimum through a flow chain", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"my_sensor":     {types.F64(), 100},
				"output_sensor": {types.F64(), 200},
			})
			h := newRuntimeHarness(ctx, `my_sensor -> min() -> output_sensor`, resolver,
				channels.Digest{Key: 100, DataType: telem.Float64T},
				channels.Digest{Key: 200, DataType: telem.Float64T},
			)
			defer h.Close(ctx)

			h.Step(ctx, 100, telem.NewSeriesV(50.0, 10.0, 30.0))

			result := h.Output("min_0", 0)
			Expect(result.Len()).To(Equal(int64(1)))
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 10.0, 0.01))
			Expect(h.OutputTime("min_0", 0).Len()).To(Equal(int64(1)))

			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(
				out.Get(200).Series[0].Unmarshal[float64]()[0],
			).To(BeNumerically("~", 10.0, 0.01))
		})

		It(
			"Should compute the minimum using qualified math.min name",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"my_sensor":     {types.F64(), 100},
					"output_sensor": {types.F64(), 200},
				})
				h := newRuntimeHarness(ctx, `import math
my_sensor -> math.min() -> output_sensor`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float64T},
					channels.Digest{Key: 200, DataType: telem.Float64T},
				)
				defer h.Close(ctx)

				h.Step(ctx, 100, telem.NewSeriesV(50.0, 10.0, 30.0))

				result := h.Output("math.min_0", 0)
				Expect(result.Len()).To(Equal(int64(1)))
				Expect(
					result.Unmarshal[float64]()[0],
				).To(BeNumerically("~", 10.0, 0.01))
			},
		)
	})

	Describe("max", func() {
		It("Should compute the maximum through a flow chain", func(ctx SpecContext) {
			resolver := channelSymbols(map[string]channelDef{
				"my_sensor":     {types.F64(), 100},
				"output_sensor": {types.F64(), 200},
			})
			h := newRuntimeHarness(ctx, `my_sensor -> max() -> output_sensor`, resolver,
				channels.Digest{Key: 100, DataType: telem.Float64T},
				channels.Digest{Key: 200, DataType: telem.Float64T},
			)
			defer h.Close(ctx)

			h.Step(ctx, 100, telem.NewSeriesV(10.0, 50.0, 30.0))

			result := h.Output("max_0", 0)
			Expect(result.Len()).To(Equal(int64(1)))
			Expect(
				result.Unmarshal[float64]()[0],
			).To(BeNumerically("~", 50.0, 0.01))
			Expect(h.OutputTime("max_0", 0).Len()).To(Equal(int64(1)))

			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(
				out.Get(200).Series[0].Unmarshal[float64]()[0],
			).To(BeNumerically("~", 50.0, 0.01))
		})

		It(
			"Should compute the maximum using qualified math.max name",
			func(ctx SpecContext) {
				resolver := channelSymbols(map[string]channelDef{
					"my_sensor":     {types.F64(), 100},
					"output_sensor": {types.F64(), 200},
				})
				h := newRuntimeHarness(ctx, `import math
my_sensor -> math.max() -> output_sensor`, resolver,
					channels.Digest{Key: 100, DataType: telem.Float64T},
					channels.Digest{Key: 200, DataType: telem.Float64T},
				)
				defer h.Close(ctx)

				h.Step(ctx, 100, telem.NewSeriesV(10.0, 50.0, 30.0))

				result := h.Output("math.max_0", 0)
				Expect(result.Len()).To(Equal(int64(1)))
				Expect(
					result.Unmarshal[float64]()[0],
				).To(BeNumerically("~", 50.0, 0.01))
			},
		)
	})

	Describe("derivative", func() {
		It(
			"Should compute pointwise derivative through a flow chain",
			func(ctx SpecContext) {
				h := runDerivative(ctx, `my_sensor -> derivative() -> rate_out`)
				result := h.Output("derivative_0", 0)
				Expect(result.Len()).To(Equal(int64(3)))
				Expect(h.OutputTime("derivative_0", 0).Len()).To(Equal(int64(3)))

				out, changed := h.Flush()
				Expect(changed).To(BeTrue())
				vals := out.Get(200).Series[0].Unmarshal[float64]()
				Expect(vals).To(HaveLen(3))
				Expect(vals[0]).To(BeNumerically("~", 0.0, 0.01))
				Expect(vals[1]).To(BeNumerically("~", 10.0, 0.01))
				Expect(vals[2]).To(BeNumerically("~", 10.0, 0.01))
			},
		)

		It(
			"Should compute derivative using qualified math.derivative name",
			func(ctx SpecContext) {
				h := runDerivative(ctx, `import math
my_sensor -> math.derivative() -> rate_out`)
				result := h.Output("math.derivative_0", 0)
				Expect(result.Len()).To(Equal(int64(3)))

				out, changed := h.Flush()
				Expect(changed).To(BeTrue())
				vals := out.Get(200).Series[0].Unmarshal[float64]()
				Expect(vals[0]).To(BeNumerically("~", 0.0, 0.01))
				Expect(vals[1]).To(BeNumerically("~", 10.0, 0.01))
				Expect(vals[2]).To(BeNumerically("~", 10.0, 0.01))
			},
		)

		DescribeTable("Should convert from the unit of the input per second",
			func(ctx SpecContext, input, output string, factor float64) {
				h := newRuntimeHarness(ctx, `import math
my_sensor -> math.derivative() -> rate_out`,
					channelSymbols(map[string]channelDef{
						"my_sensor": {units.In(types.F64(), input), 100},
						"rate_out":  {units.In(types.F64(), output), 200},
					}),
					channels.Digest{Key: 100, DataType: telem.Float64T},
					channels.Digest{Key: 200, DataType: telem.Float64T},
				)
				DeferCleanup(h.Close)
				h.IngestIndexed(99, telem.NewSeriesSecondsTSV(1, 2, 4),
					100, telem.NewSeriesV(10.0, 20.0, 60.0))
				h.Tick(ctx, telem.Millisecond)
				out, _ := h.Flush()
				Expect(out.Get(200).Series).To(HaveLen(1))
				Expect(
					out.Get(200).Series[0].Unmarshal[float64](),
				).To(HaveExactElements(
					BeZero(),
					BeNumerically("~", 10*factor, 1e-9*factor),
					BeNumerically("~", 20*factor, 1e-9*factor),
				))
			},
			Entry("into its unit", "psi", "psi/s", 1.0),
			Entry("into no unit", "psi", "", 1.0),
			Entry("from no unit", "", "psi/s", 1.0),
			Entry("into a larger unit", "bar", "kPa/s", 100.0),
			Entry("into a longer time", "m", "km/h", 3.6),
			Entry("into a listed unit of its size", "J", "kW", 0.001),
			Entry("of a time span", "ms", "%", 0.1),
			Entry("of a rate", "kHz", "Hz/s", 1000.0),
			Entry("of a temperature", "°C", "°F/s", 1.8),
			Entry("of a gauge pressure", "psig", "psi/s", 1.0),
		)

		It("Should take the derivative of a timestamp channel", func(ctx SpecContext) {
			h := newRuntimeHarness(ctx, `import math
clock -> math.derivative() -> rate_out`,
				channelSymbols(map[string]channelDef{
					"clock":    {types.TimeStamp(), 100},
					"rate_out": {types.F64(), 200},
				}),
				channels.Digest{Key: 100, DataType: telem.TimestampT},
				channels.Digest{Key: 200, DataType: telem.Float64T},
			)
			DeferCleanup(h.Close)
			stamps := telem.NewSeriesSecondsTSV(1, 2, 4)
			h.IngestIndexed(99, stamps, 100, stamps)
			h.Tick(ctx, telem.Millisecond)
			out, changed := h.Flush()
			Expect(changed).To(BeTrue())
			Expect(out.Get(200).Series[0].Unmarshal[float64]()).
				To(Equal([]float64{0, 1e9, 1e9}))
		})
	})

	Describe("abs", func() {
		DescribeTable(
			"Should give the absolute value in the type of the argument",
			func(ctx SpecContext, run func(SpecContext)) { run(ctx) },
			absTypeEntry(
				types.I8(),
				[]int8{-5, 5, 0, math.MinInt8},
				[]int8{5, 5, 0, math.MinInt8},
			),
			absTypeEntry(
				types.I16(),
				[]int16{-5, 5, 0, math.MinInt16},
				[]int16{5, 5, 0, math.MinInt16},
			),
			absTypeEntry(
				types.I32(),
				[]int32{-5, 5, 0, math.MinInt32},
				[]int32{5, 5, 0, math.MinInt32},
			),
			absTypeEntry(
				types.I64(),
				[]int64{-5, 5, 0, math.MinInt64},
				[]int64{5, 5, 0, math.MinInt64},
			),
			absTypeEntry(
				types.U8(),
				[]uint8{5, 0, math.MaxUint8},
				[]uint8{5, 0, math.MaxUint8},
			),
			absTypeEntry(
				types.U16(),
				[]uint16{5, 0, math.MaxUint16},
				[]uint16{5, 0, math.MaxUint16},
			),
			absTypeEntry(
				types.U32(),
				[]uint32{5, 0, math.MaxUint32},
				[]uint32{5, 0, math.MaxUint32},
			),
			absTypeEntry(
				types.U64(),
				[]uint64{5, 0, math.MaxUint64},
				[]uint64{5, 0, math.MaxUint64},
			),
			absTypeEntry(
				types.F32(),
				[]float32{-1.5, 1.5, 0, float32(math.Inf(-1))},
				[]float32{1.5, 1.5, 0, float32(math.Inf(1))},
			),
			absTypeEntry(
				types.F64(),
				[]float64{-1.5, 1.5, 0, math.Inf(-1)},
				[]float64{1.5, 1.5, 0, math.Inf(1)},
			),
		)

		It("Should give NaN for NaN", func(ctx SpecContext) {
			written := runAbs(ctx, types.F64(), `
			func magnitude(x chan f64) f64 {
				return math.abs(x)
			}
			magnitude(sensor) -> out`, math.NaN())
			Expect(written).To(HaveLen(1))
			Expect(math.IsNaN(written[0])).To(BeTrue())
		})

		DescribeTable("Should run a function with a channel input on each new value",
			func(ctx SpecContext, body string, values, expected []float64) {
				source := "func deviation(x chan f64, target f64) f64 {\n" + body +
					"\n}\ndeviation(sensor, 100.0) -> out"
				Expect(runAbs(ctx, types.F64(), source, values...)).To(Equal(expected))
			},
			Entry("an expression",
				"return math.abs(x - target)",
				[]float64{90, 130, 100}, []float64{10, 30, 0}),
			Entry("a channel",
				"return math.abs(x)",
				[]float64{-90, 130}, []float64{90, 130}),
			Entry("a variable",
				"v := x - target\nreturn math.abs(v)",
				[]float64{90, 130}, []float64{10, 30}),
			Entry("a float literal",
				"return x + math.abs(-2.5)",
				[]float64{1, 2}, []float64{3.5, 4.5}),
			Entry("an integer literal",
				"return x + math.abs(-3)",
				[]float64{1, 2}, []float64{4, 5}),
			Entry("a nested call",
				"return math.abs(math.abs(x) - target)",
				[]float64{-90, 130}, []float64{10, 30}),
		)

		DescribeTable("Should run a call at the head of a flow on each new value",
			func(ctx SpecContext, source string, values, expected []float64) {
				Expect(runAbs(ctx, types.F64(), source, values...)).To(Equal(expected))
			},
			Entry("a channel",
				"math.abs(sensor) -> out",
				[]float64{-90, 130}, []float64{90, 130}),
			Entry("a channel expression",
				"math.abs(sensor + 1.0) -> out",
				[]float64{-90, 130}, []float64{89, 131}),
		)

		It("Should not compile a piped call", func(ctx SpecContext) {
			root := symbol.NewRoot(nil, stl.NewSymbols())
			for _, s := range absChannels(types.F64()) {
				root.Parent.AddChild(&s)
			}
			t := arc.Text{Raw: "import math\nsensor -> math.abs() -> out"}
			Expect(
				arc.CompileText(ctx, t, root),
			).Error().
				To(MatchError(ContainSubstring(
					"missing required argument: parameter 'value' of func 'math.abs'",
				)))
		})
	})
})
