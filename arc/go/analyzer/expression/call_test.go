// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs exercise AnalyzeCall through calls in func bodies. Named-argument
// matching and the externallySatisfied trigger path are driven by the flow analyzer
// and are covered in the flow package's specs.
var _ = Describe("AnalyzeCall", func() {
	Describe("Argument count", func() {
		DescribeTable("valid argument counts",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("exact positional arguments", `
				func add() {x i32, y i32} i32 { return x + y }
				func main() { result := add(10, 20) }
			`),
			Entry("required param with optional omitted", `
				func add() {x i64, y i64 = 0} i64 { return x + y }
				func main() { result := add(10) }
			`),
			Entry("all optional params omitted", `
				func defaults() {a i64 = 1, b i64 = 2} i64 { return a + b }
				func main() { result := defaults() }
			`),
		)

		DescribeTable("invalid argument counts",
			func(ctx SpecContext, code, expectedMsg string) {
				expectFailure(ctx, code, nil, expectedMsg)
			},
			Entry("missing required argument", `
				func add() {x i32, y i32} i32 { return x + y }
				func main() { result := add(5) }
			`, "missing required argument: parameter 'y' of func 'add'"),
			Entry("missing the only required argument", `
				func getValue() {x i32} i32 { return x }
				func main() { result := getValue() }
			`, "missing required argument: parameter 'x' of func 'getValue'"),
			Entry("too many arguments", `
				func add() {x i32, y i32} i32 { return x + y }
				func main() { result := add(5, 10, 15) }
			`, "too many arguments: func 'add' takes at most 2"),
		)
	})

	Describe("Argument types", func() {
		DescribeTable("type mismatches",
			func(ctx SpecContext, code, expectedMsg string) {
				expectFailure(ctx, code, nil, expectedMsg)
			},
			Entry("string literal to i32 parameter", `
				func add() {x i32, y i32} i32 { return x + y }
				func main() { result := add(5, "hello") }
			`, "argument 'y' of 'add'"),
			Entry("i32 variable to f32 parameter", `
				func process() {x f32} f32 { return x * 2.0 }
				func main() {
					x i32 := 5
					result := process(x)
				}
			`, "argument 'x' of 'process'"),
			Entry("integer literal to a series parameter", `
				func count(s series i64) i64 { return len(s) }
				func main() { result := count(5) }
			`, "type mismatch: expected series i64, got integer in argument 's' of "+
				"'count'"),
			Entry("float literal to a series parameter", `
				func count(s series f64) i64 { return len(s) }
				func main() { result := count(1.5) }
			`, "type mismatch: expected series f64, got float in argument 's' of "+
				"'count'"),
		)

		It(
			"should report only the undefined name for a series parameter",
			func(ctx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func count(s series i64) i64 { return len(s) }
				func main() { result := count(missing) }
			`))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				Expect((*aCtx.Diagnostics)[0].Message).
					To(Equal("undefined symbol: missing"))
			},
		)

		It(
			"should give the cast as the fix for a numeric mismatch",
			func(ctx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				func process() {x f32} f32 { return x * 2.0 }
				func main() {
					x i32 := 5
					result := process(x)
				}
			`))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				d := (*aCtx.Diagnostics)[0]
				Expect(d.Fixes).To(HaveLen(1))
				Expect(d.Fixes[0].Title).To(Equal("Change to `f32(x)`"))
				Expect(d.Fixes[0].Edits).To(HaveLen(1))
				Expect(d.Fixes[0].Edits[0].NewText).To(Equal("f32(x)"))
				Expect(d.Notes).To(HaveLen(2))
				Expect(d.Notes[0].Message).To(Equal("hint: change `x` to `f32(x)`"))
				Expect(d.Notes[1].Message).To(HavePrefix("signature: "))
			},
		)

		DescribeTable("a value for a channel parameter",
			func(ctx SpecContext, body string) {
				ast := MustSucceed(parser.Parse(`
				func set(c chan f64) { c = 5.0 }
				func main() {
					` + body + `
				}
			`))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				d := (*aCtx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.ChannelExpected.Code))
				Expect(d.Message).To(ContainSubstring(
					"argument for parameter 'c' of func 'set' must be a channel",
				))
				Expect(d.Notes).To(HaveLen(1))
				Expect(d.Notes[0].Message).To(Equal(codes.ChannelNameNote))
			},
			Entry("a whole number", `set(100)`),
			Entry("a float", `set(1.0)`),
			Entry("a variable", "x f64 := 1.0\n set(x)"),
			Entry("an expression", `set(1.0 + 2.0)`),
		)

		It("should give no fix for a mismatch that a cast does not fix",
			func(ctx SpecContext) {
				ast := MustSucceed(parser.Parse(`
					func add() {x i32, y i32} i32 { return x + y }
					func main() { result := add(5, "hello") }
				`))
				aCtx := context.NewRoot(ctx, ast, NewRoot(nil))
				analyzer.AnalyzeProgram(aCtx)
				Expect(*aCtx.Diagnostics).To(HaveLen(1), aCtx.Diagnostics.String())
				d := (*aCtx.Diagnostics)[0]
				Expect(d.Fixes).To(BeEmpty())
				Expect(d.Notes).To(HaveLen(1))
				Expect(d.Notes[0].Message).To(HavePrefix("signature: "))
			})
	})

	Describe("Rate arguments", func() {
		DescribeTable("a rate for a time span parameter",
			func(ctx SpecContext, code, expectedMsg string) {
				expectFailure(ctx, code, nil, expectedMsg)
			},
			Entry("a literal", `
				func hold(t i64 ns) i64 ns { return t }
				func main() { d := hold(10hz) }
			`, "incompatible dimensions: cannot write hz to parameter 't' of 'hold' (ns)"),
			Entry("a variable", `
				func hold(t i64 ns) i64 ns { return t }
				func main(r i64 hz) { d := hold(r) }
			`, "incompatible dimensions: cannot write hz to parameter 't' of 'hold' (ns)"),
			Entry("a time span in another unit", `
				func hold(t i64 s) i64 s { return t }
				func main(r i64 khz) { d := hold(r) }
			`, "incompatible dimensions: cannot write khz to parameter 't' of 'hold' (s)"),
		)

		DescribeTable("values that a time span parameter takes",
			func(ctx SpecContext, code string) { expectSuccess(ctx, code, nil) },
			Entry("a time span in another unit", `
				func hold(t i64 ns) i64 ns { return t }
				func main(s i64 ms) { d := hold(s) }
			`),
		)

		DescribeTable("the input that the function names",
			func(bCtx SpecContext, reciprocalInput string, ok bool) {
				expr := MustSucceed(parser.ParseExpression("10hz"))
				ctx := context.NewRoot(bCtx, expr, NewRoot(nil))
				fnType := types.Function(types.FunctionProperties{
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan()},
						{Name: "timeout", Type: types.TimeSpan(), Value: 0},
					},
				})
				expression.AnalyzeCall(
					ctx,
					"func",
					"f",
					fnType,
					[]symbol.Argument{{Name: "period", Expr: expr, AST: expr}},
					nil,
					expr,
					"",
					reciprocalInput,
				)
				Expect(ctx.Diagnostics.Ok()).To(Equal(ok), ctx.Diagnostics.String())
			},
			Entry("takes a rate", "period", true),
			Entry("no input rejects a rate", "", false),
			Entry("another input rejects a rate", "timeout", false),
		)

		It("Should give the node of a computed float rate the type of the input", func(
			bCtx SpecContext,
		) {
			expr := MustSucceed(parser.ParseExpression("0.25hz + 0.25hz"))
			ctx := context.NewRoot(bCtx, expr, NewRoot(nil))
			rate := types.WithUnit(types.F64(), unitHz)
			node := MustSucceed(ctx.Scope.Root().Add(ctx, symbol.Symbol{
				Name: "rate",
				Kind: symbol.KindFunction,
				Type: types.Function(types.FunctionProperties{
					Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: rate}},
				}),
				AST: expr,
			}))
			expression.AnalyzeCall(
				ctx,
				"func",
				"f",
				types.Function(types.FunctionProperties{
					Inputs: types.Params{{Name: "period", Type: types.TimeSpan()}},
				}),
				[]symbol.Argument{{Name: "period", Expr: expr, AST: expr}},
				nil,
				expr,
				"",
				"period",
			)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(node.Type.Outputs[0].Type).To(Equal(types.TimeSpan()))
		})

		DescribeTable("Should reject a cast of a rate to a time span",
			func(ctx SpecContext, body, message string) {
				expectFailure(ctx, "func main(r i64 hz) { "+body+" }", nil, message)
			},
			Entry(
				"a literal",
				"d := i64 ms(10hz)",
				"incompatible dimensions: cannot cast a rate in hz to a time span in ms",
			),
			Entry(
				"a variable",
				"d := i64 ns(r)",
				"incompatible dimensions: cannot cast a rate in hz to a time span in ns",
			),
		)
	})

	Describe("Channel arguments", func() {
		It(
			"Should dereference a channel argument to a value-typed parameter",
			func(ctx SpecContext) {
				expectSuccess(ctx, `
				func read() {x f32} f32 { return x }
				func main() { result := read(temp) }
			`, []symbol.Symbol{
					{
						Name: "temp",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   10,
					},
				})
			},
		)
	})
})

