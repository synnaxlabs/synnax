// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package flow_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

var resolver = []symbol.Symbol{
	{
		Name: "on",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{
					Name: "channel",
					Type: types.String(),
				},
			},
		}),
	},
	{
		Name: "once",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{}),
	},
	{
		Name: "processor",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{}),
	},
	{
		Name: "sensor_chan",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
	},
	{
		Name: "output_chan",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
	},
	{
		Name: "temp_sensor",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
	},
	{
		Name: "valve_cmd",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
	},
	{
		Name: "temperature",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
	},
	{
		Name: "main",
		Kind: symbol.KindSequence,
		Type: types.Sequence(),
	},
	{
		Name: "initialization",
		Kind: symbol.KindStage,
		Type: types.Stage(),
	},
	{
		Name: "pressurization",
		Kind: symbol.KindStage,
		Type: types.Stage(),
	},
	{
		Name: "abort",
		Kind: symbol.KindStage,
		Type: types.Stage(),
	},
	{
		Name: "sensor",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F32()),
	},
	{
		Name: "pressure",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F32()),
	},
	{
		Name: "start_cmd",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.Bool()),
	},
}

// logChannels holds a flag channel and the channels that routed branches write to.
var logChannels = []symbol.Symbol{
	{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
	{Name: "log_str", Kind: symbol.KindChannel, Type: types.Chan(types.String())},
	{Name: "log_num", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
}

// gateSource declares a gate function that routes a u8 value to its yes or no output.
const gateSource = `
			func gate() {value u8} (yes u8, no u8) {
			    if (value > 0) {
			        yes = 1
			    } else {
			        no = 1
			    }
			}
`

func analyzeProgram(
	bCtx SpecContext,
	source string,
	root *symbol.Symbol,
) context.Context[parser.IProgramContext] {
	GinkgoHelper()
	ast := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, ast, root)
	analyzer.AnalyzeProgram(ctx)
	return ctx
}

var _ = Describe("Flow Statements", func() {
	Describe("Function Without Input Braces", func() {
		It(
			"Should detect when function follows function invocation without input braces",
			func(bCtx SpecContext) {
				intervalResolver := []symbol.Symbol{
					{
						Name: "tick",
						Kind: symbol.KindFunction,
						Type: types.Function(types.FunctionProperties{
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Inputs: types.Params{
								{Name: "period", Type: types.TimeSpan()},
							},
						}),
					},
				}
				ast := MustSucceed(parser.Parse(`
func sim_daq() {}

tick(period=50ms) -> sim_daq`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, intervalResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("channel expected: sim_daq is not a channel"))
				Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Notes[0].Message,
				).To(Equal("use sim_daq() to instantiate the function"))
			},
		)

		It(
			"Should detect when function follows channel without input braces",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func sim_daq() {}
sensor_chan -> sim_daq`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("channel expected: sim_daq is not a channel"))
				Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Notes[0].Message,
				).To(Equal("use sim_daq() to instantiate the function"))
			},
		)

		It(
			"Should detect when function follows expression without input braces",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func sim_daq() {}
sensor_chan > 100 -> sim_daq`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("channel expected: sim_daq is not a channel"))
				Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Notes[0].Message,
				).To(Equal("use sim_daq() to instantiate the function"))
			},
		)
	})

	Describe("Anonymous Input Values", func() {
		It("Should accept multiple anonymous input values", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
func transform(scale f64, offset f64) {x f64} f64 {
    return x * scale + offset
}

func sink() {}

sensor_chan -> transform(2.5, 0.1) -> sink()`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should accept partial anonymous input when trailing params have defaults",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func controller(setpoint f64, gain f64 = 1.0) {}

sensor_chan -> controller(100.0)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should detect type mismatch in anonymous input values",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func filter(threshold f64) {x f64} f64 {
    return x
}

func sink() {}

sensor_chan -> filter("hello") -> sink()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("type mismatch"))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("threshold"))
			},
		)

		It("Should reject too many anonymous input values", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
func filter(threshold f64) {x f64} f64 {
    return x
}

func sink() {}

sensor_chan -> filter(5.0, 20, 30) -> sink()`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("too many arguments"))
		})

		It(
			"Should reject partial anonymous input missing required params",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func controller(setpoint f64, gain f64) {}

sensor_chan -> controller(100.0)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("missing required argument: parameter 'gain' of func 'controller'"))
			},
		)

		It("Should accept a single anonymous input value", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
func filter(threshold f64) {x f64} f64 {
    return x
}

func sink() {}

sensor_chan -> filter(5.0) -> sink()`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should accept a channel identifier as anonymous input value",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func controller(sensor chan f64, setpoint f64) {
    v := sensor
}

sensor_chan -> controller(sensor_chan, 100.0)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should reject zero anonymous input values when params are required",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func filter(threshold f64) {x f64} f64 {
    return x
}

func sink() {}

sensor_chan -> filter() -> sink()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect((*ctx.Diagnostics)[0].Message).To(
					Equal(
						"missing required argument: parameter 'threshold' of func 'filter'",
					),
				)
			},
		)

		It(
			"Should accept empty input when all params have defaults",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func controller(gain f64 = 1.0, offset f64 = 0.0) {}

sensor_chan -> controller()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should detect type mismatch in second anonymous input value",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func transform(scale f64, offset f64) {x f64} f64 {
    return x * scale + offset
}

func sink() {}

sensor_chan -> transform(2.5, "bad") -> sink()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("type mismatch"))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("offset"))
			},
		)
	})

	Describe("Positional arguments with a trigger-first param", func() {
		// Mirrors stdlib funcs (control.set_authority, channels.write) whose
		// trigger is the first input param, so positional binding accounts for it.
		triggerFirstResolver := []symbol.Symbol{
			{
				Name: "set_auth",
				Kind: symbol.KindFunction,
				Exec: symbol.ExecFlow,
				Type: types.Function(types.FunctionProperties{
					Inputs: types.Params{
						{
							Name:  ir.DefaultOutputParam,
							Type:  types.U8(),
							Value: uint8(0),
						},
						{Name: "value", Type: types.U8()},
						{Name: "channel", Type: types.U8(), Value: uint8(0)},
					},
				}),
				Trigger: symbol.TriggerInput(ir.DefaultOutputParam),
			},
			{
				Name: "start_high_cmd",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()),
			},
		}

		It(
			"Should bind a positional value to the first non-trigger param on a standalone node",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
sequence main() {
    stage done {
        set_auth(0)
    }
}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, triggerFirstResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should bind a positional value while the upstream feeds the trigger",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`start_high_cmd -> set_auth(200)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, triggerFirstResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should count only non-trigger params when rejecting too many positional values",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
sequence main() {
    stage done {
        set_auth(0, 1, 2)
    }
}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, triggerFirstResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.String(),
				).To(ContainSubstring("too many arguments"))
				Expect(
					ctx.Diagnostics.String(),
				).To(ContainSubstring("takes at most 2"))
			},
		)
	})

	Describe("WASM functions used as flow nodes", func() {
		wasmResolver := []symbol.Symbol{
			{
				Name: "compute",
				Kind: symbol.KindFunction,
				Exec: symbol.ExecWASM,
				Type: types.Function(types.FunctionProperties{
					Inputs: types.Params{{Name: "input", Type: types.F64()}},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F64()},
					},
				}),
				Trigger: symbol.TriggerOnly,
			},
			{
				Name: "src_chan",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   20,
			},
			{Name: "out_chan", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
			{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
			{Name: "label", Kind: symbol.KindChannel, Type: types.Chan(types.String())},
			{Name: "count", Kind: symbol.KindChannel, Type: types.Chan(types.I64())},
		}
		analyze := func(
			bCtx SpecContext,
			source string,
		) context.Context[parser.IProgramContext] {
			GinkgoHelper()
			return analyzeProgram(bCtx, source, NewRoot(nil, wasmResolver...))
		}
		expressionNode := func(
			ctx context.Context[parser.IProgramContext],
		) *symbol.Symbol {
			GinkgoHelper()
			sym := MustSucceed(ctx.Scope.Resolve(ctx, "expression_0"))
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.AST).To(BeAssignableToTypeOf(&parser.FunctionContext{}))
			return sym
		}

		It("Should register the node as an expression node", func(bCtx SpecContext) {
			ctx := analyze(bCtx, `compute(src_chan) -> out_chan`)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			sym := expressionNode(ctx)
			output := MustBeOK(sym.Type.Outputs.Get(ir.DefaultOutputParam))
			Expect(output.Type).To(Equal(types.F64()))
			Expect(sym.Channels.Read).To(HaveKeyWithValue(uint32(20), "src_chan"))
			Expect(*ctx.CallEdges).To(HaveLen(1))
			Expect((*ctx.CallEdges)[0].Callee.Name).To(Equal("compute"))
		})

		It("Should type-check the call arguments", func(bCtx SpecContext) {
			ctx := analyze(bCtx, `src_chan -> compute() -> out_chan`)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"missing required argument: parameter 'input' of func 'compute'",
			))
		})

		It("Should check the node output against the sink", func(bCtx SpecContext) {
			ctx := analyze(bCtx, `compute(src_chan) -> flag`)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"func compute output type f64 does not match channel flag value type " +
					"bool",
			))
		})

		It(
			"Should feed a downstream func from the node output",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, `
func scale(factor f64) {value f64} f64 { return value * factor }
compute(src_chan) -> scale(factor=2.0) -> out_chan`)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should check the node output against a downstream trigger",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, `
func gate() {value bool} bool { return value }
compute(src_chan) -> gate() -> flag`)
				Expect(ctx.Diagnostics.String()).To(ContainSubstring(
					"upstream value type f64 does not match func 'gate' " +
						"trigger parameter 'value' type bool\n" +
						"  note: hint: compare the value to get a bool, such as " +
						"value != 0",
				))
			},
		)

		It(
			"Should register a stage node as an expression node",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, `
sequence main() {
    stage start {
        compute(src_chan)
    }
}`)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				expressionNode(ctx)
			},
		)

		It(
			"Should register a routing entry node as an expression node",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, `
