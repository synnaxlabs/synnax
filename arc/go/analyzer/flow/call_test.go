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

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/flow"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calls of a sequence or stage with parameters", func() {
	const declaration = `
		sequence main(limit f64, valve chan f64) {
			stage press {
				1.0 -> valve
				pressure > limit => next
			}
			stage vent {
				0.0 -> valve
			}
		}
	`
	channels := []symbol.Symbol{
		{
			Name: "start",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   1,
		},
		{
			Name: "pressure",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   2,
		},
		{
			Name: "valve_a",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   3,
		},
		{
			Name: "valve_b",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   4,
		},
	}
	analyze := func(bCtx SpecContext, source string) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		ast := MustSucceed(parser.Parse(declaration + source))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, channels...))
		analyzer.AnalyzeProgram(ctx)
		return ctx
	}

	DescribeTable("Valid",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("arguments by position", `start => main(50.0, valve_a)`),
		Entry("a call alone on a line of a stage", `
			stage holder() {
				main(50.0, valve_a)
			}
		`),
		Entry("a call alone on a line of a sequence", `
			sequence outer() {
				main(50.0, valve_a)
			}
		`),
		Entry("arguments by name", `start => main(valve=valve_a, limit=50.0)`),
		Entry("a negative literal", `start => main(-1.0, valve_a)`),
		Entry("two calls with different arguments", `
			start => main(50.0, valve_a)
			start => main(80.0, valve_b)
		`),
		Entry("a member after a call", `start => main(50.0, valve_a).vent`),
		Entry("a variable that declares its sequence", `
			a := sequence {
				stage one {
					1.0 -> valve_a
				}
			}
			start => a
			start => a.one
		`),
		Entry("a variable that declares its stage", `
			a := stage {
				1.0 -> valve_a
			}
			start => a
		`),
		Entry("a top-level constant and a top-level alias", `
			high := 80.0
			out := valve_b
			start => main(high, out)
		`),
		Entry("the parameters of the caller as arguments", `
			sequence outer(top f64, out chan f64) {
				a := main(top, out)
				stage idle {
					start => a
				}
			}
			start => outer(50.0, valve_a)
		`),
		Entry("the parameters of a calling stage as arguments", `
			stage outer(top f64, out chan f64) {
				start => main(top, out)
			}
			start => outer(50.0, valve_a)
		`),
		Entry("a variable of the calling sequence", `
			sequence outer() {
				local := 5.0
				a := main(local, valve_a)
				stage idle {
					start => a
				}
			}
		`),
		Entry("a top-level variable computed at run time", `
			double := 2.0 * 3.0
			start => main(double, valve_a)
		`),
		Entry("an expression over a variable of the calling sequence", `
			sequence outer() {
				local := 5.0
				a := main(local * 2.0, valve_a)
				stage idle {
					start => a
				}
			}
		`),
		Entry("an expression over a parameter of the caller", `
			sequence outer(top f64, out chan f64) {
				a := main(top * 2.0, out)
				stage idle {
					start => a
				}
			}
			start => outer(50.0, valve_a)
		`),
		Entry("a call in a routing table entry", `
			func split() {value f64} (high f64, low f64) {
				high = value
				low = value
			}
			pressure -> split() -> {
				high: true => main(80.0, valve_a),
				low: true => main(20.0, valve_b)
			}
		`),
		Entry("a call that is a step of a sequence", `
			sequence outer() {
				main(50.0, valve_a)
			}
		`),
		Entry("a call that is an item of a stage", `
			stage outer() {
				main(50.0, valve_a)
			}
		`),
		Entry("the name of a sequence as a step of a sequence", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				plain()
			}
		`),
		Entry("the name of a stage as a step of a sequence", `
			stage plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				plain()
			}
		`),
		Entry("the name of a sequence as an item of a stage", `
			sequence plain() {
				1.0 -> valve_a
			}
			stage outer() {
				plain()
			}
		`),
		Entry("the name of a stage as an item of a stage", `
			stage plain() {
				1.0 -> valve_a
			}
			stage outer() {
				plain()
			}
		`),
		Entry("a value parameter as the source of a flow", `
			stage follow(amount f64, out chan f64) {
				amount -> out
			}
			start => follow(1.0, valve_a)
		`),
		Entry("a variable that a call of a sequence declares", `
			a := main(50.0, valve_a)
		`),
		Entry("a variable that a call of a stage declares", `
			stage hold(out chan f64) {
				0.0 -> out
			}
			a := hold(valve_a)
		`),
		Entry("a variable that a call of a sequence by name declares", `
			a := main(valve=valve_a, limit=50.0)
			start => a
		`),
		Entry("a variable that a call by name on many lines declares", `
			a := main(
				valve=valve_a,
				limit=50.0,
			)
			start => a
		`),
		Entry("a variable that a call of a stage by name declares", `
			stage hold(out chan f64) {
				0.0 -> out
			}
			a := hold(out=valve_a)
		`),
		Entry("a call by name in a stage", `
			stage holder() {
				start => main(valve=valve_a, limit=50.0)
			}
		`),
		Entry("a variable that the name of a sequence declares", `
			sequence plain() {
				1.0 -> valve_a
			}
			a := plain()
		`),
		Entry("a variable that the name of a stage declares", `
			stage plain() {
				1.0 -> valve_a
			}
			a := plain()
		`),
		Entry("a flow that starts the copy of a sequence that a variable names", `
			a := main(50.0, valve_a)
			start => a
		`),
		Entry("a flow that starts the copy of a stage that a variable names", `
			stage plain() {
				1.0 -> valve_a
			}
			a := plain()
			start => a
		`),
		Entry("two flows that start the copy of a body that one variable names", `
			a := main(50.0, valve_a)
			start => a
			pressure > 80.0 => a
		`),
		Entry("a variable that names the copy of a second variable", `
			a := main(50.0, valve_a)
			b := a
			start => b
		`),
		Entry("a flow that starts a stage of the copy that a second variable names", `
			a := main(50.0, valve_a)
			b := a
			start => b.vent
		`),
		Entry("a variable that names the copy of a variable of a variable", `
			a := main(50.0, valve_a)
			b := a
			c := b
			start => c.vent
		`),
		Entry("a flow that starts a stage of the copy of a sequence", `
			a := main(50.0, valve_a)
			start => a.vent
		`),
		Entry("a flow that starts a stage two sequences down", `
			sequence outer() {
				sequence phase {
					stage hold {
						stage watch {
							1.0 -> valve_a
						}
					}
				}
			}
			a := outer()
			start => a.phase.hold
		`),
	)

	It("Should report a member of a variable above its declaration", func(
		bCtx SpecContext,
	) {
		ctx := analyze(bCtx, `
			start => a.press
			a := main(50.0, valve_a)
		`)
		Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
		d := (*ctx.Diagnostics)[0]
		Expect(d.Code).To(Equal(codes.ChannelUndefined.Code))
		Expect(d.Message).To(Equal("a.press does not exist"))
	})

	DescribeTable("Should report a use of a variable above its declaration",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.SymbolUndefined.Code))
			Expect(d.Message).To(Equal("undefined symbol: a"))
		},
		Entry("a flow that starts it", `
			start => a
			a := main(50.0, valve_a)
		`),
		Entry("a variable that names its copy", `
			b := a
			a := main(50.0, valve_a)
		`),
		Entry("a variable that declares its sequence", `
			start => a
			a := sequence {
				stage press {
				}
			}
		`),
		Entry("an argument of a call", `
			stage watch(target sequence) {
				start => target
			}
			start => watch(a)
			a := main(50.0, valve_a)
		`),
		Entry("a stage declared above it", `
			stage watch(target sequence) {
				start => target
			}
			stage holder() {
				watch(a)
			}
			a := main(50.0, valve_a)
		`),
	)

	DescribeTable(
		"Should accept a use of a variable of a sequence above its declaration",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(BeEmpty(), ctx.Diagnostics.String())
		},
		Entry("a line that goes to it", `
			sequence holder() {
				stage idle {
					start => a
				}
				a := main(50.0, valve_a)
			}
		`),
		Entry("a line that goes to a stage of it", `
			sequence holder() {
				stage idle {
					start => a.vent
				}
				a := main(50.0, valve_a)
			}
		`),
		Entry("an argument of a call", `
			stage watch(target sequence) {
				start => target
			}
			sequence holder() {
				watch(a)
				a := main(50.0, valve_a)
			}
		`),
		Entry("an argument of a variable above it", `
			stage watch(target sequence) {
				start => target
			}
			sequence holder() {
				w := watch(a)
				a := main(50.0, valve_a)
			}
		`),
		Entry("a variable that declares its stage", `
			sequence holder() {
				stage idle {
					start => a
				}
				a := stage {
				}
			}
		`),
	)

	DescribeTable("Should report a call of a member of a variable one time",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, `
				sequence outer() {
					sequence phase {
						stage hold {
							1.0 -> valve_a
						}
					}
				}
				a := outer()
			`+source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.NotCallable.Code))
			Expect(d.Message).To(Equal(
				"not callable: 'a' names a variable of a sequence and takes no " +
					"arguments",
			))
		},
		Entry("a step", "start => a.phase(1.0)"),
		Entry("a step with no arguments", "start => a.phase()"),
		Entry("a step of a step", "start => a.phase.hold(1.0)"),
		Entry("a member that does not exist", "start => a.nope(1.0)"),
	)

	DescribeTable("Should report a member inside a stage with the name to use",
		func(bCtx SpecContext, line, member, stage, use string) {
			ctx := analyze(bCtx, `
				stage monitor() {
					stage watch {
						1.0 -> valve_a
					}
				}
				sequence outer() {
					stage hold {
						sequence inner {
							sequence deep {
								stage low {
									0.0 -> valve_a
								}
							}
						}
					}
					sequence phase {
						stage soak {
							stage watch {
								1.0 -> valve_b
							}
						}
					}
				}
				m := monitor()
				a := outer()
				b := a
			`+line)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.PartialStart.Code))
			Expect(d.Message).To(Equal(
				"partial start of a stage: '" + member + "' is inside the stage '" +
					stage + "'",
			))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(
				"sequence steps can be reached at any depth, but a stage must start " +
					"as a whole. Use " + use,
			))
		},
		Entry("a member of the copy of a stage",
			"start => m.watch", "m.watch", "monitor", "m"),
		Entry("a member of a stage of a sequence",
			"start => a.hold.inner", "a.hold.inner", "hold", "a.hold"),
		Entry(
			"a member of a stage two sequences down",
			"start => a.phase.soak.watch",
			"a.phase.soak.watch",
			"soak",
			"a.phase.soak",
		),
		Entry("a name that goes three bodies into a stage",
			"start => a.hold.inner.deep.low", "a.hold.inner", "hold", "a.hold"),
		Entry("a member through a second variable",
			"start => b.hold.inner", "b.hold.inner", "hold", "b.hold"),
		Entry("a member after the call of a stage",
			"start => monitor().watch", "monitor().watch", "monitor", "monitor()"),
		Entry(
			"a member of a stage after a call",
			"start => outer().hold.inner",
			"outer().hold.inner",
			"hold",
			"outer().hold",
		),
	)

	DescribeTable("Should report a wrong member after a call",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, `
				func double(x f64) f64 {
					return x * 2.0
				}
			`+source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
			Expect(d.Message).To(Equal("invalid transition target: " + message))
		},
		Entry("a member that the sequence does not have",
			"start => main(50.0, valve_a).nope",
			"sequence 'main' has no stage or sequence 'nope'"),
		Entry("a member of a member that the sequence does not have",
			"start => main(50.0, valve_a).press.nope",
			"sequence 'main' has no stage or sequence 'press.nope'"),
		Entry("a member after the call of a function",
			"pressure -> double(pressure).value -> valve_a",
			"'double' is a function, so no member can follow its call"),
	)

	DescribeTable("Should report a variable that declares a wrong stage or sequence",
		func(bCtx SpecContext, source string, code any, message string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(code))
			Expect(d.Message).To(Equal(message))
		},
		Entry("a name on the sequence", `
			a := sequence run {
				stage one {
					1.0 -> valve_a
				}
			}
		`, codes.NamedFlowBody.Code, "a stage or sequence cannot have a name here"),
		Entry("parentheses on the sequence", `
			a := sequence() {
				stage one {
					1.0 -> valve_a
				}
			}
		`, codes.BodyDeclaration.Code,
			"invalid stage or sequence declaration: a sequence with a parameter list "+
				"needs a name"),
		Entry("parentheses on a stage in a sequence", `
			sequence holder() {
				a := stage() {
					1.0 -> valve_a
				}
			}
		`, codes.BodyDeclaration.Code,
			"invalid stage or sequence declaration: sequence members cannot declare "+
				"parameters"),
		Entry("a declaration in a function", `
			func f() f64 {
				a := stage {
					1.0 -> valve_a
				}
				return 1.0
			}
		`, codes.BodyDeclaration.Code,
			"invalid stage or sequence declaration: a function cannot declare a "+
				"stage or sequence"),
	)

	DescribeTable("Should check a member after a call in a routing table entry",
		func(bCtx SpecContext, entry string, code any, message string) {
			ctx := analyze(bCtx, `
				func double(x f64) f64 {
					return x * 2.0
				}
				func pick() {value f64} (yes bool, no bool) {
					yes = value > 1.0
					no = value < 1.0
				}
				stage monitor() {
					stage watch {
						1.0 -> valve_a
					}
				}
				pressure -> pick() -> {
					yes: `+entry+`,
					no: main(20.0, valve_b)
				}
			`)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(code))
			Expect(d.Message).To(Equal(message))
		},
		Entry(
			"a member that the sequence does not have",
			"main(80.0, valve_a).nope",
			codes.TransitionTarget.Code,
			"invalid transition target: sequence 'main' has no stage or sequence 'nope'",
		),
		Entry(
			"a member inside a stage",
			"monitor().watch",
			codes.PartialStart.Code,
			"partial start of a stage: 'monitor().watch' is inside the stage 'monitor'",
		),
		Entry("a member after a call of a function",
			"double(1.0).value",
			codes.TransitionTarget.Code,
			"invalid transition target: 'double' is a function, so no member can "+
				"follow its call"),
	)

	DescribeTable("Should report one error for a wrong use of a variable of a copy",
		func(bCtx SpecContext, source string, code any, message string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(code))
			Expect(d.Message).To(Equal(message))
		},
		Entry("a call in an assignment to the variable", `
			sequence holder() {
				a := main(50.0, valve_a)
				stage again {
					a = main(60.0, valve_b)
				}
			}`,
			codes.AssignmentTarget.Code,
			"invalid assignment: cannot assign to 'a', a variable of a sequence"),
		Entry("a name in an assignment to the variable", `
			sequence holder() {
				a := main(50.0, valve_a)
				b := main(60.0, valve_b)
				stage again {
					a = b
				}
			}`,
			codes.AssignmentTarget.Code,
			"invalid assignment: cannot assign to 'a', a variable of a sequence"),
		Entry("a call of the variable in a declaration at the top level", `
			a := main(50.0, valve_a)
			b := a()
			start => b
			start => b`,
			codes.NotCallable.Code,
			"not callable: 'a' names a variable of a sequence and takes no arguments"),
		Entry("a call of the variable in a declaration in a sequence", `
			sequence holder() {
				b := a()
				a := main(50.0, valve_a)
			}`,
			codes.NotCallable.Code,
			"not callable: 'a' names a variable of a sequence and takes no arguments"),
	)

	DescribeTable(
		"Invalid",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring(message))
		},
		Entry(
			"the bare name",
			`start => main`,
			"invalid transition target: main needs parentheses",
		),
		Entry("a call of a sibling stage with no trigger", `
			sequence outer() {
				stage idle {
				}
				idle()
			}
		`, "invalid transition target: idle is not a top-level stage or sequence"),
		Entry("a value parameter as the sink of a flow", `
			stage follow(amount f64) {
				1.0 -> amount
			}
			start => follow(1.0)
		`, "cannot reassign parameter 'amount'"),
		Entry("a channel alias of the calling sequence for a channel parameter", `
			sequence outer() {
				out := valve_a
				a := main(50.0, out)
				stage idle {
					start => a
				}
			}
		`, "not a constant: argument for parameter 'valve' of sequence 'main' is not fixed at compile time"),
		Entry(
			"an expression for a channel parameter",
			`start => main(50.0, pressure * 2.0)`,
			"channel expected: argument for parameter 'valve' of sequence 'main' must be a channel",
		),
		Entry(
			"a channel for a value parameter",
			`start => main(pressure, valve_a)`,
			"invalid argument value: argument for parameter 'limit' of sequence 'main' cannot be a channel",
		),
		Entry("a channel alias for a value parameter", `
			out := valve_b
			start => main(out, valve_a)
		`, "invalid argument value: argument for parameter 'limit' of sequence 'main' cannot be a channel"),
		Entry(
			"a value for a channel parameter",
			`start => main(50.0, 1.0)`,
			"channel expected: argument for parameter 'valve' of sequence 'main' must be a channel",
		),
		Entry("a missing argument", `start => main(50.0)`,
			"missing required argument: parameter 'valve' of sequence 'main'"),
		Entry("a call alone on a line of a variable that names a copy of a sequence", `
			a := main(50.0, valve_a)
			stage holder() {
				a(60.0, valve_a)
			}`,
			"not callable: 'a' names a variable of a sequence and takes no arguments"),
		Entry("a call in a flow of a variable that names a copy of a sequence", `
			a := main(50.0, valve_a)
			start => a(60.0, valve_a)`,
			"not callable: 'a' names a variable of a sequence and takes no arguments"),
		Entry("a call of a variable that names a copy of a stage", `
			stage plain() {
				1.0 -> valve_a
			}
			a := plain()
			start => a()`,
			"not callable: 'a' names a variable of a stage and takes no arguments"),
		Entry("a member that does not exist alone on a line", `
			a := main(50.0, valve_a)
			stage holder() {
				a.nope
			}`,
			"a.nope does not exist"),
		Entry("a missing argument in a declaration", `a := main(50.0)`,
			"missing required argument: parameter 'valve' of sequence 'main'"),
		Entry(
			"a value for a channel parameter in a declaration",
			`a := main(50.0, 1.0)`,
			"channel expected: argument for parameter 'valve' of sequence 'main' must be a channel",
		),
		Entry("a missing argument by name in a declaration", `a := main(limit=50.0)`,
			"missing required argument: parameter 'valve' of sequence 'main'"),
		Entry(
			"an unknown parameter name in a declaration",
			`a := main(gain=50.0, valve=valve_a)`,
			"unknown parameter: 'gain' for sequence 'main'",
		),
		Entry(
			"a parameter bound two times in a declaration",
			`a := main(limit=1.0, limit=2.0)`,
			"duplicate argument: parameter 'limit' of sequence 'main'",
		),
		Entry("an extra argument", `start => main(50.0, valve_a, valve_b)`,
			"too many arguments: sequence 'main' takes at most 2"),
		Entry("an unknown parameter name", `start => main(gain=50.0, valve=valve_a)`,
			"unknown parameter: 'gain' for sequence 'main'"),
		Entry("a parameter bound two times", `start => main(limit=1.0, limit=2.0)`,
			"duplicate argument: parameter 'limit' of sequence 'main'"),
		Entry("a value of the wrong type", `start => main("high", valve_a)`,
			"type mismatch: expected f64, got str in argument 'limit' of 'main'"),
		Entry("a channel of the wrong type", `start => main(50.0, start)`,
			"type mismatch: expected f64, got bool in argument 'valve' of 'main'"),
		Entry("a missing argument of a stage", `
			stage hold(out chan f64) {
				0.0 -> out
			}
			start => hold()
		`, "missing required argument: parameter 'out' of stage 'hold'"),
		Entry("no parentheses on a sequence with no parameters", `
			sequence plain() {
				stage idle {
				}
			}
			start => plain
		`, "invalid transition target: plain needs parentheses"),
		Entry("no parentheses on a stage with no parameters", `
			stage plain() {
			}
			start => plain
		`, "invalid transition target: plain needs parentheses"),
		Entry("an argument for a sequence with no parameters", `
			sequence plain() {
				stage idle {
				}
			}
			start => plain(50.0)
		`, "too many arguments: sequence 'plain' takes at most 0"),
		Entry("an argument for a stage with no parameters", `
			stage plain() {
			}
			start => plain(50.0)
		`, "too many arguments: stage 'plain' takes at most 0"),
		Entry("parentheses on a stage of the calling sequence", `
			sequence outer() {
				stage first {
					start => second()
				}
				stage second {
				}
			}
		`, "invalid transition target: second is not a top-level stage or sequence"),
		Entry("no parentheses on a sequence in a routing table entry", `
			func split() {value f64} (high f64, low f64) {
				high = value
				low = value
			}
			sequence plain() {
				stage idle {
				}
			}
			pressure -> split() -> {
				high: true => plain,
				low: true => main(20.0, valve_b)
			}
		`, "invalid transition target: plain needs parentheses"),
		Entry("no parentheses on a stage in a routing table entry", `
			func split() {value f64} (high f64, low f64) {
				high = value
				low = value
			}
			stage plain() {
			}
			pressure -> split() -> {
				high: true => plain,
				low: true => main(20.0, valve_b)
			}
		`, "invalid transition target: plain needs parentheses"),
		Entry("the name of a sequence with parameters as a step", `
			sequence outer() {
				main
			}
		`, "invalid transition target: main needs parentheses"),
		Entry("a missing argument in a call that is a step", `
			sequence outer() {
				main(50.0)
			}
		`, "missing required argument: parameter 'valve' of sequence 'main'"),
		Entry("the name of a sequence with no parameters as a step", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				plain
			}
		`, "invalid transition target: plain needs parentheses"),
	)

	It("Should take a module constant as a value argument", func(bCtx SpecContext) {
		symbols := stl.NewSymbols()
		for i := range channels {
			symbols = append(symbols, &channels[i])
		}
		ast := MustSucceed(parser.Parse(
			"import math\n" + declaration + "start => main(-math.inf, valve_a)",
		))
		ctx := context.NewRoot(bCtx, ast, symbol.NewRoot(nil, symbols))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
	})

	It("Should say how to start a sequence named with no arguments", func(
		bCtx SpecContext,
	) {
		ctx := analyze(bCtx, `start => main`)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes[0].Message).
			To(Equal("use main()"))
	})

	DescribeTable("Should say how to start one named with no parentheses",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Notes[0].Message).To(Equal("use plain()"))
			Expect((*ctx.Diagnostics)[0].Fixes).To(HaveLen(1))
			Expect(
				(*ctx.Diagnostics)[0].Fixes[0].Title,
			).To(Equal("Add the parentheses"))
			Expect((*ctx.Diagnostics)[0].Fixes[0].Edits).To(HaveLen(1))
			Expect((*ctx.Diagnostics)[0].Fixes[0].Edits[0].NewText).To(Equal("()"))
		},
		Entry("a sequence", `
			sequence plain() {
				stage idle {
				}
			}
			start => plain
		`),
		Entry("a stage", `
			stage plain() {
			}
			start => plain
		`),
	)

	It("Should say how to go to a step called with parentheses", func(
		bCtx SpecContext,
	) {
		ctx := analyze(bCtx, `
			sequence outer() {
				stage first {
					start => second()
				}
				stage second {
				}
			}
		`)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes[0].Message).
			To(Equal("use second with no parentheses"))
	})

	DescribeTable("Should start one with no parameters by a call",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		},
		Entry("a sequence", `
			sequence plain() {
				stage idle {
				}
			}
			start => plain()
		`),
		Entry("a stage", `
			stage plain() {
			}
			start => plain()
		`),
		Entry("a sequence in a routing table entry", `
			func split() {value f64} (high f64, low f64) {
				high = value
				low = value
			}
			sequence plain() {
				stage idle {
				}
			}
			pressure -> split() -> {
				high: true => plain(),
				low: true => main(20.0, valve_b)
			}
		`),
		Entry("a sequence that is a step", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				plain()
			}
		`),
	)

	DescribeTable("Should report only the default for a call of one with a bad default",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(Equal(message))
		},
		Entry("a sequence called with no argument", `
			sequence other(gain f64 = "a") {
				stage idle {
				}
			}
			start => other()
		`, "type mismatch: cannot assign string to f64 "+
			"(invalid default value for input parameter gain)"),
		Entry("a stage called with no argument", `
			stage other(gain f64 = "a") {
			}
			start => other()
		`, "type mismatch: cannot assign string to f64 "+
			"(invalid default value for input parameter gain)"),
		Entry("a sequence called with an argument", `
			sequence other(gain f64 = "a") {
				stage idle {
				}
			}
			start => other(2.0)
		`, "type mismatch: cannot assign string to f64 "+
			"(invalid default value for input parameter gain)"),
		Entry("a default that is out of range", `
			sequence other(count u8 = 300) {
				stage idle {
				}
			}
			start => other()
		`, "constant overflow: value 300 out of range for u8 (must be in [0, 255]) "+
			"(invalid default value for input parameter count)"),
	)

	DescribeTable("Should report only the order for a call of one with a bad order",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(Equal("invalid parameter order: " +
				"required input parameter out cannot follow optional input parameters"))
		},
		Entry("a sequence called with each argument", `
			sequence other(gain f64 = 1.0, out chan f64) {
				stage idle {
				}
			}
			start => other(2.0, valve_a)
		`),
		Entry("a stage called with each argument", `
			stage other(gain f64 = 1.0, out chan f64) {
			}
			start => other(2.0, valve_a)
		`),
	)

	It("Should list the channel arguments that are fixed at compile time", func(
		bCtx SpecContext,
	) {
		ctx := analyze(bCtx, `
			sequence outer() {
				out := valve_a
				a := main(50.0, out)
				stage idle {
					start => a
				}
			}
		`)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes[0].Message).To(Equal(
			"use a channel, a top-level alias, or a channel parameter",
		))
	})

	It("Should show the signature in a call error", func(bCtx SpecContext) {
		ctx := analyze(bCtx, `start => main(50.0)`)
		Expect(*ctx.Diagnostics).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes).To(HaveLen(1))
		Expect((*ctx.Diagnostics)[0].Notes[0].Message).
			To(Equal("signature: main(limit f64, valve chan f64)"))
	})
})

var _ = Describe("A stage or sequence as a parameter", func() {
	const declarations = `
		stage watch(target stage) {
			pressure > 500.0 => target
		}
		stage monitor(run sequence) {
			skip => run
		}
		sequence hotfire() {
			stage s1 {
				watch(s2)
			}
			stage s2 {
				0.0 -> valve
			}
		}
		sequence fill(limit f64) {
			stage open {
				pressure > limit => next
			}
			stage close {
				0.0 -> valve
			}
		}
		x := hotfire()
	`
	channels := []symbol.Symbol{
		{
			Name: "start",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   1,
		},
		{Name: "skip", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 2},
		{
			Name: "pressure",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   3,
		},
		{Name: "valve", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 4},
		{Name: "q.s1", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 5},
	}
	analyze := func(
		bCtx SpecContext,
		source string,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		ast := MustSucceed(parser.Parse(declarations + source))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, channels...))
		analyzer.AnalyzeProgram(ctx)
		return ctx
	}

	DescribeTable("Valid",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
		},
		Entry("a step of the sequence that holds the call", ``),
		Entry("a named argument", `
			sequence main() {
				stage press {
					watch(target=vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a step that is a sequence, for a sequence parameter", `
			sequence main() {
				stage press {
					monitor(vent)
				}
				sequence vent {
					stage open {
						0.0 -> valve
					}
				}
			}
		`),
		Entry("a parameter of the stage that holds the call", `
			stage outer(t stage) {
				watch(t)
			}
			sequence main() {
				stage press {
					outer(vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a variable that names a copy of a sequence", `start => monitor(x)`),
		Entry("a member of a variable", `start => watch(x.s2)`),
		Entry("a variable that names a copy of a sequence with parameters", `
			f := fill(10.0)
			start => monitor(f)
		`),
		Entry("the declaration of a variable", `
			a := monitor(x)
			start => a
		`),
		Entry("a member of the parameter after an arrow", `
			stage jump(hf sequence) {
				skip => hf.s1
			}
			start => jump(x)
		`),
		Entry("a member of a parameter as an argument", `
			stage outer(r sequence) {
				watch(r.s2)
			}
			start => outer(x)
		`),
		Entry("a call of a top-level sequence", `start => monitor(hotfire())`),
		Entry(
			"a call of a top-level sequence with arguments",
			`start => monitor(fill(10.0))`,
		),
		Entry("a call of a top-level stage, in a call in a stage", `
			stage vent() {
				0.0 -> valve
			}
			sequence main() {
				stage press {
					watch(vent())
				}
			}
		`),
		Entry("a call of a top-level sequence in the declaration of a variable", `
			a := monitor(hotfire())
			start => a
		`),
		Entry("a second name for the parameter after an arrow", `
			stage again(r sequence) {
				a := r
				skip => a
			}
			start => again(x)
		`),
		Entry("a member of a second name for the parameter after an arrow", `
			stage jump(hf sequence) {
				a := hf
				skip => a.s1
			}
			start => jump(x)
		`),
		Entry("a second name for the parameter as an argument", `
			stage outer(r sequence) {
				a := r
				monitor(a)
			}
			start => outer(x)
		`),
	)

	DescribeTable(
		"Should report the name of a top-level body as an argument with a fix",
		func(bCtx SpecContext, source, name string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
			Expect(d.Message).To(Equal(
				"invalid transition target: " + name + " needs parentheses",
			))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal("use " + name + "()"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add the parentheses"))
		},
		Entry("a sequence", `start => monitor(hotfire)`, "hotfire"),
		Entry("a sequence with parameters", `start => monitor(fill)`, "fill"),
		Entry("a sequence for a stage parameter", `start => watch(hotfire)`, "hotfire"),
		Entry("a stage in a call in a stage", `
			stage vent() {
				0.0 -> valve
			}
			sequence main() {
				stage press {
					watch(vent)
				}
			}
		`, "vent"),
		Entry("a sequence in the declaration of a variable", `
			a := monitor(hotfire)
			start => a
		`, "hotfire"),
	)

	DescribeTable("Invalid",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(Equal(message))
		},
		Entry(
			"a call of a sequence with no parameters, for a stage parameter",
			`start => watch(hotfire())`,
			"invalid argument value: argument for parameter 'target' of stage 'watch' "+
				"must be a stage",
		),
		Entry("a stage for a sequence parameter", `
			sequence main() {
				stage press {
					monitor(vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`, "invalid argument value: argument for parameter 'run' of stage 'monitor' "+
			"must be a sequence"),
		Entry("a sequence parameter for a stage parameter", `
			stage outer(r sequence) {
				watch(r)
			}
		`, "invalid argument value: argument for parameter 'target' of stage 'watch' "+
			"must be a stage"),
		Entry("a member inside a stage of a variable", `
			sequence deep() {
				stage hold {
					1.0 -> valve
					stage inner {
						0.0 -> valve
					}
				}
			}
			d := deep()
			start => watch(d.hold.inner)
		`, "partial start of a stage: 'd.hold.inner' is inside the stage 'hold'"),
		Entry(
			"a value for a stage parameter",
			`start => watch(1.0)`,
			"invalid argument value: argument for parameter 'target' of stage 'watch' "+
				"must be a stage",
		),
		Entry(
			"a channel for a sequence parameter",
			`start => monitor(valve)`,
			"invalid argument value: argument for parameter 'run' of stage 'monitor' "+
				"must be a sequence",
		),
		Entry(
			"a name that does not exist",
			`start => watch(nope)`,
			"undefined symbol: nope",
		),
		Entry(
			"no argument",
			`start => watch()`,
			"missing required argument: parameter 'target' of stage 'watch'",
		),
		Entry("the parameter as the source of a flow", `
			stage bad(t stage) {
				t => next
			}
		`, "channel expected: t is not a channel"),
		Entry(
			"a variable that names a copy of a sequence, for a stage parameter",
			`start => watch(x)`,
			"invalid argument value: argument for parameter 'target' of stage 'watch' "+
				"must be a stage",
		),
		Entry(
			"a call of a sequence, for a stage parameter",
			`start => watch(fill(10.0))`,
			"invalid argument value: argument for parameter 'target' of stage 'watch' "+
				"must be a stage",
		),
		Entry(
			"a call of a top-level sequence with a missing argument",
			`start => monitor(fill())`,
			"missing required argument: parameter 'limit' of sequence 'fill'",
		),
		Entry("a call of a sequence from the same sequence, as an argument", `
			sequence loop() {
				monitor(loop())
			}
		`, "circular function call: sequence 'loop' cannot hold a copy of itself"),
		Entry("a second name for a member of the parameter", `
			stage bad(r sequence) {
				a := r.s1
			}
		`, "invalid assignment: 'a' cannot name the member 'r.s1'"),
		Entry("a call of a second name for the parameter", `
			stage bad(r sequence) {
				a := r
				start => a()
			}
		`, "not callable: 'a' names a parameter of a sequence and takes no arguments"),
		Entry("a second declaration of a second name for the parameter", `
			stage bad(r sequence) {
				a := r
				a := r
			}
		`, "name conflict: name a conflicts with existing variable at line 27, col 4"),
		Entry("a call of the parameter", `
			stage bad(r sequence) {
				start => r(1.0)
			}
		`, "not callable: 'r' names a parameter of a sequence and takes no arguments"),
		Entry("a call of the parameter alone on a line", `
			stage bad(r stage) {
				r(1.0)
			}
		`, "not callable: 'r' names a parameter of a stage and takes no arguments"),
		Entry("a channel at the path of a member of the parameter", `
			stage bad(q sequence) {
				start => q.s1
			}
		`, "member and channel share a name: q.s1 (parameter q)"),
	)

	Describe("With no type", func() {
		const note = " that has these members, and a type checks them here"

		DescribeTable("Should warn one time at the parameter",
			func(bCtx SpecContext, source, message, kind, at string) {
				ctx := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.UntypedParam.Code))
				Expect(d.Message).To(Equal("parameter with no type: " + message))
				Expect(d.Notes).To(HaveExactElements(
					HaveField("Message", "each call must pass a "+kind+note),
				))
				line := strings.Split(declarations+source, "\n")[d.Range.Start.Line]
				Expect(line[d.Range.Start.Character:]).To(HavePrefix(at))
			},
			Entry("for each member after an arrow, one time each", `
				stage jump(hf sequence) {
					skip => hf.s1
					start => hf.s9
					pressure > 500.0 => hf.s1
				}
			`, "'hf' has no type, and 'jump' goes to 'hf.s1', 'hf.s9'",
				"sequence", "hf sequence)"),
			Entry("for a member as an argument", `
				stage outer(r sequence) {
					watch(r.s2)
				}
			`, "'r' has no type, and 'outer' passes 'r.s2'", "sequence", "r sequence)"),
			Entry("for a member after an arrow and a member as an argument", `
				stage outer(r sequence) {
					watch(r.s2)
					skip => r.s1
				}
			`, "'r' has no type, and 'outer' goes to 'r.s1' and passes 'r.s2'",
				"sequence", "r sequence)"),
			Entry("for a member of a member", `
				stage deep(v sequence) {
					skip => v.s3.close
				}
			`, "'v' has no type, and 'deep' goes to 'v.s3.close'",
				"sequence", "v sequence)"),
			Entry("for a stage parameter", `
				stage top(t stage) {
					skip => t.inner
				}
			`, "'t' has no type, and 'top' goes to 't.inner'", "stage", "t stage)"),
			Entry("with no call of the stage", `
				stage jump(hf sequence) {
					skip => hf.nope
				}
			`, "'hf' has no type, and 'jump' goes to 'hf.nope'",
				"sequence", "hf sequence)"),
		)

		It("Should warn for each parameter", func(bCtx SpecContext) {
			ctx := analyze(bCtx, `
				stage both(a sequence, b sequence) {
					skip => a.s1
					start => b.s2
				}
			`)
			Expect(*ctx.Diagnostics).To(HaveExactElements(
				HaveField("Message", ContainSubstring("'both' goes to 'a.s1'")),
				HaveField("Message", ContainSubstring("'both' goes to 'b.s2'")),
			), ctx.Diagnostics.String())
		})

		DescribeTable("Should give no warning",
			func(bCtx SpecContext, source string) {
				ctx := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(BeEmpty(), ctx.Diagnostics.String())
			},
			Entry("for the parameter after an arrow", `
				stage jump(hf sequence) {
					skip => hf
				}
			`),
			Entry("for the parameter as an argument", `
				stage outer(r sequence) {
					monitor(r)
				}
			`),
			Entry("for a member of a parameter that has a name", `
				stage jump(hf sequence hotfire) {
					skip => hf.s1
				}
			`),
			Entry("for a member of a parameter that has a list of members", `
				stage jump(hf sequence { stage s1 }) {
					skip => hf.s1
				}
			`),
		)

		It("Should give no warning for a type that has an error", func(
			bCtx SpecContext,
		) {
			ctx := analyze(bCtx, `
				stage jump(hf sequence nope) {
					skip => hf.s1
				}
			`)
			Expect(*ctx.Diagnostics).To(HaveExactElements(
				HaveField("Code", codes.SymbolUndefined.Code),
			), ctx.Diagnostics.String())
		})
	})

	Describe("With a name as its type", func() {
		const typed = `
			sequence purge() {
				stage s1 {
					0.0 -> valve
				}
			}
			stage safe() {
				0.0 -> valve
			}
			stage only(run sequence hotfire) {
				skip => run
			}
			stage guard(target stage safe) {
				skip => target
			}
			p := purge()
			s := safe()
		`

		DescribeTable("Valid",
			func(bCtx SpecContext, source string) {
				ctx := analyze(bCtx, typed+source)
				Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			},
			Entry("a variable that names a copy of the sequence", `skip => only(x)`),
			Entry("a second name of that variable", `
				y := x
				skip => only(y)
			`),
			Entry("a variable that names a copy of the stage", `skip => guard(s)`),
			Entry("a name that is declared below the parameter", `
				stage first(run sequence later) {
					skip => run.open
				}
				sequence later() {
					stage open {
						0.0 -> valve
					}
				}
				l := later()
				skip => first(l)
			`),
			Entry("a sequence with parameters as the name", `
				stage top(f sequence fill) {
					skip => f.close
				}
				v := fill(10.0)
				skip => top(v)
			`),
			Entry("a member that the sequence has, after an arrow", `
				stage jump(hf sequence hotfire) {
					skip => hf.s1
				}
				skip => jump(x)
			`),
			Entry("a member that the sequence has, as an argument", `
				stage outer(hf sequence hotfire) {
					watch(hf.s2)
				}
				skip => outer(x)
			`),
			Entry("a parameter of the caller with the same name as its type", `
				stage outer(r sequence hotfire) {
					only(r)
				}
				skip => outer(x)
			`),
			Entry("a parameter of the caller with no type", `
				stage outer(r sequence) {
					only(r)
				}
				skip => outer(x)
			`),
		)

		DescribeTable("Should report an argument that is no copy of the name",
			func(bCtx SpecContext, source, message, note string) {
				ctx := analyze(bCtx, typed+source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.FuncArgValue.Code))
				Expect(d.Message).To(Equal("invalid argument value: " + message))
				Expect(d.Notes).To(HaveExactElements(HaveField("Message", note)))
			},
			Entry(
				"a variable that names a copy of a different sequence",
				`skip => only(p)`,
				"argument for parameter 'run' of stage 'only' must be a 'hotfire' "+
					"sequence",
				"'p' is a 'purge' sequence",
			),
			Entry("a second name of that variable", `
				p2 := p
				skip => only(p2)
			`, "argument for parameter 'run' of stage 'only' must be a 'hotfire' "+
				"sequence", "'p2' is a 'purge' sequence"),
			Entry("a step of the sequence that holds the call", `
				sequence main() {
					stage press {
						guard(vent)
					}
					stage vent {
						0.0 -> valve
					}
				}
			`, "argument for parameter 'target' of stage 'guard' must be a 'safe' "+
				"stage", "'vent' is no copy of a top-level stage or sequence"),
			Entry("a parameter of the caller with a different name as its type", `
				stage outer(r sequence purge) {
					only(r)
				}
			`, "argument for parameter 'run' of stage 'only' must be a 'hotfire' "+
				"sequence", "'r' is a 'purge' sequence"),
			Entry("a member of a parameter of the caller", `
				sequence nest() {
					sequence inner {
						stage s1 {
							0.0 -> valve
						}
					}
				}
				stage outer(n sequence nest) {
					only(n.inner)
				}
			`, "argument for parameter 'run' of stage 'only' must be a 'hotfire' "+
				"sequence", "'n.inner' is no copy of a top-level stage or sequence"),
			Entry("a member of a variable", `
				sequence nest() {
					sequence inner {
						stage s1 {
							0.0 -> valve
						}
					}
				}
				n := nest()
				skip => only(n.inner)
			`, "argument for parameter 'run' of stage 'only' must be a 'hotfire' "+
				"sequence", "'n.inner' is no copy of a top-level stage or sequence"),
		)

		DescribeTable("Should report a member that the name does not have, at its line",
			func(bCtx SpecContext, source, message, at string) {
				full := declarations + typed + source
				ctx := analyze(bCtx, typed+source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Message).To(Equal(message))
				line := strings.Split(full, "\n")[d.Range.Start.Line]
				Expect(line[d.Range.Start.Character:]).To(HavePrefix(at))
			},
			Entry("after an arrow", `
				stage jump(hf sequence hotfire) {
					skip => hf.s9
				}
			`, "member 's9' of sequence 'hotfire' does not exist", "hf.s9"),
			Entry("as an argument", `
				stage outer(hf sequence hotfire) {
					watch(hf.s9)
				}
			`, "member 's9' of sequence 'hotfire' does not exist", "hf.s9"),
			Entry("a member inside a stage of the name", `
				sequence deep() {
					stage hold {
						1.0 -> valve
						stage inner {
							0.0 -> valve
						}
					}
				}
				stage jump(d sequence deep) {
					skip => d.hold.inner
				}
			`, "partial start of a stage: 'd.hold.inner' is inside the stage 'hold'",
				"d.hold.inner"),
		)

		DescribeTable("Should report a name that is no stage or sequence of that kind",
			func(bCtx SpecContext, source, message, at string) {
				full := declarations + typed + source
				ctx := analyze(bCtx, typed+source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Message).To(Equal(message))
				line := strings.Split(full, "\n")[d.Range.Start.Line]
				Expect(line[d.Range.Start.Character:]).To(HavePrefix(at))
			},
			Entry("a name that is not declared", `
				stage bad(run sequence nope) {
					skip => run
				}
			`, "undefined symbol: nope", "nope)"),
			Entry("a stage after the word sequence", `
				stage bad(run sequence safe) {
					skip => run
				}
			`, "invalid stage or sequence declaration: 'safe' is not a sequence",
				"safe)"),
			Entry("a sequence after the word stage", `
				stage bad(target stage hotfire) {
					skip => target
				}
			`, "invalid stage or sequence declaration: 'hotfire' is not a stage",
				"hotfire)"),
			Entry("a channel", `
				stage bad(run sequence valve) {
					skip => run
				}
			`, "invalid stage or sequence declaration: 'valve' is not a sequence",
				"valve)"),
			Entry("a variable that names a copy", `
				stage bad(run sequence x) {
					skip => run
				}
			`, "invalid stage or sequence declaration: 'x' is not a sequence", "x)"),
			Entry("a member of a sequence", `
				stage bad(target stage hotfire.s1) {
					skip => target
				}
			`, "undefined symbol: hotfire.s1", "hotfire.s1)"),
		)
	})

	Describe("With a list of members as its type", func() {
		const listed = `
			sequence purge() {
				stage s1 {
					0.0 -> valve
				}
			}
			sequence nest() {
				stage s1 {
					0.0 -> valve
				}
				sequence s3 {
					stage close {
						0.0 -> valve
					}
				}
			}
			stage vent_down(v sequence { stage s1, sequence s3 { stage close } }) {
				skip => v.s1
				start => v.s3.close
			}
			stage first(v sequence { stage s1 }) {
				skip => v.s1
			}
			stage named(run sequence hotfire) {
				skip => run
			}
			p := purge()
			n := nest()
		`

		DescribeTable("Valid",
			func(bCtx SpecContext, source string) {
				ctx := analyze(bCtx, listed+source)
				Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			},
			Entry("a sequence that has each member", `skip => vent_down(n)`),
			Entry("a sequence that has more members", `skip => first(n)`),
			Entry("a different sequence that has each member", `skip => first(x)`),
			Entry("members with no comma between them", `
				stage loose(v sequence { stage s1 stage s2 }) {
					skip => v.s2
				}
				skip => loose(x)
			`),
			Entry("a parameter of the caller with a name that has each member", `
				stage outer(r sequence nest) {
					vent_down(r)
				}
				skip => outer(n)
			`),
			Entry("a parameter of the caller with a list that has each member", `
				stage outer(r sequence { stage s1, stage s2 }) {
					first(r)
				}
				skip => outer(x)
			`),
			Entry("a parameter of the caller with no type", `
				stage outer(r sequence) {
					vent_down(r)
				}
				skip => outer(n)
			`),
			Entry("a member of a parameter of the caller that has its own list", `
				stage inner(c sequence { stage close }) {
					skip => c.close
				}
				stage outer(r sequence { sequence s3 { stage close } }) {
					inner(r.s3)
				}
				skip => outer(n)
			`),
			Entry("a member of a variable that has each member", `
				stage inner(c sequence { stage close }) {
					skip => c.close
				}
				skip => inner(n.s3)
			`),
		)

		DescribeTable("Should report an argument that the list does not take",
			func(bCtx SpecContext, source, message, note string) {
				ctx := analyze(bCtx, listed+source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.FuncArgValue.Code))
				Expect(d.Message).To(Equal("invalid argument value: " + message))
				Expect(d.Notes).To(HaveExactElements(HaveField("Message", note)))
			},
			Entry(
				"a sequence that lacks a member",
				`skip => vent_down(p)`,
				"argument for parameter 'v' of stage 'vent_down' must have sequence "+
					"'s3'",
				"'p' is a 'purge' sequence",
			),
			Entry("a sequence that lacks a member of a member", `
				sequence shallow() {
					stage s1 {
						0.0 -> valve
					}
					sequence s3 {
						stage open {
							0.0 -> valve
						}
					}
				}
				sh := shallow()
				skip => vent_down(sh)
			`, "argument for parameter 'v' of stage 'vent_down' must have stage "+
				"'s3.close'", "'sh' is a 'shallow' sequence"),
			Entry("a member that is a stage, for a sequence in the list", `
				sequence flat() {
					stage s1 {
						0.0 -> valve
					}
					stage s3 {
						0.0 -> valve
					}
				}
				f := flat()
				skip => vent_down(f)
			`, "argument for parameter 'v' of stage 'vent_down' must have sequence "+
				"'s3'", "'f' is a 'flat' sequence"),
			Entry("a step of the sequence that holds the call", `
				sequence main() {
					stage press {
						first(vent)
					}
					sequence vent {
						stage s1 {
							0.0 -> valve
						}
					}
				}
			`, "argument for parameter 'v' of stage 'first' cannot be a step",
				"'vent' is no copy of a top-level stage or sequence"),
			Entry("a member of a variable that lacks a member", `
				stage inner(c sequence { stage open }) {
					skip => c.open
				}
				skip => inner(n.s3)
			`, "argument for parameter 'c' of stage 'inner' must have stage 'open'",
				"'n.s3' is no copy of a top-level stage or sequence"),
			Entry("a parameter of the caller with a list that lacks a member", `
				stage outer(r sequence { stage s1 }) {
					vent_down(r)
				}
			`, "argument for parameter 'v' of stage 'vent_down' must have sequence "+
				"'s3'", "the type of 'r' is a list of members"),
			Entry("a parameter of the caller with a list, for a name", `
				stage outer(r sequence { stage s1 }) {
					named(r)
				}
			`, "argument for parameter 'run' of stage 'named' must be a 'hotfire' "+
				"sequence", "the type of 'r' is a list of members"),
		)

		DescribeTable("Should report at its line",
			func(bCtx SpecContext, source, message, at string) {
				full := declarations + listed + source
				ctx := analyze(bCtx, listed+source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Message).To(ContainSubstring(message))
				line := strings.Split(full, "\n")[d.Range.Start.Line]
				Expect(line[d.Range.Start.Character:]).To(HavePrefix(at))
			},
			Entry("a member that the list does not have, after an arrow", `
				stage bad(v sequence { stage s1 }) {
					skip => v.s4
				}
			`, "member 's4' of the type of 'v' does not exist", "v.s4"),
			Entry("a member that the list does not have, as an argument", `
				stage bad(v sequence { stage s1 }) {
					watch(v.s4)
				}
			`, "member 's4' of the type of 'v' does not exist", "v.s4"),
			Entry("a member that the list of a member does not have", `
				stage bad(v sequence { sequence s3 { stage close } }) {
					skip => v.s3.open
				}
			`, "member 's3.open' of the type of 'v' does not exist", "v.s3.open"),
			Entry("a list on a stage parameter", `
				stage bad(t stage { stage s1 }) {
					skip => t
				}
			`, "invalid stage or sequence declaration: a stage parameter cannot have "+
				"a list of members", "{ stage s1 }"),
			Entry("a member that the list names two times", `
				stage bad(v sequence { stage s1, stage s1 }) {
					skip => v
				}
			`, "name conflict: name s1 conflicts with existing stage", "stage s1 }"),
		)
	})
})

