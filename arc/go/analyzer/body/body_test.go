// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package body_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/body"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var resolver = []symbol.Symbol{
	{
		Name: "interval",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Name: "duration", Type: types.TimeSpan()}},
			Outputs: types.Params{{Name: "output", Type: types.U8()}},
		}),
	},
	{
		Name: "wait",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Name: "duration", Type: types.TimeSpan()}},
			Outputs: types.Params{{Name: "output", Type: types.U8()}},
		}),
	},
	{
		Name: "log",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{{Name: "message", Type: types.String()}},
		}),
	},
	{
		Name: "control",
		Kind: symbol.KindFunction,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{{Name: "target", Type: types.F64()}},
		}),
	},
	{Name: "start_cmd", Kind: symbol.KindChannel, Type: types.Chan(types.Bool())},
	{Name: "abort_btn", Kind: symbol.KindChannel, Type: types.Chan(types.U8())},
	{Name: "pressure", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
	{Name: "valve_cmd", Kind: symbol.KindChannel, Type: types.Chan(types.F64())},
}

// analyzeAndExpectSuccess parses the source, analyzes it, and expects success.
func analyzeAndExpectSuccess(bCtx SpecContext, source string) {
	GinkgoHelper()
	ast := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
	analyzer.AnalyzeProgram(ctx)
	Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
}

// analyzeAndExpectError parses the source, analyzes it, expects failure, and returns
// the first error message.
func analyzeAndExpectError(bCtx SpecContext, source string) string {
	GinkgoHelper()
	ast := MustSucceed(parser.Parse(source))
	ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
	analyzer.AnalyzeProgram(ctx)
	Expect(ctx.Diagnostics.Ok()).To(BeFalse())
	Expect(*ctx.Diagnostics).ToNot(BeEmpty())
	return (*ctx.Diagnostics)[0].Message
}