func demux() {value f64} (high f64, low f64) {
    if (value > 100.0) {
        high = value
    } else {
        low = value
    }
}
src_chan -> demux() -> {
    high: compute(src_chan) -> out_chan,
    low: 0.0 -> out_chan
}`)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				expressionNode(ctx)
			},
		)

		It("Should accept the len builtin as a flow node", func(bCtx SpecContext) {
			ctx := analyze(bCtx, `len(label) -> count`)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			sym := expressionNode(ctx)
			output := MustBeOK(sym.Type.Outputs.Get(ir.DefaultOutputParam))
			Expect(output.Type).To(Equal(types.I64()))
		})

		It(
			"Should accept the len builtin with its named input",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, `len(input=label) -> count`)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				expressionNode(ctx)
			},
		)

		DescribeTable("Should reject bad arguments to the len builtin",
			func(bCtx SpecContext, source, message string) {
				ctx := analyze(bCtx, source)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
			},
			Entry("unknown named argument",
				`len(unknown=label) -> count`,
				"[E3004]: unknown parameter: 'unknown' for func 'len'"),
			Entry("too many positional arguments",
				`len(label, label) -> count`,
				"too many arguments: func 'len' takes at most 1"),
			Entry("duplicate named argument",
				`len(input=label, input=label) -> count`,
				"[E3003]: duplicate argument: parameter 'input' of func 'len'"),
			Entry("too many positional arguments in a func body",
				`func f() {} i64 {
    return len(label, label)
}`,
				"too many arguments: func 'len' takes at most 1"),
		)
	})

	Describe("Channel to func Flows", func() {
		Context("function to function connections", func() {
			It(
				"Should detect when func with no output connects to func expecting input",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func source() {}
func sink() {v u8} {}
source() -> sink()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Code,
					).To(Equal(codes.FlowConnection.Code))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(Equal("invalid flow connection: func 'source' has no return value but 'sink' expects an input parameter"))
				},
			)

			It(
				"Should detect type mismatch between func output and next func input",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func producer() u8 {
    return 1
}
func consumer() {v f64} {}
producer() -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("does not match"))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("trigger parameter"))
				},
			)

			It(
				"Should detect unit mismatch between func output and next func input",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func producer() f32 psi {
    return 5psi
}
func consumer() {v f32 bar} {}
producer() -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("does not match"))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("trigger parameter"))
				},
			)

			It(
				"Should detect when func with multiple params is used without routing table",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func source() u8 {
    return 1
}
func multi() {a u8, b u8} {}
source() -> multi()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(Equal("missing required argument: parameter 'b' of func 'multi'"))
				},
			)

			It(
				"Should detect when func with named outputs is chained without routing table",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func splitter() (high f64, low f64) {
    high = 1.0
    low = 0.0
}
func consumer() {v f64} {}
splitter() -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("has named outputs and requires a routing table"))
				},
			)

			It(
				"Should allow valid func-to-func connection with matching types",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func producer() f64 {
    return 1.0
}
func consumer() {v f64} {}
producer() -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				},
			)
		})

		Context("channel to function type checking", func() {
			It(
				"Should detect when non-channel identifier is used as flow source",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "my_func",
							Kind: symbol.KindFunction,
							Type: types.Function(types.FunctionProperties{}),
						},
					}
					ast := MustSucceed(parser.Parse(`
func consumer() {v f64} {}
my_func -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(Equal("channel expected: my_func is not a channel"))
				},
			)

			It(
				"Should detect channel value type mismatch with func parameter",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "int_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func consumer() {v f64} {}
int_chan -> consumer()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect((*ctx.Diagnostics)[0].Message).To(Equal(
						"type mismatch: upstream value type i32 does not match func 'consumer' trigger parameter 'v' type f64",
					))
					Expect(ctx.Diagnostics.String()).To(
						ContainSubstring("note: hint: use f64(value) to convert"),
					)
				},
			)
		})

		It("Should parse simple channel to func flow", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			once() -> processor()
			`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should return an error when once of the tasks being called is not defined",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			once() -> processor()
			`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Complete analysis reports all undefined symbols
				Expect(*ctx.Diagnostics).To(HaveLen(2))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("undefined symbol: once"))
				Expect(
					(*ctx.Diagnostics)[1].Message,
				).To(Equal("undefined symbol: processor"))
			},
		)

		It(
			"Should verify func input parameters match the expected signature types",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func controller(setpoint f64, input chan f64, output chan f64) {
			    value := input
			    if value > setpoint {
			        output = value
			    }
			}
			// This should work - types match
			sensor_chan -> controller(setpoint=100.0, input=sensor_chan, output=output_chan)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should detect when func is invoked with missing required parameters",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func filter(threshold f64, input chan f64, output chan f64) {
			    value := input
			    if value > threshold {
			        output = value
			    }
			}
			// Missing 'threshold' and 'output' parameters
			sensor_chan -> filter(input=sensor_chan)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Complete analysis reports all missing required parameters
				Expect(*ctx.Diagnostics).To(HaveLen(2))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("missing required argument: parameter 'threshold' of func 'filter'"))
				Expect(
					(*ctx.Diagnostics)[1].Message,
				).To(Equal("missing required argument: parameter 'output' of func 'filter'"))
			},
		)

		It(
			"Should allow omitting input param with default value",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func controller(setpoint f64, gain f64 = 1.0) {}

			sensor_chan -> controller(setpoint=100.0)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should allow overriding input param default value", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func controller(setpoint f64, gain f64 = 1.0) {}

			sensor_chan -> controller(setpoint=100.0, gain=2.5)`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should still require input params without defaults",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func controller(setpoint f64, gain f64 = 1.0) {}

			sensor_chan -> controller(gain=2.5)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("missing required argument: parameter 'setpoint' of func 'controller'"))
			},
		)

		It(
			"Should detect when func is invoked with extra parameters not in signature",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func simple(input chan f64) {
			    value := input
			}
			// 'extra' is not a valid input parameter for 'simple'
			sensor_chan -> simple(input=sensor_chan, extra=42.0)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("unknown parameter: 'extra' for func 'simple'"))
			},
		)

		It(
			"Should detect type mismatch in func input parameters",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func typed_task(threshold f64, count u32, message str, input chan f64) {
			    value := input
			    if value > threshold {
			    // do something
			}
			}
			// Type mismatches:
			// - threshold should be f64, but given str
			// - count should be u32, but given f64
			// - message should be str, but given number
			sensor_chan -> typed_task(
			    threshold = "not a number",
			    count = 3.14,
			    message = 42,
			    input = sensor_chan
			)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Complete analysis reports all type mismatches
				Expect(*ctx.Diagnostics).ToNot(BeEmpty())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("type mismatch"))
			},
		)

		It(
			"Should accept correct types for func input parameters",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func typed_task(threshold f64, count u32, message str, input chan f64) {
			    value := input
			    if value > threshold {
			    // do something
			}
			}
			// All types match correctly
			sensor_chan -> typed_task(
			    threshold = 100.5,
			    count = u32(42),
			    message = "hello",
			    input = sensor_chan
			)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should allow channels as both sources and targets in flow statements",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func process(input chan f64, output chan f64) {
			    value := input
			    processed := value * 2.0
			    output = processed
			}
			// Channel as source -> func -> channel as target
			temp_sensor -> process(input=temp_sensor, output=valve_cmd)
			// Direct channel to channel piping (no fn)
			// This represents a direct connection/pass-through
			sensor_chan -> output_chan
			// Channel as source in multi-func flow
			sensor_chan -> process(input=sensor_chan, output=output_chan) -> valve_cmd`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should understand channel pass-through triggers tasks on new values",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func logger(value chan f64) {
			    v := value
			    // Log the value
			}

			func controller(temp chan f64, setpoint f64) {
			    current := temp
			    if current > setpoint {
			    // Take action
			}
			}
			// Channel pass-through - these trigger tasks on channel updates
			// The channel IS the implicit first parameter to the fn
			temperature -> controller(temp=temperature, setpoint=100.0)
			// This is shorthand for: "when sensor_chan gets a value, pass it to logger"
			sensor_chan -> logger(value=sensor_chan)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should implicitly convert channel sources to on{channel} func invocations",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func display(input chan f64) {
			    value := input
			    // Display the value
			}
			// This channel as source:
			sensor_chan -> display(input=sensor_chan)`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				// The analyzer should have converted the channel source to an "on" fn
				// This test verifies that the "on" func is required in the resolver
			},
		)

		It("Using channel as source", func(bCtx SpecContext) {
			// Create a resolver without the "on" fn
			noOnResolver := []symbol.Symbol{
				{
					Name: "sensor_chan",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
				},
			}

			ast := MustSucceed(parser.Parse(`
			func display(input chan f64) {
			    value := input
			}
			// This should fail because "on" func is not available
			sensor_chan -> display(input=sensor_chan)`))

			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, noOnResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should convert expressions in flow statements to anonymous tasks",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func alarm() {}
func logger() {}
// Expression as source - should be converted to anonymous fn
// The expression "sensor_chan > 100" becomes an anonymous func that:
// 1. Reads from sensor_chan
// 2. Evaluates the comparison
// 3. Outputs u8 (boolean) result
sensor_chan > 100 -> alarm()
// Arithmetic expression
 (sensor_chan * 1.8) + 32.0 -> logger()`))

				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				// The expressions should be validated successfully
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should validate that expressions in flows only reference channels and literals",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
func alarm() {}

func setup() {
    threshold := 100 // Variables can only exist in functions/tasks
}
// This should fail - can't use variables in flow expressions
// 'threshold' doesn't exist at the inter-func layer scope
sensor_chan > threshold -> alarm()`))

				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(Equal("undefined symbol: threshold"))
			},
		)
	})

	Describe("Multi-Output fns and Routing Tables", func() {
		Context("routing table structure validation", func() {
			It(
				"Should detect output routing table not following a func",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func target() {v f64} {}
sensor_chan -> {
    high: target()
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					d := (*ctx.Diagnostics)[0]
					Expect(d.Code).To(Equal(codes.RoutingTable.Code))
					Expect(
						d.Message,
					).To(ContainSubstring("output routing table must follow a func invocation"))
				},
			)

			It(
				"Should reject a routing entry writing to a top-level variable",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func demux() {value f64} (high f64, low f64) {
    high = value
    low = value
}

some_var f64 := 0.0

sensor_chan -> demux() -> {
    high: some_var
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(Equal("invalid assignment: cannot reassign top-level variable 'some_var'"))
				},
			)

			It(
				"Should accept a stage-scoped variable as a routing entry sink",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func demux() {value f64} (high f64, low f64) {
    high = value
    low = value
}

sequence main() {
    stage first {
        v := false
        sensor_chan -> demux() -> {
            high: true -> v
        }
    }
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				},
			)

			It(
				"Should accept a channel alias as a routing entry sink",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
						{
							Name: "out_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.Bool()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func demux() {value f64} (high f64, low f64) {
    high = value
    low = value
}

sequence main() {
    stage first {
        sink := out_chan
        sensor_chan -> demux() -> {
            high: true -> sink
        }
    }
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				},
			)

			It(
				"Should reject a channel-read variable as a routing entry sink",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func demux() {value f64} (high f64, low f64) {
    high = value
    low = value
}

sequence main() {
    stage first {
        v := sensor_chan * 2.0
        sensor_chan -> demux() -> {
            high: 1.0 -> v
        }
    }
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					d := (*ctx.Diagnostics)[0]
					Expect(d.Code).To(Equal(codes.ReadOnlyWrite.Code))
					Expect(
						d.Message,
					).To(Equal("read-only write: cannot write to channel-read variable v; it is read-only"))
				},
			)

			It(
				"Should reject a routing entry whose output does not match the variable sink type",
				func(bCtx SpecContext) {
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
					}
					ast := MustSucceed(parser.Parse(`