var _ = Describe("BodyNoun", func() {
	It("Should name a sequence and a top-level stage", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`
			sequence main(limit f64) {
				stage press {
				}
			}
			stage hold(limit f64) {
			}
		`))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		Expect(flow.BodyNoun(MustSucceed(ctx.Scope.Resolve(bCtx, "main")))).
			To(Equal("sequence"))
		Expect(flow.BodyNoun(MustSucceed(ctx.Scope.Resolve(bCtx, "hold")))).
			To(Equal("stage"))
	})
})

var _ = Describe("Uses of a stage or sequence by name", func() {
	const declarations = `
		sequence main(limit f64) {
			stage press {
			}
		}
		stage hold() {
		}
	`
	// analyze returns the context of declarations and source, with its syntax tree.
	analyze := func(
		bCtx SpecContext,
		source string,
	) (context.Context[parser.IProgramContext], parser.IProgramContext) {
		GinkgoHelper()
		ast := MustSucceed(parser.Parse(declarations + source))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, symbol.Symbol{
			Name: "start",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   1,
		}, symbol.Symbol{
			Name: "a.trig",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   2,
		}))
		analyzer.AnalyzeProgram(ctx)
		return ctx, ast
	}
	// item returns the expression that is the first item of the third declaration.
	item := func(ast parser.IProgramContext) parser.IExpressionContext {
		return ast.TopLevelItem(2).StageDeclaration().Body().BodyItem(0).
			SingleInvocation().Expression()
	}

	Describe("UsedBody", func() {
		It("Should find a call in a flow and a call alone on a line", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, `
				a := hold()
				start => main(1.0)
				start => hold()
				start => a
				stage holder() {
					hold()
				}
			`)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			var found []string
			var walk func(node antlr.Tree)
			walk = func(node antlr.Tree) {
				var use antlr.ParserRuleContext
				switch n := node.(type) {
				case parser.IIdentifierContext:
					use = n
				case parser.IFunctionContext:
					use = n
				case parser.IExpressionContext:
					use = n
				}
				if use != nil && flow.UsedBody(ctx, use) != nil {
					found = append(found, use.GetText())
				}
				for i := range node.GetChildCount() {
					walk(node.GetChild(i))
				}
			}
			// The declaration of the variable is not a use in a flow.
			for _, line := range ast.AllTopLevelItem()[3:] {
				walk(line)
			}
			Expect(found).To(Equal([]string{"main(1.0)", "hold()", "hold()"}))
		})
	})

	Describe("AnalyzeBodyName", func() {
		It("Should report the name of a step of the sequence", func(bCtx SpecContext) {
			ctx, _ := analyze(bCtx, `
				sequence outer() {
					stage press {
					}
					press
				}`)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
			Expect(
				d.Message,
			).To(Equal("invalid transition target: 'press' already runs at line 10"))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal("did you mean 'cond => press'?"))
			Expect(d.Fixes).To(BeEmpty())
		})

		DescribeTable("Should report the name of a top-level body with a fix",
			func(bCtx SpecContext, name string) {
				ctx, _ := analyze(bCtx, "stage holder() {\n"+name+"\n}")
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
				Expect(d.Message).To(Equal(
					"invalid transition target: " + name + " needs parentheses",
				))
				Expect(d.Notes).To(HaveLen(1))
				Expect(d.Notes[0].Message).To(Equal("use " + name + "()"))
				Expect(d.Fixes).To(HaveLen(1))
				Expect(d.Fixes[0].Title).To(Equal("Add the parentheses"))
			},
			Entry("a stage with no parameters", "hold"),
			Entry("a sequence with parameters", "main"),
		)

		DescribeTable("Should report a label alone on a line",
			func(bCtx SpecContext, source, message string, line, character int) {
				ctx, _ := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
				Expect(d.Message).To(Equal("invalid transition target: " + message))
				Expect(d.Range.Start.Line).To(BeEquivalentTo(line))
				Expect(d.Range.Start.Character).To(BeEquivalentTo(character))
				Expect(d.Fixes).To(BeEmpty())
			},
			Entry(
				"a step of the body of a variable",
				"sequence holder() {\na := main(1.0)\n    a.press\n}",
				"'a.press' already runs in 'a'", 9, 4,
			),
			Entry(
				"a stage inside a stage of a variable",
				"stage monitor() {\nstage watch {\n}\n}\nsequence holder() {\n"+
					"m := monitor()\n  m.watch\n}",
				"'m.watch' already runs in 'm'",
				13,
				2,
			),
			Entry(
				"a top-level variable as a step of a sequence",
				"a := main(1.0)\nsequence outer() {\n  a\n}",
				"a line of sequence 'outer' cannot go to the top-level variable 'a'",
				9,
				2,
			),
			Entry(
				"a top-level variable in a stage",
				"h := hold()\nstage holder() {\n  h\n}",
				"a line of stage 'holder' cannot go to the top-level variable 'h'",
				9,
				2,
			),
			Entry(
				"a second name of a top-level variable",
				"a := main(1.0)\nb := a\nstage holder() {\n  b\n}",
				"a line of stage 'holder' cannot go to the top-level variable 'b'",
				10,
				2,
			),
			Entry(
				"a sequence parameter in a stage",
				"stage holder(run sequence) {\n    run\n}",
				"'run' is a label and runs nothing alone on a line", 8, 4,
			),
			Entry(
				"a sequence parameter as a step of a sequence",
				"sequence outer(last sequence) {\n  stage first {\n  }\n  last\n}",
				"'last' is a label and runs nothing alone on a line", 10, 2,
			),
			Entry(
				"a stage parameter in a stage",
				"stage holder(target stage) {\n  target\n}",
				"'target' is a label and runs nothing alone on a line", 8, 2,
			),
			Entry(
				"a second name of a parameter",
				"stage holder(run sequence) {\nr := run\nr\n}",
				"'r' is a label and runs nothing alone on a line", 9, 0,
			),
			Entry(
				"a variable of a sequence below its declaration",
				"sequence outer() {\nstage first {\n}\na := main(1.0)\na\n}",
				"'a' already runs at line 11", 11, 0,
			),
			Entry(
				"a variable of a sequence above its declaration",
				"sequence outer() {\na\nstage first {\n}\na := main(1.0)\n}",
				"'a' already runs at line 12", 8, 0,
			),
			Entry(
				"a second name of a variable of a sequence",
				"sequence outer() {\nb := a\na := main(1.0)\nb\n}",
				"'b' already runs at line 10", 10, 0,
			),
			Entry(
				"a variable of a sequence that declares its stage",
				"sequence outer() {\na := stage {\n}\na\n}",
				"'a' already runs at line 9", 10, 0,
			),
			Entry(
				"a variable of a sequence in a stage of the sequence",
				"sequence outer() {\na := main(1.0)\nstage first {\n  a\n}\n}",
				"'a' already runs at line 9", 10, 2,
			),
			Entry(
				"a step of a sequence parameter",
				"stage holder(run sequence) {\n    run.press\n}",
				"'run.press' is a label and runs nothing alone on a line", 8, 4,
			),
			Entry(
				"a parameter of a sequence in a stage of the sequence",
				"sequence outer(last sequence) {\n  stage first {\n    last\n  }\n}",
				"'last' is a label and runs nothing alone on a line", 9, 4,
			),
		)

		It("Should report a member that the body of the variable does not have", func(
			bCtx SpecContext,
		) {
			ctx, _ := analyze(bCtx, "a := main(1.0)\nstage holder() {\n  a.nope\n}")
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.ChannelUndefined.Code))
			Expect(d.Message).To(ContainSubstring("a.nope does not exist"))
			Expect(d.Range.Start.Line).To(BeEquivalentTo(9))
		})

		It("Should leave an expression that names no stage or sequence", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, "stage holder() {\nstart\n}")
			Expect(flow.AnalyzeBodyName(ctx.Child(item(ast)))).To(BeFalse())
		})

		It("Should leave a channel path that starts with the name of a variable", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, "stage holder() {\na.trig\n}\na := main(1.0)")
			Expect(ctx.Diagnostics.Errors()).To(BeEmpty(), ctx.Diagnostics.String())
			Expect(flow.AnalyzeBodyName(ctx.Child(item(ast)))).To(BeFalse())
		})
	})

	// declared returns the expression of the variable that is the last declaration.
	declared := func(ast parser.IProgramContext) parser.IExpressionContext {
		items := ast.AllTopLevelItem()
		return items[len(items)-1].VariableDeclaration().LocalVariable().Expression()
	}

	Describe("CopiedBody", func() {
		DescribeTable("Should return the stage or sequence that the expression names",
			func(bCtx SpecContext, source, name string, called bool) {
				ctx, ast := analyze(bCtx, source)
				body, n, call := flow.CopiedBody(ctx, declared(ast))
				Expect(body).To(HaveField("Name", name))
				Expect(n.String()).To(Equal(name))
				Expect(call != nil).To(Equal(called))
			},
			Entry("a name", "a := hold", "hold", false),
			Entry("a call", "a := main(1.0)", "main", true),
		)

		DescribeTable("Should return no body",
			func(bCtx SpecContext, source string) {
				ctx, ast := analyze(bCtx, source)
				body, _, call := flow.CopiedBody(ctx, declared(ast))
				Expect(body).To(BeNil())
				Expect(call).To(BeNil())
			},
			Entry("a literal", "a := 1.0"),
			Entry("a channel", "a := start"),
			Entry("a name that is not declared", "a := missing"),
			Entry("a variable that names a copy of a body", "b := hold\na := b"),
		)
	})

	Describe("AnalyzeBodyCopy", func() {
		DescribeTable("Should return the stage or sequence with no diagnostic",
			func(bCtx SpecContext, source, name string) {
				ctx, ast := analyze(bCtx, source)
				Expect(flow.AnalyzeBodyCopy(ctx.Child(declared(ast)))).
					To(HaveField("Name", name))
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
			Entry("a call with no arguments", "a := hold()", "hold"),
			Entry("a call", "a := main(1.0)", "main"),
		)

		It("Should return nil for an expression that names no stage or sequence", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, "a := 1.0")
			Expect(flow.AnalyzeBodyCopy(ctx.Child(declared(ast)))).To(BeNil())
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		DescribeTable("Should report a wrong use of the parameters",
			func(bCtx SpecContext, source, name, message string) {
				ctx, ast := analyze(bCtx, source)
				*ctx.Diagnostics = nil
				Expect(flow.AnalyzeBodyCopy(ctx.Child(declared(ast)))).
					To(HaveField("Name", name))
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				Expect((*ctx.Diagnostics)[0].Message).To(Equal(message))
			},
			Entry(
				"a name with parameters and no call",
				"a := main",
				"main",
				"invalid transition target: main needs parentheses",
			),
			Entry(
				"a name with no parameters and no call",
				"a := hold",
				"hold",
				"invalid transition target: hold needs parentheses",
			),
			Entry("a call with no argument for a parameter",
				"a := main()", "main",
				"missing required argument: parameter 'limit' of sequence 'main'"),
			Entry("an argument of the wrong type",
				"a := main(true)", "main",
				"type mismatch: expected f64, got bool in argument 'limit' of 'main'"),
		)
	})
})