var _ = Describe("Sequence Analyzer", func() {
	DescribeTable("Valid Sequences",
		analyzeAndExpectSuccess,
		Entry("single stage sequence", `
			sequence main() {
				stage start {
				}
			}
		`),
		Entry("multiple stages in sequence", `
			sequence main() {
				stage step1 {
				}
				stage step2 {
				}
				stage step3 {
				}
			}
		`),
		Entry("multiple sequences", `
			sequence main() {
				stage start {
				}
			}
			sequence abort() {
				stage safed {
				}
			}
		`),
		Entry("a variable that declares its sequence", `
			main := sequence {
				stage start {
				}
			}
		`),
		Entry("a variable that declares its stage", `
			hold := stage {
			}
		`),
	)

	Describe("Transitions", func() {
		DescribeTable("Valid Transitions",
			analyzeAndExpectSuccess,
			Entry("next transition", `
				sequence main() {
					stage step1 {
						true => next
					}
					stage step2 {
					}
				}
			`),
			Entry("named stage transitions", `
				sequence main() {
					stage step1 {
						true => step2
					}
					stage step2 {
						true => step1
					}
				}
			`),
		)

		DescribeTable("Invalid Transitions",
			func(bCtx SpecContext, source, expectedError string) {
				msg := analyzeAndExpectError(bCtx, source)
				Expect(msg).To(Equal(expectedError))
			},
			Entry("unknown stage name", `
				sequence main() {
					stage step1 {
						1 => unknown_stage
					}
				}
			`, "undefined symbol: unknown_stage"),
			Entry("unknown sequence name", `
				sequence main() {
					stage step1 {
						1 => unknown_sequence
					}
				}
			`, "undefined symbol: unknown_sequence"),
		)
	})

	Describe("Name Collisions", func() {
		DescribeTable("Should detect name conflicts",
			func(bCtx SpecContext, source, expectedError string) {
				msg := analyzeAndExpectError(bCtx, source)
				Expect(msg).To(ContainSubstring(expectedError))
			},
			Entry("duplicate sequence names", `
				sequence main() {
					stage step1 {
					}
				}
				sequence main() {
					stage step1 {
					}
				}
			`, "conflicts with existing sequence"),
			Entry("duplicate stage names within sequence", `
				sequence main() {
					stage step1 {
					}
					stage step1 {
					}
				}
			`, "conflicts with existing stage"),
			Entry("duplicate top-level stage names", `
				stage main() {
				}
				stage main() {
				}
			`, "conflicts with existing stage"),
			Entry("a stage with the name of a sequence above it", `
				sequence abort() {
					stage safed {
					}
				}
				sequence main() {
					stage abort {
					}
				}
			`, "name abort conflicts with existing sequence"),
			Entry("a stage with the name of a sequence below it", `
				sequence main() {
					stage abort {
					}
				}
				sequence abort() {
					stage safed {
					}
				}
			`, "name abort conflicts with existing sequence"),
			Entry("a step of a nested sequence with the name of a stage below it", `
				sequence main() {
					sequence inner {
						stage vent {
						}
					}
				}
				stage vent() {
				}
			`, "name vent conflicts with existing stage"),
		)
	})

	Describe("Scoped Variables", func() {
		DescribeTable(
			"Valid",
			analyzeAndExpectSuccess,
			Entry("variable declared in a sequence body", `
				sequence main() {
					counter := 0
					stage s1 {
					}
				}
			`),
			Entry("reassigning a literal variable in a stage", `
				sequence main() {
					counter := 0
					stage s1 {
						counter = 1
					}
				}
			`),
			Entry("reassigning a literal variable in a sequence body", `
				sequence main() {
					counter := 0
					counter = 1
					stage s1 {
					}
				}
			`),
			Entry("re-expressing a channel-read variable in a sequence body", `
				sequence main() {
					r := pressure + 1
					r = pressure + 2
					stage s1 {
					}
				}
			`),
			Entry("re-expressing a channel-read variable in a stage", `
				sequence main() {
					r := pressure + 1
					stage s1 {
						r = pressure + 2
					}
				}
			`),
			Entry("nested stage reads a variable from the enclosing sequence", `
				sequence main() {
					counter := 0
					stage s1 {
						doubled := counter
					}
				}
			`),
			Entry("channel read/write declared in a sequence body", `
				sequence main() {
					p := pressure
					stage s1 {
					}
				}
			`),
			Entry(
				"rebinding a channel read/write to a same-type channel in a sequence body",
				`
				sequence main() {
					p := pressure
					p = valve_cmd
					stage s1 {
					}
				}
			`,
			),
			Entry("nested sequence reads a variable from the enclosing sequence", `
				sequence main() {
					counter := 0
					sequence inner {
						doubled := counter
						stage s1 {
						}
					}
				}
			`),
			Entry("a sequence using a top-level variable declared before it", `
				greeting := "hi"
				sequence main() {
					message := greeting
					stage s1 {
					}
				}
			`),
		)

		DescribeTable(
			"Invalid",
			func(bCtx SpecContext, source, expectedError string) {
				Expect(
					analyzeAndExpectError(bCtx, source),
				).To(ContainSubstring(expectedError))
			},
			Entry("shadowing a variable inherited from the enclosing sequence", `
				sequence main() {
					counter := 0
					stage s1 {
						counter := 1
					}
				}
			`, "conflicts with existing variable"),
			Entry("referencing a variable declared in a sibling stage", `
				sequence main() {
					stage s1 {
						x := 1
					}
					stage s2 {
						y := x
					}
				}
			`, "undefined symbol: x"),
			Entry("using a variable before it is declared in the same scope", `
				sequence main() {
					stage s1 {
						a := b
						b := 0
					}
				}
			`, "undefined symbol: b"),
			Entry("a stage using a sequence variable declared after the stage", `
				sequence main() {
					stage s1 {
						a := counter
					}
					counter := 0
				}
			`, "undefined symbol: counter"),
			Entry("shadowing an inherited variable in a nested sequence", `
				sequence main() {
					counter := 0
					sequence inner {
						counter := 1
						stage s1 {
						}
					}
				}
			`, "conflicts with existing variable"),
			Entry("a top-level variable after a sequence that declares it", `
				sequence main() {
					limit := 1.0
				}
				limit := 5.0
			`, "name limit conflicts with existing variable"),
			Entry("a top-level variable after a nested stage that declares it", `
				sequence main() {
					stage s1 {
						limit := 1.0
					}
				}
				limit := 5.0
			`, "name limit conflicts with existing variable"),
			Entry("a top-level variable after a top-level stage that declares it", `
				stage s1() {
					limit := 1.0
				}
				limit := 5.0
			`, "name limit conflicts with existing variable"),
			Entry("a sequence variable after a stage that declares it", `
				sequence main() {
					stage s1 {
						limit := 1.0
					}
					limit := 5.0
				}
			`, "name limit conflicts with existing variable"),
			Entry("a sequence variable after a nested sequence that declares it", `
				sequence main() {
					sequence inner {
						limit := 1.0
					}
					limit := 5.0
				}
			`, "name limit conflicts with existing variable"),
			Entry("a stage variable after a nested sequence that declares it", `
				sequence main() {
					stage s1 {
						sequence inner {
							limit := 1.0
						}
						limit := 5.0
					}
				}
			`, "name limit conflicts with existing variable"),
			Entry("referencing a variable declared in a sibling sequence", `
				sequence a() {
					x := 1
					stage s1 {
					}
				}
				sequence b() {
					y := x
					stage s1 {
					}
				}
			`, "undefined symbol: x"),
			Entry("rebinding a channel read/write to a different-type channel", `
				sequence main() {
					p := pressure
					p = start_cmd
					stage s1 {
					}
				}
			`, "type mismatch: cannot rebind 'p'"),
			Entry("rebinding a top-level channel read/write in a stage", `
				p := pressure
				sequence main() {
					stage s1 {
						p = valve_cmd
					}
				}
			`, "cannot reassign top-level variable 'p'"),
			Entry("reassigning a variable that was never declared", `
				sequence main() {
					stage s1 {
						missing = 1
					}
				}
			`, "undefined symbol: missing"),
			Entry("using a variable before it is declared in a sequence body", `
				sequence main() {
					a := b
					b := 0
					stage s1 {
					}
				}
			`, "undefined symbol: b"),
			Entry("a nested sequence using an enclosing variable declared after it", `
				sequence main() {
					sequence inner {
						a := counter
						stage s1 {
						}
					}
					counter := 0
				}
			`, "undefined symbol: counter"),
			Entry("a sequence using a top-level variable declared after it", `
				sequence main() {
					message := greeting
					stage s1 {
					}
				}
				greeting := "hi"
			`, "undefined symbol: greeting"),
			Entry("compound assignment to a scoped variable is unsupported", `
				sequence main() {
					level f64 := 0
					level += 1
					stage s1 {
					}
				}
			`, "compound assignment to a variable is not supported"),
			Entry("reassigning a bare channel with '='", `
				sequence main() {
					stage s1 {
						pressure = 1.0
					}
				}
			`, "use '<value> -> pressure' to write to 'pressure'"),
			Entry("rebinding a channel read/write to a literal", `
				sequence main() {
					p := pressure
					p = 5.0
					stage s1 {
					}
				}
			`, "use '<value> -> p' to write to 'p'"),
			Entry("rebinding a channel read/write to a value variable", `
				sequence main() {
					p := pressure
					level f64 := 0
					p = level
					stage s1 {
					}
				}
			`, "use '<value> -> p' to write to 'p'"),
			Entry("rebinding a channel read/write to an undefined name", `
				sequence main() {
					p := pressure
					p = mystery
					stage s1 {
					}
				}
			`, "use '<value> -> p' to write to 'p'"),
		)
	})

	Describe("Variables And Aliases In Flows", func() {
		DescribeTable("Valid",
			analyzeAndExpectSuccess,
			Entry("channel read/write drives a transition condition", `
				sequence main() {
					p := pressure
					stage s1 {
						p > 0.0 => s2
					}
					stage s2 {
					}
				}
			`),
			Entry("value variable is the sink of a flow", `
				sequence main() {
					level f64 := 0
					stage s1 {
						pressure -> level
					}
				}
			`),
			Entry("value variable is a standalone flow source", `
				sequence main() {
					level f64 := 0
					stage s1 {
						level -> valve_cmd
					}
				}
			`),
			Entry("channel read/write is a flow source", `
				sequence main() {
					p := pressure
					stage s1 {
						p -> valve_cmd
					}
				}
			`),
			Entry("rebinding a channel read/write to a same-type channel", `
				sequence main() {
					p := pressure
					p = valve_cmd
					stage s1 {
					}
				}
			`),
			Entry("value variable read in a transition condition", `
				sequence main() {
					threshold f64 := 10
					stage s1 {
						pressure > threshold => s2
					}
					stage s2 {
					}
				}
			`),
		)

		DescribeTable("Invalid",
			func(bCtx SpecContext, source, expectedError string) {
				Expect(
					analyzeAndExpectError(bCtx, source),
				).To(ContainSubstring(expectedError))
			},
			Entry("type mismatch feeding an expression into a variable sink", `
				sequence main() {
					level f64 := 0
					stage s1 {
						"hello" -> level
					}
				}
			`, "does not match"),
			Entry("writing a flow into a reactive variable", `
				sequence main() {
					r := pressure + 1
					stage s1 {
						pressure -> r
					}
				}
			`, "read-only"),
		)
	})

	Describe("Top-Level Transitions", func() {
		It("Should validate top-level entry points", func(bCtx SpecContext) {
			analyzeAndExpectSuccess(bCtx, `
				start_cmd => main()
				sequence main() {
					stage step1 {
					}
				}
			`)
		})

		It("Should error when target sequence doesn't exist", func(bCtx SpecContext) {
			msg := analyzeAndExpectError(bCtx, `
				start_cmd => unknown_sequence
			`)
			Expect(msg).To(Equal("undefined symbol: unknown_sequence"))
		})
	})

	Describe("Top-Level Stages", func() {
		It("Should record a top-level stage as a stage", func(bCtx SpecContext) {
			ast := MustSucceed(parser.Parse(`stage main() {}`))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			main := MustSucceed(ctx.Scope.Resolve(ctx, "main"))
			Expect(main.Kind).To(Equal(symbol.KindStage))
			Expect(main.Type.Kind).To(Equal(types.KindStage))
		})

		DescribeTable(
			"Valid Top-Level Stages",
			analyzeAndExpectSuccess,
			Entry("named top-level stage", `
				stage main() {
					true -> start_cmd
				}
			`),
			Entry("anonymous top-level stage", `
				stage {
					true -> start_cmd
				}
			`),
			Entry("top-level stage with anonymous routing case body", `
				stage main() {
					start_cmd -> select() -> {
						true: stage { 1 -> abort_btn },
						false: stage { 1 -> abort_btn }
					}
				}
			`),
			Entry(
				"top-level stage containing a nested sequence with anonymous routing",
				`
				stage main() {
					sequence inner {
						start_cmd -> select() -> {
							true: stage { 1 -> abort_btn }
						}
					}
				}
			`,
			),
			Entry("top-level stage with anonymous flow target", `
				stage main() {
					start_cmd => stage { 1 -> abort_btn }
				}
			`),
			Entry(
				"top-level stage containing a nested sequence with anonymous flow target",
				`
				stage main() {
					sequence inner {
						start_cmd => stage { 1 -> abort_btn }
					}
				}
			`,
			),
		)
	})

	Describe("Anonymous Routing Case Bodies", func() {
		DescribeTable("Valid Anonymous Routing",
			analyzeAndExpectSuccess,
			Entry("anonymous stage in routing case body (stage context)", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: stage { 1 -> abort_btn }
						}
					}
				}
			`),
			Entry("anonymous sequence in routing case body (stage context)", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: sequence {
								1 -> abort_btn
							}
						}
					}
				}
			`),
			Entry("anonymous routing directly in sequence body", `
				sequence main() {
					start_cmd -> select() -> {
						true: stage { 1 -> abort_btn }
					}
				}
			`),
			Entry("anonymous routing inside nested sequence", `
				sequence main() {
					stage hold {
						sequence inner {
							start_cmd -> select() -> {
								true: stage { 1 -> abort_btn }
							}
						}
					}
				}
			`),
			Entry("empty anonymous stage body", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: stage { },
							false: stage { 1 -> abort_btn }
						}
					}
				}
			`),
			Entry("empty anonymous sequence body", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: sequence { },
							false: stage { 1 -> abort_btn }
						}
					}
				}
			`),
		)

		It(
			"Should give a named anonymous routing case body its code",
			func(bCtx SpecContext) {
				ast := MustSucceed(parser.Parse(`
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: stage my_stage { 1 -> abort_btn }
						}
					}
				}
			`))
				ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).ToNot(BeEmpty())
				Expect((*ctx.Diagnostics)[0].Code).
					To(Equal(codes.NamedFlowBody.Code))
			},
		)

		DescribeTable("Should reject named anonymous routing case bodies",
			func(bCtx SpecContext, source, expectedError string) {
				msg := analyzeAndExpectError(bCtx, source)
				Expect(msg).To(ContainSubstring(expectedError))
			},
			Entry("named anonymous stage", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: stage my_stage { 1 -> abort_btn }
						}
					}
				}
			`, `a stage or sequence cannot have a name here`),
			Entry("named anonymous sequence", `
				sequence main() {
					stage hold {
						start_cmd -> select() -> {
							true: sequence my_seq { 1 -> abort_btn }
						}
					}
				}
			`, `a stage or sequence cannot have a name here`),
		)
		DescribeTable(
			"Should give a fix that removes the name of an anonymous routing case body",
			func(bCtx SpecContext, body, fixed string) {
				const format = "sequence main() {\n    stage hold {\n" +
					"        start_cmd -> select() -> { true: %s }\n    }\n}\n"
				source := fmt.Sprintf(format, body)
				ctx := context.NewRoot(
					bCtx,
					MustSucceed(parser.Parse(source)),
					NewRoot(nil, resolver...),
				)
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).ToNot(BeEmpty())
				fixes := (*ctx.Diagnostics)[0].Fixes
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove name"))
				Expect(
					testutil.ApplyFix(source, fixes[0]),
				).To(Equal(fmt.Sprintf(format, fixed)))
			},
			Entry(
				"stage",
				"stage my_stage { 1 -> abort_btn }",
				"stage { 1 -> abort_btn }",
			),
			Entry(
				"sequence",
				"sequence my_seq { 1 -> abort_btn }",
				"sequence { 1 -> abort_btn }",
			),
			Entry(
				"name on the line before the body",
				"stage my_stage\n{ 1 -> abort_btn }",
				"stage { 1 -> abort_btn }",
			),
		)
	})

	Describe("Anonymous Flow Target Bodies", func() {
		DescribeTable("Valid Anonymous Flow Targets",
			analyzeAndExpectSuccess,
			Entry("anonymous stage as flow target (stage context)", `
				sequence main() {
					stage hold {
						start_cmd => stage { 1 -> abort_btn }
					}
				}
			`),
			Entry("anonymous sequence as flow target (stage context)", `
				sequence main() {
					stage hold {
						start_cmd => sequence {
							1 -> abort_btn
						}
					}
				}
			`),
			Entry("anonymous flow target directly in sequence body", `
				sequence main() {
					start_cmd => stage { 1 -> abort_btn }
				}
			`),
			Entry("anonymous stage flow target at module scope", `
				start_cmd => stage { 1 -> abort_btn }
			`),
			Entry("anonymous sequence flow target at module scope", `
				start_cmd => sequence {
					1 -> abort_btn
				}
			`),
			Entry("module-scope anonymous stage with multiple parallel writes", `
				start_cmd => stage {
					1 -> abort_btn
					true -> start_cmd
				}
			`),
			Entry("module-scope anonymous sequence with multiple steps", `
				start_cmd => sequence {
					1 -> abort_btn
					true -> start_cmd
				}
			`),
			Entry("anonymous flow target inside nested sequence", `
				sequence main() {
					stage hold {
						sequence inner {
							start_cmd => stage { 1 -> abort_btn }
						}
					}
				}
			`),
			Entry("empty anonymous stage flow target", `
				sequence main() {
					stage hold {
						start_cmd => stage { }
					}
				}
			`),
			Entry("empty anonymous sequence flow target", `
				sequence main() {
					stage hold {
						start_cmd => sequence { }
					}
				}
			`),
		)

		DescribeTable("Should reject named anonymous flow targets",
			func(bCtx SpecContext, source, expectedError string) {
				msg := analyzeAndExpectError(bCtx, source)
				Expect(msg).To(ContainSubstring(expectedError))
			},
			Entry("named anonymous stage", `
				sequence main() {
					stage hold {
						start_cmd => stage my_stage { 1 -> abort_btn }
					}
				}
			`, `a stage or sequence cannot have a name here`),
			Entry("named anonymous sequence", `
				sequence main() {
					stage hold {
						start_cmd => sequence my_seq { 1 -> abort_btn }
					}
				}
			`, `a stage or sequence cannot have a name here`),
			Entry("named stage that a variable declares", `
				hold := stage my_stage {
				}
			`, `a stage or sequence cannot have a name here`),
		)

		DescribeTable("Should accept an item with no name",
			analyzeAndExpectSuccess,
			Entry("an anonymous stage", `
				sequence main() {
					stage hold {
						stage { 1 -> abort_btn }
					}
				}
			`),
			Entry("an anonymous sequence", `
				stage hold() {
					sequence { 1 -> abort_btn }
				}
			`),
		)

		DescribeTable("Should accept an external stage alone on a line",
			analyzeAndExpectSuccess,
			Entry("a call with no arguments", `
				stage safe() {
					0.0 -> valve_cmd
				}
				stage hold() {
					safe()
				}
			`),
			Entry("a call with an argument", `
				stage vent(target f64) {
					target -> valve_cmd
				}
				stage hold() {
					vent(1.0)
				}
			`),
		)
	})

	Describe("RejectReactiveAssignment", func() {
		channelOf := func(value types.Type) *symbol.Symbol {
			return &symbol.Symbol{
				Name: "valve",
				Kind: symbol.KindChannel,
				Type: types.Chan(value),
			}
		}
		variableOf := func(value types.Type) *symbol.Symbol {
			return &symbol.Symbol{Name: "total", Kind: symbol.KindVariable, Type: value}
		}
		reject := func(
			bCtx SpecContext,
			source string,
			target *symbol.Symbol,
			module bool,
		) diagnostics.Diagnostics {
			GinkgoHelper()
			stmt := MustSucceed(parser.ParseStatement(source))
			ctx := context.NewRoot(bCtx, stmt.Assignment(), nil).WithModule(module)
			body.RejectReactiveAssignment(ctx, target)
			return *ctx.Diagnostics
		}

		It("Should point the assignment at a flow write", func(bCtx SpecContext) {
			diag := reject(bCtx, "valve = 1", channelOf(types.I64()), false)
			Expect(diag).To(HaveLen(1))
			Expect(diag[0].Message).
				To(Equal("invalid assignment: use '<value> -> valve' to write to 'valve'"))
		})

		DescribeTable(
			"Should give a fix that changes the assignment to a flow write",
			func(bCtx SpecContext, source string, target *symbol.Symbol, fixed string) {
				diag := reject(bCtx, source, target, false)
				Expect(diag).To(HaveLen(1))
				Expect(diag[0].Fixes).To(HaveLen(1))
				Expect(diag[0].Fixes[0].Title).To(Equal("Change to `" + fixed + "`"))
				Expect(testutil.ApplyFix(source, diag[0].Fixes[0])).To(Equal(fixed))
			},
			Entry("literal", "valve = 1", channelOf(types.I64()), "1 -> valve"),
			Entry(
				"expression",
				"valve = level + 1",
				channelOf(types.I64()),
				"level + 1 -> valve",
			),
			Entry(
				"compound assignment",
				"total += 1",
				variableOf(types.I64()),
				"total + 1 -> total",
			),
			Entry(
				"compound with a call",
				"total -= f(1)",
				variableOf(types.I64()),
				"total - f(1) -> total",
			),
			Entry(
				"compound with an index",
				"total %= a[0]",
				variableOf(types.I64()),
				"total % a[0] -> total",
			),
			Entry(
				"compound with an expression",
				"total *= level + 1",
				variableOf(types.I64()),
				"total * (level + 1) -> total",
			),
			Entry(
				"compound with a sign",
				"total /= -2",
				variableOf(types.I64()),
				"total / (-2) -> total",
			),
			Entry(
				"compound with parentheses",
				"total -= (level + 1)",
				variableOf(types.I64()),
				"total - (level + 1) -> total",
			),
			Entry(
				"compound division of a float",
				"total /= 2.0",
				variableOf(types.F64()),
				"total / 2.0 -> total",
			),
			Entry(
				"compound addition to a string",
				`total += "!"`,
				variableOf(types.String()),
				`total + "!" -> total`,
			),
		)

		DescribeTable("Should give no fix",
			func(bCtx SpecContext, source string, target *symbol.Symbol, module bool) {
				diag := reject(bCtx, source, target, module)
				Expect(diag).To(HaveLen(1))
				Expect(diag[0].Fixes).To(BeEmpty())
			},
			Entry("indexed assignment", "valve[0] = 1", channelOf(types.I64()), false),
			Entry(
				"indexed compound assignment",
				"total[0] += 1",
				variableOf(types.Series(types.I64())),
				false,
			),
			Entry("assignment in a module", "valve = 1", channelOf(types.I64()), true),
			Entry(
				"compound assignment in a module",
				"total += 1",
				variableOf(types.I64()),
				true,
			),
			Entry(
				"compound assignment to a channel",
				"valve += 1",
				channelOf(types.I64()),
				false,
			),
			Entry(
				"compound assignment to a channel alias",
				"total += 1",
				variableOf(types.Chan(types.I64())),
				false,
			),
			Entry("modulo of a float", "total %= 2.0", variableOf(types.F64()), false),
			Entry(
				"modulo of a 32-bit float",
				"total %= 2.0",
				variableOf(types.F32()),
				false,
			),
			Entry(
				"subtraction from a string",
				`total -= "!"`,
				variableOf(types.String()),
				false,
			),
			Entry(
				"compound assignment to a bool",
				"total += true",
				variableOf(types.Bool()),
				false,
			),
			Entry(
				"compound assignment to a series",
				"total += 1.0",
				variableOf(types.Series(types.F64())),
				false,
			),
		)

		It("Should give no fix at the top level of a module", func(bCtx SpecContext) {
			ctx := context.NewRoot(
				bCtx,
				MustSucceed(parser.Parse("pressure = 1.0\n")),
				NewRoot(nil, resolver...),
			).WithModule(true)
			analyzer.AnalyzeProgram(ctx)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Code).To(Equal(codes.AssignmentTarget.Code))
			Expect((*ctx.Diagnostics)[0].Fixes).To(BeEmpty())
		})

		DescribeTable(
			"Should give a fix that makes the program valid",
			func(bCtx SpecContext, format, assignment, write string) {
				source := fmt.Sprintf(format, assignment)
				ctx := context.NewRoot(
					bCtx,
					MustSucceed(parser.Parse(source)),
					NewRoot(nil, resolver...),
				)
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				fixes := (*ctx.Diagnostics)[0].Fixes
				Expect(fixes).To(HaveLen(1))
				fixed := testutil.ApplyFix(source, fixes[0])
				Expect(fixed).To(Equal(fmt.Sprintf(format, write)))
				analyzeAndExpectSuccess(bCtx, fixed)
			},
			Entry(
				"channel in a stage",
				"sequence main() {\n    stage s1 {\n        %s\n    }\n}\n",
				"pressure = 1.0",
				"1.0 -> pressure",
			),
			Entry(
				"channel alias in a sequence",
				"sequence main() {\n    p := pressure\n    %s\n    stage s {\n    }\n}\n",
				"p = 5.0",
				"5.0 -> p",
			),
			Entry(
				"channel at the top level",
				"%s\n",
				"pressure = 1.0",
				"1.0 -> pressure",
			),
			Entry(
				"compound assignment to a variable in a stage",
				"sequence main() {\n    v f64 := 1.0\n    stage s1 {\n        %s\n    }\n}\n",
				"v += 1.0",
				"v + 1.0 -> v",
			),
			Entry(
				"compound assignment to a variable in a sequence",
				"sequence main() {\n    v f64 := 1.0\n    %s\n    stage s {\n    }\n}\n",
				"v *= v + 1.0",
				"v * (v + 1.0) -> v",
			),
			Entry(
				"compound assignment to a stateful variable",
				"sequence main() {\n    v $= 0\n    stage s {\n        %s\n    }\n}\n",
				"v += 1",
				"v + 1 -> v",
			),
			Entry(
				"modulo of a variable with an integer literal",
				"sequence main() {\n    v := 1\n    stage s {\n        %s\n    }\n}\n",
				"v %= 2",
				"v % 2 -> v",
			),
		)

		DescribeTable(
			"Should name the statement and the kind of its target",
			func(bCtx SpecContext, source, subject string) {
				ctx := context.NewRoot(
					bCtx,
					MustSucceed(parser.Parse(source)),
					NewRoot(nil, resolver...),
				)
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect((*ctx.Diagnostics)[0].Message).To(Equal(
					"invalid assignment: " + subject + " is not supported",
				))
			},
			Entry(
				"compound assignment to a variable",
				"sequence main() {\nv f64 := 1.0\nstage s {\nv += 1.0\n}\n}\n",
				"compound assignment to a variable",
			),
			Entry(
				"compound assignment to a channel",
				"sequence main() {\nstage s {\npressure += 1.0\n}\n}\n",
				"compound assignment to a channel",
			),
			Entry(
				"compound assignment to a channel alias",
				"sequence main() {\np := pressure\np += 1.0\nstage s {\n}\n}\n",
				"compound assignment to a channel",
			),
			Entry(
				"indexed assignment to a variable",
				"sequence main() {\nv f64 := 1.0\nstage s {\nv[0] = 1.0\n}\n}\n",
				"indexed assignment to a variable",
			),
			Entry(
				"indexed assignment to a channel",
				"sequence main() {\nstage s {\npressure[0] = 1.0\n}\n}\n",
				"indexed assignment to a channel",
			),
			Entry(
				"indexed compound assignment to a channel",
				"sequence main() {\nstage s {\npressure[0] += 1.0\n}\n}\n",
				"indexed assignment to a channel",
			),
		)

		DescribeTable(
			"Should give no fix for a compound assignment in a reactive scope",
			func(bCtx SpecContext, source string, module bool) {
				ctx := context.NewRoot(
					bCtx,
					MustSucceed(parser.Parse(source)),
					NewRoot(nil, resolver...),
				).WithModule(module)
				analyzer.AnalyzeProgram(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect(
					(*ctx.Diagnostics)[0].Code,
				).To(Equal(codes.AssignmentTarget.Code))
				Expect((*ctx.Diagnostics)[0].Fixes).To(BeEmpty())
			},
			Entry(
				"channel",
				"sequence main() {\nstage s {\npressure += 1.0\n}\n}\n",
				false,
			),
			Entry(
				"channel alias",
				"sequence main() {\np := pressure\np += 1.0\nstage s {\n}\n}\n",
				false,
			),
			Entry("channel at the top level", "pressure -= 1.0\n", false),
			Entry(
				"variable in a module",
				"sequence main() {\nv f64 := 1.0\nstage s {\nv += 1.0\n}\n}\n",
				true,
			),
			Entry(
				"modulo of a float variable",
				"sequence main() {\nv f64 := 1.0\nstage s {\nv %= 2.0\n}\n}\n",
				false,
			),
			Entry(
				"modulo of a variable with a float literal",
				"sequence main() {\nv := 1.5\nstage s {\nv %= 2.0\n}\n}\n",
				false,
			),
			Entry(
				"series variable",
				"sequence main() {\nv series f64 := [1.0]\nstage s {\nv += 1.0\n}\n}\n",
				false,
			),
		)
	})
})

var _ = Describe("Stage reassignment types", func() {
	DescribeTable("Should give a reassigned expression the variable's type",
		func(bCtx SpecContext, decl, value string, expected types.Type) {
			ast := MustSucceed(parser.Parse("sequence main() {\n" + decl +
				"\nstage a {\nv = " + value + "\n}\n}\ngo => main()"))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, symbol.Symbol{
				Name: "go",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.Bool()),
				ID:   1,
			}))
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			var outputs []types.Type
			for _, sym := range ctx.Scope.Root().Children() {
				if out, ok := sym.Type.Outputs.Get(ir.DefaultOutputParam); ok &&
					sym.Kind == symbol.KindFunction {
					outputs = append(
						outputs,
						ctx.Constraints.ApplySubstitutions(out.Type),
					)
				}
			}
			Expect(outputs).To(Equal([]types.Type{expected}))
		},
		Entry("an i32 variable", "v i32 := 0", "1 + 2", types.I32()),
		Entry("an f32 variable", "v f32 := 0.0", "1.5 * 2.0", types.F32()),
		Entry("an f32 stateful variable", "v f32 $= 0.0", "1.5 * 2.0", types.F32()),
	)

	It("Should give a reassigned reactive variable's expression its value type", func(
		bCtx SpecContext,
	) {
		ast := MustSucceed(
			parser.Parse("sequence main() {\nv := sensor + 1.0\nstage a {\n" +
				"v = 1.0 + 2.0\n}\n}\ngo => main()"),
		)
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, symbol.Symbol{
			Name: "go", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 1,
		}, symbol.Symbol{
			Name: "sensor",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   2,
		}))
		analyzer.AnalyzeProgram(ctx)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		Expect(
			(*ctx.Diagnostics)[0].Message,
		).To(ContainSubstring("from a constant value"))
		for _, sym := range ctx.Scope.Root().Children() {
			if out, ok := sym.Type.Outputs.Get(ir.DefaultOutputParam); ok &&
				sym.Kind == symbol.KindFunction {
				Expect(ctx.Constraints.ApplySubstitutions(out.Type).Kind).
					ToNot(Equal(types.KindChan))
			}
		}
	})
})

var _ = Describe("Parameters", func() {
	DescribeTable("Valid",
		analyzeAndExpectSuccess,
		Entry("a sequence with a value and a channel parameter", `
			sequence main(limit f64, valve chan f64) {
				stage press {
					1.0 -> valve
					pressure > limit => next
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a top-level stage with a channel parameter", `
			stage hold(valve chan f64) {
				0.0 -> valve
			}
		`),
		Entry("a second name for a stage parameter", `
			stage watch(target stage) {
				a := target
			}
		`),
		Entry("a second name for a sequence parameter", `
			stage monitor(run sequence) {
				a := run
			}
		`),
		Entry("a parameter with a default", `
			sequence main(valve chan f64, limit f64 = 50.0) {
				stage press {
					pressure > limit => next
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a channel parameter as a flow source", `
			sequence main(sensor chan f64) {
				stage copy {
					sensor -> valve_cmd
				}
			}
		`),
		Entry("a variable computed from a value parameter", `
			sequence main(limit f64) {
				high := limit * 2.0
				stage press {
					pressure > high => next
				}
				stage vent {
				}
			}
		`),
		Entry("a variable that copies a value parameter", `
			sequence main(limit f64) {
				copy := limit
				stage press {
					pressure > copy => next
				}
				stage vent {
				}
			}
		`),
		Entry("a value parameter as a function input", `
			sequence main(note str) {
				stage hold {
					start_cmd -> log(message=note)
				}
			}
		`),
		Entry("a parameter as the source of a function trigger", `
			func double() {v f64} f64 {
				return v * 2.0
			}
			sequence main(limit f64, sensor chan f64) {
				stage copy {
					limit -> double() -> valve_cmd
					sensor -> double() -> valve_cmd
				}
			}
		`),
		Entry("a parameter with the name of a channel", `
			sequence main(pressure f64) {
				stage hold {
					pressure -> valve_cmd
				}
			}
		`),
		Entry("a stage with a stage and a sequence parameter", `
			stage watch(target stage, run sequence) {
				1.0 -> valve_cmd
			}
		`),
		Entry("a sequence with a stage and a sequence parameter", `
			sequence main(limit f64, target stage, run sequence) {
				stage press {
					pressure > limit => next
				}
				stage vent {
					0.0 -> valve_cmd
				}
			}
		`),
		Entry("an empty parameter list on a sequence", `
			sequence main() {
				stage press {
				}
			}
		`),
		Entry("an empty parameter list on a stage", `
			stage hold() {
			}
		`),
		Entry("spaces in the parentheses of a sequence", `
			sequence main(    ) {
				stage press {
				}
			}
		`),
		Entry("a new line in the parentheses of a stage", `
			stage hold(
			) {
			}
		`),
		Entry("a space before the empty parentheses of a sequence", `
			sequence main () {
				stage press {
				}
			}
		`),
	)

	DescribeTable("Invalid",
		func(bCtx SpecContext, source, expectedError string) {
			Expect(
				analyzeAndExpectError(bCtx, source),
			).To(ContainSubstring(expectedError))
		},
		Entry("a parameter list on a stage in a sequence", `
			sequence main() {
				stage press(limit f64) {
				}
			}
		`, "invalid stage or sequence declaration: sequence members cannot declare parameters"),
		Entry("a parameter list on a stage in a stage", `
			stage main() {
				stage inner(limit f64) {
				}
			}
		`, "invalid stage or sequence declaration: stage members cannot declare parameters"),
		Entry("a parameter list on a sequence in a sequence", `
			sequence main() {
				sequence inner(limit f64) {
					0.0 -> valve_cmd
				}
			}
		`, "invalid stage or sequence declaration: sequence members cannot declare parameters"),
		Entry("a parameter list on an anonymous stage", `
			start_cmd => stage(limit f64) {
				0.0 -> valve_cmd
			}
		`, "invalid stage or sequence declaration: a stage in a flow cannot declare parameters"),
		Entry("a parameter list on a sequence with no name", `
			sequence(limit f64) {
				0.0 -> valve_cmd
			}
		`, "invalid stage or sequence declaration: a sequence with a parameter list needs a name"),
		Entry("a parameter list on a stage with no name", `
			stage(limit f64) {
				0.0 -> valve_cmd
			}
		`, "invalid stage or sequence declaration: a stage with a parameter list needs a name"),
		Entry("no parentheses on a top-level sequence", `
			sequence main {
				stage press {
				}
			}
		`, "invalid stage or sequence declaration: a top-level sequence needs "+
			"parentheses after its name"),
		Entry("no parentheses on a top-level stage", `
			stage hold {
			}
		`, "invalid stage or sequence declaration: a top-level stage needs "+
			"parentheses after its name"),
		Entry("an empty parameter list on a stage in a sequence", `
			sequence main() {
				stage press() {
				}
			}
		`, "invalid stage or sequence declaration: sequence members cannot declare parameters"),
		Entry("an empty parameter list on a sequence in a sequence", `
			sequence main() {
				sequence inner() {
					0.0 -> valve_cmd
				}
			}
		`, "invalid stage or sequence declaration: sequence members cannot declare parameters"),
		Entry("an empty parameter list on an anonymous stage", `
			start_cmd => stage() {
				0.0 -> valve_cmd
			}
		`, "invalid stage or sequence declaration: a stage in a flow cannot declare parameters"),
		Entry("an empty parameter list on a sequence with no name", `
			sequence() {
				0.0 -> valve_cmd
			}
		`, "invalid stage or sequence declaration: a sequence with a parameter list "+
			"needs a name"),
		Entry("spaces in the parentheses of a stage in a sequence", `
			sequence main() {
				stage press(    ) {
				}
			}
		`, "invalid stage or sequence declaration: sequence members cannot declare parameters"),
		Entry("a default of the wrong type", `
			sequence main(limit f64 = "high") {
				stage press {
				}
			}
		`, "invalid default value for input parameter limit"),
		Entry("a default on a channel parameter of a sequence", `
			sequence main(valve chan f64 = 0) {
				stage press {
				}
			}
		`, "invalid stage or sequence declaration: channel parameter 'valve' "+
			"cannot have a default"),
		Entry("a default on a channel parameter of a stage", `
			stage hold(valve chan f64 = 0) {
				0.0 -> valve
			}
		`, "invalid stage or sequence declaration: channel parameter 'valve' "+
			"cannot have a default"),
		Entry("a bool default on a channel parameter of a sequence", `
			sequence main(valve chan bool = false) {
				stage press {
				}
			}
		`, "invalid stage or sequence declaration: channel parameter 'valve' "+
			"cannot have a default"),
		Entry("a bool default on a channel parameter of a stage", `
			stage hold(valve chan bool = false) {
				true -> valve
			}
		`, "invalid stage or sequence declaration: channel parameter 'valve' "+
			"cannot have a default"),
		Entry("a default on a channel parameter after a value parameter", `
			sequence main(limit f64 = 1.0, valve chan u8 = 1) {
				stage press {
				}
			}
		`, "invalid stage or sequence declaration: channel parameter 'valve' "+
			"cannot have a default"),
		Entry("a default on a stage parameter", `
			stage watch(target stage = 1) {
			}
		`, "invalid stage or sequence declaration: stage parameter 'target' "+
			"cannot have a default"),
		Entry("a default on a sequence parameter", `
			sequence main(run sequence = 1) {
				stage press {
				}
			}
		`, "invalid stage or sequence declaration: sequence parameter 'run' "+
			"cannot have a default"),
		Entry("a stage parameter after an optional one", `
			stage watch(limit f64 = 1.0, target stage) {
			}
		`, "required input parameter target cannot follow optional input parameters"),
		Entry("a required parameter after an optional one", `
			sequence main(limit f64 = 1.0, valve chan f64) {
				stage press {
				}
			}
		`, "required input parameter valve cannot follow optional input parameters"),
		Entry("an assignment to a value parameter", `
			sequence main(limit f64) {
				stage press {
					limit = 1.0
				}
			}
		`, "invalid assignment: cannot reassign parameter 'limit'"),
		Entry("an assignment to a variable that declares its stage", `
			sequence main() {
				hold := stage {
				}
				stage press {
					hold = 1.0
				}
			}
		`, "invalid assignment: cannot assign to 'hold', a variable of a stage"),
		Entry("a flow into a value parameter", `
			sequence main(limit f64) {
				stage press {
					1.0 -> limit
				}
			}
		`, "invalid assignment: cannot reassign parameter 'limit'"),
		Entry("an assignment to a channel parameter", `
			sequence main(valve chan f64) {
				stage press {
					valve = 1.0
				}
			}
		`, "use '<value> -> valve' to write to 'valve'"),
		Entry("a flow of the wrong type into a channel parameter", `
			sequence main(valve chan f64) {
				stage press {
					start_cmd -> valve
				}
			}
		`, "does not match channel valve value type f64"),
		Entry("an alias of a channel parameter", `
			sequence main(valve chan f64) {
				out := valve
				stage press {
					1.0 -> out
				}
			}
		`, "invalid assignment: a channel parameter cannot have an alias, use 'valve' directly"),
		Entry("two parameters with one name", `
			sequence main(limit f64, limit f64) {
				stage press {
				}
			}
		`, "name limit conflicts with existing input parameter"),
		Entry("a parameter with the name of a top-level variable above it", `
			limit := 1.0
			sequence main(limit f64) {
				stage press {
				}
			}
		`, "name limit conflicts with existing variable"),
		Entry("a parameter with the name of a function", `
			func limit() f64 {
				return 1.0
			}
			sequence main(limit f64) {
				stage press {
				}
			}
		`, "name limit conflicts with existing function"),
		Entry("a parameter with the name of another sequence", `
			sequence main(abort f64) {
				stage press {
				}
			}
			sequence abort() {
				stage safed {
				}
			}
		`, "name abort conflicts with existing sequence"),
		Entry("a variable with the name of a parameter", `
			sequence main(limit f64) {
				limit := 1.0
				stage press {
				}
			}
		`, "name limit conflicts with existing input parameter"),
		Entry("a parameter with the name of a stage in its sequence", `
			sequence main(press f64) {
				stage press {
				}
			}
		`, "name press conflicts with existing stage"),
		Entry("the bare name of its own sequence", `
			sequence main(limit f64) {
				stage press {
					start_cmd => main
				}
			}
		`, "invalid transition target: main needs parentheses"),
		Entry("a member of its own sequence by qualified name", `
			sequence main(limit f64) {
				stage press {
					start_cmd => main.vent
				}
				stage vent {
				}
			}
		`, "main.vent does not exist"),
		Entry("a parameter read by qualified name from outside", `
			sequence main(limit f64) {
				stage press {
				}
			}
			main.limit -> valve_cmd
		`, "main.limit does not exist"),
	)

	It("Should give the sequence type its inputs", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
			sequence main(valve chan f64, limit f64 = 50.0) {
				stage press {
				}
			}
		`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
		body.CollectDeclarations(ctx)
		main := MustSucceed(ctx.Scope.Resolve(bCtx, "main"))
		Expect(main.Type.Inputs).To(Equal(types.Params{
			{Name: "valve", Type: types.Chan(types.F64())},
			{Name: "limit", Type: types.F64(), Value: 50.0},
		}))
	})
})