func demux() {value f64} (high f64, low f64) {
    high = value
    low = value
}

sequence main() {
    stage first {
        v u8 := 0
        sensor_chan -> demux() -> {
            high: "hello" -> v
        }
    }
}`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("does not match channel v value type u8"))
				},
			)

			It(
				"Should accept a stage name as a routing table target",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
func router() {value f64} (high u8, low u8) {
    if (value > 50) {
        high = 1
    } else {
        low = 1
    }
}

sequence main() {
    stage first {
        sensor_chan -> router() -> {
            high: opt_1,
        }
    }
    stage opt_1 {}
}`))
					localResolver := []symbol.Symbol{
						{
							Name: "sensor_chan",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.F64()),
						},
					}
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, localResolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				},
			)
		})

		It("Should analyze func with multiple named outputs", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux(threshold f64) {value f32} (high f32, low f32) {
			    if (value > f32(threshold)) {
			        high = value
			    } else {
			        low = value
			    }
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

			demuxSymbol := MustSucceed(ctx.Scope.Resolve(ctx, "demux"))
			// Verify this has named outputs (not a default output)
			_, hasDefaultOutput := demuxSymbol.Type.Outputs.Get(ir.DefaultOutputParam)
			hasNamedOutputs := len(demuxSymbol.Type.Outputs) > 1 ||
				(len(demuxSymbol.Type.Outputs) == 1 && !hasDefaultOutput)
			Expect(hasNamedOutputs).To(BeTrue())
			Expect(demuxSymbol.Type.Outputs).To(HaveLen(2))

			highParam := MustBeOK(demuxSymbol.Type.Outputs.Get("high"))
			Expect(highParam.Type).To(Equal(types.F32()))

			lowParam := MustBeOK(demuxSymbol.Type.Outputs.Get("low"))
			Expect(lowParam.Type).To(Equal(types.F32()))
		})

		It("Should analyze routing table with named outputs", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux(threshold f64) {value f64} (high f64, low f64) {
			    if (value > threshold) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func alarm() {value f64} {}
			func logger() {value f64} {}

			sensor_chan -> demux(threshold=100.0) -> {
			    high: alarm(),
			    low: logger()
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should detect when routing table is used with func without named outputs",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func simple() {value f64} f64 {
			    return value * 2.0
			}

			func target() {value f64} {}

			sensor_chan -> simple() -> {
			    output: target()
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("does not have named outputs"))
			},
		)

		It("Should detect when routing to non-existent output", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func target() {value f64} {}

			sensor_chan -> demux() -> {
			    high: target(),
			    medium: target()
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Message,
			).To(ContainSubstring("does not have output 'medium'"))
		})

		It("Should type-check routing table targets", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func u32_target() {value u32} {}

			sensor_chan -> demux() -> {
			    high: u32_target()
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("does not match"))
		})

		It("Should analyze routing table with chained nodes", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func multiplier() {value f64} f64 {
			    return value * 2.0
			}

			func alarm() {value f64} {}
			func logger() {value f64} {}

			sensor_chan -> demux() -> {
			    high: multiplier() -> alarm(),
			    low: logger()
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should analyze routing table with chained nodes via =>",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func multiplier() {value f64} f64 {
			    return value * 2.0
			}

			func alarm() {value f64} {}
			func logger() {value f64} {}

			sensor_chan -> demux() -> {
			    high: multiplier() => alarm(),
			    low: logger()
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should type-check multi-node case body via chain, not select output",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "sensor_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
					{
						Name: "log_num",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: "above" -> log_str,
			    low: 1 -> log_num
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should type-check multi-node case body via => chain, not select output",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "sensor_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
					{
						Name: "log_num",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: "above" => log_str,
			    low: 1 => log_num
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(ConsistOf(
					HaveField("Code", codes.TruthyCondition.Code),
					HaveField("Code", codes.TruthyCondition.Code),
				))
			},
		)

		It(
			"Should reject type mismatch in a chained case body node",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "sensor_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: 123 -> log_str,
			    low: "below" -> log_str
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("does not match channel log_str value type str"))
			},
		)

		It(
			"Should reject type mismatch in a => chained case body node",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "sensor_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: 123 => log_str,
			    low: "below" => log_str
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(
					ContainSubstring("does not match channel log_str value type str"),
				)
			},
		)

		DescribeTable(
			"Should reject a polymorphic func output that does not match the sink",
			func(bCtx SpecContext, fn string, src, sink types.Type) {
				customResolver := StaticResolver{
					{Name: "src", Kind: symbol.KindChannel, Type: types.Chan(src)},
					{Name: "sink", Kind: symbol.KindChannel, Type: types.Chan(sink)},
				}
				source := `
			import math

			src -> ` + fn + `() -> sink`
				ast := MustSucceed(parser.Parse(source))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				errs := ctx.Diagnostics.Errors()
				Expect(errs).To(HaveLen(1))
				Expect(errs[0].Message).To(ContainSubstring(
					"func " + fn + " output type " + src.String() +
						" does not match channel sink value type " + sink.String(),
				))
				line := strings.Split(source, "\n")[errs[0].Range.Start.Line]
				Expect(int(errs[0].Range.Start.Character)).To(
					Equal(strings.Index(line, "sink")),
				)
			},
			Entry("avg f32 into f64", "math.avg", types.F32(), types.F64()),
			Entry("avg f64 into f32", "math.avg", types.F64(), types.F32()),
			Entry("avg u8 into f32", "math.avg", types.U8(), types.F32()),
			Entry("avg i32 into u8", "math.avg", types.I32(), types.U8()),
			Entry("avg f32 into str", "math.avg", types.F32(), types.String()),
			Entry("avg u8 into str", "math.avg", types.U8(), types.String()),
			Entry("min f32 into f64", "math.min", types.F32(), types.F64()),
			Entry("min f32 into str", "math.min", types.F32(), types.String()),
			Entry("max f32 into f64", "math.max", types.F32(), types.F64()),
			Entry("max f32 into str", "math.max", types.F32(), types.String()),
		)

		DescribeTable(
			"Should accept a polymorphic func output that matches the sink",
			func(bCtx SpecContext, fn string, t types.Type) {
				customResolver := StaticResolver{
					{Name: "src", Kind: symbol.KindChannel, Type: types.Chan(t)},
					{Name: "sink", Kind: symbol.KindChannel, Type: types.Chan(t)},
				}
				ast := MustSucceed(parser.Parse(`
			import math

			src -> ` + fn + `() -> sink`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
			Entry("avg f32", "math.avg", types.F32()),
			Entry("avg f64", "math.avg", types.F64()),
			Entry("avg u8", "math.avg", types.U8()),
			Entry("avg i32", "math.avg", types.I32()),
			Entry("min f64", "math.min", types.F64()),
			Entry("max f64", "math.max", types.F64()),
		)

		It(
			"Should keep polymorphic calls independent across sinks",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "a_f32",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
					{
						Name: "out_f32",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
					{
						Name: "b_f64",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "out_f64",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			import math

			a_f32 -> math.avg() -> out_f32
			b_f64 -> math.avg() -> out_f64`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should reject a func with named outputs in a non-terminal chain position",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "sensor_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_num",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: demux() -> log_num,
			    low: 1 -> log_num
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("named outputs and requires a routing table"))
			},
		)

		It(
			"Should accept select() with boolean discriminator and string-literal chain bodies",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			flag -> select() -> {
			    true: "high" -> log_str,
			    false: "low" -> log_str
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should accept select() with => chain bodies", func(bCtx SpecContext) {
			customResolver := StaticResolver{
				{
					Name: "flag",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
				},
				{
					Name: "log_str",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
				},
			}
			ast := MustSucceed(parser.Parse(`
			flag -> select() -> {
			    true: "high" => log_str,
			    false: "low" => log_str
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(*ctx.Diagnostics).To(ConsistOf(
				HaveField("Code", codes.TruthyCondition.Code),
				HaveField("Code", codes.TruthyCondition.Code),
			))
		})

		It(
			"Should infer channel value type for a channel in a non-terminal chain position",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "source_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "feed_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_num",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func pass() {value f64} f64 {
			    return value
			}

			source_chan -> demux() -> {
			    high: feed_chan -> pass() -> log_num,
			    low: 1 -> log_num
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should report undefined symbol for an unresolved func in a chain",
			func(bCtx SpecContext) {
				customResolver := StaticResolver{
					{
						Name: "source_chan",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "log_num",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			source_chan -> demux() -> {
			    high: unknown_fn() -> log_num,
			    low: 1 -> log_num
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("unknown_fn"))
			},
		)

		It(
			"Should accept anonymous stage with multiple parallel flow statements per case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: stage {
			                "yes_branch_a" -> log_str
			                "yes_branch_b" -> log_str
			                1 -> log_num
			            },
			            no: stage {
			                "no_branch_a" -> log_str
			                "no_branch_b" -> log_str
			                0 -> log_num
			            }
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept anonymous sequence with multiple sequential steps per case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: sequence {
			                "yes_step_1" -> log_str
			                "yes_step_2" -> log_str
			                1 -> log_num
			            },
			            no: sequence {
			                "no_step_1" -> log_str
			                "no_step_2" -> log_str
			                0 -> log_num
			            }
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should register anonymous stage case bodies under the lexically enclosing scope",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			stage main() {
			    flag -> gate() -> {
			        yes: stage { "yes_branch" -> log_str },
			        no: stage { "no_branch" -> log_str }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				mainScope := ctx.Scope.FindChild("main")
				Expect(mainScope).ToNot(BeNil())
				var anonymous []*symbol.Symbol
				for _, child := range mainScope.Children() {
					if strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
						anonymous = append(anonymous, child)
					}
				}
				Expect(anonymous).To(HaveLen(2),
					"both anonymous stages must be registered under main with the synth prefix")
			},
		)

		It(
			"Should register anonymous sequence case bodies under the lexically enclosing scope",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			stage main() {
			    flag -> gate() -> {
			        yes: sequence {
			            "yes_a" -> log_str
			            "yes_b" -> log_str
			        },
			        no: sequence {
			            "no_a" -> log_str
			            "no_b" -> log_str
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				mainScope := ctx.Scope.FindChild("main")
				Expect(mainScope).ToNot(BeNil())
				var anonymous []*symbol.Symbol
				for _, child := range mainScope.Children() {
					if strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
						anonymous = append(anonymous, child)
					}
				}
				Expect(anonymous).To(HaveLen(2),
					"both anonymous sequences must be registered under main with the synth prefix")
			},
		)

		It("Should reject a named anonymous stage case body", func(bCtx SpecContext) {
			customResolver := []symbol.Symbol{
				{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
				{
					Name: "log_str",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
				},
			}
			ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage owner {
			        flag -> gate() -> {
			            yes: stage my_step { "yes_branch" -> log_str },
			            no: stage { "no_branch" -> log_str }
			        }
			    }
			}`, NewRoot(nil, customResolver...))
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			msgs := make([]string, 0, len(*ctx.Diagnostics))
			for _, d := range *ctx.Diagnostics {
				msgs = append(msgs, d.Message)
			}
			Expect(msgs).To(ContainElement(
				"a stage or sequence cannot have a name here",
			), "diagnostics: %v", msgs)
		})

		It(
			"Should reject a named anonymous sequence case body",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage owner {
			        flag -> gate() -> {
			            yes: sequence my_seq { "yes_branch" -> log_str },
			            no: sequence { "no_branch" -> log_str }
			        }
			    }
			}`, NewRoot(nil, customResolver...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				msgs := make([]string, 0, len(*ctx.Diagnostics))
				for _, d := range *ctx.Diagnostics {
					msgs = append(msgs, d.Message)
				}
				Expect(msgs).To(ContainElement(
					"a stage or sequence cannot have a name here",
				), "diagnostics: %v", msgs)
			},
		)

		It(
			"Should reject `=> name` from a peer stage targeting a named anonymous",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "trigger",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage owner {
			        flag -> gate() -> {
			            yes: stage child { "took_yes" -> log_str },
			            no: stage { "took_no" -> log_str }
			        }
			    }
			    stage peer {
			        trigger => child
			    }
			}`, NewRoot(nil, customResolver...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse(),
					"expected peer to be unable to reference anonymous by name; got: %s",
					ctx.Diagnostics.String())
			},
		)

		It(
			"Should accept a routing table mixing one anonymous case body and one chain case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: stage {
			                "yes_anonymous" -> log_str
			                1 -> log_num
			            },
			            no: "no_chain" -> log_str
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should reject a type mismatch inside an anonymous stage case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: stage {
			                "wrong_type" -> log_num
			            }
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("does not match"))
			},
		)

		It(
			"Should reject a type mismatch inside an anonymous sequence case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: sequence {
			                "wrong_type" -> log_num
			            }
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("does not match"))
			},
		)

		It(
			"Should report an undefined symbol referenced inside an anonymous stage case body",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        flag -> gate() -> {
			            yes: stage {
			                "hello" -> mystery_chan
			            }
			        }
			    }
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("mystery_chan"))
			},
		)

		It(
			"Should accept an anonymous case body routed off a custom multi-output func",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "pressure",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
					},
					{
						Name: "vent_log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
					{
						Name: "press_log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
					{
						Name: "abort_log",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			func decide(low f64, high f64) {value f64} (vent u8, press u8, abort u8) {
			    if (value < low) {
			        vent = 1
			    } else if (value <= high) {
			        press = 1
			    } else {
			        abort = 1
			    }
			}

			sequence main() {
			    stage hold {
			        pressure -> decide(low=30.0, high=80.0) -> {
			            vent: stage { "vent" -> vent_log },
			            press: sequence {
			                "press_step_1" -> press_log
			                "press_step_2" -> press_log
			            },
			            abort: "abort" -> abort_log
			        }
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept nested routing tables inside an anonymous stage case body",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "outer_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "inner_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ctx := analyzeProgram(bCtx, gateSource+`
			sequence main() {
			    stage hold {
			        outer_flag -> gate() -> {
			            yes: stage {
			                inner_flag -> gate() -> {
			                    yes: stage { "inner_yes" -> log_str },
			                    no: "inner_no" -> log_str
			                }
			            }
			        }
			    }
			}`, NewRoot(nil, customResolver...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept a top-level anonymous stage with multiple parallel flow statements",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag != 0 => stage {
			    "branch_a" -> log_str
			    "branch_b" -> log_str
			    1 -> log_num
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept a top-level anonymous sequence with multiple sequential steps",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag != 0 => sequence {
			    "step_1" -> log_str
			    "step_2" -> log_str
			    1 -> log_num
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should register top-level anonymous stage flow targets under the root scope",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "other",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			flag => stage { "first_branch" -> log_str }
			other => stage { "second_branch" -> log_str }`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				var anonymous []*symbol.Symbol
				for _, child := range ctx.Scope.Children() {
					if strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
						anonymous = append(anonymous, child)
					}
				}
				Expect(anonymous).To(HaveLen(2),
					"both top-level anonymous stage flow targets must be registered under the root scope")
			},
		)

		It(
			"Should register top-level anonymous sequence flow targets under the root scope",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "other",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			flag => sequence {
			    "first_a" -> log_str
			    "first_b" -> log_str
			}
			other => sequence {
			    "second_a" -> log_str
			    "second_b" -> log_str
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())

				var anonymous []*symbol.Symbol
				for _, child := range ctx.Scope.Children() {
					if strings.HasPrefix(child.Name, ir.AnonymousPrefix) {
						anonymous = append(anonymous, child)
					}
				}
				Expect(anonymous).To(HaveLen(2),
					"both top-level anonymous sequence flow targets must be registered under the root scope")
			},
		)

		It(
			"Should reject a named top-level anonymous stage flow target",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag => stage my_step { "branch" -> log_str }`,
					NewRoot(nil, logChannels...),
				)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				msgs := make([]string, 0, len(*ctx.Diagnostics))
				for _, d := range *ctx.Diagnostics {
					msgs = append(msgs, d.Message)
				}
				Expect(msgs).To(ContainElement(
					"a stage or sequence cannot have a name here",
				), "diagnostics: %v", msgs)
			},
		)

		It(
			"Should reject a named top-level anonymous sequence flow target",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag => sequence my_seq { "branch" -> log_str }`,
					NewRoot(nil, logChannels...),
				)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				msgs := make([]string, 0, len(*ctx.Diagnostics))
				for _, d := range *ctx.Diagnostics {
					msgs = append(msgs, d.Message)
				}
				Expect(msgs).To(ContainElement(
					"a stage or sequence cannot have a name here",
				), "diagnostics: %v", msgs)
			},
		)

		It(
			"Should reject `=> name` from a peer stage targeting a named anonymous flow target",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "trigger",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			sequence main() {
			    stage owner {
			        flag => stage child { "took" -> log_str }
			    }
			    stage peer {
			        trigger => child
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse(),
					"expected peer to be unable to reference anonymous by name; got: %s",
					ctx.Diagnostics.String())
			},
		)

		It(
			"Should accept a top-level scope mixing one anonymous flow target and one plain flow chain",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag != 0 => stage {
			    "anonymous_branch" -> log_str
			    1 -> log_num
			}
			flag -> log_num`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should reject a type mismatch inside a top-level anonymous stage flow target",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag => stage {
			    "wrong_type" -> log_num
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.Errors()[0].Message,
				).To(ContainSubstring("does not match"))
			},
		)

		It(
			"Should reject a type mismatch inside a top-level anonymous sequence flow target",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag => sequence {
			    "wrong_type" -> log_num
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.Errors()[0].Message,
				).To(ContainSubstring("does not match"))
			},
		)

		It(
			"Should report an undefined symbol referenced inside a top-level anonymous stage flow target",
			func(bCtx SpecContext) {
				ctx := analyzeProgram(bCtx, `
			flag => stage {
			    "hello" -> mystery_chan
			}`, NewRoot(nil, logChannels...))
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.Errors()[0].Message,
				).To(ContainSubstring("mystery_chan"))
			},
		)

		It(
			"Should accept nested top-level anonymous flow targets",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "outer_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "inner_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			outer_flag => stage {
			    inner_flag => stage { "inner" -> log_str }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept a top-level anonymous flow body containing a routing table with its own anonymous body",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "outer_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "inner_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			outer_flag => stage {
			    inner_flag -> select() -> {
			        true: stage { "inner" -> log_str }
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should accept a top-level routing case anonymous body containing an anonymous flow body",
			func(bCtx SpecContext) {
				customResolver := []symbol.Symbol{
					{
						Name: "outer_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "inner_flag",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
					{
						Name: "log_str",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
					},
				}
				ast := MustSucceed(parser.Parse(`
			outer_flag -> select() -> {
			    true: stage {
			        inner_flag => stage { "inner" -> log_str }
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, customResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should route to channels in routing table", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: output_chan,
			    low: temp_sensor
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It("Should warn about unassigned outputs", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func incomplete() {value f32} (high f32, low f32) {
			    if (value > 100.0) {
			        high = value
			    }
			    // 'low' is never assigned
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Severity,
			).To(Equal(protocol.DiagnosticSeverityWarning))
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("never assigned"))
		})

		It(
			"Should validate input parameters in routing table targets",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func configurable(threshold f64) {value f64} {}

			sensor_chan -> demux() -> {
			    high: configurable(threshold=50.0),
			    low: configurable()
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				// Should fail because 'low' route is missing a required argument
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					ctx.Diagnostics.Errors()[0].Message,
				).To(ContainSubstring("missing required argument"))
			},
		)

		It(
			"Should analyze routing table with parameter mapping",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func combiner() {a f64, b f64} f64 {
			    return a + b
			}

			sensor_chan -> demux() -> {
			    high: output_chan: a,
			    low: temp_sensor: b
			} -> combiner()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should map routing entries to a built-in func that a channel shares a name with",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: output_chan: a,
			    low: temp_sensor: b
			} -> ge()`))
				channels := StaticResolver{{
					Name: "ge",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   90,
				}}
				ctx := context.NewRoot(bCtx, ast, NewRoot(channels, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should check a sink fed by a built-in func that a channel shares a name with",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(
					"sensor_chan -> stable_for(duration=10ms) -> label",
				))
				channels := StaticResolver{
					{
						Name: "stable_for",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   90,
					},
					{
						Name: "label",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   91,
					},
				}
				ctx := context.NewRoot(bCtx, ast, NewRoot(channels, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.String()).
					To(ContainSubstring("func stable_for output type"))
			},
		)

		It(
			"Should detect invalid parameter name in routing table",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func doubler() {a f64} f64 {
			    return a * 2.0
			}

			sensor_chan -> demux() -> {
			    high: output_chan: invalid_param
			} -> doubler()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("does not have parameter 'invalid_param'"))
			},
		)

		It("Should type-check parameter mapping", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func multiplier() {value f64} f64 {
			    return value * 2.0
			}

			func converter() {a f32} f64 {
			    return f64(a) + 1.0
			}

			sensor_chan -> demux() -> {
			    high: 1.0 -> multiplier(): a
			} -> converter()`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("type mismatch"))
		})

		It(
			"Should analyze routing table with chained processing and parameter mapping",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			func filter() {value f64} f64 {
			    return value
			}

			func amplifier() {value f64} f64 {
			    return value * 10.0
			}

			func scaler() {input f64, scale f64} f64 {
			    return input * scale
			}

			sensor_chan -> demux() -> {
			    high: 1.0 -> filter() -> amplifier(): input,
			    low: output_chan: scale
			} -> scaler()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should require next func when using parameter mapping",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}

			sensor_chan -> demux() -> {
			    high: output_chan: a
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("parameter mapping requires a func after the routing table"))
			},
		)

		It(
			"Should reject a func with named outputs before a mapped parameter",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    high = value
			    low = value
			}

			func amplifier() {value f64} f64 {
			    return value * 10.0
			}

			sensor_chan -> demux() -> {
			    high: amplifier() -> demux(): value
			} -> amplifier()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring(
					"func 'demux' has named outputs and requires explicit output selection",
				))
			},
		)

		Context("Input routing tables", func() {
			It(
				"Should analyze each node before the parameter of an input routing entry",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
				func combiner() {a f64, b f64} f64 {
				    return a + b
				}

				 {
				    sensor_chan: missing_chan -> a
				} -> combiner()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(*ctx.Diagnostics).To(ContainElement(HaveField(
						"Message",
						ContainSubstring("undefined symbol: missing_chan"),
					)))
				},
			)

			It(
				"Should analyze input routing table mapping sources to parameters",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
				func combiner() {a f64, b f64} f64 {
				    return a + b
				}

				 {
				    sensor_chan: a,
				    output_chan: b
				} -> combiner()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				},
			)

			It(
				"Should detect when input routing table has invalid parameter name",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
				func combiner() {a f64, b f64} f64 {
				    return a + b
				}

				 {
				    sensor_chan: invalid_param
				} -> combiner()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("does not have parameter 'invalid_param'"))
				},
			)

			It(
				"Should detect when input routing table is not followed by a func",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
				{ sensor_chan: a } -> output_chan
				`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("input routing table must precede a func invocation"))
				},
			)

			It(
				"Should detect when input routing entry does not end with identifier",
				func(bCtx SpecContext) {
					ast := MustSucceed(parser.Parse(`
				func combiner() {a f64, b f64} f64 {
				    return a + b
				}

				func processor() f64 {
				    return 1.0
				}

				 {
				    sensor_chan: processor()
				} -> combiner()`))
					ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
					analyzer.AnalyzeProgram(ctx)
					Expect(ctx.Diagnostics.Ok()).To(BeFalse())
					Expect(*ctx.Diagnostics).To(HaveLen(1))
					Expect(
						(*ctx.Diagnostics)[0].Message,
					).To(ContainSubstring("last element in input routing entry must be a parameter name"))
				},
			)
		})
	})

	Describe("Literal Type Inference", func() {
		DescribeTable("Should infer literal types from target channel",
			func(bCtx SpecContext, source string, chanType types.Type) {
				literalResolver := []symbol.Symbol{
					{
						Name: "output",
						Kind: symbol.KindChannel,
						Type: types.Chan(chanType),
					},
				}
				ast := MustSucceed(parser.Parse(source))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, literalResolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
			Entry("integer literal to f32 channel", `1 -> output`, types.F32()),
			Entry("integer literal to i32 channel", `1 -> output`, types.I32()),
			Entry("float literal to f64 channel", `1.5 -> output`, types.F64()),
		)
	})

	Describe("Single Invocations in Stages", func() {
		It(
			"Should allow standalone function invocation with no required inputs",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func setup() {
			// Do something
			}

			sequence main() {
			    stage start {
			        setup()
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It(
			"Should detect when standalone function has required inputs without defaults",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func process() {value f64} {
			// value is required but has no source
			}

			sequence main() {
			    stage start {
			        process()
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Message,
				).To(ContainSubstring("missing required argument: parameter 'value'"))
			},
		)

		It(
			"Should allow standalone function with inputs that have default values",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func greet() {count u8 = 1} {
			// count has a default value, so this is valid
			}

			sequence main() {
			    stage start {
			        greet()
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should allow a standalone expression in a stage of a v0.62 text", func(
			bCtx SpecContext,
		) {
			ast := MustSucceed(parser.Parse(`
			sequence main() {
			    stage start {
			        1 + 1
			    }
			}`, parser.Config{FreeLines: true}))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It(
			"Should allow mixing flow statements and single invocations",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func setup() {}
			func process() {value f32} u8 {
			    return 1
			}

			sequence main() {
			    stage start {
			        setup()
			        sensor -> process() => next
			    }

			    stage running {
			        sensor -> process() => next
			    }
			}`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)
	})

	Describe("Sequence Stages and Flow Operators", func() {
		It(
			"Should compile sequences with stage targets and mixed flow operators",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
			func threshold() {val f32} bool {
			    return val > 100
			}

			func prepare() u8 {
			    return 1
			}

			func recover() u8 {
			    return 1
			}

			sequence main() {
			    stage initialization {
			        sensor -> prepare() => next
			    }

			    stage pressurization {
			        sensor -> threshold() => next
			        pressure -> threshold() => abort
			    }

			    stage abort {
			        recover() => initialization
			    }
			}

			start_cmd => main()`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)
	})

	Describe("Numeric transition deprecation", func() {
		DescribeTable(
			"warns when a numeric condition feeds =>",
			func(bCtx SpecContext, source string, fixes ...string) {
				customResolver := StaticResolver{
					{
						Name: "u8_gate",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
					},
					{
						Name: "bool_gate",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.Bool()),
					},
				}
				ast := MustSucceed(parser.Parse(source))
				ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(len(fixes)))
				for i, w := range *ctx.Diagnostics {
					Expect(w.Message).To(Equal(
						"non-boolean condition: deprecated, use an explicit " +
							"comparison like x != 0",
					))
					Expect(w.Code).To(Equal(codes.TruthyCondition.Code))
					Expect(w.Fixes).To(HaveLen(1))
					Expect(w.Fixes[0].Edits).To(Equal([]protocol.TextEdit{
						{Range: w.Range, NewText: fixes[i]},
					}))
				}
			},
			Entry(
				"nonzero literal gate",
				`sequence main() {
					stage first { 1 => next }
					stage second {}
				}`,
				"true",
			),
			Entry(
				"string literal gate",
				`sequence main() {
					stage first { "hello" => next }
					stage second {}
				}`,
				"true",
			),
			Entry(
				"zero literal gate",
				`sequence main() {
					stage first { 0 => next }
					stage second {}
				}`,
				"false",
			),
			Entry(
				"numeric channel gate",
				`sequence main() {
					stage first { u8_gate => next }
					stage second {}
				}`,
				"u8_gate != 0",
			),
			Entry(
				"numeric variable gate",
				`x := u8_gate * 2
				sequence main() {
					stage first { x => next }
					stage second {}
				}`,
				"x != 0",
			),
			Entry(
				"bool channel gate",
				`sequence main() {
					stage first { bool_gate => next }
					stage second {}
				}`,
			),
			Entry(
				"comparison gate",
				`sequence main() {
					stage first { u8_gate > 1 => next }
					stage second {}
				}`,
			),
			Entry(
				"numeric top-level entry",
				`u8_gate => main()
				sequence main() { stage first {} }`,
				"u8_gate != 0",
			),
			Entry(
				"numeric expression in a routing entry",
				`func split() {v u8} (a u8, b u8) {
					a = v
					b = v
				}
				sequence main() {
					stage first {
						u8_gate -> split() -> {
							a: u8_gate * 2 => next
						}
					}
					stage second {}
				}`,
				"u8_gate * 2 != 0",
			),
		)
	})
})

var _ = Describe("TriggerOnly upstream activation", func() {
	It("Should accept a void func feeding a TriggerOnly func", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
		func void_src() {}
		func sink(value f64) {}
		void_src() -> sink(value=5.0)`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
	})

	It(
		"Should not type-check a channel upstream against a TriggerOnly func",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func sink(value f64) {}
		sensor_chan -> sink(value=5.0)`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
	)

	It(
		"Should still reject a void func feeding a func with a wire-fed input",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func void_src() {}
		func consumer() {v f64} {}
		void_src() -> consumer()`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("has no return value"))
		},
	)
})

