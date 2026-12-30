// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

var _ = Describe("Dashed identifier lexing", func() {
	tokens := func(src string, cfg parser.Config) []string {
		lexer := parser.NewLexer(src, cfg)
		lexer.RemoveErrorListeners()
		var out []string
		for _, t := range lexer.GetAllTokens() {
			if t.GetChannel() == antlr.TokenDefaultChannel {
				out = append(out, t.GetText())
			}
		}
		return out
	}

	Context("enabled", func() {
		DescribeTable(
			"'-' joins identifiers, but not '->'/'-=' or non-identifiers",
			func(src string, want []string) {
				Expect(
					tokens(src, parser.Config{AllowDashedNames: true}),
				).To(Equal(want))
			},
			Entry("internal dash", "a-b", []string{"a-b"}),
			Entry(
				"multiple dashes and digits",
				"sensor-1-raw",
				[]string{"sensor-1-raw"},
			),
			Entry("dash before digit", "a-1", []string{"a-1"}),
			Entry("trailing dash", "log-", []string{"log-"}),
			Entry("trailing dash before space", "a- b", []string{"a-", "b"}),
			Entry("leading dash is MINUS", "-a", []string{"-", "a"}),
			Entry("arrow stays intact", "a->b", []string{"a", "->", "b"}),
			Entry("chained arrows", "a->b->c", []string{"a", "->", "b", "->", "c"}),
			Entry("minus-assign stays intact", "a-=b", []string{"a", "-=", "b"}),
			Entry("space before dash is MINUS", "a -b", []string{"a", "-", "b"}),
			Entry("spaced subtraction", "a - b", []string{"a", "-", "b"}),
			Entry("spaced arrow", "a -> b", []string{"a", "->", "b"}),
			Entry("digits do not start a dashed name", "1-2", []string{"1", "-", "2"}),
			Entry(
				"dashed name then spaced subtraction",
				"a-b - c",
				[]string{"a-b", "-", "c"},
			),
			Entry(
				"subtraction between dashed names",
				"a-b - c-d",
				[]string{"a-b", "-", "c-d"},
			),
			Entry("dashed name then arrow", "a-b->c", []string{"a-b", "->", "c"}),
			Entry(
				"dashed name then minus-assign",
				"a-b-=c",
				[]string{"a-b", "-=", "c"},
			),
			Entry("leading dash then dashed name", "-a-b", []string{"-", "a-b"}),
			Entry("trailing dash then arrow", "a- ->b", []string{"a-", "->", "b"}),
		)
	})

	Context("disabled", func() {
		DescribeTable("'-' is always an operator",
			func(src string, want []string) {
				Expect(tokens(src, parser.Config{})).To(Equal(want))
			},
			Entry("dashed name splits", "a-b", []string{"a", "-", "b"}),
			Entry("named channel splits", "sensor-1", []string{"sensor", "-", "1"}),
			Entry("arrow unaffected", "a->b", []string{"a", "->", "b"}),
			Entry("minus-assign unaffected", "a-=b", []string{"a", "-=", "b"}),
		)
	})
})

