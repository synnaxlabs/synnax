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
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
		},
		Entry("arguments by position", `start => main(50.0, valve_a)`),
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
		Entry("a variable in a stage that declares its stage", `
			stage holder() {
				a := stage {
					1.0 -> valve_a
				}
				start => a
			}
		`),
		Entry("a top-level constant and a top-level alias", `
			high := 80.0
			out := valve_b
			start => main(high, out)
		`),
		Entry("a call from a stage of another sequence", `
			sequence outer() {
				stage idle {
					start => main(50.0, valve_a)
				}
			}
		`),
		Entry("the parameters of the caller as arguments", `
			sequence outer(top f64, out chan f64) {
				stage idle {
					start => main(top, out)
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
				stage idle {
					start => main(local, valve_a)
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
				stage idle {
					start => main(local * 2.0, valve_a)
				}
			}
		`),
		Entry("an expression over a parameter of the caller", `
			sequence outer(top f64, out chan f64) {
				stage idle {
					start => main(top * 2.0, out)
				}
			}
			start => outer(50.0, valve_a)
		`),
		Entry("a call in a routing table entry", `
			func split() {value f64} (high f64, low f64) {
				high = value
			}
			pressure -> split() -> {
				high: true => main(80.0, valve_a),
				low: true => main(20.0, valve_b)
			}
		`),
		Entry("an inline copy of the stage that a variable of the holder declares", `
			stage outer() {
				w := stage {
					1.0 -> valve_a
				}
				inline w
			}
		`),
		Entry("an inline call as a step of a sequence", `
			sequence outer() {
				inline main(50.0, valve_a)
			}
		`),
		Entry("an inline call as an item of a stage", `
			stage outer() {
				inline main(50.0, valve_a)
			}
		`),
		Entry("the inline name of a sequence as a step of a sequence", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				inline plain()
			}
		`),
		Entry("the inline name of a stage as a step of a sequence", `
			stage plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				inline plain()
			}
		`),
		Entry("the inline name of a sequence as an item of a stage", `
			sequence plain() {
				1.0 -> valve_a
			}
			stage outer() {
				inline plain()
			}
		`),
		Entry("the inline name of a stage as an item of a stage", `
			stage plain() {
				1.0 -> valve_a
			}
			stage outer() {
				inline plain()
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
		Entry("a variable in a stage that a call by name declares", `
			stage holder() {
				a := main(valve=valve_a, limit=50.0)
				start => a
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
		Entry("a flow above the variable that it names", `
			start => a
			a := main(50.0, valve_a)
		`),
		Entry("a flow in a stage above the variable that it names", `
			stage user() {
				start => a
			}
			a := main(50.0, valve_a)
		`),
		Entry("a flow in a stage above the variable that starts a stage of it", `
			stage user() {
				start => a.vent
			}
			a := main(50.0, valve_a)
		`),
		Entry("a variable above the variable that it names", `
			b := a
			a := main(50.0, valve_a)
			start => b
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
		Entry("an inline copy of the body that a variable names", `
			a := main(50.0, valve_a)
			stage holder() {
				inline a
			}
		`),
		Entry("an inline copy that starts at a stage of a sequence", `
			a := main(50.0, valve_a)
			stage holder() {
				inline a.vent
			}
		`),
		Entry("an inline copy after a trigger that starts at a stage", `
			a := main(50.0, valve_a)
			start => inline a.vent
		`),
		Entry("an inline copy as a step of a sequence", `
			a := main(50.0, valve_a)
			sequence holder() {
				inline a.vent
			}
		`),
		Entry("an inline copy at the top level", `
			a := main(50.0, valve_a)
			inline a.vent
		`),
		Entry("an inline copy that starts at a stage two sequences down", `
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
			stage holder() {
				inline a.phase.hold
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
		Entry(
			"an inline copy at a member of a stage",
			"stage holder() {\ninline a.hold.inner\n}",
			"a.hold.inner",
			"hold",
			"a.hold",
		),
		Entry("an inline copy at the top level",
			"inline m.watch", "m.watch", "monitor", "m"),
		Entry("an inline copy after a trigger",
			"start => inline m.watch", "m.watch", "monitor", "m"),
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
		Entry("parentheses on a stage in a stage", `
			stage holder() {
				a := stage() {
					1.0 -> valve_a
				}
			}
		`, codes.BodyDeclaration.Code,
			"invalid stage or sequence declaration: only a top-level stage or "+
				"sequence can have a parameter list"),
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
			stage holder() {
				a := main(50.0, valve_a)
				a = main(60.0, valve_b)
				start => a
			}`,
			codes.AssignmentTarget.Code,
			"invalid assignment: cannot assign to 'a', a variable of a sequence"),
		Entry("a name in an assignment to the variable", `
			stage holder() {
				a := main(50.0, valve_a)
				b := main(60.0, valve_b)
				a = b
				start => a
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
		Entry("a call of the variable in a declaration in a stage", `
			stage holder() {
				a := main(50.0, valve_a)
				b := a()
				start => b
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
		Entry("a call with no trigger and no inline", `
			stage holder() {
				main(50.0, valve_a)
			}
		`, "missing inline: 'main' needs a trigger or inline"),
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
				stage idle {
					start => main(50.0, out)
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
		Entry("a call after inline of a variable that names a copy of a sequence", `
			a := main(50.0, valve_a)
			stage holder() {
				inline a(60.0, valve_a)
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
		Entry("an inline copy of a variable that names a copy of its holder", `
			b := loop()
			sequence loop() {
				stage one {
					inline b
				}
			}`,
			"sequence 'loop' cannot hold an inline copy of itself"),
		Entry("an inline copy that starts at a member that does not exist", `
			a := main(50.0, valve_a)
			stage holder() {
				inline a.nope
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
		Entry("the inline name of a sequence with parameters as a step", `
			sequence outer() {
				inline main
			}
		`, "invalid transition target: main needs parentheses"),
		Entry("a missing argument in an inline call that is a step", `
			sequence outer() {
				inline main(50.0)
			}
		`, "missing required argument: parameter 'valve' of sequence 'main'"),
		Entry("the inline name of a sequence with no parameters as a step", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				inline plain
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
		Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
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
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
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
		Entry("an inline sequence that is a step", `
			sequence plain() {
				1.0 -> valve_a
			}
			sequence outer() {
				inline plain()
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
				stage idle {
					start => main(50.0, out)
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
				inline watch(s2)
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
		Entry("a step of the sequence that holds an inline call", ``),
		Entry("an inline call after an arrow", `
			sequence main() {
				stage press {
					start => inline watch(vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a named argument", `
			sequence main() {
				stage press {
					inline watch(target=vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`),
		Entry("a step that is a sequence, for a sequence parameter", `
			sequence main() {
				stage press {
					inline monitor(vent)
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
				inline watch(t)
			}
			sequence main() {
				stage press {
					inline outer(vent)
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
				inline watch(r.s2)
			}
			start => outer(x)
		`),
		Entry("the parameter after inline", `
			stage again(r sequence) {
				inline r
			}
			start => again(x)
		`),
		Entry("a member of the parameter after inline", `
			stage again(r sequence) {
				inline r.s1
			}
			start => again(x)
		`),
	)

	DescribeTable("Should tell the user to pass a variable for a top-level body",
		func(bCtx SpecContext, source, note string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.FuncArgValue.Code))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(note))
			Expect(d.Fixes).To(BeEmpty())
		},
		Entry(
			"a name",
			`start => monitor(hotfire)`,
			"declare a variable, such as x := hotfire(), and pass the variable",
		),
		Entry(
			"a call with no arguments",
			`start => monitor(hotfire())`,
			"declare a variable, such as x := hotfire(), and pass the variable",
		),
		Entry(
			"a call",
			`start => monitor(fill(10.0))`,
			"declare a variable, such as x := fill(...), and pass the variable",
		),
	)

	DescribeTable("Invalid",
		func(bCtx SpecContext, source, message string) {
			ctx := analyze(bCtx, source)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(Equal(message))
		},
		Entry(
			"a sequence for a stage parameter",
			`start => watch(hotfire)`,
			"invalid argument value: argument for parameter 'target' of stage 'watch' "+
				"must be a stage",
		),
		Entry("a stage for a sequence parameter", `
			sequence main() {
				stage press {
					inline monitor(vent)
				}
				stage vent {
					0.0 -> valve
				}
			}
		`, "invalid argument value: argument for parameter 'run' of stage 'monitor' "+
			"must be a sequence"),
		Entry("a sequence parameter for a stage parameter", `
			stage outer(r sequence) {
				inline watch(r)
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
			"the name of a top-level sequence",
			`start => monitor(hotfire)`,
			"invalid argument value: argument for parameter 'run' of stage 'monitor' "+
				"cannot be the top-level sequence 'hotfire'",
		),
		Entry(
			"a call of a top-level sequence",
			`start => monitor(fill(10.0))`,
			"invalid argument value: argument for parameter 'run' of stage 'monitor' "+
				"cannot be the top-level sequence 'fill'",
		),
		Entry(
			"a top-level sequence with parameters and no call",
			`start => monitor(fill)`,
			"invalid argument value: argument for parameter 'run' of stage 'monitor' "+
				"cannot be the top-level sequence 'fill'",
		),
		Entry("a top-level stage in an inline call", `
			stage vent() {
				0.0 -> valve
			}
			sequence main() {
				stage press {
					inline watch(vent)
				}
			}
		`, "invalid argument value: argument for parameter 'target' of stage 'watch' "+
			"cannot be the top-level stage 'vent'"),
		Entry("a top-level sequence in the declaration of a variable", `
			a := monitor(hotfire)
			start => a
		`, "invalid argument value: argument for parameter 'run' of stage 'monitor' "+
			"cannot be the top-level sequence 'hotfire'"),
		Entry("a call of the parameter", `
			stage bad(r sequence) {
				start => r(1.0)
			}
		`, "not callable: 'r' names a parameter of a sequence and takes no arguments"),
		Entry("a call of the parameter after inline", `
			stage bad(r stage) {
				inline r(1.0)
			}
		`, "not callable: 'r' names a parameter of a stage and takes no arguments"),
		Entry("a channel at the path of a member of the parameter", `
			stage bad(q sequence) {
				start => q.s1
			}
		`, "member and channel share a name: q.s1 (parameter q)"),
	)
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
		Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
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
		It("Should find a call in a flow and a call after inline", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, `
				sequence outer() {
					stage press {
					}
					stage run {
						start => main(1.0)
						start => hold()
						start => press
						inline hold()
					}
				}
			`)
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			outer := MustSucceed(ctx.Scope.Resolve(bCtx, "outer"))
			run := ctx.WithScope(MustSucceed(outer.Resolve(bCtx, "run")))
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
				if use != nil && flow.UsedBody(run, use) != nil {
					found = append(found, use.GetText())
				}
				for i := range node.GetChildCount() {
					walk(node.GetChild(i))
				}
			}
			walk(ast.TopLevelItem(2))
			Expect(found).To(Equal([]string{"main(1.0)", "hold()", "hold()"}))
		})
	})

	Describe("AnalyzeBodyName", func() {
		It("Should report the name of an external stage, with the fix", func(
			bCtx SpecContext,
		) {
			ctx, _ := analyze(bCtx, "stage holder() {\nhold\n}")
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.InlineRequired.Code))
			Expect(
				d.Message,
			).To(Equal("missing inline: 'hold' needs a trigger or inline"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add inline"))
			Expect(d.Fixes[0].Edits).To(HaveLen(1))
			Expect(d.Fixes[0].Edits[0].NewText).To(Equal("inline hold()"))
		})

		It("Should add the call in the fix for a body with parameters", func(
			bCtx SpecContext,
		) {
			ctx, _ := analyze(bCtx, "stage holder() {\nmain\n}")
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(
				d.Message,
			).To(Equal("missing inline: 'main' needs a trigger or inline"))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Add inline"))
			Expect(d.Fixes[0].Edits).To(HaveLen(1))
			Expect(d.Fixes[0].Edits[0].NewText).To(Equal("inline main()"))
		})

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
			).To(Equal("invalid transition target: 'press' needs a trigger"))
			Expect(d.Fixes).To(BeEmpty())
		})

		DescribeTable(
			"Should report a variable of a copy of a body at its line, with no fix",
			func(bCtx SpecContext, source, message string, line, character int) {
				ctx, _ := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.InlineRequired.Code))
				Expect(d.Message).To(Equal("missing inline: " + message))
				Expect(d.Range.Start.Line).To(BeEquivalentTo(line))
				Expect(d.Range.Start.Character).To(BeEquivalentTo(character))
				Expect(d.Fixes).To(BeEmpty())
			},
			Entry(
				"a variable that the stage declares",
				"stage holder() {\na := main(1.0)\n    a\n}",
				"'a' needs a trigger or inline", 9, 4,
			),
			Entry(
				"a step of the body of the variable",
				"stage holder() {\na := main(1.0)\n    a.press\n}",
				"'a.press' needs a trigger or inline", 9, 4,
			),
			Entry(
				"a top-level variable as a step of a sequence",
				"a := main(1.0)\nsequence outer() {\n  a\n}",
				"'a' needs a trigger or inline", 9, 2,
			),
			Entry(
				"a step of a top-level variable as a step of a sequence",
				"a := main(1.0)\nsequence outer() {\n  a.press\n}",
				"'a.press' needs a trigger or inline", 9, 2,
			),
			Entry(
				"a variable of a stage",
				"h := hold()\nstage holder() {\n  h\n}",
				"'h' needs a trigger or inline", 9, 2,
			),
			Entry(
				"a variable that names the copy of a second variable",
				"a := main(1.0)\nb := a\nstage holder() {\n  b\n}",
				"'b' needs a trigger or inline", 10, 2,
			),
		)

		DescribeTable(
			"Should report a stage or sequence parameter at its line, with no fix",
			func(bCtx SpecContext, source, message string, line, character int) {
				ctx, _ := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				d := (*ctx.Diagnostics)[0]
				Expect(d.Code).To(Equal(codes.InlineRequired.Code))
				Expect(d.Message).To(Equal("missing inline: " + message))
				Expect(d.Range.Start.Line).To(BeEquivalentTo(line))
				Expect(d.Range.Start.Character).To(BeEquivalentTo(character))
				Expect(d.Fixes).To(BeEmpty())
			},
			Entry(
				"a sequence parameter in a stage",
				"stage holder(run sequence) {\n    run\n}",
				"'run' needs a trigger or inline", 8, 4,
			),
			Entry(
				"a step of a sequence parameter",
				"stage holder(run sequence) {\n    run.press\n}",
				"'run.press' needs a trigger or inline", 8, 4,
			),
			Entry(
				"a sequence parameter as a step of a sequence",
				"sequence outer(last sequence) {\n  stage first {\n  }\n  last\n}",
				"'last' needs a trigger or inline", 10, 2,
			),
			Entry(
				"a stage parameter in a stage",
				"stage holder(target stage) {\n  target\n}",
				"'target' needs a trigger or inline", 8, 2,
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

		It("Should report a member inside a stage of the variable", func(
			bCtx SpecContext,
		) {
			ctx, _ := analyze(bCtx, `
				stage monitor() {
					stage watch {
					}
				}
				m := monitor()
				stage holder() {
					m.watch
				}`)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.PartialStart.Code))
			Expect(d.Message).To(Equal(
				"partial start of a stage: 'm.watch' is inside the stage 'monitor'",
			))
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

	Describe("AnalyzeInline", func() {
		// inline returns the inline body that is the first item of the third
		// declaration.
		inline := func(ast parser.IProgramContext) parser.IInlineBodyContext {
			return ast.TopLevelItem(2).StageDeclaration().Body().BodyItem(0).
				InlineBody()
		}

		DescribeTable("Should accept an external stage or sequence",
			func(bCtx SpecContext, source string) {
				ctx, ast := analyze(bCtx, source)
				Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
				flow.AnalyzeInline(ctx.Child(inline(ast)))
				Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			},
			Entry("a call with no arguments", "stage holder() {\ninline hold()\n}"),
			Entry("a call", "stage holder() {\ninline main(1.0)\n}"),
			Entry("an anonymous stage", "stage holder() {\ninline stage {}\n}"),
		)

		DescribeTable("Should report a name that is not an external stage or sequence",
			func(bCtx SpecContext, source, message string) {
				ctx, _ := analyze(bCtx, source)
				Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
				Expect(
					(*ctx.Diagnostics)[0].Code,
				).To(Equal(codes.TransitionTarget.Code))
				Expect((*ctx.Diagnostics)[0].Message).To(Equal(message))
			},
			Entry(
				"a channel",
				"stage holder() {\ninline start\n}",
				"invalid transition target: cannot inline 'start', which is not a stage "+
					"or sequence",
			),
			Entry("a step of the sequence that holds the line", `
				sequence outer() {
					stage press {
					}
					inline press
				}`,
				"invalid transition target: cannot inline 'press', which is not "+
					"declared at the top level or in a module"),
			Entry("a name with parameters and no call",
				"stage holder() {\ninline main\n}",
				"invalid transition target: main needs parentheses"),
			Entry("a name with no parameters and no call",
				"stage holder() {\ninline hold\n}",
				"invalid transition target: hold needs parentheses"),
		)

		It("Should report a name that is not declared", func(bCtx SpecContext) {
			ctx, _ := analyze(bCtx, "stage holder() {\ninline missing\n}")
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			Expect((*ctx.Diagnostics)[0].Message).To(ContainSubstring("missing"))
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
				Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
			},
			Entry("a call with no arguments", "a := hold()", "hold"),
			Entry("a call", "a := main(1.0)", "main"),
		)

		It("Should return nil for an expression that names no stage or sequence", func(
			bCtx SpecContext,
		) {
			ctx, ast := analyze(bCtx, "a := 1.0")
			Expect(flow.AnalyzeBodyCopy(ctx.Child(declared(ast)))).To(BeNil())
			Expect(ctx.Diagnostics.Ok()).To(BeTrue(), ctx.Diagnostics.String())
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

	Describe("InlinedBody", func() {
		// inlined returns what InlinedBody finds for target after inline in a stage.
		inlined := func(
			bCtx SpecContext,
			target string,
		) (body, variable *symbol.Symbol, start string) {
			GinkgoHelper()
			ctx, ast := analyze(
				bCtx,
				"tank := main(1.0)\nstage holder() {\ninline "+target+"\n}",
			)
			inline := ast.TopLevelItem(3).StageDeclaration().Body().BodyItem(0).
				InlineBody()
			holder := ctx.WithScope(MustSucceed(ctx.Scope.Resolve(bCtx, "holder")))
			if fn := inline.Function(); fn != nil {
				return flow.InlinedBody(holder, fn)
			}
			return flow.InlinedBody(holder, inline.Identifier())
		}

		DescribeTable("Should return the body, the variable, and the start member",
			func(bCtx SpecContext, target, start string) {
				body, variable, at := inlined(bCtx, target)
				Expect(body).To(HaveField("Name", "main"))
				Expect(variable).To(HaveField("Name", "tank"))
				Expect(at).To(Equal(start))
			},
			Entry("a variable", "tank", ""),
			Entry("a member of the body of a variable", "tank.press", "press"),
		)

		DescribeTable("Should return a stage or sequence with no variable",
			func(bCtx SpecContext, target, name string) {
				body, variable, at := inlined(bCtx, target)
				Expect(body).To(HaveField("Name", name))
				Expect(variable).To(BeNil())
				Expect(at).To(BeEmpty())
			},
			Entry("a name", "hold", "hold"),
			Entry("a call", "main(1.0)", "main"),
		)

		DescribeTable("Should return no body",
			func(bCtx SpecContext, target string) {
				body, variable, at := inlined(bCtx, target)
				Expect(body).To(BeNil())
				Expect(variable).To(BeNil())
				Expect(at).To(BeEmpty())
			},
			Entry("a missing member of the body of a variable", "tank.nope"),
			Entry("a channel", "start"),
			Entry("a name that is not declared", "missing"),
		)
	})
})