var _ = Describe("Trigger call-site conflict", func() {
	It(
		"Should flag a param bound by both a named call-site argument and an upstream wire",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func consumer() {v f64} {}
		sensor_chan -> consumer(v=5.0)`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"[E5009]: invalid trigger binding: parameter 'v' of func 'consumer' is bound by both a call-site argument and an upstream wire",
			))
		},
	)

	It(
		"Should reject a positional argument when the only param is the trigger",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func consumer() {v f64} {}
		sensor_chan -> consumer(5.0)`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"too many arguments: func 'consumer' takes at most 0",
			))
		},
	)
})

var _ = Describe("Duplicate call-site argument", func() {
	It("Should flag a parameter supplied twice by name", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
		func sink(v i32) {}
		sensor_chan -> sink(v=1, v=2)`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics.Ok()).To(BeFalse())
		Expect(ctx.Diagnostics.String()).To(ContainSubstring(
			"duplicate argument: parameter 'v' of func 'sink'",
		))
	})
})

var _ = Describe("Trigger in select routing branches", func() {
	It(
		"Should not type-check a select branch routing into a TriggerOnly func",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func setter(key_or_name str, message str, variant str) {}
		start_cmd -> select() -> {
			true: setter(key_or_name="a", message="up", variant="info"),
			false: setter(key_or_name="b", message="down", variant="info")
		}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
	)

	It(
		"Should type-check a select branch routing into a func with a wire-fed input",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
		func sink() {v str} {}
		start_cmd -> select() -> {
			true: sink(),
			false: sink()
		}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("does not match"))
		},
	)

	It(
		"Should accept a select branch chaining time.now into an i64 channel",
		func(bCtx SpecContext) {
			customResolver := StaticResolver{
				{
					Name: "flag",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
				},
				{
					Name: "i64_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.I64()),
				},
			}
			ast := MustSucceed(parser.Parse(`
		import time
		flag -> select() -> {
			true: time.now() -> i64_ch,
			false: time.now() -> i64_ch
		}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(customResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
	)

	Describe("A name at the head of a branch", func() {
		branchResolver := StaticResolver{
			{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
			{Name: "f32_ch", Kind: symbol.KindChannel, Type: types.Chan(types.F32())},
			{Name: "u8_ch", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
		}
		analyze := func(
			bCtx SpecContext,
			source string,
		) context.Context[parser.IProgramContext] {
			GinkgoHelper()
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(branchResolver))
			analyzer.AnalyzeProgram(ctx)
			return ctx
		}

		DescribeTable("Should report a name whose type the func does not take",
			func(bCtx SpecContext, source, message string) {
				Expect(analyze(bCtx, source).Diagnostics.String()).To(
					ContainSubstring(message),
				)
			},
			Entry("a string variable", `
		x := "hi"
		func g() {v f32} f32 { return v }
		flag -> select() -> { true: x -> g() -> f32_ch, false: u8_ch }`,
				"upstream value type str does not match func 'g' trigger parameter "+
					"'v' type f32",
			),
			Entry("a variable of a channel", `
		x := f32_ch
		func g() {v str} f32 { return 1.0 }
		flag -> select() -> { true: x -> g() -> f32_ch, false: u8_ch }`,
				"upstream value type f32 does not match func 'g' trigger parameter "+
					"'v' type str",
			),
			Entry("a channel parameter", `
		sequence main(p chan f32) {
			stage run {
				flag -> select() -> { true: p -> g() -> f32_ch, false: u8_ch }
			}
		}
		func g() {v str} f32 { return 1.0 }
		flag => main(f32_ch)`,
				"upstream value type f32 does not match func 'g' trigger parameter "+
					"'v' type str",
			),
			Entry("a value parameter", `
		sequence main(p f32) {
			stage run {
				flag -> select() -> { true: p -> g() -> f32_ch, false: u8_ch }
			}
		}
		func g() {v str} f32 { return 1.0 }
		flag => main(1.0)`,
				"upstream value type f32 does not match func 'g' trigger parameter "+
					"'v' type str",
			),
		)
	})
})

var _ = Describe("Routing entry strictness", func() {
	routingResolver := StaticResolver{
		{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
		{Name: "vlv_cmd", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
		{Name: "log_str", Kind: symbol.KindChannel, Type: types.Chan(types.String())},
		{Name: "sensor_chan", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
		{Name: "vlv_u8", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
	}

	DescribeTable("Should accept a bare routing entry target",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("bare next", `
			sequence main() {
			    stage first {
			        flag -> select() -> { true: next }
			    }
			    stage second {}
			}`),
		Entry("bare stage", `
			sequence main() {
			    stage first {
			        flag -> select() -> { true: second }
			    }
			    stage second {}
			}`),
		Entry("bare sequence", `
			sequence alarm() {
			    stage active {}
			}
			flag -> select() -> { true: alarm() }`),
		Entry("bare channel", `
			flag -> select() -> { false: vlv_u8 }`),
		Entry("bare func invocation", `
			func alarm() {value u8} {}
			flag -> select() -> { true: alarm() }`),
		Entry("bare func invocations on a custom routing func", `
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}
			func alarm() {value f64} {}
			func logger() {value f64} {}
			sensor_chan -> demux() -> { high: alarm(), low: logger() }`),
		Entry("bare targets beside a full flow statement", `
			sequence alarm() {
			    stage active {}
			}
			flag -> select() -> { true: alarm(), false: false -> vlv_cmd }`),
	)

	DescribeTable("Should reject a bare routing entry target of the wrong type",
		func(bCtx SpecContext, source, message string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
		},
		Entry("bare expression", `
			flag -> select() -> { true: 1 }`,
			"must be a full statement"),
		Entry("bare channel of another type", `
			flag -> select() -> { false: log_str }`,
			"func select output type u8 does not match channel log_str value type str"),
		Entry("bare bool channel after select", `
			flag -> select() -> { false: vlv_cmd }`,
			"func select output type u8 does not match channel vlv_cmd value type"),
		Entry("bare func with a trigger of another type", `
			func alarm() {value str} {}
			flag -> select() -> { true: alarm() }`,
			"does not match func 'alarm' trigger parameter 'value'"),
		Entry("head func with a trigger of another type", `
			func amplify() {value f64} f64 {
			    return value * 2.0
			}
			flag -> select() -> { true: amplify() -> sensor_chan }`,
			"does not match func 'amplify' trigger parameter 'value'"),
		Entry("bare func that is not called", `
			func alarm() {value u8} {}
			flag -> select() -> { true: alarm }`,
			"alarm is not a channel"),
	)

	It("Should feed the routed value into an entry's head func",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func amplify() {value u8} u8 {
			    return value * 2
			}
			flag -> select() -> {
			    true: amplify() -> vlv_u8
			}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
	)

	DescribeTable("Should accept a full flow statement entry",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("boolean transition to next", `
			sequence main() {
			    stage first {
			        flag -> select() -> { true: true => next }
			    }
			    stage second {}
			}`),
		Entry("explicit value per branch", `
			flag -> select() -> {
			    true: true -> vlv_cmd,
			    false: false -> vlv_cmd
			}`),
		Entry("boolean transition to a sequence", `
			sequence alarm() {
			    stage active {}
			}
			flag -> select() -> { true: true => alarm() }`),
	)

	DescribeTable("Should reject '=>' feeding a routing table",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			errs := ctx.Diagnostics.Errors()
			Expect(errs).To(HaveLen(1))
			Expect(errs[0].Message).To(ContainSubstring(
				"'=>' cannot feed a routing table",
			))
			line := strings.Split(source, "\n")[errs[0].Range.Start.Line]
			Expect(int(errs[0].Range.Start.Character)).To(
				Equal(strings.Index(line, "=>")),
			)
		},
		Entry("top-level select", `
			flag -> select() => {
			    true: true -> vlv_cmd,
			    false: false -> vlv_cmd
			}`),
		Entry("select inside a stage", `
			sequence main() {
			    stage first {
			        flag -> select() => { true: true => next }
			    }
			    stage second {}
			}`),
		Entry("custom routing func", `
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}
			sensor_chan -> demux() => {
			    high: true -> vlv_cmd,
			    low: false -> vlv_cmd
			}`),
		Entry("inside an anonymous stage in a routing entry", `
			flag -> select() -> {
			    true: stage {
			        flag -> select() => {
			            true: true -> vlv_cmd
			        }
			    }
			}`),
	)

	DescribeTable("Should reject '=>' feeding select",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			errs := ctx.Diagnostics.Errors()
			Expect(errs).To(HaveLen(1))
			Expect(errs[0].Message).To(ContainSubstring("'=>' cannot feed select()"))
			line := strings.Split(source, "\n")[errs[0].Range.Start.Line]
			Expect(int(errs[0].Range.Start.Character)).To(
				Equal(strings.Index(line, "=>")),
			)
		},
		Entry("channel source", `
			flag => select() -> {
			    true: true -> vlv_cmd,
			    false: false -> vlv_cmd
			}`),
		Entry("expression source", `
			sensor_chan > 100.0 => select() -> {
			    true: true -> vlv_cmd,
			    false: false -> vlv_cmd
			}`),
		Entry("inside a stage", `
			sequence main() {
			    stage first {
			        flag => select() -> { true: true => next }
			    }
			    stage second {}
			}`),
		Entry("inside a routing entry", `
			flag -> select() -> {
			    true: flag => select()
			}`),
		Entry("inside an anonymous stage in a routing entry", `
			flag -> select() -> {
			    true: stage {
			        flag => select() -> {
			            true: true -> vlv_cmd
			        }
			    }
			}`),
	)

	DescribeTable("Should give a fix that adds '()' to a function name",
		func(bCtx SpecContext, source, fixed string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			var fixes []diagnostics.Fix
			for _, d := range *ctx.Diagnostics {
				if d.Code == codes.ChannelExpected.Code {
					fixes = append(fixes, d.Fixes...)
				}
			}
			Expect(fixes).To(HaveLen(1))
			Expect(fixes[0].Title).To(Equal("Change to `shout()`"))
			Expect(testutil.ApplyFix(source, fixes[0])).To(Equal(fixed))
		},
		Entry(
			"between two channels",
			"func shout() {value str} str {\n    return value\n}\n"+
				"log_str -> shout -> log_str",
			"func shout() {value str} str {\n    return value\n}\n"+
				"log_str -> shout() -> log_str",
		),
		Entry(
			"at the end of a flow",
			"func shout() {value str} {}\nlog_str -> shout",
			"func shout() {value str} {}\nlog_str -> shout()",
		),
	)

	DescribeTable("Should give a fix that changes '=>' to '->'",
		func(bCtx SpecContext, source, fixed string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			errs := ctx.Diagnostics.Errors()
			Expect(errs).To(HaveLen(1))
			Expect(errs[0].Fixes).To(HaveLen(1))
			Expect(errs[0].Fixes[0].Title).To(Equal("Change to `->`"))
			Expect(testutil.ApplyFix(source, errs[0].Fixes[0])).To(Equal(fixed))
		},
		Entry(
			"into a routing table",
			"flag -> select() => {\n    true: true -> vlv_cmd\n}",
			"flag -> select() -> {\n    true: true -> vlv_cmd\n}",
		),
		Entry(
			"into select",
			"flag => select() -> {\n    true: true -> vlv_cmd\n}",
			"flag -> select() -> {\n    true: true -> vlv_cmd\n}",
		),
		Entry(
			"after another '=>' on the line",
			"flag -> select() -> { true: true => next, false: flag => select() }",
			"flag -> select() -> { true: true => next, false: flag -> select() }",
		),
	)

	DescribeTable("Should reject '->' in front of a stage or sequence, with a fix",
		func(bCtx SpecContext, source, fixed string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			errs := ctx.Diagnostics.Errors()
			Expect(errs).To(HaveLen(1), ctx.Diagnostics.String())
			Expect(errs[0].Message).To(Equal("invalid flow operator: " +
				"'->' cannot start a stage or sequence, use '=>'"))
			Expect(errs[0].Fixes).To(HaveLen(1))
			Expect(errs[0].Fixes[0].Title).To(Equal("Change to `=>`"))
			Expect(testutil.ApplyFix(source, errs[0].Fixes[0])).To(Equal(fixed))
		},
		Entry(
			"a stage with no name",
			"flag -> stage {\n    true -> vlv_cmd\n}",
			"flag => stage {\n    true -> vlv_cmd\n}",
		),
		Entry(
			"a sequence with no name",
			"flag -> sequence {\n    stage a {}\n}",
			"flag => sequence {\n    stage a {}\n}",
		),
		Entry(
			"the name of a sequence",
			"sequence main() {\n    stage a {}\n}\nflag -> main()",
			"sequence main() {\n    stage a {}\n}\nflag => main()",
		),
		Entry(
			"a call of a stage",
			"stage main(out chan bool) {\n    true -> out\n}\nflag -> main(vlv_cmd)",
			"stage main(out chan bool) {\n    true -> out\n}\nflag => main(vlv_cmd)",
		),
		Entry(
			"the name of a stage",
			"stage hold() {\n    true -> vlv_cmd\n}\nflag -> hold()",
			"stage hold() {\n    true -> vlv_cmd\n}\nflag => hold()",
		),
		Entry(
			"a sibling stage",
			"sequence main() {\n    stage a {\n        flag -> b\n    }\n"+
				"    stage b {}\n}\nflag => main()",
			"sequence main() {\n    stage a {\n        flag => b\n    }\n"+
				"    stage b {}\n}\nflag => main()",
		),
		Entry(
			"a sequence in a routing entry",
			"sequence alarm() {\n    stage active {}\n}\n"+
				"flag -> select() -> { true: true -> alarm() }",
			"sequence alarm() {\n    stage active {}\n}\n"+
				"flag -> select() -> { true: true => alarm() }",
		),
		Entry(
			"a variable that names a copy of a sequence",
			"sequence main() {\n    stage a {}\n}\nm := main()\nflag -> m",
			"sequence main() {\n    stage a {}\n}\nm := main()\nflag => m",
		),
		Entry(
			"a stage of a variable that names a copy of a sequence",
			"sequence main() {\n    stage a {}\n}\nm := main()\nflag -> m.a",
			"sequence main() {\n    stage a {}\n}\nm := main()\nflag => m.a",
		),
	)

	DescribeTable(
		"Should accept a channel path that starts with the name of a variable",
		func(bCtx SpecContext, line string) {
			channel := func(name string) symbol.Symbol {
				return symbol.Symbol{
					Name: name,
					Kind: symbol.KindChannel,
					Type: types.Chan(types.Bool()),
				}
			}
			ast := MustSucceed(parser.Parse(
				"sequence main() {\n    stage a {}\n}\nstage hold() {}\n" +
					"m := main()\nh := hold()\n" + line,
			))
			ctx := context.NewRoot(bCtx, ast, NewRoot(
				routingResolver, channel("m.cmd"), channel("m.a.cmd"), channel("h.cmd"),
			))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Errors()).To(BeEmpty(), ctx.Diagnostics.String())
		},
		Entry("a write under a variable of a sequence", "flag -> m.cmd"),
		Entry("a write under a variable of a stage", "flag -> h.cmd"),
		Entry("a read under a variable of a stage", "h.cmd -> vlv_cmd"),
		Entry("a trigger under a variable of a stage", "h.cmd => main()"),
		Entry("a write below the name of a stage of the sequence", "flag -> m.a.cmd"),
		Entry("a read below the name of a stage of the sequence", "m.a.cmd -> vlv_cmd"),
		Entry("a write in a stage", "stage holder() {\n    flag -> m.cmd\n}"),
	)

	It("Should reject '->' in front of next, with a fix", func(bCtx SpecContext) {
		source := "sequence main() {\n    stage a {\n        flag -> next\n    }\n" +
			"    stage b {}\n}\nflag => main()"
		ast := MustSucceed(parser.Parse(source))
		ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
		analyzer.AnalyzeProgram(ctx)
		errs := ctx.Diagnostics.Errors()
		Expect(errs).To(HaveLen(1), ctx.Diagnostics.String())
		Expect(errs[0].Message).To(Equal(
			"invalid flow operator: '->' cannot go to next, use '=>'",
		))
		Expect(errs[0].Fixes).To(HaveLen(1))
		Expect(errs[0].Fixes[0].Title).To(Equal("Change to `=>`"))
		Expect(testutil.ApplyFix(source, errs[0].Fixes[0])).To(Equal(
			"sequence main() {\n    stage a {\n        flag => next\n    }\n" +
				"    stage b {}\n}\nflag => main()",
		))
	})

	It("Should report every '=>' feeding select", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
			flag -> select() -> {
			    true: flag => select(),
			    false: flag => select()
			}`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
		analyzer.AnalyzeProgram(ctx)
		errs := ctx.Diagnostics.Errors()
		Expect(errs).To(HaveLen(2))
		for _, err := range errs {
			Expect(err.Message).To(ContainSubstring("'=>' cannot feed select()"))
		}
	})

	// Anonymous bodies are the exception to the full-statement rule. They are
	// self-contained, so they run without the entry providing an upstream flow.
	DescribeTable("Should accept an anonymous body without an upstream flow",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(routingResolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("anonymous stage body", `
			flag -> select() -> {
			    true: stage { true -> vlv_cmd }
			}`),
		Entry("anonymous sequence body", `
			flag -> select() -> {
			    true: sequence { true -> vlv_cmd }
			}`),
		Entry("anonymous bodies on both branches", `
			flag -> select() -> {
			    true: stage { true -> vlv_cmd },
			    false: sequence { false -> vlv_cmd }
			}`),
	)

	It("Should type-check a param-mapped entry head against the parameter",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`
			func demux() {value f64} (high f64, low f64) {
			    if (value > 100.0) {
			        high = value
			    } else {
			        low = value
			    }
			}
			func combiner() {a f64, b f64} f64 {
			    return a + b
			}
			sensor_chan -> demux() -> {
			    high: log_str: a,
			    low: 1.0: b
			} -> combiner()`))
			resolver := StaticResolver{
				{
					Name: "sensor_chan",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
				},
				{
					Name: "log_str",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
				},
			}
			ctx := context.NewRoot(bCtx, ast, NewRoot(resolver))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(
				ContainSubstring("does not match target parameter a"),
			)
		},
	)
})

var _ = Describe("Flow Sink Type Compatibility", func() {
	sinkResolver := []symbol.Symbol{
		{Name: "log_str", Kind: symbol.KindChannel, Type: types.Chan(types.String())},
		{Name: "num_f64", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
		{Name: "sink_f64", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
		{Name: "num_i64", Kind: symbol.KindChannel, Type: types.Chan(types.I64())},
		{Name: "num_u8", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
		{Name: "flag", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
	}

	type mismatchCase struct {
		source     string
		line       uint32
		substrings []string
	}

	DescribeTable(
		"Should report a located error when a source does not match the channel sink",
		func(bCtx SpecContext, tc mismatchCase) {
			ast := MustSucceed(parser.Parse(tc.source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, sinkResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse(), ctx.Diagnostics.String())
			diag := (*ctx.Diagnostics)[0]
			Expect(diag.Range.Start.Line).To(Equal(tc.line))
			for _, s := range tc.substrings {
				Expect(diag.Message).To(ContainSubstring(s))
			}
		},
		Entry("value variable source", mismatchCase{
			source: "z := 3\n\nz -> log_str",
			line:   2,
			substrings: []string{
				"z value type",
				"does not match channel log_str value type str",
			},
		}),
		Entry("channel source", mismatchCase{
			source: "num_f64 -> log_str",
			line:   0,
			substrings: []string{
				"num_f64 value type f64",
				"does not match channel log_str value type str",
			},
		}),
		Entry("expression source", mismatchCase{
			source: "num_f64 + 1.0 -> log_str",
			line:   0,
			substrings: []string{
				"expression type",
				"does not match channel log_str value type str",
			},
		}),
		Entry("bool function output into a u8 channel", mismatchCase{
			source: "func check() bool { return true }\n\ncheck() -> num_u8",
			line:   2,
			substrings: []string{
				"func check output type bool",
				"does not match channel num_u8 value type u8",
			},
		}),
		Entry("bool channel into a u8 channel", mismatchCase{
			source: "flag -> num_u8",
			line:   0,
			substrings: []string{
				"flag value type bool",
				"does not match channel num_u8 value type u8",
			},
		}),
		Entry("channel into a channel alias", mismatchCase{
			source: "sequence main() {\n    vlv := num_u8\n    num_f64 -> vlv\n}",
			line:   2,
			substrings: []string{
				"num_f64 value type f64",
				"does not match channel vlv value type u8",
			},
		}),
		Entry("qualified func output into a bool channel", mismatchCase{
			source: "import time\ntime.wait(duration=1s) -> flag",
			line:   1,
			substrings: []string{
				"func time.wait output type u8",
				"does not match channel flag value type bool",
			},
		}),
	)

	DescribeTable("Should accept a source whose type matches the channel sink",
		func(bCtx SpecContext, source string) {
			ast := MustSucceed(parser.Parse(source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, sinkResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("value variable to matching channel", "z := 3\n\nz -> num_i64"),
		Entry("channel to matching channel", "num_f64 -> sink_f64"),
		Entry(
			"bool function output to matching bool channel",
			"func check() bool { return true }\n\ncheck() -> flag",
		),
		Entry(
			"qualified func output to a matching u8 channel",
			"import time\ntime.wait(duration=1s) -> num_u8",
		),
	)

	It(
		"Should report an unknown qualified func source without a sink mismatch",
		func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse("import time\ntime.missing() -> num_u8"))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, sinkResolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("missing"))
			Expect(ctx.Diagnostics.String()).ToNot(ContainSubstring("does not match"))
		},
	)

	Describe("Writing to a channelRead variable", func() {
		It(
			"Should reject a flow that writes into a channelRead variable",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
r := sensor_chan + 1
sensor_chan -> r`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(ContainSubstring("read-only"))
			},
		)
	})
})