var _ = Describe("len", func() {
	count := []symbol.Symbol{{
		Name: "count",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.I64()),
		ID:   10,
	}}

	DescribeTable("Should accept a series or a string",
		func(ctx SpecContext, code string) { expectSuccess(ctx, code, count) },
		Entry("a series", `func f() i64 { s := [1, 2]
 return len(s) }`),
		Entry("a series literal", `func f() i64 { return len([1, 2]) }`),
		Entry("a string", `func f() i64 { return len("abc") }`),
		Entry("a string of a channel", `len(str(count)) -> count`),
	)

	It("Should check a call of a declared len by its own signature", func(
		ctx SpecContext,
	) {
		expectSuccess(ctx, `
			func len(x i64) i64 { return x * 2 }
			func f() i64 { return len(21) }
		`, nil)
	})

	It("Should not panic on a call of a declared len with no parameters", func(
		ctx SpecContext,
	) {
		expectSuccess(ctx, `
			func len() i64 { return 0 }
			func f() i64 { return len() }
		`, nil)
	})

	DescribeTable("Should reject a call that has no series or string",
		func(ctx SpecContext, code, message string) {
			expectFailure(ctx, code, count, message)
		},
		Entry("no argument", `func f() i64 { return len() }`,
			"missing required argument: parameter 'input' of func 'len'"),
		Entry("a number", `func f() i64 { return len(5) }`,
			"argument of 'len' must be a series or a str, got integer"),
		Entry("a bool", `func f() i64 { return len(true) }`,
			"argument of 'len' must be a series or a str, got bool"),
		Entry("an element of a series", `func f() i64 { s := [1, 2]
 return len(s[0]) }`, "argument of 'len' must be a series or a str, got i64"),
		Entry("a channel of numbers", `func f() i64 { return len(count) }`,
			"argument of 'len' must be a series or a str, got i64"),
	)
})