var _ = Describe("A stage that goes to a parameter and to a step of it", func() {
	const fill = `
		sequence fill() {
			stage open {
				1.0 -> valve_cmd
			}
			stage pump {
				0.0 -> valve_cmd
			}
		}
		fill_a := fill()
		start_cmd => run(fill_a)`
	analyze := func(bCtx SpecContext, stage string) diagnostics.Diagnostics {
		GinkgoHelper()
		ast := MustSucceed(parser.Parse(stage + fill))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
		return *ctx.Diagnostics
	}

	It("Should warn at each line that goes to a step of the parameter", func(
		bCtx SpecContext,
	) {
		reported := analyze(bCtx, `stage run(f sequence) {
			pressure > 10.0 => f
			pressure > 20.0 => f.pump
			pressure > 30.0 => f.open
		}`)
		Expect(reported).To(HaveLen(2))
		for i, part := range []string{"f.pump", "f.open"} {
			d := reported[i]
			Expect(d.Code).To(Equal(codes.StageHandler.Code))
			Expect(d.Message).To(Equal(
				"stage ends at its first go to: '" + part +
					"' cannot run after the stage goes to 'f'",
			))
			Expect(d.Range.Start.Line).To(BeEquivalentTo(2 + i))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(
				"to start a sequence and then go to one of its steps, write both " +
					"lines at the top level, where lines stay active",
			))
		}
	})

	DescribeTable("Should not warn",
		func(bCtx SpecContext, stage string) {
			Expect(analyze(bCtx, stage)).To(BeEmpty())
		},
		Entry("two lines that go to the parameter", `stage run(f sequence) {
			pressure > 10.0 => f
			pressure > 20.0 => f
		}`),
		Entry("two lines that go to steps of the parameter", `stage run(f sequence) {
			pressure > 10.0 => f.open
			pressure > 20.0 => f.pump
		}`),
		Entry("a line that goes to the parameter and a line with next",
			`stage run(f sequence) {
			pressure > 10.0 => f
			pressure > 20.0 => next
		}`),
	)

	It("Should report a line of routing tables only", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`stage run() {
			{a: valve_cmd} -> {b: valve_cmd}
		}
		start_cmd => run()`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
		analyzer.AnalyzeProgram(ctx)
		Expect(*ctx.Diagnostics).To(ContainElement(
			HaveField("Code", codes.RoutingTable.Code),
		))
	})
})