var _ = Describe("Module constants in flows", func() {
	// analyze analyzes source with the standard library and channels x and y.
	analyze := func(bCtx SpecContext, source string) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		root := symbol.NewRoot(nil, append(stl.NewSymbols(), &symbol.Symbol{
			Name: "x", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 1,
		}, &symbol.Symbol{
			Name: "y", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 2,
		}))
		ast := MustSucceed(parser.Parse("import math\n" + source))
		ctx := context.NewRoot(bCtx, ast, root)
		analyzer.AnalyzeProgram(ctx)
		return ctx
	}
	// constantTypes returns the type of each use of math.inf.
	constantTypes := func(ctx context.Context[parser.IProgramContext]) []types.Type {
		var out []types.Type
		for node, t := range ctx.TypeMap {
			if id, ok := node.(parser.IIdentifierContext); ok &&
				id.GetText() == "math.inf" {
				out = append(out, ctx.Constraints.ApplySubstitutions(t))
			}
		}
		return out
	}

	DescribeTable("Should type a constant at the node it feeds",
		func(
			bCtx SpecContext,
			source string,
			expected types.Type,
			warnings ...diagnostics.Kind,
		) {
			ctx := analyze(bCtx, source)
			if len(warnings) == 0 {
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			} else {
				matchers := make([]any, len(warnings))
				for i, w := range warnings {
					matchers[i] = HaveField("Code", w.Code)
				}
				Expect(*ctx.Diagnostics).To(ConsistOf(matchers...))
			}
			Expect(constantTypes(ctx)).To(Equal([]types.Type{expected}))
		},
		Entry("a channel sink", "x -> math.inf -> y", types.F32()),
		Entry("a function input", `
		func keep() {v f32} f32 {
			return v
		}
		math.inf -> keep() -> y`, types.F32()),
		Entry("a routing entry", `
		func split() {value f64} (high f64, low f64) {
			high = value
			low = value
		}
		func amplify() {signal f32} f32 {
			return signal
		}
		x -> split() -> {
			high: math.inf -> amplify() -> y
		}`, types.F32()),
		Entry("a transition", `
		sequence main() {
			stage a {
				x -> math.inf => b
			}
			stage b {
			}
		}
		x != 0 => main()`, types.F64(), codes.TruthyCondition),
	)

	It("Should reject an unknown member in a routing entry", func(bCtx SpecContext) {
		ctx := analyze(bCtx, `
		func split() {value f64} (high f64, low f64) {
			high = value
			low = value
		}
		func amplify() {signal f32} f32 {
			return signal
		}
		x -> split() -> {
			high: math.nope -> amplify() -> y
		}`)
		Expect(ctx.Diagnostics.String()).To(ContainSubstring("undefined symbol: nope"))
	})
})