var _ = Describe("AnalyzeCallSite", func() {
	var root, caller, callee *symbol.Symbol
	BeforeEach(func(bCtx SpecContext) {
		root = NewRoot(nil, symbol.Symbol{
			Name: "ch",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
			ID:   10,
		})
		caller = MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "caller",
			Kind: symbol.KindFunction,
			Type: types.Function(types.FunctionProperties{}),
		}))
		callee = MustSucceed(root.Add(bCtx, symbol.Symbol{
			Name: "callee",
			Kind: symbol.KindFunction,
			Exec: symbol.ExecBoth,
			Type: types.Function(types.FunctionProperties{
				Inputs: types.Params{{Name: "c", Type: types.Chan(types.F32())}},
			}),
		}))
	})
	call := func(
		bCtx SpecContext,
		arg symbol.Argument,
	) context.Context[parser.IExpressionContext] {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression("ch"))
		arg.Expr, arg.AST = expr, expr
		ctx := context.NewRoot(bCtx, expr, root).WithScope(caller)
		args := []symbol.Argument{arg}
		expression.AnalyzeCallSite(ctx, callee, "callee", callee.Type, args, args, expr)
		return ctx
	}
	mapping := context.ChannelMapping{ChannelID: 10, ChannelName: "ch"}

	It(
		"Should record a call edge binding a positional channel argument",
		func(bCtx SpecContext) {
			ctx := call(bCtx, symbol.Argument{Index: 0})
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(*ctx.CallEdges).To(HaveLen(1))
			edge := (*ctx.CallEdges)[0]
			Expect(edge.Caller).To(BeIdenticalTo(caller))
			Expect(edge.Callee).To(BeIdenticalTo(callee))
			Expect(edge.ArgChannels).To(HaveKeyWithValue(0, mapping))
		},
	)

	It(
		"Should bind a named channel argument by its parameter position",
		func(bCtx SpecContext) {
			ctx := call(bCtx, symbol.Argument{Name: "c"})
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect((*ctx.CallEdges)[0].ArgChannels).To(HaveKeyWithValue(0, mapping))
		},
	)

	It("Should reject a flow-only callee inside a func body", func(bCtx SpecContext) {
		callee.Exec = symbol.ExecFlow
		ctx := call(bCtx, symbol.Argument{Index: 0})
		Expect(ctx.Diagnostics.String()).To(
			ContainSubstring("cannot be called inside a func block"),
		)
		Expect(*ctx.CallEdges).To(BeEmpty())
	})
})