var _ = Describe("Parser", func() {
	Describe("Trailing input", func() {
		DescribeTable(
			"Should report the first token after the parsed construct",
			func(parse func() *diagnostics.Diagnostics, want string) {
				Expect(parse()).To(MatchError(Equal(want)))
			},
			Entry("an expression", func() *diagnostics.Diagnostics {
				_, diag := parser.ParseExpression("a b")
				return diag
			}, "1:2 error [E1000]: syntax error: extraneous input 'b' expecting <EOF>"),
			Entry("a statement", func() *diagnostics.Diagnostics {
				_, diag := parser.ParseStatement("x := 1 y := 2")
				return diag
			}, "1:7 error [E1000]: syntax error: extraneous input 'y' expecting <EOF>"),
			Entry("a block", func() *diagnostics.Diagnostics {
				_, diag := parser.ParseBlock("{ x := 1 } y := 2")
				return diag
			}, "1:11 error [E1000]: syntax error: extraneous input 'y' expecting <EOF>"),
			Entry("a body that closes its block", func() *diagnostics.Diagnostics {
				_, diag := parser.ParseBody("x := 1\n}\ny := 2")
				return diag
			}, "3:0 error [E1000]: syntax error: extraneous input 'y' expecting <EOF>"),
			Entry("an expression at a place", func() *diagnostics.Diagnostics {
				_, diag := parser.ParseExpressionAt(
					"a, b",
					func(i int) (int, int) { return 3, 7 + i },
				)
				return diag
			}, "3:8 error [E1000]: syntax error: extraneous input ',' expecting <EOF>"),
		)
	})

	Describe("ParseExpressionAt", func() {
		// at places rune i of a source at line 3, column 7 + 2i.
		at := func(i int) (int, int) { return 3, 7 + 2*i }

		It("Should give each token the position of its first rune", func() {
			expr := MustSucceed(parser.ParseExpressionAt("a + b", at))
			start := expr.GetStart()
			Expect(start.GetLine()).To(Equal(3))
			Expect(start.GetColumn()).To(Equal(7))
			stop := expr.GetStop()
			Expect(stop.GetText()).To(Equal("b"))
			Expect(stop.GetColumn()).To(Equal(15))
		})

		It("Should report a parse error at its position in the source", func() {
			_, diags := parser.ParseExpressionAt("a +", at)
			Expect(*diags).To(HaveLen(1))
			Expect((*diags)[0].Range.Start.Line).To(Equal(uint32(2)))
			Expect((*diags)[0].Range.Start.Character).To(Equal(uint32(13)))
		})

		It("Should report a lexer error at its position in the source", func() {
			_, diags := parser.ParseExpressionAt("a\n  # b", at)
			Expect(*diags).ToNot(BeEmpty())
			Expect((*diags)[0].Range.Start.Line).To(Equal(uint32(2)))
			Expect((*diags)[0].Range.Start.Character).To(Equal(uint32(15)))
		})

		It("Should reject a space after a name that starts the expression", func() {
			_, diags := parser.ParseExpressionAt("len (ch)", at)
			Expect(*diags).To(HaveLen(1))
			Expect((*diags)[0].Code).To(Equal(codes.ParenSpacing.Code))
			Expect((*diags)[0].Range.End.Line).To(Equal(uint32(2)))
			Expect((*diags)[0].Range.End.Character).To(Equal(uint32(15)))
		})
	})

	Describe("Expressions", func() {
		Context("Numeric Literals", func() {
			It("Should parse integer literals", func() {
				expr := mustParseExpression("42")
				Expect(expr).NotTo(BeNil())
				logicalOr := expr.LogicalOrExpression()
				Expect(logicalOr).NotTo(BeNil())
				var (
					logicalAnd     = logicalOr.LogicalAndExpression(0)
					equality       = logicalAnd.EqualityExpression(0)
					relational     = equality.RelationalExpression(0)
					additive       = relational.AdditiveExpression(0)
					multiplicative = additive.MultiplicativeExpression(0)
					unary          = multiplicative.UnaryExpression(0)
					power          = unary.PowerExpression()
					postfix        = power.PostfixExpression()
					primary        = postfix.PrimaryExpression()
					literal        = primary.Literal()
				)
				Expect(literal).NotTo(BeNil())
				Expect(literal.NumericLiteral()).NotTo(BeNil())
				Expect(literal.NumericLiteral().INTEGER_LITERAL()).NotTo(BeNil())
				Expect(
					literal.NumericLiteral().INTEGER_LITERAL().GetText(),
				).To(Equal("42"))
			})

			It("Should parse float literals", func() {
				expr := mustParseExpression("3.14")
				literal := getPrimaryLiteral(expr)
				Expect(
					literal.NumericLiteral().FLOAT_LITERAL().GetText(),
				).To(Equal("3.14"))
			})
		})

		Context("Unit Literals", func() {
			It("Should parse millisecond literals", func() {
				expr := mustParseExpression("100ms")
				literal := getPrimaryLiteral(expr)
				numLit := literal.NumericLiteral()
				Expect(numLit).NotTo(BeNil())
				Expect(numLit.INTEGER_LITERAL().GetText()).To(Equal("100"))
				Expect(numLit.IDENTIFIER().GetText()).To(Equal("ms"))
			})

			It("Should parse frequency literals", func() {
				expr := mustParseExpression("10hz")
				literal := getPrimaryLiteral(expr)
				numLit := literal.NumericLiteral()
				Expect(numLit).NotTo(BeNil())
				Expect(numLit.INTEGER_LITERAL().GetText()).To(Equal("10"))
				Expect(numLit.IDENTIFIER().GetText()).To(Equal("hz"))
			})

			It("Should parse pressure literals", func() {
				expr := mustParseExpression("100psi")
				literal := getPrimaryLiteral(expr)
				numLit := literal.NumericLiteral()
				Expect(numLit).NotTo(BeNil())
				Expect(numLit.INTEGER_LITERAL().GetText()).To(Equal("100"))
				Expect(numLit.IDENTIFIER().GetText()).To(Equal("psi"))
			})

			It("Should NOT parse unit when separated by space", func() {
				expr := mustParseExpression("100")
				literal := getPrimaryLiteral(expr)
				numLit := literal.NumericLiteral()
				Expect(numLit).NotTo(BeNil())
				Expect(numLit.INTEGER_LITERAL().GetText()).To(Equal("100"))
				Expect(numLit.IDENTIFIER()).To(BeNil())
			})
		})

		Context("Binary Operations", func() {
			It("Should parse addition", func() {
				expr := mustParseExpression("2 + 3")
				additive := getAdditiveExpression(expr)

				Expect(additive.AllMultiplicativeExpression()).To(HaveLen(2))
				Expect(additive.PLUS(0)).NotTo(BeNil())
			})

			It("Should parse multiplication with correct precedence", func() {
				expr := mustParseExpression("2 + 3 * 4")
				additive := getAdditiveExpression(expr)
				// Should be parsed as 2 + (3 * 4)
				Expect(additive.AllMultiplicativeExpression()).To(HaveLen(2))
				// First term is just "2"
				first := additive.MultiplicativeExpression(0)
				Expect(first.AllUnaryExpression()).To(HaveLen(1))
				// Second term is "3 * 4"
				second := additive.MultiplicativeExpression(1)
				Expect(second.AllUnaryExpression()).To(HaveLen(2))
				Expect(second.STAR(0)).NotTo(BeNil())
			})

			It("Should parse exponentiation with right associativity", func() {
				expr := mustParseExpression("2 ^ 3 ^ 2")
				// Should be parsed as 2 ^ (3 ^ 2)
				power := getPowerExpression(expr)
				Expect(power).NotTo(BeNil())
				Expect(power.CARET()).NotTo(BeNil())
				// The right side should be another power expression
				rightPower := power.UnaryExpression().PowerExpression()
				Expect(rightPower).NotTo(BeNil())
				Expect(rightPower.CARET()).NotTo(BeNil())
			})
		})

		Context("Unary Operations", func() {
			It("Should parse unary minus", func() {
				expr := mustParseExpression("-42")
				unary := getUnaryExpression(expr)
				Expect(unary.MINUS()).NotTo(BeNil())
				Expect(unary.UnaryExpression().GetText()).To(Equal("42"))
			})

			It("Should parse logical NOT", func() {
				expr := mustParseExpression("not true")
				unary := getUnaryExpression(expr)
				Expect(unary.NOT()).NotTo(BeNil())
			})
		})

		Context("Series", func() {
			It("Should parse series literals", func() {
				expr := mustParseExpression("[1, 2, 3]")
				literal := getPrimaryLiteral(expr)
				Expect(literal.SeriesLiteral()).NotTo(BeNil())
				series := literal.SeriesLiteral()
				Expect(series.LBRACKET()).NotTo(BeNil())
				Expect(series.RBRACKET()).NotTo(BeNil())
				Expect(series.ExpressionList()).NotTo(BeNil())
				Expect(series.ExpressionList().AllExpression()).To(HaveLen(3))
			})

			It("Should parse array indexing", func() {
				expr := mustParseExpression("data[0]")
				postfix := getPostfixExpression(expr)
				Expect(
					postfix.PrimaryExpression().IDENTIFIER().GetText(),
				).To(Equal("data"))
				Expect(postfix.AllIndexOrSlice()).To(HaveLen(1))
				index := postfix.IndexOrSlice(0)
				Expect(index.LBRACKET()).NotTo(BeNil())
				Expect(index.RBRACKET()).NotTo(BeNil())
				Expect(index.AllExpression()).To(HaveLen(1))
			})

			It("Should parse array slicing", func() {
				expr := mustParseExpression("data[1:3]")
				postfix := getPostfixExpression(expr)
				index := postfix.IndexOrSlice(0)
				Expect(index.COLON()).NotTo(BeNil())
				Expect(index.AllExpression()).To(HaveLen(2))
			})
		})

		Context("Type Casting", func() {
			It("Should parse type casts", func() {
				expr := mustParseExpression("f32(42)")
				primary := parser.GetPrimaryExpression(expr)
				Expect(primary.TypeCast()).NotTo(BeNil())
				cast := primary.TypeCast()
				Expect(
					cast.Type_().PrimitiveType().NumericType().FloatType().F32(),
				).NotTo(BeNil())
				Expect(cast.Expression().GetText()).To(Equal("42"))
			})
		})
	})

	Describe("Export", func() {
		It("Should parse an exported function", func() {
			prog := mustParseProgram(`export func f() {}`)
			item := prog.TopLevelItem(0)
			Expect(item.EXPORT()).NotTo(BeNil())
			Expect(item.FunctionDeclaration().IDENTIFIER().GetText()).To(Equal("f"))
		})

		It("Should parse an exported sequence", func() {
			prog := mustParseProgram(`export sequence s() { stage a {} }`)
			item := prog.TopLevelItem(0)
			Expect(item.EXPORT()).NotTo(BeNil())
			Expect(item.SequenceDeclaration().IDENTIFIER().GetText()).To(Equal("s"))
		})

		It("Should parse an exported stage", func() {
			prog := mustParseProgram(`export stage s() {}`)
			item := prog.TopLevelItem(0)
			Expect(item.EXPORT()).NotTo(BeNil())
			Expect(item.StageDeclaration().IDENTIFIER().GetText()).To(Equal("s"))
		})

		It("Should parse an exported variable", func() {
			prog := mustParseProgram(`export x := 1`)
			item := prog.TopLevelItem(0)
			Expect(item.EXPORT()).NotTo(BeNil())
			local := item.VariableDeclaration().LocalVariable()
			Expect(local.IDENTIFIER().GetText()).To(Equal("x"))
		})

		It("Should leave export nil on a plain declaration", func() {
			prog := mustParseProgram(`func f() {}`)
			Expect(prog.TopLevelItem(0).EXPORT()).To(BeNil())
		})

		DescribeTable("Should reject export on other items",
			func(code, want string) {
				Expect(parser.Parse(code)).Error().
					To(MatchError(ContainSubstring(want)))
			},
			Entry("import", "export import time", "at input 'export import'"),
			Entry("authority", "export authority 255", "at input 'export authority'"),
			Entry("flow", "export trig -> out", "at input 'trig ->'"),
		)
	})

	Describe("Authority", func() {
		It("Should parse simple authority declaration", func() {
			prog := mustParseProgram(`authority 200`)
			Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			authBlock := prog.TopLevelItem(0).AuthorityBlock()
			Expect(authBlock).NotTo(BeNil())
			Expect(authBlock.INTEGER_LITERAL()).NotTo(BeNil())
			Expect(authBlock.INTEGER_LITERAL().GetText()).To(Equal("200"))
		})

		It("Should parse grouped authority with default only", func() {
			prog := mustParseProgram(`authority (200)`)
			Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			authBlock := prog.TopLevelItem(0).AuthorityBlock()
			Expect(authBlock).NotTo(BeNil())
			entries := authBlock.AllAuthorityEntry()
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].IDENTIFIER()).To(BeNil())
			Expect(entries[0].INTEGER_LITERAL().GetText()).To(Equal("200"))
		})

		It("Should parse grouped authority with channel overrides", func() {
			prog := mustParseProgram(`authority (200 valve 100 vent 150)`)
			Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			authBlock := prog.TopLevelItem(0).AuthorityBlock()
			Expect(authBlock).NotTo(BeNil())
			entries := authBlock.AllAuthorityEntry()
			Expect(entries).To(HaveLen(3))
			Expect(entries[0].IDENTIFIER()).To(BeNil())
			Expect(entries[0].INTEGER_LITERAL().GetText()).To(Equal("200"))
			Expect(entries[1].IDENTIFIER()).NotTo(BeNil())
			Expect(entries[1].IDENTIFIER().GetText()).To(Equal("valve"))
			Expect(entries[1].INTEGER_LITERAL().GetText()).To(Equal("100"))
			Expect(entries[2].IDENTIFIER()).NotTo(BeNil())
			Expect(entries[2].IDENTIFIER().GetText()).To(Equal("vent"))
			Expect(entries[2].INTEGER_LITERAL().GetText()).To(Equal("150"))
		})

		It("Should parse authority before function declarations", func() {
			prog := mustParseProgram(`
authority 200
func test() {}`)
			Expect(prog.AllTopLevelItem()).To(HaveLen(2))
			Expect(prog.TopLevelItem(0).AuthorityBlock()).NotTo(BeNil())
			Expect(prog.TopLevelItem(1).FunctionDeclaration()).NotTo(BeNil())
		})

		It("Should parse empty grouped authority", func() {
			prog := mustParseProgram(`authority ()`)
			authBlock := prog.TopLevelItem(0).AuthorityBlock()
			Expect(authBlock).NotTo(BeNil())
			Expect(authBlock.AllAuthorityEntry()).To(BeEmpty())
		})
	})

	Describe("Functions", func() {
		It("Should parse basic function declaration", func() {
			prog := mustParseProgram(`
func add() {x f64, y f64} f64 {
    return x + y
}`)

			Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(funcDecl).NotTo(BeNil())

			Expect(funcDecl.FUNC()).NotTo(BeNil())
			Expect(funcDecl.IDENTIFIER().GetText()).To(Equal("add"))

			params := funcDecl.TriggerList()
			Expect(params).NotTo(BeNil())
			Expect(params.AllTrigger()).To(HaveLen(2))

			Expect(params.Trigger(0).IDENTIFIER().GetText()).To(Equal("x"))
			Expect(
				params.Trigger(0).
					Type_().
					PrimitiveType().
					NumericType().
					FloatType().
					F64(),
			).NotTo(BeNil())

			returnType := funcDecl.OutputType()
			Expect(returnType).NotTo(BeNil())
			Expect(
				returnType.Type_().PrimitiveType().NumericType().FloatType().F64(),
			).NotTo(BeNil())

			block := funcDecl.Block()
			Expect(block).NotTo(BeNil())
			Expect(block.AllStatement()).To(HaveLen(1))

			returnStmt := block.Statement(0).ReturnStatement()
			Expect(returnStmt).NotTo(BeNil())
			Expect(returnStmt.RETURN()).NotTo(BeNil())
			Expect(returnStmt.Expression().GetText()).To(Equal("x+y"))
		})

		It("Should parse function with channel parameters", func() {
			prog := mustParseProgram(`
func process() {input chan f64, output chan f64} {
    value := input
    output = value
}`)

			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			params := funcDecl.TriggerList()

			// First parameter: input chan f64
			param1 := params.Trigger(0)
			Expect(param1.IDENTIFIER().GetText()).To(Equal("input"))
			Expect(param1.Type_().ChannelType().CHAN()).NotTo(BeNil())
			Expect(
				param1.Type_().
					ChannelType().
					PrimitiveType().
					NumericType().
					FloatType().
					F64(),
			).NotTo(BeNil())

			// Second parameter: output chan f64
			param2 := params.Trigger(1)
			Expect(param2.IDENTIFIER().GetText()).To(Equal("output"))
			Expect(param2.Type_().ChannelType().CHAN()).NotTo(BeNil())
		})

		It("Should parse inputs in parens and triggers in braces", func() {
			prog := mustParseProgram(`
func scale(factor f64) {value f64} f64 {
    return value * factor
}`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			inputs := funcDecl.InputList()
			Expect(inputs.AllInput()).To(HaveLen(1))
			Expect(inputs.Input(0).IDENTIFIER().GetText()).To(Equal("factor"))
			triggers := funcDecl.TriggerList()
			Expect(triggers.AllTrigger()).To(HaveLen(1))
			Expect(triggers.Trigger(0).IDENTIFIER().GetText()).To(Equal("value"))
		})

		It("Should parse a declaration without triggers", func() {
			prog := mustParseProgram(`func tick() { x := 1 }`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(funcDecl.InputList()).To(BeNil())
			Expect(funcDecl.LBRACE()).To(BeNil())
			Expect(funcDecl.TriggerList()).To(BeNil())
			Expect(funcDecl.Block().AllStatement()).To(HaveLen(1))
		})

		It("Should parse empty trigger braces before the body", func() {
			prog := mustParseProgram(`func tick() {} {}`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(funcDecl.LBRACE()).NotTo(BeNil())
			Expect(funcDecl.TriggerList()).To(BeNil())
			Expect(funcDecl.Block()).NotTo(BeNil())
		})

		It("Should parse an output type without triggers", func() {
			prog := mustParseProgram(`func one() f64 { return 1.0 }`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(funcDecl.LBRACE()).To(BeNil())
			Expect(funcDecl.OutputType()).NotTo(BeNil())
			Expect(funcDecl.Block().AllStatement()).To(HaveLen(1))
		})

		It("Should take the last block as the body", func() {
			prog := mustParseProgram(`func f(x f64) {y f64} { return x }`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(funcDecl.InputList().AllInput()).To(HaveLen(1))
			Expect(funcDecl.TriggerList().AllTrigger()).To(HaveLen(1))
			Expect(funcDecl.Block().AllStatement()).To(HaveLen(1))
		})

		It("Should parse multiple outputs after the trigger braces", func() {
			prog := mustParseProgram(`
func split() {value f64} (high f64, low f64) {
    high = value
}`)
			funcDecl := prog.TopLevelItem(0).FunctionDeclaration()
			outputs := funcDecl.OutputType().MultiOutputBlock().AllNamedOutput()
			Expect(outputs).To(HaveLen(2))
		})

		DescribeTable("Should reject inputs outside parens",
			func(code, message string) {
				Expect(parser.Parse(code)).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"missing input parens",
				"func f {x f64} f64 { return x }",
				"1:7 error [E1000]: syntax error: mismatched input '{' expecting '('",
			),
			Entry(
				"inputs in braces",
				"func f{x f64} (y f64) f64 { return x }",
				"1:6 error [E1000]: syntax error: mismatched input '{' expecting '('",
			),
		)
	})

	Describe("Tasks", func() {
		It("Should parse function with input block", func() {
			prog := mustParseProgram(`
func controller(
    setpoint f64,
    sensor chan f64,
    actuator chan f64
) {enable u8} {
    error := setpoint - sensor
    actuator = error
}`)

			taskDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(taskDecl).NotTo(BeNil())

			Expect(taskDecl.FUNC()).NotTo(BeNil())
			Expect(taskDecl.IDENTIFIER().GetText()).To(Equal("controller"))

			// Inputs
			Expect(taskDecl.InputList()).NotTo(BeNil())
			Expect(taskDecl.InputList().AllInput()).To(HaveLen(3))

			// Triggers
			triggers := taskDecl.TriggerList()
			Expect(triggers).NotTo(BeNil())
			Expect(triggers.AllTrigger()).To(HaveLen(1))
			Expect(triggers.Trigger(0).IDENTIFIER().GetText()).To(Equal("enable"))

			// Raw
			block := taskDecl.Block()
			Expect(block).NotTo(BeNil())
			Expect(block.AllStatement()).To(HaveLen(2))
		})

		It("Should parse function with return type", func() {
			prog := mustParseProgram(`
func doubler(
    input chan f64,
) f64 {
    return (input) * 2
}`)

			taskDecl := prog.TopLevelItem(0).FunctionDeclaration()

			returnType := taskDecl.OutputType()
			Expect(returnType).NotTo(BeNil())
			Expect(
				returnType.Type_().PrimitiveType().NumericType().FloatType().F64(),
			).NotTo(BeNil())
		})
	})

	Describe("Inter-func Flow", func() {
		It("Should parse simple channel to funcflow", func() {
			prog := mustParseProgram(`sensor -> controller() -> actuator`)

			flow := prog.TopLevelItem(0).FlowStatement()
			Expect(flow).NotTo(BeNil())

			// First node: sensor channel
			node1 := flow.FlowNode(0)
			Expect(node1.Identifier()).NotTo(BeNil())
			Expect(node1.Identifier().IDENTIFIER().GetText()).To(Equal("sensor"))

			// Second node: controller{}
			node2 := flow.FlowNode(1)
			Expect(node2.Function()).NotTo(BeNil())
			Expect(node2.Function().IDENTIFIER().GetText()).To(Equal("controller"))

			// Third node: actuator
			node3 := flow.FlowNode(2)
			Expect(node3.Identifier()).NotTo(BeNil())
			Expect(node3.Identifier().IDENTIFIER().GetText()).To(Equal("actuator"))
		})

		It("Should parse func invocation with named input", func() {
			prog := mustParseProgram(`
controller(
    setpoint=100,
    sensor=temp_sensor,
    period=100ms
) -> output`)

			flow := prog.TopLevelItem(0).FlowStatement()
			node := flow.FlowNode(0)
			invocation := node.Function()

			Expect(invocation.IDENTIFIER().GetText()).To(Equal("controller"))

			// Input values
			input := invocation.InputValues()
			Expect(input).NotTo(BeNil())
			Expect(input.NamedInputValues()).NotTo(BeNil())
			Expect(input.NamedInputValues().AllNamedInputValue()).To(HaveLen(3))
		})

		It("Should parse func invocation with anonymous input", func() {
			prog := mustParseProgram(`any(ox_pt_1, ox_pt_2) -> average() -> ox_pt_avg`)

			flow := prog.TopLevelItem(0).FlowStatement()
			node := flow.FlowNode(0)
			invocation := node.Function()

			Expect(invocation.IDENTIFIER().GetText()).To(Equal("any"))

			// Anonymous input values
			input := invocation.InputValues()
			Expect(input).NotTo(BeNil())
			Expect(input.AnonymousInputValues()).NotTo(BeNil())
			Expect(input.AnonymousInputValues().AllExpression()).To(HaveLen(2))

			// Check the second node also has func invocation
			node2 := flow.FlowNode(1)
			Expect(node2.Function()).NotTo(BeNil())
			Expect(node2.Function().IDENTIFIER().GetText()).To(Equal("average"))
		})

		It("Should parse func invocation with anonymous input in flow", func() {
			prog := mustParseProgram(`
func average() {first chan f64, second chan f64} chan f64 {
    return (first + second) / 2
}

any(ox_pt_1, ox_pt_2) -> average() -> ox_pt_avg`)

			// Check func declaration
			taskDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(taskDecl).NotTo(BeNil())

			// Check flow statement
			flow := prog.TopLevelItem(1).FlowStatement()
			node := flow.FlowNode(0)
			invocation := node.Function()

			// Verify anonymous input
			input := invocation.InputValues()
			Expect(input).NotTo(BeNil())
			Expect(input.AnonymousInputValues()).NotTo(BeNil())

			exprs := input.AnonymousInputValues().AllExpression()
			Expect(exprs).To(HaveLen(2))

			// First expression should be ox_pt_1
			expr1 := parser.GetPrimaryExpression(exprs[0])
			Expect(expr1.IDENTIFIER().GetText()).To(Equal("ox_pt_1"))

			// Second expression should be ox_pt_2
			expr2 := parser.GetPrimaryExpression(exprs[1])
			Expect(expr2.IDENTIFIER().GetText()).To(Equal("ox_pt_2"))
		})

		It("Should parse expression in flow", func() {
			prog := mustParseProgram(`ox_pt_1 > 100 -> alarm()`)

			flow := prog.TopLevelItem(0).FlowStatement()
			node := flow.FlowNode(0)

			Expect(node.Expression().GetText()).To(Equal("ox_pt_1>100"))
			relational := getRelationalExpression(node.Expression())
			Expect(relational.GT(0)).NotTo(BeNil())
		})

		It("Should parse empty input in flow chains", func() {
			prog := mustParseProgram(`
func average() {first chan f64, second chan f64} chan f64 {
    return (first + second) / 2
}

any(ox_pt_1, ox_pt_2) -> average() -> ox_pt_avg`)

			// Check func declaration
			taskDecl := prog.TopLevelItem(0).FunctionDeclaration()
			Expect(taskDecl).NotTo(BeNil())

			// Check flow statement
			flow := prog.TopLevelItem(1).FlowStatement()

			// Check first func invocation (any)
			node1 := flow.FlowNode(0)
			Expect(node1.Function()).NotTo(BeNil())
			Expect(node1.Function().IDENTIFIER().GetText()).To(Equal("any"))

			// Check middle func invocation (average with empty input)
			node2 := flow.FlowNode(1)
			Expect(node2.Function()).NotTo(BeNil())
			Expect(node2.Function().IDENTIFIER().GetText()).To(Equal("average"))

			// Verify average has empty input
			avgInput := node2.Function().InputValues()
			Expect(avgInput).NotTo(BeNil())
			Expect(avgInput.CALL_LPAREN()).NotTo(BeNil())
			Expect(avgInput.RPAREN()).NotTo(BeNil())
			Expect(avgInput.NamedInputValues()).To(BeNil())
			Expect(avgInput.AnonymousInputValues()).To(BeNil())

			// Check final node (channel)
			node3 := flow.FlowNode(2)
			Expect(node3.Identifier()).NotTo(BeNil())
			Expect(node3.Identifier().IDENTIFIER().GetText()).To(Equal("ox_pt_avg"))
		})

		It("Should fail parsing mixed named and anonymous input values", func() {
			// Note: 'stage' is now a reserved keyword, so we use a different function
			// name
			Expect(
				parser.Parse(`myfunc(ox_pt_1, second: ox_pt_2) -> output`),
			).Error().
				To(MatchError(ContainSubstring("1:22 error [E1000]: syntax error: no viable alternative")))
		})

		It("Should parse a name touching its paren as a function node", func() {
			prog := mustParseProgram(`sensor -> filter(50.0) -> out`)
			Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
			Expect(nodes).To(HaveLen(3))
			fn := nodes[1].Function()
			Expect(fn).NotTo(BeNil())
			values := fn.InputValues().AnonymousInputValues().AllExpression()
			Expect(values).To(HaveLen(1))
		})

		It("Should read a name and a paren on the next line as two items", func() {
			prog := mustParseProgram("sensor -> filter\n(50.0) -> out")
			items := prog.AllTopLevelItem()
			Expect(items).To(HaveLen(2))
			first := items[0].FlowStatement().AllFlowNode()
			Expect(first).To(HaveLen(2))
			Expect(first[1].Identifier().IDENTIFIER().GetText()).To(Equal("filter"))
			second := items[1].FlowStatement().AllFlowNode()
			Expect(second[0].Expression().GetText()).To(Equal("(50.0)"))
		})

		DescribeTable(
			"Should reject a space between a name and its paren",
			func(code, position string) {
				Expect(parser.Parse(code)).Error().To(MatchError(
					Equal(position + " error [E1004]: space before '('"),
				))
			},
			Entry("function declaration",
				"func greet (text str) str {\n    return text\n}", "1:10"),
			Entry("function declaration with a new line",
				"func greet\n(text str) str {\n    return text\n}", "1:10"),
			Entry("function declaration with no parameters", "func tick () {}", "1:9"),
			Entry("sequence declaration",
				"sequence main (x str) { stage a { } }", "1:13"),
			Entry("stage declaration", "stage hold (x str) { }", "1:10"),
			Entry("stage declaration with a new line",
				"stage hold\n(x str) { }", "1:10"),
			Entry("call in a function",
				"func f() i64 {\n    return twice (2)\n}", "2:16"),
			Entry(
				"call with a tab",
				"func f() i64 {\n    return twice\t(2)\n}",
				"2:16",
			),
			Entry("call of a module member",
				"func f() f64 {\n    return math.abs (x)\n}", "2:19"),
			Entry("function in a flow", `tick -> greet ("hello") -> log`, "1:13"),
			Entry(
				"function at the start of a program",
				`greet ("hello") -> log`,
				"1:5",
			),
			Entry("function with a named value in a flow",
				"time.interval (period=1s) -> tick", "1:13"),
			Entry("member named as a keyword in a flow",
				"sensor -> stable.for (1s) -> out", "1:20"),
			Entry("sequence in a flow", `tick => main ("a")`, "1:12"),
			Entry("channel before a second item in a stage",
				"stage a() {\n    1 -> valve (p > 5) => next\n}", "2:14"),
		)

		DescribeTable("Should accept a space before a paren that follows no name",
			func(code string) { mustParseProgram(code) },
			Entry("output list", "func f() (a f64, b f64) {\n    a = 1.0\n}"),
			Entry("condition", "func f() {\n    if (x > 1) {\n    }\n}"),
			Entry("cast", "func f() f64 {\n    return f64 (x)\n}"),
			Entry("operator", "func f() u8 {\n    return a and (b)\n}"),
			Entry("import block", "import (\n    time\n    math\n)"),
		)

		It("Should give each space before a paren its own error", func() {
			_, diag := parser.Parse("func f (x i64) i64 {\n    return twice (x)\n}")
			Expect(*diag).To(HaveLen(2))
		})

		It("Should attach a fix that removes the space", func() {
			_, diag := parser.Parse("func greet  (text str) str {\n    return text\n}")
			gap := protocol.Range{
				Start: protocol.Position{Line: 0, Character: 10},
				End:   protocol.Position{Line: 0, Character: 12},
			}
			Expect((*diag)[0].Range).To(Equal(gap))
			Expect((*diag)[0].Fixes).To(HaveLen(1))
			Expect((*diag)[0].Fixes[0].Title).To(Equal("Remove the space before `(`"))
			Expect((*diag)[0].Fixes[0].Edits).To(Equal(
				[]protocol.TextEdit{{Range: gap, NewText: ""}},
			))
		})

		It("Should attach a fix that removes a new line in a declaration", func() {
			_, diag := parser.Parse(
				"func greet\n  (text str) str {\n    return text\n}",
			)
			Expect((*diag)[0].Fixes[0].Edits[0].Range).To(Equal(protocol.Range{
				Start: protocol.Position{Line: 0, Character: 10},
				End:   protocol.Position{Line: 1, Character: 2},
			}))
		})

		It("Should attach no fix when a comment sits before the paren", func() {
			_, diag := parser.Parse(
				"func greet /* in */ (text str) str {\n    return text\n}",
			)
			Expect(*diag).To(HaveLen(1))
			Expect((*diag)[0].Fixes).To(BeEmpty())
		})

		It("Should leave an empty list after a space to its own error", func() {
			mustParseProgram("sequence main () { stage a { } }")
			mustParseProgram("stage hold () { }")
		})

		It("Should give the position of a space in the body of a calculation", func() {
			body := "return twice (2)"
			_, diag := parser.ParseBody(body)
			Expect(parser.UnwrapDiagnostics(diag, body)).To(MatchError(
				Equal("1:12 error [E1004]: space before '('"),
			))
		})

		It("Should start a top-level item at a paren after an expression", func() {
			prog := mustParseProgram("a -> b + 1\n(len(ch)) -> out")
			Expect(prog.AllTopLevelItem()).To(HaveLen(2))
		})

		It("Should start a stage item at a paren after an expression", func() {
			prog := mustParseProgram("stage a() {\n  p > limit\n  (p > 5) => next\n}")
			body := prog.TopLevelItem(0).StageDeclaration().Body()
			Expect(body.AllBodyItem()).To(HaveLen(2))
		})

		It("Should start a statement at a paren after a name", func() {
			block := MustSucceed(parser.ParseBlock("{\n  n := twice\n  (2)\n}"))
			Expect(block.AllStatement()).To(HaveLen(2))
		})

		It("Should parse a dotted name touching its paren as a function node", func() {
			prog := mustParseProgram(`time.interval(1s) -> tick`)
			nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
			Expect(nodes[0].Function()).NotTo(BeNil())
			Expect(parser.FunctionName(nodes[0].Function())).To(Equal("time.interval"))
		})

		It("Should parse a bare call as a function node", func() {
			prog := mustParseProgram(`len(ch) -> out`)
			nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
			Expect(nodes[0].Function()).NotTo(BeNil())
		})

		It("Should parse a call inside a larger expression as an expression", func() {
			prog := mustParseProgram(`len(ch) * 2 -> out`)
			nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
			Expect(nodes[0].Function()).To(BeNil())
			Expect(nodes[0].Expression().GetText()).To(Equal("len(ch)*2"))
		})

		It("Should parse a parenthesized call as an expression", func() {
			prog := mustParseProgram(`(len(ch)) -> out`)
			nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
			Expect(nodes[0].Function()).To(BeNil())
			Expect(nodes[0].Expression().GetText()).To(Equal("(len(ch))"))
		})

		It("Should parse a stage item call as a function", func() {
			prog := mustParseProgram(`stage s() { time.wait(2s) }`)
			body := prog.TopLevelItem(0).StageDeclaration().Body()
			Expect(body.BodyItem(0).SingleInvocation().Function()).NotTo(BeNil())
		})

		It("Should reject the brace instantiation form", func() {
			Expect(parser.Parse(`sensor -> scale{factor=2.0} -> out`)).Error().
				To(MatchError(ContainSubstring("1:22 error [E1000]: syntax error: mismatched input '=' expecting ':'")))
		})

		DescribeTable("CalleeTouchesParen",
			func(code string, want bool) {
				stream := antlr.NewCommonTokenStream(
					parser.NewLexer(code, parser.Config{}),
					antlr.TokenDefaultChannel,
				)
				Expect(parser.NewArcParser(stream).CalleeTouchesParen()).To(Equal(want))
			},
			Entry("bare name touching", "filter(50.0)", true),
			Entry("bare name apart", "filter (50.0)", false),
			Entry("dotted name touching", "time.interval(1s)", true),
			Entry("dotted name apart", "time.interval (1s)", false),
			Entry("no paren", "filter -> out", false),
		)
	})

	Describe("Statements", func() {
		Context("Variable Declarations", func() {
			It("Should parse local variable declaration", func() {
				stmt := mustParseStatement("x := 42")

				varDecl := stmt.VariableDeclaration()
				Expect(varDecl).NotTo(BeNil())

				local := varDecl.LocalVariable()
				Expect(local).NotTo(BeNil())
				Expect(local.IDENTIFIER().GetText()).To(Equal("x"))
				Expect(local.DECLARE()).NotTo(BeNil())
				Expect(local.Expression().GetText()).To(Equal("42"))
			})

			It("Should parse named arguments in the call of a declaration", func() {
				stmt := mustParseStatement("a := fill(valve=valve_cmd, limit=50.0)")
				local := stmt.VariableDeclaration().LocalVariable()
				_, call := parser.ExpressionCall(local.Expression())
				Expect(call).NotTo(BeNil())
				Expect(call.ArgumentList()).To(BeNil())
				Expect(call.NamedInputValues().AllNamedInputValue()).To(HaveLen(2))
			})

			It("Should fail on named and positional arguments in one call", func() {
				Expect(parser.ParseExpression("fill(50.0, valve=valve_cmd)")).Error().
					To(MatchError(ContainSubstring("syntax error")))
			})

			It("Should parse typed variable declaration", func() {
				stmt := mustParseStatement("voltage f32 := 3.3")

				local := stmt.VariableDeclaration().LocalVariable()
				Expect(local.IDENTIFIER().GetText()).To(Equal("voltage"))
				Expect(local.Type_()).NotTo(BeNil())
				Expect(
					local.Type_().PrimitiveType().NumericType().FloatType().F32(),
				).NotTo(BeNil())
			})

			It("Should parse stateful variable declaration", func() {
				stmt := mustParseStatement("total $= 0")

				stateful := stmt.VariableDeclaration().StatefulVariable()
				Expect(stateful).NotTo(BeNil())
				Expect(stateful.IDENTIFIER().GetText()).To(Equal("total"))
				Expect(stateful.STATE_DECLARE()).NotTo(BeNil())
			})
		})

		Context("Variable Assignment", func() {
			It("Should parse assignment to existing variable", func() {
				stmt := mustParseStatement("x = 10")

				assignment := stmt.Assignment()
				Expect(assignment).NotTo(BeNil())
				Expect(assignment.IDENTIFIER().GetText()).To(Equal("x"))
				Expect(assignment.ASSIGN()).NotTo(BeNil())
				Expect(assignment.Expression().GetText()).To(Equal("10"))
			})

			It("Should parse assignment with complex expression", func() {
				stmt := mustParseStatement("total = total + 1")

				assignment := stmt.Assignment()
				Expect(assignment).NotTo(BeNil())
				Expect(assignment.IDENTIFIER().GetText()).To(Equal("total"))
				Expect(assignment.ASSIGN()).NotTo(BeNil())

				// Check the expression is an addition
				expr := assignment.Expression()
				additive := getAdditiveExpression(expr)
				Expect(additive.PLUS(0)).NotTo(BeNil())
			})

			It("Should distinguish between declaration and assignment", func() {
				// Declaration with :=
				declStmt := mustParseStatement("x := 5")
				Expect(declStmt.VariableDeclaration()).NotTo(BeNil())
				Expect(declStmt.Assignment()).To(BeNil())

				// Assignment with =
				assignStmt := mustParseStatement("x = 10")
				Expect(assignStmt.Assignment()).NotTo(BeNil())
				Expect(assignStmt.VariableDeclaration()).To(BeNil())
			})

			It(
				"Should distinguish between stateful declaration and assignment",
				func() {
					// Stateful declaration with $=
					declStmt := mustParseStatement("count $= 0")
					Expect(declStmt.VariableDeclaration()).NotTo(BeNil())
					Expect(
						declStmt.VariableDeclaration().StatefulVariable(),
					).NotTo(BeNil())
					Expect(declStmt.Assignment()).To(BeNil())

					// Assignment to stateful variable with =
					assignStmt := mustParseStatement("count = count + 1")
					Expect(assignStmt.Assignment()).NotTo(BeNil())
					Expect(assignStmt.VariableDeclaration()).To(BeNil())
				},
			)
		})

		Context("Channel write", func() {
			DescribeTable("Should give the value and the target of a write",
				func(source, value, target string) {
					stmt := mustParseStatement(source)
					expr, id, ok := parser.ChannelWrite(stmt)
					Expect(ok).To(BeTrue())
					Expect(expr.GetText()).To(Equal(value))
					Expect(parser.IdentifierName(id).String()).To(Equal(target))
				},
				Entry("a name", "x + 1 -> out", "x+1", "out"),
				Entry("a quoted name", "x -> 'rig.tank 1'", "x", "rig.tank 1"),
				Entry("a dotted name", "x -> t.vlv", "x", "t.vlv"),
				Entry("a negative value", "-1 -> out", "-1", "out"),
				Entry("a call", "f(x) -> out", "f(x)", "out"),
				Entry("a target on the next line", "x\n-> out", "x", "out"),
			)

			DescribeTable("Should read a line of a body",
				func(body string, statements ...string) {
					block := MustSucceed(parser.ParseBlock("{\n" + body + "\n}"))
					Expect(lo.Map(
						block.AllStatement(),
						func(s parser.IStatementContext, _ int) string { return s.GetText() },
					)).To(Equal(statements))
				},
				Entry("with a negative write under a call",
					"f()\n-1 -> out", "f()", "-1->out"),
				Entry("with a write of a series under a call",
					"f()\n[1, 2] -> out", "f()", "[1,2]->out"),
				Entry("with a write of one element under a call",
					"f(x)\n[1] -> out", "f(x)", "[1]->out"),
				Entry("with a write that ends on a later line",
					"f()\n[\n1,\n-2\n]\n-> out", "f()", "[1,-2]->out"),
				Entry("with a write that continues at an operator",
					"f()\n-x\n+ 1 -> out", "f()", "-x+1->out"),
				Entry("with a write under a comment",
					"f() // a\n// b\n-1 -> out", "f()", "-1->out"),
				Entry("with a write under a comment that ends on its line",
					"f() /* a\n*/-1 -> out", "f()", "-1->out"),
				Entry(
					"with a write under each other statement",
					"y := x\n-1 -> a\ny = 2\n[1] -> a\ny += x\n-1 -> a\nbreak\n-1 -> a",
					"y:=x",
					"-1->a",
					"y=2",
					"[1]->a",
					"y+=x",
					"-1->a",
					"break",
					"-1->a",
				),
				Entry("with a write in a nested block",
					"if x {\nf()\n-1 -> a\n}\n-2 -> a", "ifx{f()\n-1->a}", "-2->a"),
				Entry("with a write under a line that starts with '-'",
					"y := x\n-1\n-2 -> a", "y:=x-1", "-2->a"),

				// These lines read as before `->` was a statement.
				Entry("that starts with '-' and is no write", "y := x\n-1", "y:=x-1"),
				Entry("that starts with '-' under a call", "f()\n-1", "f()-1"),
				Entry("that starts with '[' and is no write", "y := s\n[0]", "y:=s[0]"),
				Entry("that starts with '-' above a write",
					"y := x\n-1\n2 -> a", "y:=x-1", "2->a"),
				Entry("that starts with '-' above an assignment",
					"y := x\n-1\nz = 2", "y:=x-1", "z=2"),
				Entry("that ends with '-'", "f() -\n1 -> out", "f()-1->out"),
				Entry("in parentheses", "(f()\n-1) -> out", "(f()-1)->out"),
				Entry("in the inputs of a call", "f(x\n-1) -> out", "f(x-1)->out"),
			)

			DescribeTable("Should reject a value that a write seems to continue",
				func(body, fixed string) {
					_, diag := parser.ParseBlock("{\n" + body + " -> out\n}")
					Expect(*diag).To(HaveLen(1))
					d := (*diag)[0]
					Expect(d.Message).To(ContainSubstring("this value has no effect"))
					Expect(d.Range.Start).To(Equal(protocol.Position{Line: 1}))
					Expect(d.Fixes).To(HaveLen(1))
					lines := strings.Split(body, "\n")
					for _, e := range slices.Backward(d.Fixes[0].Edits) {
						line := &lines[e.Range.Start.Line-1]
						at := e.Range.Start.Character
						*line = (*line)[:at] + e.NewText + (*line)[at:]
					}
					Expect(strings.Join(lines, "\n")).To(Equal(fixed))
					MustSucceed(parser.ParseBlock("{\n" + fixed + " -> out\n}"))
				},
				Entry("at a '-'", "x * gain\n- offset", "(x * gain\n- offset)"),
				Entry("at a '-' after a call in a value",
					"f(x) + 1\n- y * 2", "(f(x) + 1\n- y * 2)"),
				Entry("at a '['", "s\n[1]", "(s\n[1])"),
			)

			It("Should reject such a value in a nested block of a function", func() {
				Expect(parser.Parse("func f() {\nif x {\na\n- b -> out\n}\n}")).Error().
					To(MatchError(ContainSubstring("this value has no effect")))
			})

			// Old programs hold these, so they keep their meaning. A channel name ends
			// a
			// flow, and a call does not.
			DescribeTable("Should read a flow outside a function as before",
				func(open, above string, flows ...string) {
					program := MustSucceed(parser.Parse(
						"func f() {v f64} f64 {\nreturn v\n}\n" + open +
							above + "\n-1 -> b\n" +
							strings.Repeat("}\n", strings.Count(open, "{")),
					))
					Expect(flowTexts(program)).To(Equal(flows))
				},
				Entry("at the top level under a flow", "", "x -> a", "x->a", "-1->b"),
				Entry("in a stage under a flow",
					"stage s() {\n", "x -> a", "x->a", "-1->b"),
				Entry("in a sequence under a flow",
					"sequence s() {\n", "x -> a", "x->a", "-1->b"),
				Entry("in a stage under a flow to a call",
					"stage s() {\n", "x -> f()", "x->f()", "-1->b"),
				Entry("in a stage under a call", "stage s() {\n", "f()", "f()-1->b"),
				Entry("in a sequence under a call",
					"sequence s() {\n", "f()", "f()-1->b"),
			)

			DescribeTable("Should give no write for another statement",
				func(source string) {
					_, _, ok := parser.ChannelWrite(mustParseStatement(source))
					Expect(ok).To(BeFalse())
				},
				Entry("an assignment", "x = 1"),
				Entry("an expression", "f(x)"),
			)

			DescribeTable("Should reject", func(source, message string) {
				_, diag := parser.ParseBlock("{\n" + source + "\n}")
				Expect(diag.String()).To(ContainSubstring(message))
			},
				Entry("a chain", "x -> a -> b", "'->'"),
				Entry("a call as the target", "x -> f()", "'('"),
				Entry("a transition", "x => a", "'=>'"),
			)
		})

		Context("Control Flow", func() {
			It("Should parse if statement", func() {
				stmt := mustParseStatement(`if x > 10 {
    y := 20
}`)

				ifStmt := stmt.IfStatement()
				Expect(ifStmt).NotTo(BeNil())
				Expect(ifStmt.IF()).NotTo(BeNil())
				Expect(ifStmt.Expression().GetText()).To(Equal("x>10"))
				Expect(ifStmt.Block().AllStatement()).To(HaveLen(1))
			})

			It("Should parse if-else-if-else chain", func() {
				stmt := mustParseStatement(`if x > 10 {
    y := 20
} else if x > 5 {
    y := 10
} else {
    y := 0
}`)

				ifStmt := stmt.IfStatement()
				Expect(ifStmt.AllElseIfClause()).To(HaveLen(1))
				Expect(ifStmt.ElseClause()).NotTo(BeNil())
			})
		})

		Context("For Loops", func() {
			It("Should parse for with range(1 arg)", func() {
				stmt := mustParseStatement(`for i := range(10) { x := i }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				Expect(forStmt.FOR()).NotTo(BeNil())

				clause := forStmt.ForClause()
				Expect(clause).NotTo(BeNil())
				Expect(clause.AllIDENTIFIER()).To(HaveLen(1))
				Expect(clause.AllIDENTIFIER()[0].GetText()).To(Equal("i"))
				Expect(clause.DECLARE()).NotTo(BeNil())
				Expect(clause.Expression().GetText()).To(Equal("range(10)"))
				Expect(forStmt.Block().AllStatement()).To(HaveLen(1))
			})

			It("Should parse for with range(2 args)", func() {
				stmt := mustParseStatement(`for i := range(5, 10) { x := i }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				clause := forStmt.ForClause()
				Expect(clause.AllIDENTIFIER()).To(HaveLen(1))
				Expect(clause.DECLARE()).NotTo(BeNil())
			})

			It("Should parse for with range(3 args)", func() {
				stmt := mustParseStatement(`for i := range(0, 10, 2) { x := i }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
			})

			It("Should parse for with two identifiers (series iteration)", func() {
				stmt := mustParseStatement(`for i, x := data { y := x }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				clause := forStmt.ForClause()
				Expect(clause.AllIDENTIFIER()).To(HaveLen(2))
				Expect(clause.AllIDENTIFIER()[0].GetText()).To(Equal("i"))
				Expect(clause.AllIDENTIFIER()[1].GetText()).To(Equal("x"))
				Expect(clause.COMMA()).NotTo(BeNil())
				Expect(clause.DECLARE()).NotTo(BeNil())
			})

			It("Should parse conditional (while-style) for loop", func() {
				stmt := mustParseStatement(`for running { x := 1 }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				clause := forStmt.ForClause()
				Expect(clause.Expression().GetText()).To(Equal("running"))
				Expect(clause.DECLARE()).To(BeNil())
			})

			It("Should parse infinite for loop", func() {
				stmt := mustParseStatement(`for { x := 1 }`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				clause := forStmt.ForClause()
				Expect(clause.Expression()).To(BeNil())
				Expect(clause.DECLARE()).To(BeNil())
				Expect(clause.AllIDENTIFIER()).To(BeEmpty())
			})

			It("Should parse break statement", func() {
				stmt := mustParseStatement(`break`)
				Expect(stmt.BreakStatement()).NotTo(BeNil())
				Expect(stmt.BreakStatement().BREAK()).NotTo(BeNil())
			})

			It("Should parse continue statement", func() {
				stmt := mustParseStatement(`continue`)
				Expect(stmt.ContinueStatement()).NotTo(BeNil())
				Expect(stmt.ContinueStatement().CONTINUE()).NotTo(BeNil())
			})

			It("Should parse nested for loops", func() {
				stmt := mustParseStatement(`for i := range(3) {
					for j := range(5) {
						x := i + j
					}
				}`)
				forStmt := stmt.ForStatement()
				Expect(forStmt).NotTo(BeNil())
				block := forStmt.Block()
				Expect(block.AllStatement()).To(HaveLen(1))
				innerFor := block.Statement(0).ForStatement()
				Expect(innerFor).NotTo(BeNil())
			})
		})
	})

	Describe("Comprehensive Tests", func() {
		Context("Complex if-else chains", func() {
			It("Should parse multiple else-if chain", func() {
				stmt := mustParseStatement(`if x > 100 {
					high := true
				} else if x > 75 {
					medium_high := true
				} else if x > 50 {
					medium := true
				} else if x > 25 {
					medium_low := true
				} else if x > 0 {
					low := true
				} else {
					zero := true
				}`)

				ifStmt := stmt.IfStatement()
				Expect(ifStmt).NotTo(BeNil())

				// Check main if condition
				Expect(ifStmt.IF()).NotTo(BeNil())
				mainCond := ifStmt.Expression()
				Expect(mainCond).NotTo(BeNil())
				relational := getRelationalExpression(mainCond)
				Expect(relational.GT(0)).NotTo(BeNil())

				// Verify all else-if clauses
				elseIfClauses := ifStmt.AllElseIfClause()
				Expect(
					elseIfClauses,
				).To(HaveLen(4))
				// There are 4 else-if clauses (last one is just else)

				// Check first else-if: x > 75
				firstElseIf := elseIfClauses[0]
				Expect(firstElseIf.ELSE()).NotTo(BeNil())
				Expect(firstElseIf.IF()).NotTo(BeNil())
				cond1 := getRelationalExpression(firstElseIf.Expression())
				Expect(cond1.GT(0)).NotTo(BeNil())

				// Check each block has statements
				Expect(ifStmt.Block().AllStatement()).To(HaveLen(1))
				Expect(firstElseIf.Block().AllStatement()).To(HaveLen(1))

				// Verify else clause exists
				Expect(ifStmt.ElseClause()).NotTo(BeNil())
				Expect(ifStmt.ElseClause().ELSE()).NotTo(BeNil())
				Expect(ifStmt.ElseClause().Block().AllStatement()).To(HaveLen(1))
			})

			It("Should parse nested if statements", func() {
				stmt := mustParseStatement(`if x > 0 {
					if y > 0 {
						if z > 0 {
							positive := true
						} else {
							z_negative := true
						}
					} else {
						y_negative := true
					}
				} else {
					x_negative := true
				}`)

				// Outer if
				outerIf := stmt.IfStatement()
				Expect(outerIf).NotTo(BeNil())

				// First nested if (y > 0)
				outerBlock := outerIf.Block()
				Expect(outerBlock.AllStatement()).To(HaveLen(1))
				middleIf := outerBlock.Statement(0).IfStatement()
				Expect(middleIf).NotTo(BeNil())

				// Second nested if (z > 0)
				middleBlock := middleIf.Block()
				Expect(middleBlock.AllStatement()).To(HaveLen(1))
				innerIf := middleBlock.Statement(0).IfStatement()
				Expect(innerIf).NotTo(BeNil())

				// Verify all have else clauses
				Expect(outerIf.ElseClause()).NotTo(BeNil())
				Expect(middleIf.ElseClause()).NotTo(BeNil())
				Expect(innerIf.ElseClause()).NotTo(BeNil())
			})
		})

		Context("Complex operator precedence", func() {
			It("Should parse chained exponentials right-to-left", func() {
				// 2 ^ 3 ^ 2 ^ 1 should be 2 ^ (3 ^ (2 ^ 1))
				expr := mustParseExpression("2 ^ 3 ^ 2 ^ 1")

				power := getPowerExpression(expr)
				Expect(power.CARET()).NotTo(BeNil())

				// Right side should be another power expression
				rightPower := power.UnaryExpression().PowerExpression()
				Expect(rightPower).NotTo(BeNil())
				Expect(rightPower.CARET()).NotTo(BeNil())

				// And that should have another power expression
				rightRightPower := rightPower.UnaryExpression().PowerExpression()
				Expect(rightRightPower).NotTo(BeNil())
				Expect(rightRightPower.CARET()).NotTo(BeNil())
			})

			It("Should parse complex logical expressions", func() {
				// not a and b or c and not d
				// Should be: ((not a) and b) or (c and (not d))
				expr := mustParseExpression("not a and b or c and not d")

				// Top level is OR
				logicalOr := expr.LogicalOrExpression()
				Expect(logicalOr.AllLogicalAndExpression()).To(HaveLen(2))
				Expect(logicalOr.OR(0)).NotTo(BeNil())

				// Left side: not a and b
				leftAnd := logicalOr.LogicalAndExpression(0)
				Expect(leftAnd.AllEqualityExpression()).To(HaveLen(2))
				Expect(leftAnd.AND(0)).NotTo(BeNil())

				// Right side: c and not d
				rightAnd := logicalOr.LogicalAndExpression(1)
				Expect(rightAnd.AllEqualityExpression()).To(HaveLen(2))
				Expect(rightAnd.AND(0)).NotTo(BeNil())
			})
		})

		Context("Complex series operations", func() {
			It("Should parse chained indexing and slicing", func() {
				expr := mustParseExpression("data[1:5][2]")

				postfix := getPostfixExpression(expr)
				Expect(postfix.AllIndexOrSlice()).To(HaveLen(2))

				// First operation: slice [1:5]
				slice := postfix.IndexOrSlice(0)
				Expect(slice.COLON()).NotTo(BeNil())
				Expect(slice.AllExpression()).To(HaveLen(2))

				// Second operation: index [2]
				index := postfix.IndexOrSlice(1)
				Expect(index.COLON()).To(BeNil())
				Expect(index.AllExpression()).To(HaveLen(1))
			})

			It("Should parse open-ended slices", func() {
				// data[:5]
				expr1 := mustParseExpression("data[:5]")
				slice1 := getPostfixExpression(expr1).IndexOrSlice(0)
				Expect(slice1.COLON()).NotTo(BeNil())
				Expect(slice1.AllExpression()).To(HaveLen(1)) // Only end expression

				// data[5:]
				expr2 := mustParseExpression("data[5:]")
				slice2 := getPostfixExpression(expr2).IndexOrSlice(0)
				Expect(slice2.COLON()).NotTo(BeNil())
				Expect(slice2.AllExpression()).To(HaveLen(1)) // Only start expression

				// data[:]
				expr3 := mustParseExpression("data[:]")
				slice3 := getPostfixExpression(expr3).IndexOrSlice(0)
				Expect(slice3.COLON()).NotTo(BeNil())
				Expect(slice3.AllExpression()).To(BeEmpty()) // No expressions
			})
		})

		Context("Edge cases", func() {
			It("Should parse empty series literal", func() {
				expr := mustParseExpression("[]")
				literal := getPrimaryLiteral(expr)
				series := literal.SeriesLiteral()
				Expect(series).NotTo(BeNil())
				Expect(series.ExpressionList()).To(BeNil())
			})

			It("Should parse deeply nested expressions", func() {
				// Create a deeply nested expression
				expr := mustParseExpression("((((((1))))))")

				// Navigate through all the parentheses
				primary := parser.GetPrimaryExpression(expr)
				Expect(primary.LPAREN()).NotTo(BeNil())
				Expect(primary.RPAREN()).NotTo(BeNil())

				inner1 := parser.GetPrimaryExpression(primary.Expression())
				Expect(inner1.LPAREN()).NotTo(BeNil())

				inner2 := parser.GetPrimaryExpression(inner1.Expression())
				Expect(inner2.LPAREN()).NotTo(BeNil())
			})
		})

		Context("Error cases", func() {
			It("Should report error for unclosed parenthesis", func() {
				Expect(
					parser.ParseExpression("(2 + 3"),
				).Error().
					To(MatchError(ContainSubstring("missing ')'")))
			})

			It("Should report error for invalid operators", func() {
				Expect(
					parser.ParseExpression("2 %% 3"),
				).Error().
					To(MatchError(ContainSubstring("extraneous input '%'")))
			})

			It("Should leave out a long set of expected tokens", func() {
				Expect(parser.ParseExpression("2 %% 3")).Error().To(MatchError(
					HaveSuffix("syntax error: extraneous input '%'"),
				))
			})

			It("Should capture lexer errors for invalid tokens (regression)", func() {
				// Regression test: lexer errors were not being captured properly. An
				// unrecognized character should produce a lexer token recognition
				// error.
				Expect(
					parser.ParseExpression("a > 5 @ b < 10"),
				).Error().
					To(MatchError(ContainSubstring("token recognition error at: '@'")))
			})

			It("Should report error for double assignment", func() {
				Expect(parser.Parse(`func test() {
					x := := 5
				}`)).Error().To(MatchError(ContainSubstring("error [E1000]: syntax error: extraneous input")))
			})

			It("Should report multiple errors with line information", func() {
				// Invalid syntax that should produce multiple parse errors
				_, err := parser.Parse(`
func broken() {
    x := := 5
    y = = 10
}`)
				Expect(err).To(MatchError(ContainSubstring("extraneous input ':='")))
				Expect(err).To(MatchError(ContainSubstring("3:9 error")))
				Expect(err).To(MatchError(ContainSubstring("4:8 error")))
			})

			It("Should handle empty input gracefully", func() {
				MustSucceed(parser.Parse(""))
			})

			It("Should handle whitespace-only input", func() {
				MustSucceed(parser.Parse("   \n\t  \n  "))
			})

			It("Should report error for unclosed brace", func() {
				Expect(parser.Parse(`func test() {
					x := 5
				`)).Error().To(MatchError(ContainSubstring("3:4 error [E1000]: syntax error: extraneous input")))
			})

			It("Should report error for missing function body", func() {
				Expect(parser.Parse(`func test()`)).
					Error().To(MatchError(ContainSubstring("no viable alternative")))
			})

			It("Should reject a chain of flows inside a function body", func() {
				Expect(parser.Parse(`func test() {
					x := 0
					1 -> x -> x
				}`)).Error().To(MatchError(ContainSubstring("'->'")))
			})
		})

		Context("String Literals", func() {
			It(
				"Should lex a backtick string spanning newlines as a single STR_LITERAL_MULTI token",
				func() {
					expr := MustSucceed(parser.ParseExpression("`a\nb`"))
					lit := parser.GetLiteral(expr)
					Expect(lit).NotTo(BeNil())
					multiTok := lit.STR_LITERAL_MULTI()
					Expect(multiTok).NotTo(BeNil())
					Expect(multiTok.GetText()).To(Equal("`a\nb`"))
					Expect(lit.STR_LITERAL()).To(BeNil())
				},
			)

			It("Should lex an f-prefixed double-quoted string as STR_LITERAL", func() {
				expr := MustSucceed(parser.ParseExpression(`f"hi {x}"`))
				lit := parser.GetLiteral(expr)
				Expect(lit).NotTo(BeNil())
				tok := lit.STR_LITERAL()
				Expect(tok).NotTo(BeNil())
				Expect(tok.GetText()).To(Equal(`f"hi {x}"`))
				Expect(lit.STR_LITERAL_MULTI()).To(BeNil())
			})

			It(
				"Should lex an rf-prefixed backtick string as STR_LITERAL_MULTI",
				func() {
					expr := MustSucceed(
						parser.ParseExpression("rf`path: {p}\nraw: \\n`"),
					)
					lit := parser.GetLiteral(expr)
					Expect(lit).NotTo(BeNil())
					multiTok := lit.STR_LITERAL_MULTI()
					Expect(multiTok).NotTo(BeNil())
					Expect(multiTok.GetText()).To(Equal("rf`path: {p}\nraw: \\n`"))
					Expect(lit.STR_LITERAL()).To(BeNil())
				},
			)

			It(
				"Should lex a raw string with embedded escapes as a single STR_LITERAL",
				func() {
					expr := MustSucceed(parser.ParseExpression(`r"say \"hi\""`))
					lit := parser.GetLiteral(expr)
					Expect(lit).NotTo(BeNil())
					tok := lit.STR_LITERAL()
					Expect(tok).NotTo(BeNil())
					Expect(tok.GetText()).To(Equal(`r"say \"hi\""`))
					Expect(lit.STR_LITERAL_MULTI()).To(BeNil())
				},
			)

			It("Should lex an f-prefixed backtick string as STR_LITERAL_MULTI", func() {
				expr := MustSucceed(parser.ParseExpression("f`v={x}\nt={t}`"))
				lit := parser.GetLiteral(expr)
				Expect(lit).NotTo(BeNil())
				multiTok := lit.STR_LITERAL_MULTI()
				Expect(multiTok).NotTo(BeNil())
				Expect(multiTok.GetText()).To(Equal("f`v={x}\nt={t}`"))
				Expect(lit.STR_LITERAL()).To(BeNil())
			})

			It("Should lex a backtick raw string as STR_LITERAL_MULTI", func() {
				expr := MustSucceed(parser.ParseExpression("r`line1\nline2`"))
				lit := parser.GetLiteral(expr)
				Expect(lit).NotTo(BeNil())
				multiTok := lit.STR_LITERAL_MULTI()
				Expect(multiTok).NotTo(BeNil())
				Expect(multiTok.GetText()).To(Equal("r`line1\nline2`"))
				Expect(lit.STR_LITERAL()).To(BeNil())
			})

			It("Should lex an rf-prefixed single-quoted string as STR_LITERAL", func() {
				expr := MustSucceed(parser.ParseExpression(`rf"path: {p}"`))
				lit := parser.GetLiteral(expr)
				Expect(lit).NotTo(BeNil())
				tok := lit.STR_LITERAL()
				Expect(tok).NotTo(BeNil())
				Expect(tok.GetText()).To(Equal(`rf"path: {p}"`))
				Expect(lit.STR_LITERAL_MULTI()).To(BeNil())
			})
		})
	})

	Describe("Wrapper Functions", func() {
		Context("ParseExpression", func() {
			It("Should parse valid expression and return nil error", func() {
				expr := MustSucceed(parser.ParseExpression("2 + 3"))
				Expect(expr).NotTo(BeNil())
			})

			It("Should return error for invalid expression", func() {
				Expect(
					parser.ParseExpression("2 + + 3"),
				).Error().
					To(MatchError(ContainSubstring("extraneous input '+'")))
			})

			It("Should handle empty expression", func() {
				Expect(parser.ParseExpression("")).
					Error().To(MatchError(ContainSubstring("mismatched input")))
			})
		})

		Context("ParseStatement", func() {
			It("Should parse valid statement and return nil error", func() {
				stmt := MustSucceed(parser.ParseStatement("x := 42"))
				Expect(stmt).NotTo(BeNil())
			})

			It("Should return error for invalid statement", func() {
				Expect(parser.ParseStatement("x := := 5")).
					Error().To(MatchError(ContainSubstring("extraneous input ':='")))
			})

			It("Should error on an empty statement", func() {
				Expect(parser.ParseStatement("")).
					Error().To(MatchError(ContainSubstring("mismatched input")))
			})
		})

		Context("ParseBlock", func() {
			It("Should parse valid block and return nil error", func() {
				block := MustSucceed(parser.ParseBlock("{ x := 42\n y := 10 }"))
				Expect(block).NotTo(BeNil())
			})

			It("Should return error for invalid block", func() {
				Expect(parser.ParseBlock("{ x := := 5 }")).
					Error().
					To(MatchError(ContainSubstring("1:7 error [E1000]: syntax error: extraneous input")))
			})

			It("Should handle empty block", func() {
				block := MustSucceed(parser.ParseBlock("{}"))
				Expect(block).NotTo(BeNil())
			})

			It("Should handle block without braces", func() {
				Expect(parser.ParseBlock("x := 42")).
					Error().To(MatchError(ContainSubstring("missing '{'")))
			})
		})

		Context("WrapBlock", func() {
			DescribeTable(
				"Should wrap a body that ParseBlock parses",
				func(body string, statements int) {
					block := MustSucceed(parser.ParseBlock(parser.WrapBlock(body)))
					Expect(block.AllStatement()).To(HaveLen(statements))
				},
				Entry("with a comment on its last line", "return 4 // four", 1),
				Entry(
					"with a block comment on its last line",
					"return 4 /* four */",
					1,
				),
				Entry(
					"with a comment on each line",
					"x := 4 // x\nreturn x // four",
					2,
				),
				Entry("with no comment", "x := 4\nreturn x", 2),
				Entry("that is empty", "", 0),
			)
		})

		Context("ParseBody", func() {
			It("Should parse a body whose last line ends in a comment", func() {
				block := MustSucceed(parser.ParseBody("x := 4\nreturn x // four"))
				Expect(block.AllStatement()).To(HaveLen(2))
			})

			It("Should parse a body at its positions in WrapBlock(body)", func() {
				statements := MustSucceed(parser.ParseBody("x := 4 // x\nreturn x")).
					AllStatement()
				Expect(statements).To(HaveLen(2))
				Expect(statements[0].GetStart().GetColumn()).To(Equal(1))
				Expect(statements[1].GetStart().GetLine()).To(Equal(2))
			})

			It("Should return the error of a body at its position in WrapBlock(body)",
				func() {
					Expect(parser.ParseBody("x := := 5")).Error().To(MatchError(
						ContainSubstring(
							"1:6 error [E1000]: syntax error: extraneous input",
						),
					))
				})
		})

		Context("UnwrapPosition", func() {
			DescribeTable(
				"Should move a position in WrapBlock(body) to its place in body",
				func(body string, wrapped, unwrapped protocol.Position) {
					Expect(parser.UnwrapPosition(wrapped, body)).To(Equal(unwrapped))
				},
				Entry(
					"back one character on the first line",
					"return x",
					protocol.Position{Line: 0, Character: 8},
					protocol.Position{Line: 0, Character: 7},
				),
				Entry(
					"nowhere at the opening brace",
					"return x",
					protocol.Position{Line: 0, Character: 0},
					protocol.Position{Line: 0, Character: 0},
				),
				Entry(
					"nowhere on a later line",
					"x := 1\nreturn x",
					protocol.Position{Line: 1, Character: 3},
					protocol.Position{Line: 1, Character: 3},
				),
				Entry(
					"to the end of body from the closing brace",
					"x := 1\nreturn x",
					protocol.Position{Line: 2, Character: 0},
					protocol.Position{Line: 1, Character: 8},
				),
				Entry(
					"to the end of a body whose last line has a multibyte character",
					"y := 1 // é",
					protocol.Position{Line: 1, Character: 0},
					protocol.Position{Line: 0, Character: 11},
				),
				Entry(
					"to the start of an empty body",
					"",
					protocol.Position{Line: 1, Character: 0},
					protocol.Position{Line: 0, Character: 0},
				),
			)
		})

		Context("UnwrapDiagnostics", func() {
			It(
				"Should move each range, note, and fix edit in place",
				func() {
					wrapped := protocol.Range{
						Start: protocol.Position{Line: 0, Character: 5},
						End:   protocol.Position{Line: 1, Character: 0},
					}
					unwrapped := protocol.Range{
						Start: protocol.Position{Line: 0, Character: 4},
						End:   protocol.Position{Line: 0, Character: 10},
					}
					diags := &diagnostics.Diagnostics{{
						Range: wrapped,
						Notes: []protocol.DiagnosticRelatedInformation{
							{Location: protocol.Location{Range: wrapped}},
						},
						Fixes: []diagnostics.Fix{
							{Edits: []protocol.TextEdit{{Range: wrapped}}},
						},
					}}
					Expect(parser.UnwrapDiagnostics(diags, "return x +")).
						To(BeIdenticalTo(diags))
					d := (*diags)[0]
					Expect(d.Range).To(Equal(unwrapped))
					Expect(d.Notes[0].Location.Range).To(Equal(unwrapped))
					Expect(d.Fixes[0].Edits[0].Range).To(Equal(unwrapped))
				},
			)
		})

		Context("Parse (full program)", func() {
			It("Should parse valid program and return nil error", func() {
				prog := MustSucceed(parser.Parse(`func test() { x := 42 }`))
				Expect(prog).NotTo(BeNil())
			})

			It("Should return error for invalid program", func() {
				Expect(parser.Parse(`func test() { x := := 5 }`)).
					Error().To(MatchError(ContainSubstring("extraneous input ':='")))
			})

			It("Should handle program with multiple top-level items", func() {
				prog := MustSucceed(parser.Parse(`
func test1() { x := 1 }
func test2() { y := 2 }
sensor -> controller()`))
				Expect(prog).NotTo(BeNil())
				Expect(prog.AllTopLevelItem()).To(HaveLen(3))
			})
		})
	})

	Describe("Unicode and Special Characters", func() {
		Context("Unicode identifiers", func() {
			It("Should handle ASCII identifiers", func() {
				expr := mustParseExpression("sensor_1")
				primary := parser.GetPrimaryExpression(expr)
				Expect(primary.IDENTIFIER().GetText()).To(Equal("sensor_1"))
			})

			It("Should handle identifiers with underscores", func() {
				expr := mustParseExpression("temp_sensor_value")
				primary := parser.GetPrimaryExpression(expr)
				Expect(primary.IDENTIFIER().GetText()).To(Equal("temp_sensor_value"))
			})
		})

		Context("Comments handling", func() {
			It("Should parse code with comments", func() {
				prog := mustParseProgram(`
// This is a comment
func test() {
    x := 42  // inline comment
}`)
				Expect(prog).NotTo(BeNil())
				Expect(prog.AllTopLevelItem()).To(HaveLen(1))
			})
		})
	})

	Describe("Named Output Routing", func() {
		Context("Multi-Output func Declarations", func() {
			It("Should parse func with multiple named outputs", func() {
				prog := mustParseProgram(`
func demux(
    threshold f64,
) {value f32} (high f32, low f32) {
    if (value > f32(threshold)) {
        high = value
    } else {
        low = value
    }
}`)

				stageDecl := prog.TopLevelItem(0).FunctionDeclaration()
				Expect(stageDecl).NotTo(BeNil())
				Expect(stageDecl.IDENTIFIER().GetText()).To(Equal("demux"))

				// Check multi-output block
				returnType := stageDecl.OutputType()
				Expect(returnType).NotTo(BeNil())

				multiOutput := returnType.MultiOutputBlock()
				Expect(multiOutput).NotTo(BeNil())
				Expect(multiOutput.LPAREN()).NotTo(BeNil())
				Expect(multiOutput.RPAREN()).NotTo(BeNil())

				// Check named outputs
				outputs := multiOutput.AllNamedOutput()
				Expect(outputs).To(HaveLen(2))

				// First output: high f32
				Expect(outputs[0].IDENTIFIER().GetText()).To(Equal("high"))
				Expect(outputs[0].Type_().
					PrimitiveType().NumericType().FloatType().F32()).NotTo(BeNil())

				// Second output: low f32
				Expect(outputs[1].IDENTIFIER().GetText()).To(Equal("low"))
				Expect(outputs[1].Type_().
					PrimitiveType().NumericType().FloatType().F32()).NotTo(BeNil())
			})

			It("Should parse func with three named outputs", func() {
				prog := mustParseProgram(`
func range_classifier(
    low f64,
    high f64,
) {value f32} (below_range f32, in_range f32, above_range f32) {
    // Logic
}`)

				stageDecl := prog.TopLevelItem(0).FunctionDeclaration()
				returnType := stageDecl.OutputType()
				multiOutput := returnType.MultiOutputBlock()
				outputs := multiOutput.AllNamedOutput()
				Expect(outputs).To(HaveLen(3))
				Expect(outputs[0].IDENTIFIER().GetText()).To(Equal("below_range"))
				Expect(outputs[1].IDENTIFIER().GetText()).To(Equal("in_range"))
				Expect(outputs[2].IDENTIFIER().GetText()).To(Equal("above_range"))
			})

			It("Should still parse stages with single return type", func() {
				prog := mustParseProgram(`
func simple() {value f32} f32 {
    return value * 2.0
}`)

				stageDecl := prog.TopLevelItem(0).FunctionDeclaration()
				returnType := stageDecl.OutputType()
				Expect(returnType).NotTo(BeNil())

				// Should have Type, not MultiOutputBlock
				Expect(returnType.Type_()).NotTo(BeNil())
				Expect(returnType.MultiOutputBlock()).To(BeNil())
			})
		})

		Context("Routing Tables", func() {
			It("Should parse simple routing table", func() {
				prog := mustParseProgram(`
sensor -> demux(threshold=100) -> {
    high: alarm(),
    low: logger()
}`)

				flow := prog.TopLevelItem(0).FlowStatement()
				Expect(flow).NotTo(BeNil())

				// Check routing table exists (should be one routing table)
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				Expect(routingTable).NotTo(BeNil())
				Expect(routingTable.LBRACE()).NotTo(BeNil())
				Expect(routingTable.RBRACE()).NotTo(BeNil())

				// Check routing entries
				entries := routingTable.AllRoutingEntry()
				Expect(entries).To(HaveLen(2))

				// First entry: high -> alarm{}
				Expect(entries[0].RoutingKey().GetText()).To(Equal("high"))
				Expect(entries[0].AllFlowOperator()).To(BeEmpty())
				highTargets := entries[0].AllFlowNode()
				Expect(highTargets).To(HaveLen(1))
				Expect(highTargets[0].Function()).NotTo(BeNil())
				Expect(
					highTargets[0].Function().IDENTIFIER().GetText(),
				).To(Equal("alarm"))

				// Second entry: low -> logger{}
				Expect(entries[1].RoutingKey().GetText()).To(Equal("low"))
				lowTargets := entries[1].AllFlowNode()
				Expect(lowTargets).To(HaveLen(1))
				Expect(lowTargets[0].Function()).NotTo(BeNil())
				Expect(
					lowTargets[0].Function().IDENTIFIER().GetText(),
				).To(Equal("logger"))
			})

			It("Should parse a => transition inside a routing case body", func() {
				prog := mustParseProgram(`
sensor -> select() -> {
    true: value > 450 => restore_helium
}`)
				flow := prog.TopLevelItem(0).FlowStatement()
				entries := flow.AllRoutingTable()[0].AllRoutingEntry()
				Expect(entries).To(HaveLen(1))
				Expect(entries[0].RoutingKey().GetText()).To(Equal("true"))
				Expect(entries[0].AllFlowNode()).To(HaveLen(2))
				ops := entries[0].AllFlowOperator()
				Expect(ops).To(HaveLen(1))
				Expect(ops[0].TRANSITION()).NotTo(BeNil())
				Expect(ops[0].ARROW()).To(BeNil())
			})

			It("Should parse routing table with three outputs", func() {
				prog := mustParseProgram(`
sensor -> range_classifier() -> {
    below_range: low_alarm(),
    in_range: controller(),
    above_range: high_alarm()
}`)

				flow := prog.TopLevelItem(0).FlowStatement()
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()

				Expect(entries).To(HaveLen(3))
				Expect(entries[0].RoutingKey().GetText()).To(Equal("below_range"))
				Expect(entries[1].RoutingKey().GetText()).To(Equal("in_range"))
				Expect(entries[2].RoutingKey().GetText()).To(Equal("above_range"))
			})

			It("Should parse routing table to channels", func() {
				prog := mustParseProgram(`
processor -> splitter() -> {
    output_a: channel_a,
    output_b: channel_b
}`)

				flow := prog.TopLevelItem(0).FlowStatement()
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()

				Expect(entries).To(HaveLen(2))

				// Target can be channel identifier
				targets := entries[0].AllFlowNode()
				Expect(targets).To(HaveLen(1))
				Expect(targets[0].Identifier()).NotTo(BeNil())
				Expect(
					targets[0].Identifier().IDENTIFIER().GetText(),
				).To(Equal("channel_a"))
			})

			It("Should parse flow without routing table", func() {
				prog := mustParseProgram(`sensor -> controller() -> actuator`)

				flow := prog.TopLevelItem(0).FlowStatement()
				Expect(flow).NotTo(BeNil())

				// Routing table should be optional (no routing tables)
				Expect(flow.AllRoutingTable()).To(BeEmpty())
			})

			It("Should parse routing table with chained nodes", func() {
				prog := mustParseProgram(`
sensor -> state_router() -> {
    idle_out: processor() -> idle_display(),
    active_out: controller() -> actuator
}`)

				flow := prog.TopLevelItem(0).FlowStatement()
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()

				Expect(entries).To(HaveLen(2))

				// First entry: idle_out: processor{} -> idle_display{}
				Expect(entries[0].RoutingKey().GetText()).To(Equal("idle_out"))
				entry0Nodes := entries[0].AllFlowNode()
				Expect(entry0Nodes).To(HaveLen(2))
				Expect(entries[0].AllFlowOperator()).To(HaveLen(1))
				Expect(
					entry0Nodes[0].Function().IDENTIFIER().GetText(),
				).To(Equal("processor"))
				Expect(
					entry0Nodes[1].Function().IDENTIFIER().GetText(),
				).To(Equal("idle_display"))

				// Second entry: active_out: controller{} -> actuator
				Expect(entries[1].RoutingKey().GetText()).To(Equal("active_out"))
				entry1Nodes := entries[1].AllFlowNode()
				Expect(entry1Nodes).To(HaveLen(2))
				Expect(entries[1].AllFlowOperator()).To(HaveLen(1))
				Expect(
					entry1Nodes[0].Function().IDENTIFIER().GetText(),
				).To(Equal("controller"))
				Expect(
					entry1Nodes[1].Identifier().IDENTIFIER().GetText(),
				).To(Equal("actuator"))
			})

			It(
				"Should parse routing table with chained nodes via => transition",
				func() {
					prog := mustParseProgram(`
sensor -> state_router() -> {
    idle_out: processor() => idle_display(),
    active_out: controller() => actuator
}`)

					flow := prog.TopLevelItem(0).FlowStatement()
					entries := flow.AllRoutingTable()[0].AllRoutingEntry()
					Expect(entries).To(HaveLen(2))

					// First entry: idle_out: processor{} => idle_display{}
					Expect(entries[0].RoutingKey().GetText()).To(Equal("idle_out"))
					entry0Nodes := entries[0].AllFlowNode()
					Expect(entry0Nodes).To(HaveLen(2))
					ops0 := entries[0].AllFlowOperator()
					Expect(ops0).To(HaveLen(1))
					Expect(ops0[0].TRANSITION()).NotTo(BeNil())
					Expect(
						entry0Nodes[0].Function().IDENTIFIER().GetText(),
					).To(Equal("processor"))
					Expect(
						entry0Nodes[1].Function().IDENTIFIER().GetText(),
					).To(Equal("idle_display"))

					// Second entry: active_out: controller{} => actuator
					Expect(entries[1].RoutingKey().GetText()).To(Equal("active_out"))
					entry1Nodes := entries[1].AllFlowNode()
					Expect(entry1Nodes).To(HaveLen(2))
					ops1 := entries[1].AllFlowOperator()
					Expect(ops1).To(HaveLen(1))
					Expect(ops1[0].TRANSITION()).NotTo(BeNil())
					Expect(
						entry1Nodes[0].Function().IDENTIFIER().GetText(),
					).To(Equal("controller"))
					Expect(
						entry1Nodes[1].Identifier().IDENTIFIER().GetText(),
					).To(Equal("actuator"))
				},
			)

			It("Should parse routing table with parameter mapping", func() {
				prog := mustParseProgram(`
first() -> {
    outputA: processor(): paramC,
    outputB: paramD
} -> second()`)

				flow := prog.TopLevelItem(0).FlowStatement()
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()
				Expect(entries).To(HaveLen(2))

				// First entry: outputA: processor{}: paramC
				entry0 := entries[0]
				Expect(entry0.RoutingKey().GetText()).To(Equal("outputA"))
				entry0Nodes := entry0.AllFlowNode()
				Expect(entry0Nodes).To(HaveLen(1))
				Expect(
					entry0Nodes[0].Function().IDENTIFIER().GetText(),
				).To(Equal("processor"))
				// Check trailing parameter name
				Expect(entry0.IDENTIFIER()).NotTo(BeNil())
				Expect(entry0.IDENTIFIER().GetText()).To(Equal("paramC"))

				// Second entry: outputB: paramD (no trailing parameter)
				entry1 := entries[1]
				Expect(entry1.RoutingKey().GetText()).To(Equal("outputB"))
				entry1Nodes := entry1.AllFlowNode()
				Expect(entry1Nodes).To(HaveLen(1))
				Expect(
					entry1Nodes[0].Identifier().IDENTIFIER().GetText(),
				).To(Equal("paramD"))
				// No trailing parameter
				Expect(entry1.IDENTIFIER()).To(BeNil())
			})

			It(
				"Should parse routing table with chained processing and parameter mapping",
				func() {
					prog := mustParseProgram(`
stage1() -> {
    out1: filter() -> amplifier(): input,
    out2: processor() -> converter(): value
} -> stage2()`)

					flow := prog.TopLevelItem(0).FlowStatement()
					routingTable := flow.AllRoutingTable()[0]
					entries := routingTable.AllRoutingEntry()
					Expect(entries).To(HaveLen(2))

					// First entry: out1: filter{} -> amplifier{}: input
					entry0 := entries[0]
					Expect(entry0.RoutingKey().GetText()).To(Equal("out1"))
					Expect(entry0.AllFlowNode()).To(HaveLen(2))
					Expect(entry0.AllFlowOperator()).To(HaveLen(1))
					Expect(entry0.IDENTIFIER()).NotTo(BeNil())
					Expect(entry0.IDENTIFIER().GetText()).To(Equal("input"))

					// Second entry: out2: processor{} -> converter{}: value
					entry1 := entries[1]
					Expect(entry1.RoutingKey().GetText()).To(Equal("out2"))
					Expect(entry1.AllFlowNode()).To(HaveLen(2))
					Expect(entry1.AllFlowOperator()).To(HaveLen(1))
					Expect(entry1.IDENTIFIER()).NotTo(BeNil())
					Expect(entry1.IDENTIFIER().GetText()).To(Equal("value"))
				},
			)

			It(
				"Should parse routing table with => chained processing and parameter mapping",
				func() {
					prog := mustParseProgram(`
stage1() -> {
    out1: filter() => amplifier(): input,
    out2: processor() => converter(): value
} -> stage2()`)

					flow := prog.TopLevelItem(0).FlowStatement()
					entries := flow.AllRoutingTable()[0].AllRoutingEntry()
					Expect(entries).To(HaveLen(2))

					// First entry: out1: filter{} => amplifier{}: input
					entry0 := entries[0]
					Expect(entry0.RoutingKey().GetText()).To(Equal("out1"))
					Expect(entry0.AllFlowNode()).To(HaveLen(2))
					ops0 := entry0.AllFlowOperator()
					Expect(ops0).To(HaveLen(1))
					Expect(ops0[0].TRANSITION()).NotTo(BeNil())
					Expect(entry0.IDENTIFIER()).NotTo(BeNil())
					Expect(entry0.IDENTIFIER().GetText()).To(Equal("input"))

					// Second entry: out2: processor{} => converter{}: value
					entry1 := entries[1]
					Expect(entry1.RoutingKey().GetText()).To(Equal("out2"))
					Expect(entry1.AllFlowNode()).To(HaveLen(2))
					ops1 := entry1.AllFlowOperator()
					Expect(ops1).To(HaveLen(1))
					Expect(ops1[0].TRANSITION()).NotTo(BeNil())
					Expect(entry1.IDENTIFIER()).NotTo(BeNil())
					Expect(entry1.IDENTIFIER().GetText()).To(Equal("value"))
				},
			)
		})

		Context("Combined Multi-Output and Routing", func() {
			It(
				"Should parse complete example with multi-output func and routing",
				func() {
					prog := mustParseProgram(`
func demux(
    threshold f64,
) {value f32} (high f32, low f32) {
    if (value > f32(threshold)) {
        high = value
    } else {
        low = value
    }
}

sensor -> demux(threshold=100.0) -> {
    high: alarm(),
    low: logger()
}`)

					// Check func declaration
					stageDecl := prog.TopLevelItem(0).FunctionDeclaration()
					Expect(stageDecl).NotTo(BeNil())

					multiOutput := stageDecl.OutputType().MultiOutputBlock()
					Expect(multiOutput.AllNamedOutput()).To(HaveLen(2))

					// Check flow statement
					flow := prog.TopLevelItem(1).FlowStatement()
					Expect(flow).NotTo(BeNil())

					allRoutingTables := flow.AllRoutingTable()
					Expect(allRoutingTables).To(HaveLen(1))
					Expect(allRoutingTables[0].AllRoutingEntry()).To(HaveLen(2))
				},
			)
		})

		Context("Input Routing Tables", func() {
			It("Should parse simple input routing table", func() {
				prog := mustParseProgram(`
{
    sensor1: a,
    sensor2: b
} -> add()`)

				flow := prog.TopLevelItem(0).FlowStatement()
				Expect(flow).NotTo(BeNil())

				// Check routing table exists at start
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()
				Expect(entries).To(HaveLen(2))

				// First entry: sensor1 -> a
				Expect(entries[0].RoutingKey().GetText()).To(Equal("sensor1"))
				entry0Targets := entries[0].AllFlowNode()
				Expect(entry0Targets).To(HaveLen(1))
				Expect(entry0Targets[0].Identifier()).NotTo(BeNil())
				Expect(
					entry0Targets[0].Identifier().IDENTIFIER().GetText(),
				).To(Equal("a"))

				// Second entry: sensor2 -> b
				Expect(entries[1].RoutingKey().GetText()).To(Equal("sensor2"))
				entry1Targets := entries[1].AllFlowNode()
				Expect(entry1Targets).To(HaveLen(1))
				Expect(entry1Targets[0].Identifier()).NotTo(BeNil())
				Expect(
					entry1Targets[0].Identifier().IDENTIFIER().GetText(),
				).To(Equal("b"))
			})

			It("Should parse input routing with flow chains", func() {
				prog := mustParseProgram(`
{
    sensor1: lowpass(cutoff=0.5) -> a,
    sensor2: scale(factor=2.0) -> b
} -> add()`)

				flow := prog.TopLevelItem(0).FlowStatement()
				allRoutingTables := flow.AllRoutingTable()
				Expect(allRoutingTables).To(HaveLen(1))

				routingTable := allRoutingTables[0]
				entries := routingTable.AllRoutingEntry()
				Expect(entries).To(HaveLen(2))

				// First entry: sensor1 -> lowpass{cutoff=0.5} -> a
				entry0 := entries[0]
				Expect(entry0.RoutingKey().GetText()).To(Equal("sensor1"))
				Expect(
					entry0.AllFlowOperator(),
				).To(HaveLen(1))
				// sensor1 -> lowpass{} -> a
				entry0Nodes := entry0.AllFlowNode()
				Expect(entry0Nodes).To(HaveLen(2)) // lowpass{}, a
				Expect(
					entry0Nodes[0].Function().IDENTIFIER().GetText(),
				).To(Equal("lowpass"))
				Expect(
					entry0Nodes[1].Identifier().IDENTIFIER().GetText(),
				).To(Equal("a"))

				// Second entry: sensor2 -> scale{factor=2.0} -> b
				entry1 := entries[1]
				Expect(entry1.RoutingKey().GetText()).To(Equal("sensor2"))
				Expect(entry1.AllFlowOperator()).To(HaveLen(1))
				entry1Nodes := entry1.AllFlowNode()
				Expect(entry1Nodes).To(HaveLen(2))
				Expect(
					entry1Nodes[0].Function().IDENTIFIER().GetText(),
				).To(Equal("scale"))
				Expect(
					entry1Nodes[1].Identifier().IDENTIFIER().GetText(),
				).To(Equal("b"))
			})

			It("Should parse input routing with => flow chains", func() {
				prog := mustParseProgram(`
{
    sensor1: lowpass(cutoff=0.5) => a,
    sensor2: scale(factor=2.0) => b
} -> add()`)

				flow := prog.TopLevelItem(0).FlowStatement()
				entries := flow.AllRoutingTable()[0].AllRoutingEntry()
				Expect(entries).To(HaveLen(2))

				entry0 := entries[0]
				Expect(entry0.RoutingKey().GetText()).To(Equal("sensor1"))
				ops0 := entry0.AllFlowOperator()
				Expect(ops0).To(HaveLen(1))
				Expect(ops0[0].TRANSITION()).NotTo(BeNil())
				Expect(entry0.AllFlowNode()).To(HaveLen(2))

				entry1 := entries[1]
				Expect(entry1.RoutingKey().GetText()).To(Equal("sensor2"))
				ops1 := entry1.AllFlowOperator()
				Expect(ops1).To(HaveLen(1))
				Expect(ops1[0].TRANSITION()).NotTo(BeNil())
			})

			It("Should parse a case body mixing -> and => operators in order", func() {
				prog := mustParseProgram(`
sensor -> demux() -> {
    out: filter() -> amplify() => sink
}`)

				flow := prog.TopLevelItem(0).FlowStatement()
				entry := flow.AllRoutingTable()[0].AllRoutingEntry()[0]
				Expect(entry.AllFlowNode()).To(HaveLen(3))
				ops := entry.AllFlowOperator()
				Expect(ops).To(HaveLen(2))
				Expect(ops[0].ARROW()).NotTo(BeNil())      // filter -> amplify
				Expect(ops[1].TRANSITION()).NotTo(BeNil()) // amplify => sink
			})
		})
	})

	Describe("Sequences and Stages", func() {
		Context("Sequence Declarations", func() {
			It("Should parse a simple sequence with stages", func() {
				prog := mustParseProgram(`
sequence main() {
    stage precheck { }
    stage pressurization { }
}`)
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				Expect(seq).NotTo(BeNil())
				Expect(seq.IDENTIFIER().GetText()).To(Equal("main"))

				stages := allStageDecls(seq)
				Expect(stages).To(HaveLen(2))

				// First stage: precheck
				Expect(stages[0].IDENTIFIER().GetText()).To(Equal("precheck"))

				// Second stage: pressurization
				Expect(stages[1].IDENTIFIER().GetText()).To(Equal("pressurization"))
			})
		})

		Context("Parameters", func() {
			It("Should parse a parameter list on a sequence", func() {
				prog := mustParseProgram(`
sequence main(limit f64, valve chan f64) {
    stage press { }
}`)
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				Expect(seq.IDENTIFIER().GetText()).To(Equal("main"))
				inputs := seq.InputList().AllInput()
				Expect(inputs).To(HaveLen(2))
				Expect(inputs[0].IDENTIFIER().GetText()).To(Equal("limit"))
				Expect(inputs[0].Type_().GetText()).To(Equal("f64"))
				Expect(inputs[1].IDENTIFIER().GetText()).To(Equal("valve"))
				Expect(inputs[1].Type_().ChannelType()).NotTo(BeNil())
				Expect(allStageDecls(seq)).To(HaveLen(1))
			})

			It("Should parse a parameter list on a stage", func() {
				prog := mustParseProgram(`stage hold(valve chan f64) { 0.0 -> valve }`)
				stage := prog.TopLevelItem(0).StageDeclaration()
				Expect(stage.IDENTIFIER().GetText()).To(Equal("hold"))
				Expect(stage.InputList().AllInput()).To(HaveLen(1))
				Expect(stage.Body().AllBodyItem()).To(HaveLen(1))
			})

			It(
				"Should parse a stage and a sequence as the type of a parameter",
				func() {
					prog := mustParseProgram(
						`stage watch(target stage, run sequence, limit f64) { }`,
					)
					inputs := prog.TopLevelItem(0).
						StageDeclaration().
						InputList().
						AllInput()
					Expect(inputs).To(HaveLen(3))
					Expect(inputs[0].IDENTIFIER().GetText()).To(Equal("target"))
					Expect(inputs[0].BodyType().STAGE()).NotTo(BeNil())
					Expect(inputs[0].Type_()).To(BeNil())
					Expect(inputs[1].IDENTIFIER().GetText()).To(Equal("run"))
					Expect(inputs[1].BodyType().SEQUENCE()).NotTo(BeNil())
					Expect(inputs[2].BodyType()).To(BeNil())
					Expect(inputs[2].Type_().GetText()).To(Equal("f64"))
				},
			)

			It("Should parse a default and a trailing comma", func() {
				prog := mustParseProgram(`
sequence main(
    valve chan f64,
    limit f64 = 50.0,
) {
    stage press { }
}`)
				inputs := prog.TopLevelItem(0).
					SequenceDeclaration().
					InputList().
					AllInput()
				Expect(inputs).To(HaveLen(2))
				Expect(inputs[1].Literal().GetText()).To(Equal("50.0"))
			})

			It("Should parse an exported sequence with parameters", func() {
				prog := mustParseProgram(
					`export sequence main(limit f64) { stage a { } }`,
				)
				item := prog.TopLevelItem(0)
				Expect(item.EXPORT()).NotTo(BeNil())
				Expect(item.SequenceDeclaration().InputList().AllInput()).To(HaveLen(1))
			})

			It("Should give no input list to a sequence or stage without one", func() {
				prog := mustParseProgram(`
sequence main() { stage press { } }
stage hold() { }`)
				Expect(
					prog.TopLevelItem(0).SequenceDeclaration().InputList(),
				).To(BeNil())
				Expect(prog.TopLevelItem(1).StageDeclaration().InputList()).To(BeNil())
			})

			It("Should parse a call of a sequence as a function node", func() {
				prog := mustParseProgram(`start => main(50.0, valve_cmd)`)
				nodes := prog.TopLevelItem(0).FlowStatement().AllFlowNode()
				Expect(nodes).To(HaveLen(2))
				fn := nodes[1].Function()
				Expect(fn).NotTo(BeNil())
				Expect(fn.IDENTIFIER().GetText()).To(Equal("main"))
				Expect(
					fn.InputValues().AnonymousInputValues().AllExpression(),
				).To(HaveLen(2))
			})

			DescribeTable("Should parse an empty parameter list",
				func(code string) {
					Expect(mustParseProgram(code).AllTopLevelItem()).To(HaveLen(1))
				},
				Entry("on a sequence", "sequence main() { stage press { } }"),
				Entry("on a stage", "stage hold() { }"),
			)
		})

		Context("Stage Items", func() {
			It("Should parse stage with multiple transitions", func() {
				prog := mustParseProgram(`
sequence seq() {
    stage hold {
        condition1 => next,
        condition2 => next
    }
}`)
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				stages := allStageDecls(seq)
				Expect(stages).To(HaveLen(1))

				stage := stages[0]
				Expect(stage.IDENTIFIER().GetText()).To(Equal("hold"))
				Expect(stage.Body().AllBodyItem()).To(HaveLen(2))
			})

			It("Should parse stage with single transition", func() {
				prog := mustParseProgram(`
sequence seq() {
    stage test {
        condition => next
    }
}`)
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				stages := allStageDecls(seq)
				stage := stages[0]
				body := stage.Body()
				items := body.AllBodyItem()
				Expect(items).To(HaveLen(1))

				// Check flow statement with transition operator
				flow := items[0].FlowStatement()
				Expect(flow).NotTo(BeNil())
				// The transition operator (=>) is used in the flow
				Expect(flow.AllFlowOperator()).To(HaveLen(1))
			})
		})

		Context("Transitions", func() {
			It("Should parse transitions in stage items", func() {
				prog := mustParseProgram(`
sequence seq() {
    stage test {
        condition1 => next,
        condition2 => target,
        pressure > target => next
    }
}`)
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				Expect(seq).NotTo(BeNil())

				stages := allStageDecls(seq)
				Expect(stages).To(HaveLen(1))

				stage := stages[0]
				Expect(stage.IDENTIFIER().GetText()).To(Equal("test"))

				items := stage.Body().AllBodyItem()
				Expect(items).To(HaveLen(3))
			})
		})

		Context("Complex Sequences", func() {
			It("Should parse sequence with multiple stages", func() {
				prog := mustParseProgram(`
sequence main() {
    stage precheck {
        sensor_ok => next,
        abort_btn => abort
    }
    stage pressurize {
        pressure > target => next,
        timeout => abort
    }
    stage complete { }
}`)
				// Verify sequence
				seq := prog.TopLevelItem(0).SequenceDeclaration()
				Expect(seq.IDENTIFIER().GetText()).To(Equal("main"))
				stages := allStageDecls(seq)
				Expect(stages).To(HaveLen(3))

				// Verify stage names
				Expect(stages[0].IDENTIFIER().GetText()).To(Equal("precheck"))
				Expect(stages[1].IDENTIFIER().GetText()).To(Equal("pressurize"))
				Expect(stages[2].IDENTIFIER().GetText()).To(Equal("complete"))
			})
		})

		Context("Optional Commas In Stage Bodies", func() {
			DescribeTable(
				"Should parse stage bodies with any mix of comma / newline separators",
				func(code string, expectedItems int) {
					prog := mustParseProgram(code)
					seq := prog.TopLevelItem(0).SequenceDeclaration()
					stages := allStageDecls(seq)
					Expect(stages).To(HaveLen(1))
					Expect(
						stages[0].Body().AllBodyItem(),
					).To(HaveLen(expectedItems))
				},
				Entry("newline-separated transitions, no commas", `
sequence seq() {
    stage hold {
        condition1 => next
        condition2 => next
    }
}`, 2),
				Entry("newline-separated flows, no commas", `
sequence seq() {
    stage fire {
        1 -> ox_cmd
        1 -> fuel_cmd
    }
}`, 2),
				Entry("mixed flows and invocations, no commas", `
sequence seq() {
    stage settle {
        0 -> vent_cmd
        wait(duration=2s)
        pressure < LOW => done
    }
}`, 3),
				Entry("mix of comma-separated and newline-separated items", `
sequence seq() {
    stage mixed {
        1 -> a,
        1 -> b
        1 -> c
    }
}`, 3),
				Entry(
					"comma-separated inline on one line",
					`sequence seq() { stage s { 1 -> a, 1 -> b } }`,
					2,
				),
				Entry("newline-separated with trailing comma still valid", `
sequence seq() {
    stage s {
        1 -> a
        1 -> b,
    }
}`, 2),
				Entry("all legacy comma-separated form still parses", `
sequence seq() {
    stage s {
        1 -> a,
        1 -> b,
        1 -> c
    }
}`, 3),
			)
		})

		Context("Optional Commas In Stageless Sequence Bodies", func() {
			DescribeTable(
				"Should parse stageless sequence bodies with any mix of separators",
				func(code string, expectedItems int) {
					prog := mustParseProgram(code)
					seq := prog.TopLevelItem(0).SequenceDeclaration()
					Expect(seq.Body().AllBodyItem()).To(HaveLen(expectedItems))
				},
				Entry("newline-separated, no commas (legacy form)", `
sequence main() {
    1 -> valve_a
    1 -> valve_b
}`, 2),
				Entry(
					"comma-separated on one line",
					`sequence main() { 1 -> valve_a, 1 -> valve_b }`,
					2,
				),
				Entry("comma-separated across multiple lines", `
sequence main() {
    1 -> valve_a,
    1 -> valve_b,
}`, 2),
				Entry("mixed commas and newlines", `
sequence main() {
    1 -> valve_a,
    1 -> valve_b
    1 -> valve_c
}`, 3),
				Entry("mixed flows and invocations with commas", `
sequence main() {
    1 -> valve_a,
    wait(duration=2s),
    0 -> valve_a
}`, 3),
			)
		})
	})

	Describe("Structs", func() {
		Context("Declarations", func() {
			It("Should parse a declaration with one field for each line", func() {
				prog := mustParseProgram(`
struct tank {
    log chan str,
    pt chan f32,
    limit f32,
}`)
				decl := prog.TopLevelItem(0).StructDeclaration()
				Expect(decl.GetName().GetText()).To(Equal("tank"))
				fields := decl.AllStructField()
				Expect(fields).To(HaveLen(3))
				Expect(fields[0].IDENTIFIER().GetText()).To(Equal("log"))
				Expect(fields[0].Type_().ChannelType()).NotTo(BeNil())
				Expect(fields[1].IDENTIFIER().GetText()).To(Equal("pt"))
				Expect(fields[2].IDENTIFIER().GetText()).To(Equal("limit"))
				Expect(fields[2].Type_().GetText()).To(Equal("f32"))
			})

			It("Should parse commas between fields and a unit on a field", func() {
				prog := mustParseProgram(`struct tank { limit f32 psi, pt chan f32, }`)
				fields := prog.TopLevelItem(0).StructDeclaration().AllStructField()
				Expect(fields).To(HaveLen(2))
				Expect(fields[0].Type_().UnitSuffix().GetText()).To(Equal("psi"))
				Expect(fields[1].IDENTIFIER().GetText()).To(Equal("pt"))
			})

			It("Should parse a declaration with no fields", func() {
				prog := mustParseProgram(`struct tank {}`)
				decl := prog.TopLevelItem(0).StructDeclaration()
				Expect(decl.AllStructField()).To(BeEmpty())
			})

			It("Should parse an exported declaration", func() {
				prog := mustParseProgram(`export struct tank { pt chan f32 }`)
				decl := prog.TopLevelItem(0).StructDeclaration()
				Expect(decl.EXPORT()).NotTo(BeNil())
				Expect(decl.GetName().GetText()).To(Equal("tank"))
			})

			It("Should leave export nil on a plain declaration", func() {
				prog := mustParseProgram(`struct tank { pt chan f32 }`)
				Expect(prog.TopLevelItem(0).StructDeclaration().EXPORT()).To(BeNil())
			})

			It("Should parse a field with the type of a struct", func() {
				prog := mustParseProgram(`struct site { main lib.tank, limit f32 }`)
				fields := prog.TopLevelItem(0).StructDeclaration().AllStructField()
				Expect(fields).To(HaveLen(2))
				Expect(fields[0].StructType().GetText()).To(Equal("lib.tank"))
				Expect(fields[0].Type_()).To(BeNil())
				Expect(fields[1].StructType()).To(BeNil())
			})

			It("Should parse a struct as the return type of a function", func() {
				prog := mustParseProgram("func f() tank {\n}")
				output := prog.TopLevelItem(0).FunctionDeclaration().OutputType()
				Expect(output.StructType().GetText()).To(Equal("tank"))
				Expect(output.Type_()).To(BeNil())
			})

			It("Should keep a name and a type as a named output", func() {
				prog := mustParseProgram("func f() result f32 {\n}")
				output := prog.TopLevelItem(0).FunctionDeclaration().OutputType()
				Expect(output.StructType()).To(BeNil())
				Expect(output.IDENTIFIER().GetText()).To(Equal("result"))
			})

			DescribeTable("Should reject",
				func(code, want string) {
					Expect(parser.Parse(code)).Error().
						To(MatchError(ContainSubstring(want)))
				},
				Entry(
					"a word that is not struct",
					`record tank { pt chan f32 }`,
					"no viable alternative at input 'record",
				),
				Entry(
					"an exported word that is not struct",
					`export record tank { pt chan f32 }`,
					"no viable alternative at input 'record tank'",
				),
				Entry("the word struct as a name", `struct := 1`, "':='"),
				Entry("a field with no type", `struct tank { pt }`, "'}'"),
				Entry(
					"two fields with no comma between them",
					"struct tank {\n pt chan f32\n limit f32\n}",
					"expecting {'}', ','}",
				),
				Entry(
					"a default for a field",
					`struct tank { limit f32 = 300 }`,
					"'='",
				),
				Entry(
					"a declaration in a function",
					`func f() { struct tank { pt chan f32 } }`,
					"no viable alternative at input '{ struct'",
				),
			)
		})

		Context("Values", func() {
			structValue := func(code string) parser.IStructValueContext {
				GinkgoHelper()
				local := mustParseProgram(code).
					TopLevelItem(0).
					VariableDeclaration().
					LocalVariable()
				value := parser.StructValueOf(local.Expression())
				Expect(value).NotTo(BeNil())
				return value
			}

			It("Should parse a struct value as the value of a variable", func() {
				value := structValue(`tank_a := tank{log = a_log, limit = 300}`)
				Expect(parser.IdentifierName(value.Identifier()).String()).
					To(Equal("tank"))
				fields := value.AllStructFieldValue()
				Expect(fields).To(HaveLen(2))
				Expect(fields[0].IDENTIFIER().GetText()).To(Equal("log"))
				Expect(fields[0].Expression().GetText()).To(Equal("a_log"))
				Expect(fields[1].IDENTIFIER().GetText()).To(Equal("limit"))
				Expect(fields[1].Expression().GetText()).To(Equal("300"))
			})

			It("Should parse a value on several lines with a last comma", func() {
				fields := structValue(`
tank_a := tank{
    log = a_log,
    limit = 2 * 150,
}`).AllStructFieldValue()
				Expect(fields).To(HaveLen(2))
				Expect(fields[1].Expression().GetText()).To(Equal("2*150"))
			})

			It("Should parse the struct of a module as the type", func() {
				value := structValue(`tank_a := lib.tank{limit = 300}`)
				name := parser.IdentifierName(value.Identifier())
				Expect(name.Head).To(Equal("lib"))
				Expect(name.Tail).To(Equal("tank"))
			})

			It("Should parse a value with no fields", func() {
				Expect(structValue(`tank_a := tank{}`).AllStructFieldValue()).
					To(BeEmpty())
			})

			It("Should parse an exported struct variable", func() {
				prog := mustParseProgram(`export tank_a := tank{limit = 300}`)
				item := prog.TopLevelItem(0)
				Expect(item.EXPORT()).NotTo(BeNil())
				local := item.VariableDeclaration().LocalVariable()
				Expect(parser.StructValueOf(local.Expression())).NotTo(BeNil())
			})

			It("Should parse a struct variable in a function and in a stage", func() {
				prog := mustParseProgram(`
func f() { x := tank{limit = 300} }
stage s { y := tank{limit = 300} }`)
				stmt := prog.TopLevelItem(0).FunctionDeclaration().Block().Statement(0)
				x := stmt.VariableDeclaration().LocalVariable()
				Expect(parser.StructValueOf(x.Expression())).NotTo(BeNil())
				item := prog.TopLevelItem(1).StageDeclaration().Body().BodyItem(0)
				y := item.VariableDeclaration().LocalVariable()
				Expect(parser.StructValueOf(y.Expression())).NotTo(BeNil())
			})

			DescribeTable(
				"Should reject a space between a struct name and its brace",
				func(code, position string) {
					Expect(parser.Parse(code)).Error().To(MatchError(
						Equal(position + " error [E1005]: space before '{'"),
					))
				},
				Entry("a value of a variable", `tank_a := tank {limit = 300}`, "1:14"),
				Entry(
					"a struct of a module",
					`tank_a := lib.tank {limit = 300}`,
					"1:18",
				),
				Entry("an argument", `a_run := fill(tank {limit = 300})`, "1:18"),
			)

			It("Should attach a fix that removes the space before the brace", func() {
				_, diag := parser.Parse(`tank_a := tank  {limit = 300}`)
				gap := protocol.Range{
					Start: protocol.Position{Line: 0, Character: 14},
					End:   protocol.Position{Line: 0, Character: 16},
				}
				Expect(*diag).To(HaveLen(1))
				Expect((*diag)[0].Range).To(Equal(gap))
				Expect(
					(*diag)[0].Fixes[0].Title,
				).To(Equal("Remove the space before `{`"))
				Expect((*diag)[0].Fixes[0].Edits).To(Equal(
					[]protocol.TextEdit{{Range: gap, NewText: ""}},
				))
			})

			It(
				"Should give a space before a paren and before a brace an error each",
				func() {
					_, diag := parser.Parse(`a_run := fill (tank {limit = 300})`)
					Expect(*diag).To(HaveLen(2))
				},
			)

			It("Should keep a variable and a routing table below it apart", func() {
				prog := mustParseProgram("x := tank\n{a: out_a} -> sink")
				local := prog.TopLevelItem(0).VariableDeclaration().LocalVariable()
				Expect(local.Expression().GetText()).To(Equal("tank"))
				Expect(parser.StructValueOf(local.Expression())).To(BeNil())
				Expect(prog.TopLevelItem(1).FlowStatement()).NotTo(BeNil())
			})

			It(
				"Should read the brace after the head of a for loop as its block",
				func() {
					prog := mustParseProgram(`func f() { for v := data { x := v } }`)
					loop := prog.TopLevelItem(0).
						FunctionDeclaration().
						Block().
						Statement(0).
						ForStatement()
					Expect(loop.ForClause().Expression().GetText()).To(Equal("data"))
					Expect(loop.Block().AllStatement()).To(HaveLen(1))
				},
			)

			It("Should give no struct value for a value with an operator", func() {
				prog := mustParseProgram(`x := tank{limit = 300} + 1`)
				local := prog.TopLevelItem(0).VariableDeclaration().LocalVariable()
				Expect(parser.StructValueOf(local.Expression())).To(BeNil())
			})

			DescribeTable("Should reject",
				func(code, want string) {
					Expect(parser.Parse(code)).Error().
						To(MatchError(ContainSubstring(want)))
				},
				Entry(
					"a value by position",
					`tank_a := tank{a_log, 300}`,
					"mismatched input ',' expecting '='",
				),
				Entry(
					"a struct value as an operand",
					`x := 1 + tank{limit = 300}`,
					"mismatched input '=' expecting ':'",
				),
				Entry(
					"field values with no comma between them",
					`tank_a := tank{log = a_log limit = 300}`,
					"'limit'",
				),
			)
		})
	})

	Describe("MarkStructBraces", func() {
		DescribeTable("Should mark only the brace of a struct value",
			func(src string, want int) {
				tokens := parser.NewLexer(src, parser.Config{}).GetAllTokens()
				parser.MarkStructBraces(tokens)
				marked := 0
				for _, t := range tokens {
					if t.GetTokenType() == parser.ArcParserSTRUCT_LBRACE {
						Expect(t.GetText()).To(Equal("{"))
						marked++
					}
				}
				Expect(marked).To(Equal(want))
			},
			Entry("a value after ':='", `a := tank{x = 1}`, 1),
			Entry("a space before the brace", `a := tank {x = 1}`, 1),
			Entry("the struct of a module", `a := lib.tank{x = 1}`, 1),
			Entry("two values", "a := tank{x = 1}\nb := tank{x = 2}", 2),
			Entry("a brace on the next line", "a := tank\n{x: y} -> z", 0),
			Entry("the block of a for loop", `for v := data { x := v }`, 0),
			Entry("the block of a loop with two names", `for i, v := data { }`, 0),
			Entry("the block of an if", `if ready { x = 1 }`, 0),
			Entry("a stateful variable", `a $= tank{x = 1}`, 1),
			Entry("a return value", `return tank{x = 1}`, 1),
			Entry("a name after an operator", `a := 1 + tank{x = 1}`, 0),
			Entry("no brace", `a := tank`, 0),
			Entry("the end of the source after a name", `a := lib.`, 0),
			Entry("an argument of a call", `a := fill(tank{x = 1})`, 1),
			Entry("a second argument", `a := fill(1, lib.tank{x = 1})`, 1),
			Entry("a named argument", `a := fill(t = tank{x = 1})`, 1),
			Entry("the block of an if after a call", `if check(a, b) { x = 1 }`, 0),
			Entry("the block of an if in parentheses", `if (ready) { x = 1 }`, 0),
			Entry("the block of a function", `func f(t tank) { x := 1 }`, 0),
		)
	})

	Describe("Struct parameters", func() {
		It("Should parse the struct type of a parameter", func() {
			prog := MustSucceed(parser.Parse(
				"func f(t tank, u lib.tank, x f32) {\n}",
			))
			inputs := prog.TopLevelItem(0).FunctionDeclaration().InputList().AllInput()
			Expect(inputs).To(HaveLen(3))
			Expect(inputs[0].StructType().GetText()).To(Equal("tank"))
			Expect(inputs[1].StructType().GetText()).To(Equal("lib.tank"))
			Expect(inputs[2].StructType()).To(BeNil())
			Expect(inputs[2].Type_().GetText()).To(Equal("f32"))
		})

		It("Should parse a struct value as an argument", func() {
			prog := MustSucceed(parser.Parse("r := fill(tank{pt = a_pt}, 2)"))
			local := prog.TopLevelItem(0).VariableDeclaration().LocalVariable()
			_, call := parser.ExpressionCall(local.Expression())
			args := call.ArgumentList().AllExpression()
			Expect(args).To(HaveLen(2))
			Expect(parser.StructValueOf(args[0]).GetText()).To(Equal("tank{pt=a_pt}"))
			Expect(parser.StructValueOf(args[1])).To(BeNil())
		})
	})

	Describe("Qualified Identifiers", func() {
		It("Should parse a qualified identifier in an expression", func() {
			expr := mustParseExpression("math.avg")
			primary := parser.GetPrimaryExpression(expr)
			Expect(primary).ToNot(BeNil())
			qid := primary.QualifiedIdentifier()
			Expect(qid).ToNot(BeNil())
			ids := qid.AllIDENTIFIER()
			Expect(ids).To(HaveLen(2))
			Expect(ids[0].GetText()).To(Equal("math"))
			Expect(ids[1].GetText()).To(Equal("avg"))
		})

		It("Should parse a qualified function call", func() {
			expr := mustParseExpression("math.avg(x)")
			postfix := getPostfixExpression(expr)
			Expect(postfix).ToNot(BeNil())
			primary := postfix.PrimaryExpression()
			qid := primary.QualifiedIdentifier()
			Expect(qid).ToNot(BeNil())
			Expect(qid.GetText()).To(Equal("math.avg"))
			funcCalls := postfix.AllFunctionCallSuffix()
			Expect(funcCalls).To(HaveLen(1))
			args := funcCalls[0].ArgumentList().AllExpression()
			Expect(args).To(HaveLen(1))
		})

		It("Should not confuse float literals with qualified identifiers", func() {
			expr := mustParseExpression("1.5")
			primary := parser.GetPrimaryExpression(expr)
			Expect(primary).ToNot(BeNil())
			Expect(primary.QualifiedIdentifier()).To(BeNil())
			Expect(primary.Literal()).ToNot(BeNil())
			Expect(primary.Literal().NumericLiteral()).ToNot(BeNil())
		})

		It("Should parse a qualified identifier as a flow node", func() {
			prog := mustParseProgram("trig -> m.f")
			id := prog.TopLevelItem(0).FlowStatement().FlowNode(1).Identifier()
			Expect(id.IDENTIFIER()).To(BeNil())
			Expect(id.QualifiedIdentifier().GetText()).To(Equal("m.f"))
		})

		It("Should parse a bare identifier as a flow node", func() {
			prog := mustParseProgram("trig -> out")
			id := prog.TopLevelItem(0).FlowStatement().FlowNode(1).Identifier()
			Expect(id.QualifiedIdentifier()).To(BeNil())
			Expect(id.IDENTIFIER().GetText()).To(Equal("out"))
		})

		It("Should parse a bare identifier without a dot", func() {
			expr := mustParseExpression("foo")
			primary := parser.GetPrimaryExpression(expr)
			Expect(primary).ToNot(BeNil())
			Expect(primary.QualifiedIdentifier()).To(BeNil())
			Expect(primary.IDENTIFIER()).ToNot(BeNil())
			Expect(primary.IDENTIFIER().GetText()).To(Equal("foo"))
		})

		It("Should parse qualified identifier in flow function", func() {
			prog := mustParseProgram("sensor -> error.panic(msg=\"fail\")")
			items := prog.AllTopLevelItem()
			Expect(items).To(HaveLen(1))
			flow := items[0].FlowStatement()
			Expect(flow).ToNot(BeNil())
			nodes := flow.AllFlowNode()
			fn := nodes[1].Function()
			Expect(fn).ToNot(BeNil())
			qid := fn.QualifiedIdentifier()
			Expect(qid).ToNot(BeNil())
			Expect(parser.FunctionName(fn)).To(Equal("error.panic"))
		})

		It("Should use PrimaryName for qualified identifiers", func() {
			expr := mustParseExpression("time.now()")
			postfix := getPostfixExpression(expr)
			primary := postfix.PrimaryExpression()
			Expect(parser.PrimaryName(primary).String()).To(Equal("time.now"))
		})

		It("Should use PrimaryName for bare identifiers", func() {
			expr := mustParseExpression("now()")
			postfix := getPostfixExpression(expr)
			primary := postfix.PrimaryExpression()
			Expect(parser.PrimaryName(primary).String()).To(Equal("now"))
		})

		It("Should use FunctionName for bare function", func() {
			prog := mustParseProgram("sensor -> set_point(value=50)")
			flow := prog.AllTopLevelItem()[0].FlowStatement()
			fn := flow.AllFlowNode()[1].Function()
			Expect(fn).ToNot(BeNil())
			Expect(fn.QualifiedIdentifier()).To(BeNil())
			Expect(parser.FunctionName(fn)).To(Equal("set_point"))
		})
	})
})

func mustParseProgram(code string) parser.IProgramContext {
	GinkgoHelper()
	return MustSucceed(parser.Parse(code))
}

func mustParseStatement(code string) parser.IStatementContext {
	GinkgoHelper()
	return MustSucceed(parser.ParseStatement(code))
}

func mustParseExpression(expr string) parser.IExpressionContext {
	GinkgoHelper()
	return MustSucceed(parser.ParseExpression(expr))
}

// AST Navigation Helpers - traverse the parse tree to access specific nodes.
func getPrimaryLiteral(expr parser.IExpressionContext) parser.ILiteralContext {
	primary := parser.GetPrimaryExpression(expr)
	return primary.Literal()
}

func getPostfixExpression(
	expr parser.IExpressionContext,
) parser.IPostfixExpressionContext {
	return getPowerExpression(expr).PostfixExpression()
}

func getPowerExpression(expr parser.IExpressionContext) parser.IPowerExpressionContext {
	return getUnaryExpression(expr).PowerExpression()
}

func getUnaryExpression(expr parser.IExpressionContext) parser.IUnaryExpressionContext {
	return getMultiplicativeExpression(expr).UnaryExpression(0)
}

func getMultiplicativeExpression(
	expr parser.IExpressionContext,
) parser.IMultiplicativeExpressionContext {
	return getAdditiveExpression(expr).MultiplicativeExpression(0)
}

func getAdditiveExpression(
	expr parser.IExpressionContext,
) parser.IAdditiveExpressionContext {
	return getRelationalExpression(expr).AdditiveExpression(0)
}

func getRelationalExpression(
	expr parser.IExpressionContext,
) parser.IRelationalExpressionContext {
	return getEqualityExpression(expr).RelationalExpression(0)
}

func getEqualityExpression(
	expr parser.IExpressionContext,
) parser.IEqualityExpressionContext {
	return getLogicalAndExpression(expr).EqualityExpression(0)
}

func getLogicalAndExpression(
	expr parser.IExpressionContext,
) parser.ILogicalAndExpressionContext {
	return expr.LogicalOrExpression().LogicalAndExpression(0)
}

func allStageDecls(
	seq parser.ISequenceDeclarationContext,
) []parser.IStageDeclarationContext {
	var stages []parser.IStageDeclarationContext
	for _, item := range seq.Body().AllBodyItem() {
		if s := item.StageDeclaration(); s != nil {
			stages = append(stages, s)
		}
	}
	return stages
}

var _ = Describe("Limits", func() {
	const tooDeep = "error [E1001]: source limit exceeded: nesting is deeper than the parser allows"
	nested := func(open, closer string, n int) string {
		return strings.Repeat(open, n) + "1" + strings.Repeat(closer, n)
	}
	DescribeTable("Should return a diagnostic for deep nesting", func(src string) {
		Expect(parser.ParseExpression(src)).Error().
			To(MatchError(ContainSubstring(tooDeep)))
	},
		Entry("parentheses", nested("(", ")", 100_000)),
		Entry("brackets", "x"+nested("[", "]", 1_000)),
		Entry("unary minus", strings.Repeat("-", 100_000)+"1"),
		Entry("not", strings.Repeat("not ", 100_000)+"true"),
		Entry("power", strings.Repeat("2^", 100_000)+"2"),
		Entry("casts after unary minus", strings.Repeat("-f64(", 100_000)+"1"),
	)

	DescribeTable("Should return a diagnostic for a deep program", func(src string) {
		Expect(parser.Parse(src)).Error().To(MatchError(ContainSubstring(tooDeep)))
	},
		Entry(
			"blocks",
			"func f() {"+strings.Repeat("if x {", 10_000)+strings.Repeat("}", 10_001),
		),
	)

	It("Should return a diagnostic, not a crash, for stray closers", func() {
		src := "func f() f64 { return " + strings.Repeat("x((x])", 3_000) + " }"
		Expect(parser.Parse(src)).Error().
			To(MatchError(ContainSubstring("extraneous input ']'")))
	})

	DescribeTable("Should parse source within the limits", func(src string) {
		MustSucceed(parser.ParseExpression(src))
	},
		Entry("100 levels of parentheses", nested("(", ")", 100)),
		Entry("100 unary minus", strings.Repeat("-", 100)+"1"),
		Entry("a long chain of binary operators", strings.Repeat("1 * ", 3_000)+"1"),
	)

	It("Should parse nesting at the depth bound and stop one level past it", func() {
		MustSucceed(parser.ParseExpression(nested("(", ")", 226)))
		Expect(parser.ParseExpression(nested("(", ")", 227))).Error().
			To(MatchError(ContainSubstring(tooDeep)))
	})

	It("Should parse brackets nested as deep as the rule depth allows", func() {
		sequences := func(n int) string {
			return strings.Repeat("sequence { ", n) + "x -> y" + strings.Repeat(" }", n)
		}
		MustSucceed(parser.Parse(sequences(800)))
		Expect(parser.Parse(sequences(900))).Error().
			To(MatchError(ContainSubstring(tooDeep)))
	})

	It("Should parse source of exactly 1 MiB", func() {
		MustSucceed(parser.Parse(strings.Repeat(" ", 1<<20)))
	})

	It("Should return a diagnostic for source past 1 MiB", func() {
		Expect(parser.Parse(strings.Repeat(" ", 1<<20+1))).Error().
			To(MatchError(ContainSubstring("error [E1001]: source limit exceeded: source is")))
	})
})

// flowTexts returns the text of each flow under node.
func flowTexts(node antlr.Tree) []string {
	if flow, ok := node.(parser.IFlowStatementContext); ok {
		return []string{flow.GetText()}
	}
	return lo.FlatMap(node.GetChildren(), func(c antlr.Tree, _ int) []string {
		return flowTexts(c)
	})
}

func BenchmarkParse(b *testing.B) {
	src := strings.Repeat(`
		func control() {in f64} f64 {
			if in > 10.0 and not (in < 0.0) {
				return -(in * 2.0 + 1.0) ^ 2.0
			}
			return in
		}
	`, 50)
	for b.Loop() {
		if _, diag := parser.Parse(src); diag != nil {
			b.Fatal(diag)
		}
	}
}