var _ = Describe("Polymorphic funcs in routing entries", func() {
	newRoot := func(lowName string) *symbol.Symbol {
		return symbol.NewRoot(nil, append(stl.NewSymbols(), &symbol.Symbol{
			Name: "x", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 1,
		}, &symbol.Symbol{
			Name: "a", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 2,
		}, &symbol.Symbol{
			Name: lowName,
			Kind: symbol.KindChannel,
			Type: types.Chan(types.I64()),
			ID:   3,
		}))
	}

	DescribeTable("Should give each call its own type variables",
		func(bCtx SpecContext, program string) {
			ast := MustSucceed(parser.Parse(program))
			ctx := context.NewRoot(bCtx, ast, newRoot("b"))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("single call", `
		import math
		func split() {value f64} (high f64, low f64) {
			high = value
			low = value
		}
		x -> split() -> {
			high: a -> math.avg() -> a,
			low: b -> math.avg() -> b
		}`),
		Entry("chain of calls", `
		import math
		func split() {value f64} (high f64, low f64) {
			high = value
			low = value
		}
		x -> split() -> {
			high: a -> math.avg() -> math.max() -> a,
			low: b -> math.avg() -> math.max() -> b
		}`),
	)

	It("Should carry a chained call's type to the next node", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
		import math
		func split() {value f64} (high f64, low f64) {
			high = value
			low = value
		}
		x -> split() -> {
			high: a -> math.avg() -> math.max() -> c
		}`))
		ctx := context.NewRoot(bCtx, ast, newRoot("c"))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics.String()).To(ContainSubstring(
			"func math.max output type f32 does not match channel c value type i64",
		))
	})
})

var _ = Describe("Callee diagnostics in a chain", func() {
	analyze := func(bCtx SpecContext, source string) diagnostics.Diagnostics {
		GinkgoHelper()
		root := symbol.NewRoot(nil, append(stl.NewSymbols(), &symbol.Symbol{
			Name: "x", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 1,
		}, &symbol.Symbol{
			Name: "y", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 2,
		}))
		ctx := context.NewRoot(bCtx, MustSucceed(parser.Parse(source)), root)
		analyzer.AnalyzeProgram(ctx)
		return *ctx.Diagnostics
	}
	// at returns where each diagnostic of kind starts.
	at := func(diags diagnostics.Diagnostics, kind diagnostics.Kind) []protocol.Position {
		var out []protocol.Position
		for _, d := range diags {
			if d.Code == kind.Code {
				out = append(out, d.Range.Start)
			}
		}
		return out
	}

	DescribeTable(
		"Should report a callee once, at its own node",
		func(bCtx SpecContext, source string, kind diagnostics.Kind, pos protocol.Position) {
			Expect(at(analyze(bCtx, source), kind)).To(Equal([]protocol.Position{pos}))
		},
		Entry("an undefined func before a func", `func double() {value f64} f64 {
	return value * 2.0
}
x -> nope() -> double() -> y`, codes.SymbolUndefined, protocol.Position{Line: 3, Character: 5}),
		Entry("a deprecated func before a func", `func double() {value f64} f64 {
	return value * 2.0
}
x -> avg() -> double() -> y`, codes.DeprecatedSymbol, protocol.Position{Line: 3, Character: 5}),
		Entry("a deprecated name before a func", `func double() {value f64} f64 {
	return value * 2.0
}
x -> now -> double() -> y`, codes.DeprecatedSymbol, protocol.Position{Line: 3, Character: 5}),
		Entry("a channel called before a func", `func double() {value f64} f64 {
	return value * 2.0
}
x -> y() -> double() -> y`, codes.NotCallable, protocol.Position{Line: 3, Character: 5}),
		Entry(
			"an undefined func before an output routing table",
			`func sink() {value f64} {}
x -> nope() -> {
	high: x -> sink()
}`,
			codes.SymbolUndefined,
			protocol.Position{Line: 1, Character: 5},
		),
		Entry("an undefined func after an input routing table", `{
	x: a
} -> nope()`, codes.SymbolUndefined, protocol.Position{Line: 2, Character: 5}),
		Entry(
			"a deprecated name before a channel",
			`x -> now -> y`,
			codes.DeprecatedSymbol,
			protocol.Position{Line: 0, Character: 5},
		),
		Entry(
			"a deprecated name before a channel in a routing entry",
			`func split() {value f64} (high f64, low f64) {
	high = value
}
x -> split() -> {
	high: now -> y
}`,
			codes.DeprecatedSymbol,
			protocol.Position{Line: 4, Character: 7},
		),
		Entry(
			"a deprecated name before a transition",
			`now => y`,
			codes.DeprecatedSymbol,
			protocol.Position{Line: 0, Character: 0},
		),
	)

	DescribeTable(
		"Should report a stage call that feeds a func",
		func(bCtx SpecContext, source string, pos protocol.Position) {
			Expect(at(analyze(bCtx, source), codes.NotCallable)).
				To(Equal([]protocol.Position{pos}))
		},
		Entry("before a func", `stage press(target f64) {
	1 -> y
}
func double() {value f64} f64 {
	return value * 2.0
}
x => press(target=1) -> double() -> y`, protocol.Position{Line: 6, Character: 24}),
		Entry("before an output routing table", `stage press(target f64) {
	1 -> y
}
func sink() {value f64} {}
x => press(target=1) -> {
	high: x -> sink()
}`, protocol.Position{Line: 4, Character: 24}),
		Entry("after an input routing table", `stage press(target f64) {
	1 -> y
}
{
	x: y
} => press(target=1)`, protocol.Position{Line: 3, Character: 0}),
	)
})

var _ = Describe("Series triggers", func() {
	DescribeTable("Should refuse a trigger that does not take the value of the edge",
		func(bCtx SpecContext, chain, message string) {
			ctx := analyzeProgram(bCtx, `
func pair() {v f64} series f64 { return [v, v] }
func scale() {v f64} f64 { return v * 2.0 }
func peak() {s series f64} f64 { return s[0] }
func ints() {s series i32} i32 { return s[0] }
func ms() {v f64} series f64 ms { return [1ms] }
func secs() {s series f64 s} i64 { return len(s) }
x -> `+chain, NewRoot(nil, symbol.Symbol{
				Name: "x",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   1,
			}))
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
		},
		Entry("a function that takes one item", "pair() -> scale()",
			"upstream value type series f64 does not match func 'scale' trigger "+
				"parameter 'v' type f64\n  note: the function gets the whole series"),
		Entry("a scalar for a function that takes a series", "peak()",
			"upstream value type f64 does not match func 'peak' trigger parameter "+
				"'s' type series f64\n  note: the edge gives one value at a time"),
		Entry("another element type", "pair() -> ints()",
			"upstream value type series f64 does not match func 'ints'"),
		Entry("another unit", "ms() -> secs()",
			"upstream value type series f64 ms does not match func 'secs'"),
	)
})

var _ = Describe("Series sinks", func() {
	const functions = `
func pair() {v f64} series f64 { return [v, v] }
func small() {v f64} series f32 { return [f32(v)] }
func names() {v f64} series str { return ["a"] }
`
	analyze := func(
		bCtx SpecContext,
		source string,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		return analyzeProgram(bCtx, functions+source, NewRoot(nil,
			symbol.Symbol{
				Name: "x",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   1,
			},
			symbol.Symbol{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   2,
			},
		))
	}

	It("Should write a series to a channel of its elements", func(bCtx SpecContext) {
		ctx := analyze(bCtx, "x -> pair() -> out")
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
	})

	DescribeTable("Should refuse a channel of another type",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(message))
		},
		Entry("text", "x -> names() -> out",
			"func names output type series str does not match channel out value type "+
				"f64"),
		Entry("another number type", "x -> small() -> out",
			"func small output type series f32 does not match channel out value type "+
				"f64"),
	)
})

var _ = Describe("Chan series", func() {
	DescribeTable("Should reject a flow that uses one",
		func(ctx SpecContext, flow string) {
			ast := MustSucceed(parser.Parse(`
sequence main(from chan series f64) {
    stage run {
        ` + flow + `
    }
}`))
			aCtx := context.NewRoot(ctx, ast, symbol.NewRoot(nil, stl.NewSymbols()))
			analyzer.AnalyzeProgram(aCtx)
			Expect(aCtx.Diagnostics.Errors()).To(ContainElement(And(
				HaveField("Code", codes.TypeMismatch.Code),
				HaveField("Message", ContainSubstring(
					"a flow cannot use 'from' of type chan series f64",
				)),
			)), aCtx.Diagnostics.String())
		},
		Entry("as a node", "from -> avg()"),
		Entry("in an expression", "from * 2.0 -> avg()"),
	)
})