var _ = Describe("Callee noun", func() {
	It("Should name the kind of callee in a call error", func(bCtx SpecContext) {
		expr := MustSucceed(parser.ParseExpression("1.5"))
		ctx := context.NewRoot(bCtx, expr, NewRoot(nil))
		seqType := types.Sequence()
		seqType.Inputs = types.Params{
			{Name: "limit", Type: types.F64()},
			{Name: "gain", Type: types.F64()},
		}
		expression.AnalyzeCall(
			ctx,
			"sequence",
			"main",
			seqType,
			[]symbol.Argument{
				{Name: "limit", Expr: expr, AST: expr},
				{Name: "limit", Expr: expr, AST: expr},
				{Name: "offset", Expr: expr, AST: expr},
				{Index: 2, Expr: expr, AST: expr},
			},
			nil,
			expr,
			"",
			"",
		)
		messages := make([]string, 0, len(*ctx.Diagnostics))
		for _, d := range *ctx.Diagnostics {
			messages = append(messages, d.Message)
		}
		Expect(messages).To(ConsistOf(
			"duplicate argument: parameter 'limit' of sequence 'main'",
			"unknown parameter: 'offset' for sequence 'main'",
			"too many arguments: sequence 'main' takes at most 2",
			"missing required argument: parameter 'gain' of sequence 'main'",
		))
		for _, d := range *ctx.Diagnostics {
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).
				To(Equal("signature: main(limit f64, gain f64)"))
		}
	})
})

var _ = Describe("Computed arguments", func() {
	It("Should type a computed argument by its node's output", func(bCtx SpecContext) {
		root := NewRoot(nil)
		expr := MustSucceed(parser.ParseExpression("1.5 * 2.0"))
		float := types.FloatConstraint()
		out := types.Variable("out", &float)
		MustSucceed(root.Add(bCtx, symbol.Symbol{
			Kind: symbol.KindFunction,
			AST:  expr,
			Type: types.Function(types.FunctionProperties{
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: out}},
			}),
		}))
		ctx := context.NewRoot(bCtx, expr, root)
		fnType := types.Function(types.FunctionProperties{
			Inputs: types.Params{{Name: "a", Type: types.F32()}},
		})
		expression.AnalyzeCall(
			ctx,
			"func",
			"f",
			fnType,
			[]symbol.Argument{{Name: "a", Expr: expr, AST: expr}},
			nil,
			expr,
			"",
			"",
		)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(ctx.Constraints.Unify()).To(Succeed())
		Expect(ctx.Constraints.ApplySubstitutions(out)).To(Equal(types.F32()))
	})
})