var _ = Describe(
	"A line that goes to a top-level stage or sequence by its name",
	func() {
		const bodies = `
		sequence abort() {
			stage vent {
				0.0 -> valve_cmd
			}
		}
		stage safe() {
			0.0 -> valve_cmd
		}`
		report := func(bCtx SpecContext, source string) diagnostics.Diagnostic {
			GinkgoHelper()
			ast := MustSucceed(parser.Parse(bodies + source))
			ctx := context.NewRoot(bCtx, ast, NewRoot(nil, resolver...))
			analyzer.AnalyzeProgram(ctx)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
			Expect(d.Notes).To(HaveLen(1))
			return d
		}

		DescribeTable("Should say what a call runs and how to go to it, with no fix",
			func(bCtx SpecContext, source, name, note string) {
				d := report(bCtx, source)
				Expect(d.Message).To(Equal(
					"invalid transition target: " + name + " needs parentheses",
				))
				Expect(d.Notes[0].Message).To(Equal(note))
				Expect(d.Fixes).To(BeEmpty())
			},
			Entry(
				"in a stage of a sequence",
				`
		sequence main() {
			stage press {
				pressure > 10.0 => abort
			}
		}
		start_cmd => main()`,
				"abort",
				"'=> abort()' runs abort and this stage keeps running. To end the stage "+
					"and go to abort, declare 'a := abort()' as the last step of the "+
					"sequence and write '=> a'",
			),
			Entry("as a step of a sequence", `
		sequence main() {
			pressure > 10.0 => abort
			1.0 -> valve_cmd
		}
		start_cmd => main()`, "abort",
				"'=> abort()' runs abort as this step, and the sequence goes on when "+
					"abort ends. To go to abort, declare 'a := abort()' as the last step "+
					"of the sequence and write '=> a'"),
			Entry(
				"in a top-level stage",
				`
		stage press() {
			pressure > 10.0 => abort
		}
		start_cmd => press()`,
				"abort",
				"'=> abort()' runs abort and this stage keeps running. To end the stage "+
					"and go to abort, pass a variable of abort to a sequence parameter of "+
					"this stage and go to the parameter",
			),
			Entry(
				"in a stage with no name",
				`
		start_cmd => stage {
			pressure > 10.0 => abort
		}`,
				"abort",
				"'=> abort()' runs abort and this stage keeps running. To end the stage "+
					"and go to abort, declare this stage with a name and a sequence "+
					"parameter, pass a variable of abort to it, and go to the parameter",
			),
			Entry("in a top-level stage, for a stage", `
		stage press() {
			pressure > 10.0 => safe
		}
		start_cmd => press()`, "safe",
				"'=> safe()' runs safe and this stage keeps running. To end the stage "+
					"and go to safe, pass a variable of safe to a stage parameter of this "+
					"stage and go to the parameter"),
		)

		It("Should keep the fix for a line at the top level", func(bCtx SpecContext) {
			d := report(bCtx, "\nstart_cmd => abort")
			Expect(d.Notes[0].Message).To(Equal("use abort()"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add the parentheses"))
		})

		DescribeTable("Should compile each form that the note names",
			func(bCtx SpecContext, source string) {
				analyzeAndExpectSuccess(bCtx, bodies+source)
			},
			Entry("a variable as the last step of the sequence", `
		sequence main() {
			stage press {
				pressure > 10.0 => a
			}
			a := abort()
		}
		start_cmd => main()`),
			Entry("a parameter of the stage", `
		stage press(on_abort sequence) {
			pressure > 10.0 => on_abort
		}
		a := abort()
		start_cmd => press(a)`),
		)
	},
)