var _ = Describe("A go to in a stage or sequence", func() {
	const declarations = `
		sequence fill(limit f64) {
			stage open {
				pressure > limit => next
			}
			stage close {
				0.0 -> valve
			}
		}
		stage abort() {
			0.0 -> valve
		}
		stage watch(target stage) {
			pressure > 500.0 => target
		}
		top := abort()
		tank := fill(10.0)
	`
	channels := []symbol.Symbol{
		{
			Name: "start",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   1,
		},
		{
			Name: "pressure",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   2,
		},
		{Name: "valve", Kind: symbol.KindChannel, Type: types.Chan(types.F64()), ID: 3},
	}
	analyze := func(
		bCtx SpecContext,
		source string,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		ast := MustSucceed(parser.Parse(declarations + source))
		ctx := context.NewRoot(bCtx, ast, NewRoot(nil, channels...))
		analyzer.AnalyzeProgram(ctx)
		return ctx
	}

	DescribeTable("Valid",
		func(bCtx SpecContext, source string) {
			ctx := analyze(bCtx, source)
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
		},
		Entry("a top-level stage from the top level", `start => abort()`),
		Entry("a call of a top-level sequence from the top level", `
			start => fill(20.0)
		`),
		Entry("a top-level variable from the top level", `start => top`),
		Entry("a member of a top-level variable from the top level", `
			start => tank.close
		`),
		Entry("a step of the sequence that holds the line", `
			sequence main() {
				stage press {
					start => vent
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a step of a sequence two levels up", `
			sequence main() {
				sequence inner {
					stage press {
						start => vent
					}
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a variable that the sequence of the line declares below the line", `
			sequence main() {
				stage idle {
					start => f
				}
				f := fill(20.0)
			}
		`),
		Entry("a variable that the sequence of the line declares above the line", `
			sequence main() {
				f := fill(20.0)
				stage idle {
					start => f
				}
			}
		`),
		Entry("a member of a variable that the sequence of the line declares", `
			sequence main() {
				stage idle {
					start => f.close
				}
				f := fill(20.0)
			}
		`),
		Entry("a call of a top-level stage from a stage", `
			stage main() {
				start => abort()
			}
		`),
		Entry("a call of a top-level sequence from a stage", `
			stage main() {
				start => fill(20.0)
			}
		`),
		Entry("a member after a call of a top-level sequence from a stage", `
			stage main() {
				start => fill(20.0).close
			}
		`),
		Entry("a call of a top-level stage from a stage of a sequence", `
			sequence main() {
				stage idle {
					start => abort()
				}
			}
		`),
		Entry("a call of a top-level stage from a routing table", `
			func pick() {value f64} (low f64, high f64) {
				low = value
				high = value
			}
			stage main() {
				pressure -> pick() -> {
					low: abort(),
					high: next
				}
			}
		`),
		Entry("a call of a top-level stage from a stage in place", `
			start => stage {
				pressure > 1.0 => abort()
			}
		`),
		Entry("a top-level stage alone on a line", `
			stage main() {
				abort()
			}
		`),
		Entry("a top-level variable as an argument at the top level", `
			start => watch(top)
		`),
	)

	DescribeTable("Invalid",
		func(bCtx SpecContext, source, message, note string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.TransitionTarget.Code))
			Expect(d.Message).To(Equal(message))
			Expect(d.Fixes).To(BeEmpty())
			if note == "" {
				Expect(d.Notes).To(BeEmpty())
				return
			}
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(note))
		},
		Entry("the name of a top-level stage, in a stage of a sequence", `
			sequence main() {
				stage idle {
					start => abort
				}
			}
		`,
			"invalid transition target: abort needs parentheses",
			"'=> abort()' runs abort and this stage keeps running. To end the stage "+
				"and go to abort, declare 'a := abort()' as the last step of the "+
				"sequence and write '=> a'",
		),
		Entry("the name of a top-level stage, as a step of a sequence", `
			sequence main() {
				start => abort
				1.0 -> valve
			}
		`,
			"invalid transition target: abort needs parentheses",
			"'=> abort()' runs abort as this step, and the sequence goes on when "+
				"abort ends. To go to abort, declare 'a := abort()' as the last step "+
				"of the sequence and write '=> a'",
		),
		Entry("the name of a top-level stage, in a top-level stage", `
			stage main() {
				start => abort
			}
		`,
			"invalid transition target: abort needs parentheses",
			"'=> abort()' runs abort and this stage keeps running. To end the stage "+
				"and go to abort, pass a variable of abort to a stage parameter of "+
				"this stage and go to the parameter",
		),
		Entry("the name of a top-level sequence, in a top-level stage", `
			stage main() {
				start => fill
			}
		`,
			"invalid transition target: fill needs parentheses",
			"'=> fill()' runs fill and this stage keeps running. To end the stage "+
				"and go to fill, pass a variable of fill to a sequence parameter of "+
				"this stage and go to the parameter",
		),
		Entry("the name of a top-level stage, in a stage with no name", `
			start => stage {
				pressure > 1.0 => abort
			}
		`,
			"invalid transition target: abort needs parentheses",
			"'=> abort()' runs abort and this stage keeps running. To end the stage "+
				"and go to abort, declare this stage with a name and a stage "+
				"parameter, pass a variable of abort to it, and go to the parameter",
		),
		Entry("a top-level variable", `
			stage main() {
				start => top
			}
		`,
			"invalid transition target: a line of stage 'main' cannot go to the "+
				"top-level variable 'top'",
			"pass it to a stage or sequence parameter",
		),
		Entry("a member of a top-level variable", `
			sequence main() {
				stage idle {
					start => tank.close
				}
			}
		`,
			"invalid transition target: a line of sequence 'main' cannot go to the "+
				"top-level variable 'tank'",
			"declare the variable in the sequence, or pass it to a stage or sequence "+
				"parameter",
		),
	)
})
