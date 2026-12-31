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
	"testing"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("AST Utilities", func() {
	parseExpr := func(code string) parser.IExpressionContext {
		GinkgoHelper()
		return MustSucceed(parser.ParseExpression(code))
	}

	// holdText stores the text of each token under t in the token, so a read of the
	// text does not allocate.
	var holdText func(t antlr.Tree)
	holdText = func(t antlr.Tree) {
		if term, ok := t.(antlr.TerminalNode); ok {
			term.GetSymbol().SetText(term.GetText())
		}
		for i := range t.GetChildCount() {
			holdText(t.GetChild(i))
		}
	}

	DescribeTable("GetMultiplicative",
		func(code, expected string) {
			product := parser.GetMultiplicative(parseExpr(code))
			if expected == "" {
				Expect(product).To(BeNil())
				return
			}
			Expect(product.GetText()).To(Equal(expected))
		},
		Entry("Should return a product", "x * 2", "x*2"),
		Entry("Should return a quotient", "x / 2", "x/2"),
		Entry("Should remove parentheses and minus signs", "-(x * 2)", "x*2"),
		Entry("Should return the outer product", "(x * 2) * 3", "(x*2)*3"),
		Entry("Should return nil for a name", "x", ""),
		Entry("Should return nil for a sum of products", "x * 2 + y * 2", ""),
		Entry("Should return nil for a product in a call", "f(x * 2)", ""),
	)

	Describe("SoleOperand", func() {
		DescribeTable("Should remove parentheses and minus signs",
			func(code, name string, expected bool) {
				primary, negated := parser.SoleOperand(parseExpr(code))
				Expect(primary).ToNot(BeNil())
				Expect(primary.GetText()).To(Equal(name))
				Expect(negated).To(Equal(expected))
			},
			Entry("bare name", "x", "x", false),
			Entry("qualified name", "math.nan", "math.nan", false),
			Entry("parentheses", "(x)", "x", false),
			Entry("nested parentheses", "((x))", "x", false),
			Entry("minus", "-x", "x", true),
			Entry("double minus", "--x", "x", false),
			Entry("minus on parentheses", "-(x)", "x", true),
			Entry("minus in parentheses", "(-x)", "x", true),
			Entry("minus on both sides", "-(-x)", "x", false),
			Entry("literal", "1.5", "1.5", false),
			Entry("f32 cast", "f32(x)", "x", false),
			Entry("f64 cast", "f64(-x)", "x", true),
			Entry("minus on a cast", "-f64((x))", "x", true),
			Entry("f64 cast with a unit", "f64 psi(x)", "x", false),
			Entry("integer cast", "i64(x)", "i64(x)", false),
			Entry("integer cast with a unit", "i64 ns(x)", "i64ns(x)", false),
		)

		DescribeTable("Should reject any other operator",
			func(code string) {
				primary, negated := parser.SoleOperand(parseExpr(code))
				Expect(primary).To(BeNil())
				Expect(negated).To(BeFalse())
			},
			Entry("not", "not x"),
			Entry("not in parentheses", "(not x)"),
			Entry("minus on not", "-(not x)"),
			Entry("addition", "x + y"),
			Entry("multiplication", "x * y"),
			Entry("power", "x ^ 2"),
			Entry("equality", "x == y"),
			Entry("comparison", "x < y"),
			Entry("logical", "x and y"),
			Entry("call", "f(x)"),
			Entry("index", "x[0]"),
		)
	})

	Describe("IsLiteral", func() {
		DescribeTable(
			"true cases",
			func(code string) { Expect(parser.IsLiteral(parseExpr(code))).To(BeTrue()) },
			Entry("integer", "42"),
			Entry("float", "3.14"),
			Entry("string", `"hello"`),
			Entry("raw string", `r"hello"`),
			Entry("format string", `f"hi {x}"`),
			Entry("multi-line string", "`a\nb`"),
			Entry("multi-line format string", "f`hi {x}\nbye`"),
			Entry("raw format string", `rf"path: {p}"`),
			Entry("unit literal", "5ms"),
			Entry("negated integer", "-1"),
			Entry("negated float", "-3.14"),
			Entry("negated unit literal", "-5ms"),
		)

		DescribeTable(
			"false cases",
			func(code string) { Expect(parser.IsLiteral(parseExpr(code))).To(BeFalse()) },
			Entry("addition", "1 + 2"),
			Entry("logical not", "not 1"),
			Entry("identifier", "x"),
			Entry("function call", "foo()"),
			Entry("index", "arr[0]"),
			Entry("parenthesized", "(42)"),
			Entry("comparison", "1 > 0"),
			Entry("logical", "1 and 0"),
		)
	})

	Describe("IsNegatedLiteral", func() {
		DescribeTable(
			"true cases",
			func(code string) { Expect(parser.IsNegatedLiteral(parseExpr(code))).To(BeTrue()) },
			Entry("negated integer", "-1"),
			Entry("negated float", "-3.14"),
			Entry("negated unit literal", "-5ms"),
		)

		DescribeTable(
			"false cases",
			func(code string) { Expect(parser.IsNegatedLiteral(parseExpr(code))).To(BeFalse()) },
			Entry("positive integer", "42"),
			Entry("positive float", "3.14"),
			Entry("positive unit literal", "5ms"),
			Entry("string", `"hello"`),
			Entry("identifier", "x"),
			Entry("addition", "1 + 2"),
			Entry("logical not", "not 1"),
		)
	})

	Describe("GetLiteral", func() {
		DescribeTable("extracts literal text",
			func(code, expected string) {
				lit := parser.GetLiteral(parseExpr(code))
				Expect(lit).NotTo(BeNil())
				Expect(lit.GetText()).To(Equal(expected))
			},
			Entry("integer", "42", "42"),
			Entry("float", "3.14", "3.14"),
			Entry("string", `"hello"`, `"hello"`),
			Entry("raw string", `r"hello"`, `r"hello"`),
			Entry("multi-line string preserves newline", "`a\nb`", "`a\nb`"),
			Entry("format string", `f"hi {x}"`, `f"hi {x}"`),
			Entry("unit literal", "5ms", "5ms"),
			Entry("negated integer extracts inner literal", "-1", "1"),
			Entry("negated float extracts inner literal", "-3.14", "3.14"),
			Entry("negated unit extracts inner literal", "-5ms", "5ms"),
		)

		It("returns nil for non-literal", func() {
			Expect(parser.GetLiteral(parseExpr("1 + 2"))).To(BeNil())
		})
	})

	Describe("IsNumericLiteral", func() {
		DescribeTable(
			"true cases",
			func(code string) { Expect(parser.IsNumericLiteral(parseExpr(code))).To(BeTrue()) },
			Entry("integer", "42"),
			Entry("float", "3.14"),
			Entry("negated integer", "-1"),
			Entry("negated float", "-3.14"),
			Entry("double negation", "--5"),
			Entry("unit literal", "5ms"),
		)

		DescribeTable(
			"false cases",
			func(code string) { Expect(parser.IsNumericLiteral(parseExpr(code))).To(BeFalse()) },
			Entry("string", `"hello"`),
			Entry("raw string", `r"hello"`),
			Entry("multi-line string", "`a\nb`"),
			Entry("format string", `f"hi {x}"`),
			Entry("identifier", "x"),
			Entry("addition", "1 + 2"),
			Entry("negated identifier", "-x"),
		)
	})

	Describe("GetPrimaryExpression", func() {
		DescribeTable(
			"extracts primary",
			func(code string, check func(parser.IPrimaryExpressionContext)) {
				primary := parser.GetPrimaryExpression(parseExpr(code))
				Expect(primary).NotTo(BeNil())
				check(primary)
			},
			Entry("identifier", "foo", func(p parser.IPrimaryExpressionContext) {
				Expect(p.IDENTIFIER().GetText()).To(Equal("foo"))
			}),
			Entry("integer literal", "42", func(p parser.IPrimaryExpressionContext) {
				Expect(
					p.Literal().NumericLiteral().INTEGER_LITERAL().GetText(),
				).To(Equal("42"))
			}),
			Entry("string literal", `"hi"`, func(p parser.IPrimaryExpressionContext) {
				Expect(p.Literal().GetText()).To(Equal(`"hi"`))
			}),
			Entry(
				"format string literal",
				`f"hi {x}"`,
				func(p parser.IPrimaryExpressionContext) {
					Expect(p.Literal().GetText()).To(Equal(`f"hi {x}"`))
				},
			),
		)

		DescribeTable(
			"returns nil for expressions with operators",
			func(code string) { Expect(parser.GetPrimaryExpression(parseExpr(code))).To(BeNil()) },
			Entry("addition", "1 + 2"),
			Entry("multiplication", "3 * 4"),
			Entry("comparison", "a > b"),
			Entry("logical or", "a or b"),
			Entry("logical and", "a and b"),
			Entry("unary minus", "-1"),
			Entry("power", "2 ^ 3"),
		)
	})

	Describe("GetExpressionText", func() {
		DescribeTable("extracts source text",
			func(code, expected string) {
				Expect(parser.GetExpressionText(parseExpr(code))).To(Equal(expected))
			},
			Entry("identifier", "foo", "foo"),
			Entry("binary with spaces", "1 + 2", "1 + 2"),
			Entry("complex expression", "a * b + c", "a * b + c"),
			Entry("function call", "foo(1, 2)", "foo(1, 2)"),
		)

		It("returns empty string for nil", func() {
			Expect(parser.GetExpressionText(nil)).To(Equal(""))
		})
	})

	Describe("GetLiteralNode", func() {
		It("extracts literal from nested postfix context", func() {
			expr := parseExpr("42")
			postfix := expr.LogicalOrExpression().LogicalAndExpression(0).
				EqualityExpression(0).RelationalExpression(0).
				AdditiveExpression(0).MultiplicativeExpression(0).
				UnaryExpression(0).PowerExpression().PostfixExpression()
			lit := parser.GetLiteralNode(postfix)
			Expect(lit).NotTo(BeNil())
			Expect(lit.GetText()).To(Equal("42"))
		})
	})

	Describe("Imports", func() {
		It("Should return nil for a nil program", func() {
			Expect(parser.Imports(nil)).To(BeNil())
		})

		It("Should return nil when no import statements are present", func() {
			prog := MustSucceed(parser.Parse(`func f() {}`))
			Expect(parser.Imports(prog)).To(BeNil())
		})

		It("Should collect a single bare import", func() {
			prog := MustSucceed(parser.Parse(`import time`))
			entries := parser.Imports(prog)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Path).To(Equal("time"))
			Expect(entries[0].Alias).To(Equal("time"))
			Expect(entries[0].AST).ToNot(BeNil())
		})

		It("Should collect multiple modules in one block", func() {
			prog := MustSucceed(parser.Parse(`import ( time math status )`))
			entries := parser.Imports(prog)
			Expect(entries).To(HaveLen(3))
			Expect(entries[0].Path).To(Equal("time"))
			Expect(entries[1].Path).To(Equal("math"))
			Expect(entries[2].Path).To(Equal("status"))
		})

		It("Should record the alias when present", func() {
			prog := MustSucceed(parser.Parse(`import time as t`))
			entries := parser.Imports(prog)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Path).To(Equal("time"))
			Expect(entries[0].Alias).To(Equal("t"))
		})

		It("Should join hierarchical path segments with dots", func() {
			prog := MustSucceed(parser.Parse(`import math.trig`))
			entries := parser.Imports(prog)
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Path).To(Equal("math.trig"))
		})

		It(
			"Should default alias to the last path segment on hierarchical paths",
			func() {
				prog := MustSucceed(parser.Parse(`import math.trig`))
				entries := parser.Imports(prog)
				Expect(entries[0].Alias).To(Equal("trig"))
			},
		)

		It("Should preserve a hierarchical alias when AS is present", func() {
			prog := MustSucceed(parser.Parse(`import math.trig as t`))
			entries := parser.Imports(prog)
			Expect(entries[0].Path).To(Equal("math.trig"))
			Expect(entries[0].Alias).To(Equal("t"))
		})

		It("Should collect items across multiple import statements", func() {
			prog := MustSucceed(parser.Parse(`
				import time
				import math
			`))
			entries := parser.Imports(prog)
			Expect(entries).To(HaveLen(2))
			Expect(entries[0].Path).To(Equal("time"))
			Expect(entries[1].Path).To(Equal("math"))
		})
	})

	Describe("Unparen", func() {
		DescribeTable("Should remove the parentheses that wrap all of an expression",
			func(code, want string) {
				Expect(parser.Unparen(parseExpr(code)).GetText()).To(Equal(want))
			},
			Entry("a bare name", "x", "x"),
			Entry("parentheses", "(x)", "x"),
			Entry("nested parentheses", "((x + 1))", "x+1"),
			Entry("parentheses on one operand", "(x) + 1", "(x)+1"),
			Entry("a call of a name in parentheses", "(f)(x)", "(f)(x)"),
			Entry("a minus before parentheses", "-(x)", "-(x)"),
		)
	})

	Describe("ExpressionName", func() {
		DescribeTable("returns the name of a lone name",
			func(code, head, tail string) {
				Expect(parser.ExpressionName(parseExpr(code))).
					To(And(HaveField("Head", head), HaveField("Tail", tail)))
			},
			Entry("bare name", "x", "x", ""),
			Entry("qualified name", "m.doubled", "m", "doubled"),
			Entry("operator", "x + 1", "", ""),
			Entry("call", "foo()", "", ""),
			Entry("call with arguments", `len("abc")`, "", ""),
			Entry("qualified call", "m.f()", "", ""),
			Entry("index", "x[0]", "", ""),
			Entry("parenthesized", "(x)", "", ""),
			Entry("literal", "42", "", ""),
			Entry("negation", "-x", "", ""),
		)

		DescribeTable("Should allocate only what GetPrimaryExpression allocates",
			func(code string, text float64) {
				expr := parseExpr(code)
				holdText(expr)
				descent := testing.AllocsPerRun(100, func() {
					parser.GetPrimaryExpression(expr)
				})
				Expect(testing.AllocsPerRun(100, func() {
					parser.ExpressionName(expr)
				})).To(Equal(descent + text))
			},
			Entry("bare name", "x", 0.0),
			Entry("qualified name, plus its text", "m.doubled", 1.0),
		)
	})

	Describe("ExpressionCall", func() {
		DescribeTable("returns the name and the call of one call of a name",
			func(code, head, tail, call string) {
				name, suffix := parser.ExpressionCall(parseExpr(code))
				Expect(name).To(And(HaveField("Head", head), HaveField("Tail", tail)))
				if call == "" {
					Expect(suffix).To(BeNil())
					return
				}
				Expect(suffix.GetText()).To(Equal(call))
			},
			Entry("call", "foo()", "foo", "", "()"),
			Entry("call with arguments", "fill(tank, 300)", "fill", "", "(tank,300)"),
			Entry("qualified call", "m.f(1)", "m", "f", "(1)"),
			Entry("bare name", "x", "", "", ""),
			Entry("operator", "f(1) + 1", "", "", ""),
			Entry("two calls", "f(1)(2)", "", "", ""),
			Entry("index", "f(1)[0]", "", "", ""),
			Entry("call of a parenthesized name", "(f)(1)", "", "", ""),
			Entry("literal", "42", "", "", ""),
		)
	})

	Describe("CollectNamedPrimaries", func() {
		DescribeTable("collects the names an expression reads",
			func(code string, expected []string) {
				primaries := parser.CollectNamedPrimaries(parseExpr(code), nil)
				names := make([]string, len(primaries))
				for i, pe := range primaries {
					names[i] = parser.PrimaryName(pe).String()
				}
				Expect(names).To(Equal(expected))
			},
			Entry("single identifier", "x", []string{"x"}),
			Entry("deduplicates repeats", "x + x", []string{"x"}),
			Entry("source order", "b + a + c", []string{"b", "a", "c"}),
			Entry("nested and indexed", "a * (b + c[i]) - d",
				[]string{"a", "b", "c", "i", "d"}),
			Entry("function call name and args", "foo(a, b)",
				[]string{"foo", "a", "b"}),
			Entry("literal only", "42", []string{}),
			Entry("format string that is not in the table",
				`f"hi {x}"`, []string{}),
			Entry("qualified names", "m.doubled + x", []string{"m.doubled", "x"}),
		)

		It("Should collect the names that format string placeholders read", func() {
			expr := parseExpr(`f"{a} and {b}"`)
			term := parser.StringTerminal(parser.GetLiteral(expr))
			fmtStrings := parser.FmtStrings{term: {
				{Text: "a", Expr: parseExpr("a + x")},
				{Text: " and "},
				{Text: "b", Expr: parseExpr("b * a")},
			}}
			primaries := parser.CollectNamedPrimaries(expr, fmtStrings)
			names := make([]string, len(primaries))
			for i, pe := range primaries {
				names[i] = parser.PrimaryName(pe).String()
			}
			Expect(names).To(Equal([]string{"a", "x", "b"}))
		})
	})

	Describe("StringTerminal", func() {
		It("Should return the terminal for a string literal", func() {
			lit := parser.GetLiteral(parseExpr(`"hello"`))
			Expect(parser.StringTerminal(lit)).ToNot(BeNil())
		})

		It("Should return the terminal for a multi-line string literal", func() {
			lit := parser.GetLiteral(parseExpr("`a\nb`"))
			Expect(parser.StringTerminal(lit)).ToNot(BeNil())
		})

		It("Should return nil for a numeric literal", func() {
			lit := parser.GetLiteral(parseExpr("42"))
			Expect(parser.StringTerminal(lit)).To(BeNil())
		})
	})

	Describe("QualifiedNameParts", func() {
		qualified := func(code string) parser.IQualifiedIdentifierContext {
			GinkgoHelper()
			primary := parser.GetPrimaryExpression(parseExpr(code))
			Expect(primary).ToNot(BeNil())
			qid := primary.QualifiedIdentifier()
			Expect(qid).ToNot(BeNil())
			return qid
		}

		It("Should split a qualified identifier into head and tail", func() {
			head, tail := parser.QualifiedNameParts(qualified("math.avg"))
			Expect(head).To(Equal("math"))
			Expect(tail).To(Equal("avg"))
		})

		It("Should read the authority keyword as a head", func() {
			head, tail := parser.QualifiedNameParts(qualified("authority.absolute"))
			Expect(head).To(Equal("authority"))
			Expect(tail).To(Equal("absolute"))
		})
	})

	Describe("FunctionNameParts and FunctionName", func() {
		var findFunction func(t antlr.Tree) parser.IFunctionContext
		findFunction = func(t antlr.Tree) parser.IFunctionContext {
			if fn, ok := t.(parser.IFunctionContext); ok {
				return fn
			}
			for i := range t.GetChildCount() {
				if found := findFunction(t.GetChild(i)); found != nil {
					return found
				}
			}
			return nil
		}
		// Flow statements are allowed at top level and in stage/sequence
		// bodies, but not in func bodies, which is the rule ParseStatement
		// parses. Parse a whole program instead.
		functionOf := func(code string) parser.IFunctionContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse(code))
			fn := findFunction(prog)
			Expect(fn).ToNot(BeNil())
			return fn
		}

		It("Should return the bare name with an empty tail", func() {
			head, tail := parser.FunctionNameParts(functionOf("x -> calc()"))
			Expect(head).To(Equal("calc"))
			Expect(tail).To(Equal(""))
		})

		It("Should split a qualified function name", func() {
			head, tail := parser.FunctionNameParts(functionOf("x -> math.avg()"))
			Expect(head).To(Equal("math"))
			Expect(tail).To(Equal("avg"))
		})

		It("Should join names only when a tail is present", func() {
			Expect(parser.FunctionName(functionOf("x -> calc()"))).To(Equal("calc"))
			Expect(parser.FunctionName(functionOf("x -> math.avg()"))).
				To(Equal("math.avg"))
		})
	})

	Describe("IdentifierName", func() {
		identifierOf := func(code string) parser.IIdentifierContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse(code))
			return prog.TopLevelItem(0).FlowStatement().FlowNode(1).Identifier()
		}

		It("Should return the bare name with an empty tail", func() {
			Expect(parser.IdentifierName(identifierOf("trig -> out"))).
				To(Equal(parser.Name{Head: "out"}))
		})

		It("Should split a qualified identifier", func() {
			Expect(parser.IdentifierName(identifierOf("trig -> m.f"))).To(And(
				HaveField("Head", "m"),
				HaveField("Tail", "f"),
				HaveField("Callee", false),
			))
		})
	})

	Describe("PrimaryName", func() {
		primaryOf := func(code string) parser.IPrimaryExpressionContext {
			GinkgoHelper()
			primary := parser.GetPrimaryExpression(parseExpr(code))
			Expect(primary).ToNot(BeNil())
			return primary
		}

		It("Should return the bare name with an empty tail", func() {
			Expect(parser.PrimaryName(primaryOf("x"))).To(Equal(parser.Name{Head: "x"}))
		})

		It("Should split a qualified identifier", func() {
			Expect(parser.PrimaryName(primaryOf("math.avg"))).To(And(
				HaveField("Head", "math"),
				HaveField("Tail", "avg"),
				HaveField("Callee", false),
			))
		})

		It("Should join a qualified name with no allocation", func() {
			n := parser.PrimaryName(primaryOf("stand.sensors.pt_01"))
			Expect(testing.AllocsPerRun(100, func() { _ = n.String() })).To(BeZero())
			Expect(n.String()).To(Equal("stand.sensors.pt_01"))
		})

		It("Should return the zero Name for a primary that is not a name", func() {
			Expect(parser.PrimaryName(primaryOf("42"))).To(BeZero())
		})

		DescribeTable(
			"Should return the source on the line before a qualified name",
			func(code, before string) {
				primaries := parser.CollectNamedPrimaries(parseExpr(code), nil)
				last := primaries[len(primaries)-1]
				Expect(parser.PrimaryName(last).Before()).To(Equal(before))
			},
			Entry("first in the source", "stand.pt_01", ""),
			Entry("after an operator", "x + stand.pt_01", "x + "),
			Entry("on a later line", "(x +\n  stand.pt_01)", "  "),
			Entry(
				"after a carriage return and a line feed",
				"(x +\r\n  stand.pt_01)",
				"  ",
			),
			Entry("after a carriage return alone", "(x +\r  stand.pt_01)", "  "),
			Entry("after a rune of more than one byte", `"é" + stand.pt_01`, `"é" + `),
			Entry("with spaces in it", "x * stand . pt_01", "x * "),
		)

		DescribeTable(
			"Should return the source of the body before a qualified name in a body",
			func(body, before string) {
				statements := MustSucceed(parser.ParseBody(body, freeLines)).
					AllStatement()
				expr := statements[len(statements)-1].Expression()
				primaries := parser.CollectNamedPrimaries(expr, nil)
				last := primaries[len(primaries)-1]
				Expect(parser.PrimaryName(last).Before()).To(Equal(before))
			},
			Entry("first in the body", "stand.pt_01 * 2", ""),
			Entry("after an operator", "x + stand.pt_01", "x + "),
			Entry("on a later line", "x := 1\n  stand.pt_01", "  "),
		)

		DescribeTable(
			"Should return the source of ParseExpressionAt before a qualified name",
			func(code, before string) {
				at := func(i int) (int, int) { return 3, 7 + i }
				expr := MustSucceed(parser.ParseExpressionAt(code, at))
				primaries := parser.CollectNamedPrimaries(expr, nil)
				last := primaries[len(primaries)-1]
				Expect(parser.PrimaryName(last).Before()).To(Equal(before))
			},
			Entry("first in the expression", "stand.pt_01", ""),
			Entry("after an operator", "x + stand.pt_01", "x + "),
		)

		It(
			"Should return no source before a bare name or a name with no source",
			func() {
				Expect(parser.PrimaryName(primaryOf("x")).Before()).To(BeEmpty())
				Expect(parser.Name{Head: "stand", Tail: "pt_01"}.Before()).To(BeEmpty())
			},
		)

		DescribeTable("Should allocate at most the text of a qualified name",
			func(code string, allocs float64) {
				primary := primaryOf(code)
				holdText(primary)
				Expect(testing.AllocsPerRun(100, func() {
					parser.PrimaryName(primary)
				})).To(Equal(allocs))
			},
			Entry("bare name", "x", 0.0),
			Entry("qualified name", "math.avg", 1.0),
			Entry("path of three segments", "stand.sensors.pt_01", 1.0),
		)
	})

	Describe("BodyItems", func() {
		It("Should return the items of a stage and of a sequence", func() {
			prog := MustSucceed(parser.Parse(`
			sequence main() {
				stage first {
					1 -> a
					stage {}
				}
				1 -> b
			}`))
			main := prog.TopLevelItem(0).SequenceDeclaration()
			items := parser.BodyItems(main.Body())
			Expect(items).To(HaveLen(2))
			first := items[0].StageDeclaration()
			Expect(parser.BodyItems(first.Body())).To(HaveLen(2))
		})

		It("Should return no items for a body that did not parse", func() {
			Expect(parser.BodyItems(nil)).To(BeEmpty())
		})
	})

	Describe("InSequence", func() {
		// first returns the first item of the first body that the item at path holds.
		first := func(source string, depth int) parser.IBodyItemContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse(source))
			body := parser.DeclarationOf(prog.TopLevelItem(0)).Body()
			for range depth {
				body = parser.DeclarationOf(parser.BodyItems(body)[0]).Body()
			}
			return parser.BodyItems(body)[0]
		}

		DescribeTable("Should report if the nearest stage or sequence is a sequence",
			func(source string, depth int, expected bool) {
				Expect(parser.InSequence(first(source, depth))).To(Equal(expected))
			},
			Entry("a line of a sequence", "sequence main() {\n1 -> a\n}", 0, true),
			Entry("a line of a stage", "stage main() {\n1 -> a\n}", 0, false),
			Entry("a line of a stage in a sequence",
				"sequence main() {\nstage one {\n1 -> a\n}\n}", 1, false),
			Entry("a line of a sequence in a stage",
				"stage main() {\nsequence one {\n1 -> a\n}\n}", 1, true),
		)

		It("Should report false for a line at the top level", func() {
			prog := MustSucceed(parser.Parse("1 -> a"))
			Expect(parser.InSequence(prog.TopLevelItem(0))).To(BeFalse())
		})

		Describe("InStage", func() {
			DescribeTable("Should report if the nearest stage or sequence is a stage",
				func(source string, depth int, expected bool) {
					Expect(parser.InStage(first(source, depth))).To(Equal(expected))
				},
				Entry("a line of a stage", "stage main() {\n1 -> a\n}", 0, true),
				Entry("a line of a sequence", "sequence main() {\n1 -> a\n}", 0, false),
				Entry("a line of a stage in a sequence",
					"sequence main() {\nstage one {\n1 -> a\n}\n}", 1, true),
				Entry("a line of a sequence in a stage",
					"stage main() {\nsequence one {\n1 -> a\n}\n}", 1, false),
			)

			It("Should report false for a line at the top level", func() {
				prog := MustSucceed(parser.Parse("1 -> a"))
				Expect(parser.InStage(prog.TopLevelItem(0))).To(BeFalse())
			})
		})
	})

	Describe("Stages and sequences in a body", func() {
		// items returns the items of the stage that source declares.
		items := func(source string) []parser.IBodyItemContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse("stage main() {\n" + source + "\n}"))
			return parser.BodyItems(prog.TopLevelItem(0).StageDeclaration().Body())
		}

		Describe("DeclarationOf", func() {
			DescribeTable(
				"Should return the stage or sequence that an item declares",
				func(source, text string) {
					Expect(
						parser.DeclarationOf(items(source)[0]).GetText(),
					).To(Equal(text))
				},
				Entry("a sequence", "sequence fill {}", "sequencefill{}"),
				Entry("an anonymous sequence", "sequence {}", "sequence{}"),
				Entry("an anonymous stage", "stage {}", "stage{}"),
			)

			It("Should return the stage that a flow node declares", func() {
				node := items("a => stage {}")[0].FlowStatement().FlowNode(1)
				Expect(parser.DeclarationOf(node).GetText()).To(Equal("stage{}"))
			})

			DescribeTable("Should return no declaration",
				func(source string) {
					Expect(parser.DeclarationOf(items(source)[0])).To(BeNil())
				},
				Entry("for a flow", "1 -> a"),
				Entry("for a name alone on a line", "abort"),
			)
		})
	})

	Describe("A stage or sequence that a variable declares", func() {
		declaration := func(source string) parser.IVariableDeclarationContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse(source))
			return prog.TopLevelItem(0).VariableDeclaration()
		}
		firstItem := func(source string) parser.IBodyItemContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse("stage main() {\n" + source + "\n}"))
			return parser.BodyItems(prog.TopLevelItem(0).StageDeclaration().Body())[0]
		}

		Describe("VariableBody", func() {
			DescribeTable("Should return the stage or sequence after the name",
				func(source, text string) {
					body := parser.VariableBody(declaration(source))
					Expect(body.GetText()).To(Equal(text))
				},
				Entry("a sequence", "main := sequence {}", "sequence{}"),
				Entry("a stage", "hold := stage {}", "stage{}"),
			)

			DescribeTable("Should return nil",
				func(source string) {
					Expect(parser.VariableBody(declaration(source))).To(BeNil())
				},
				Entry("for a value", "x := 5"),
				Entry("for a call", "a := fill()"),
			)

			It("Should return nil for no declaration", func() {
				Expect(parser.VariableBody(nil)).To(BeNil())
			})
		})

		Describe("BodyVariable", func() {
			DescribeTable("Should return the variable that declares the body",
				func(source, name string) {
					body := parser.VariableBody(declaration(source))
					variable := parser.BodyVariable(body)
					Expect(variable.IDENTIFIER().GetText()).To(Equal(name))
				},
				Entry("a sequence", "main := sequence {}", "main"),
				Entry("a stage", "hold := stage {}", "hold"),
			)

			DescribeTable("Should return nil for a body with no variable",
				func(source string) {
					decl := parser.DeclarationOf(firstItem(source))
					Expect(decl).ToNot(BeNil())
					Expect(parser.BodyVariable(decl)).To(BeNil())
				},
				Entry("a stage with a name", "stage watch {}"),
				Entry("an anonymous sequence", "sequence {}"),
			)

			It("Should return nil for a top-level stage", func() {
				prog := MustSucceed(parser.Parse("stage main() {}"))
				stage := prog.TopLevelItem(0).StageDeclaration()
				Expect(parser.BodyVariable(stage)).To(BeNil())
			})

			It("Should return nil for a stage in a flow", func() {
				node := firstItem("a => stage {}").FlowStatement().FlowNode(1)
				decl := parser.DeclarationOf(node)
				Expect(decl).ToNot(BeNil())
				Expect(parser.BodyVariable(decl)).To(BeNil())
			})

			It("Should return nil for no declaration", func() {
				Expect(parser.BodyVariable(nil)).To(BeNil())
			})
		})
	})

	Describe("MemberPathName", func() {
		DescribeTable("Should return the members that follow a call",
			func(source, name string) {
				prog := MustSucceed(parser.Parse(source))
				node := prog.TopLevelItem(0).FlowStatement().FlowNode(1)
				Expect(parser.MemberPathName(node.MemberPath())).To(Equal(name))
			},
			Entry("one member", "a => tour().three", "three"),
			Entry("two members", "a => tour().fill.close", "fill.close"),
			Entry("no member", "a => tour()", ""),
		)
	})

	Describe("AssignmentName", func() {
		DescribeTable("Should return the name of the target",
			func(code string) {
				stmt := MustSucceed(parser.ParseStatement(code))
				Expect(parser.AssignmentName(stmt.Assignment())).
					To(Equal(parser.Name{Head: "valve"}))
			},
			Entry("an assignment", "valve = 1"),
			Entry("a compound assignment", "valve += 1"),
			Entry("an indexed assignment", "valve[0] = 1"),
		)
	})

	Describe("AuthorityEntryName", func() {
		entryOf := func(code string) parser.IAuthorityEntryContext {
			GinkgoHelper()
			prog := MustSucceed(parser.Parse(code))
			return prog.TopLevelItem(0).AuthorityBlock().AuthorityEntry(0)
		}

		It("Should return the channel that an entry names", func() {
			Expect(parser.AuthorityEntryName(entryOf("authority (valve 200)"))).
				To(Equal(parser.Name{Head: "valve"}))
		})

		It("Should return the zero Name for the default entry", func() {
			Expect(parser.AuthorityEntryName(entryOf("authority (100)"))).To(BeZero())
		})
	})

	Describe("Name", func() {
		DescribeTable(
			"Should join the head and the tail",
			func(n parser.Name, joined string) {
				Expect(n.String()).To(Equal(joined))
			},
			Entry("a bare name", parser.Name{Head: "x"}, "x"),
			Entry(
				"a qualified name",
				parser.Name{Head: "math", Tail: "avg"},
				"math.avg",
			),
			Entry("the zero Name", parser.Name{}, ""),
		)
	})
})
