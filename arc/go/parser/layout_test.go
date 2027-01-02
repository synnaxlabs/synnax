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

// fix returns source with the edits of the first quick fix of d made.
func fix(source string, d diagnostics.Diagnostic) string {
	GinkgoHelper()
	Expect(d.Fixes).ToNot(BeEmpty(), "%s", d.Message)
	lines := strings.SplitAfter(source, "\n")
	offset := func(p protocol.Position) int {
		at := int(p.Character)
		for _, l := range lines[:p.Line] {
			at += len(l)
		}
		return at
	}
	edits := slices.Clone(d.Fixes[0].Edits)
	slices.SortStableFunc(edits, func(a, b protocol.TextEdit) int {
		return offset(a.Range.Start) - offset(b.Range.Start)
	})
	var b strings.Builder
	last := 0
	for _, e := range edits {
		b.WriteString(source[last:offset(e.Range.Start)] + e.NewText)
		last = offset(e.Range.End)
	}
	return b.String() + source[last:]
}

var _ = Describe("Lines", func() {
	DescribeTable(
		"Should accept",
		func(source string) { MustSucceed(parser.Parse(source)) },
		Entry("one item for each line", "a -> b\nc -> d"),
		Entry("a negative write under a call in a stage",
			"stage s {\nf()\n-1 -> a\n}"),
		Entry("a series write under a flow", "a -> b\n[1] -> c"),
		Entry("a break after an operator in parentheses", "x := (a +\n    b)"),
		Entry("a break after the open bracket", "x := (\n    a + b\n)"),
		Entry("a call with one argument on each line",
			"a -> f(\n    x=1,\n    y=2,\n) -> b"),
		Entry("a closing bracket with no comma before it", "a -> f(\n    x=1\n) -> b"),
		Entry("a series on several lines", "x := [\n    1,\n    2\n]"),
		Entry(
			"a struct value on several lines",
			"t := tank{\n    pt = a,\n    max = 2\n}",
		),
		Entry(
			"a struct on several lines",
			"struct tank {\n    pt chan f32,\n    max f32\n}",
		),
		Entry("a routing table on several lines", "a -> {\n    x: b,\n    y: c\n}"),
		Entry("a flow into a body", "a => stage {\n    b -> c\n}"),
		Entry(
			"the entries of an authority block",
			"authority (\n    200\n    valve 100\n)",
		),
		Entry("the entries of an import", "import (\n    math\n    time\n)"),
		Entry("one statement in a one-line block", "func f() { if x { a = 1 } }"),
		Entry("one step in a one-line stage", "stage s { a -> b }"),
		Entry("a gate in a sequence", "sequence s {\nx > 1\n-1 -> a\n}"),
		Entry("a lone call in a function", "func f() {\ng()\nm.h()\n}"),
		Entry("a lone call in a stage", "stage s {\ng()\nm.h()\n}"),
		Entry("a comment at the end of a line in parentheses",
			"x := (a + // first\n    b)"),
		Entry("a string on several lines", "func f() {\nx := `a\nb`\ny := 1\n}"),
		Entry("an else on the line of the brace",
			"func f() {\nif x {\n} else if y {\n} else {\n}\n}"),
	)

	DescribeTable("Should reject and fix",
		func(source string, kind diagnostics.Kind, message, fixed string) {
			_, diag := parser.Parse(source)
			Expect(diag).To(MatchError(ContainSubstring(message)))
			d := (*diag)[0]
			Expect(d.Code).To(Equal(kind.Code))
			Expect(fix(source, d)).To(Equal(fixed))
			MustSucceed(parser.Parse(fixed))
		},
		Entry("a '+' that starts a line", "x := a\n    + b", codes.LineBreak,
			"cannot start with '+'", "x := (a +\n    b)"),
		Entry("each operator of one value", "x := a\n    + b\n    + c", codes.LineBreak,
			"cannot start with '+'", "x := (a +\n    b +\n    c)"),
		Entry("a line that ends with an operator", "x := a +\n    b", codes.LineBreak,
			"cannot end with an operator", "x := (a +\n    b)"),
		Entry("a line that ends with ':='", "x :=\n    a", codes.LineBreak,
			"cannot end with an operator", "x := (\n    a)"),
		Entry("a '->' that starts a line", "a\n    -> b", codes.LineBreak,
			"cannot start with '->'", "a -> b"),
		Entry("a line that ends with '->'", "a ->\n    b", codes.LineBreak,
			"cannot end with an operator", "a -> b"),
		Entry("a line that ends with '=>'", "a =>\n    b()", codes.LineBreak,
			"cannot end with an operator", "a => b()"),
		Entry("a '.' that starts a line", "x := a\n    .b", codes.LineBreak,
			"cannot start with '.'", "x := a.b"),
		Entry("an operator that starts a line in parentheses", "x := (a\n    - b)",
			codes.LineBreak, "in brackets", "x := (a -\n    b)"),
		Entry("a comma that starts a line in brackets", "x := [1\n    , 2]",
			codes.LineBreak, "in brackets", "x := [1,\n    2]"),
		Entry("a brace on its own line", "stage s\n{\n    a -> b\n}", codes.LineBreak,
			"'{' must be on the line above", "stage s {\n    a -> b\n}"),
		Entry("an else on its own line",
			"func f() {\n    if x {\n    }\n    else {\n    }\n}", codes.LineBreak,
			"'else' must be on the line above",
			"func f() {\n    if x {\n    } else {\n    }\n}"),
		Entry("a comment before an else",
			"func f() {\n    if x {\n    }\n    // no\n    else {\n    }\n}",
			codes.LineBreak, "'else' must be on the line above",
			"func f() {\n    // no\n    if x {\n    } else {\n    }\n}"),
		Entry("two steps on one line", "stage s {\n    a -> b c -> d\n}",
			codes.SharedLine, "two statements on one line",
			"stage s {\n    a -> b\n    c -> d\n}"),
		Entry("two steps in a one-line body", "stage s { a -> b c -> d }",
			codes.SharedLine, "two statements on one line",
			"stage s {\n    a -> b\n    c -> d\n}"),
		Entry("a comma after a step", "stage s {\n    a -> b,\n    c -> d\n}",
			codes.SharedLine, "a comma does not separate",
			"stage s {\n    a -> b\n    c -> d\n}"),
		Entry("a return with its value on the next line",
			"func f() f64 {\n    return\n    a\n}", codes.LineBreak,
			"invalid line break", "func f() f64 {\n    return (\n    a)\n}"),
		Entry("a lone value under a declaration",
			"func f() {\n    y := x\n    - 1\n}", codes.UnusedValue,
			"this value has no effect", "func f() {\n    y := (x -\n    1)\n}"),
		Entry("a line of a function that starts with '['",
			"func f() {\n    y := s\n    [0]\n}", codes.UnusedValue,
			"this value has no effect", "func f() {\n    y := (s[\n    0])\n}"),
		Entry("a lone value above a line that starts with '-'",
			"stage s {\n    1\n    - b -> c\n}", codes.UnusedValue,
			"this value has no effect", "stage s {\n    (1 -\n    b) -> c\n}"),
	)

	DescribeTable("Should reject a value alone in a stage",
		func(source string) {
			_, diag := parser.Parse(source)
			Expect(diag).To(MatchError(ContainSubstring("this value has no effect")))
			Expect(*diag).To(HaveLen(1))
			d := (*diag)[0]
			Expect(d.Code).To(Equal(codes.UnusedValue.Code))
			Expect(d.Notes).To(HaveLen(1))
			Expect(d.Notes[0].Message).To(Equal(codes.UnusedStageValueNote))
			Expect(d.Fixes).To(BeEmpty())
		},
		Entry("in a one-line stage", "stage hold { x * 2 }"),
		Entry("between two flows", "stage hold {\na -> b\nx * 2\nc -> d\n}"),
		Entry("above a line that starts with a quoted channel",
			"stage hold {\nx * 2.0\n'c' -> d\n}"),
		Entry("above a call", "stage hold {\nx * 2\nf()\n}"),
		Entry("that uses the result of a call", "stage hold {\nf() + 1\n}"),
		Entry("in a stage of a sequence", "sequence s {\nstage hold {\nx > 1\n}\n}"),
		Entry("in a stage at the end of a flow", "a => stage {\nx > 1\n}"),
	)

	DescribeTable("Should give no fix that can split a channel path",
		func(source string) {
			_, diag := parser.Parse(source)
			Expect(diag).To(MatchError(ContainSubstring("two statements on one line")))
			Expect((*diag)[0].Fixes).To(BeEmpty())
			fixed, ok := parser.FixLines(source)
			Expect(ok).To(BeFalse())
			Expect(fixed).To(Equal(source))
		},
		Entry("in a function", "func f() f64 {\n    return W q.pt_01\n}"),
		Entry("at the start of a flow in a stage", "stage s {\n    W q.pt_01 -> b\n}"),
	)

	It("Should fix the lines beside a line that can hold a channel path", func() {
		fixed := MustBeOK(parser.FixLines(
			"stage s {\n    W q.pt_01 -> b\n    f() -> c, g() -> d\n}",
		))
		Expect(fixed).To(Equal(
			"stage s {\n    W q.pt_01 -> b\n    f() -> c\n    g() -> d\n}",
		))
	})

	DescribeTable("Should split a line with a value that is no part of a channel path",
		func(source, want string) {
			Expect(MustBeOK(parser.FixLines(source))).To(Equal(want))
		},
		Entry("after a call", "sequence s {\n    f() x > 50\n}",
			"sequence s {\n    f()\n    x > 50\n}"),
		Entry("after a comma", "sequence s {\n    y > 1, x > 50\n}",
			"sequence s {\n    y > 1\n    x > 50\n}"),
	)

	DescribeTable(
		"Should start a new item at a line that starts with '-' or '['",
		func(open, above, below string, flows ...string) {
			program := MustSucceed(parser.Parse(
				open + above + "\n" + below + " -> b\n" +
					strings.Repeat("}\n", strings.Count(open, "{")),
			))
			Expect(flowTexts(program)).To(Equal(flows))
		},
		Entry("at the top level", "", "x -> a", "-1", "x->a", "-1->b"),
		Entry(
			"in a stage under a flow",
			"stage s {\n",
			"x -> a",
			"-1",
			"x->a",
			"-1->b",
		),
		Entry("in a stage under a flow to a call",
			"stage s {\n", "x -> f()", "-1", "x->f()", "-1->b"),
		Entry("in a stage under a call", "stage s {\n", "f()", "-1", "-1->b"),
		Entry("in a sequence under a call", "sequence s {\n", "f()", "-1", "-1->b"),
		Entry("with a series", "stage s {\n", "f()", "[1, 2]", "[1,2]->b"),
		Entry("under a comment", "stage s {\n", "f() // a\n// b", "-1", "-1->b"),
		Entry("under a comment that ends on its line",
			"stage s {\n", "f() /* a\n*/", "-1", "-1->b"),
	)

	It("Should reject a lone value with no line to join", func() {
		_, diag := parser.Parse("func f() {\nx * 2\n}")
		Expect(*diag).To(HaveLen(1))
		Expect((*diag)[0].Code).To(Equal(codes.UnusedValue.Code))
		Expect((*diag)[0].Fixes).To(BeEmpty())
	})

	It("Should report a shared line beside a lone value", func() {
		_, diag := parser.Parse("func f(a i64) {\n    x := 1 y := 2\n    a * 2\n}")
		Expect(*diag).To(HaveExactElements(
			HaveField("Code", codes.SharedLine.Code),
			HaveField("Code", codes.UnusedValue.Code),
		))
	})

	It("Should give each lone value of a tree", func() {
		program := MustSucceed(parser.Parse(
			"func f() {\nx * 2\ng()\nif x {\ny\n}\nz = 1\n}",
			parser.Config{FreeLines: true},
		))
		Expect(lo.Map(
			parser.LoneValues(program),
			func(e parser.IExpressionContext, _ int) string { return e.GetText() },
		)).To(Equal([]string{"x*2", "y"}))
	})

	DescribeTable("Should report only a whole call as a call",
		func(source string, want bool) {
			expr := MustSucceed(parser.ParseExpression(source))
			Expect(parser.IsCall(expr)).To(Equal(want))
		},
		Entry("a call", "f(x)", true),
		Entry("a call of a member", "m.h()", true),
		Entry("a call in parentheses", "(f())", false),
		Entry("an index of a call", "f()[0]", false),
		Entry("an operator on a call", "f() + 1", false),
		Entry("a name", "f", false),
	)

	It("Should return the tree with the errors of the lines", func() {
		program, diag := parser.Parse("func f() {\nti\n}")
		Expect(*diag).To(HaveLen(1))
		Expect(program.GetText()).To(HavePrefix("funcf(){ti}"))
	})

	It("Should split the statements of a body with no edit at its wrapper", func() {
		body := "x := 1 return x"
		_, diag := parser.ParseBody(body)
		unwrapped := *parser.UnwrapDiagnostics(diag, body)
		Expect(fix(body, unwrapped[0])).To(Equal("x := 1\nreturn x"))
	})

	DescribeTable(
		"Should read a line end as a space with free lines",
		func(source, text string) {
			program := MustSucceed(parser.Parse(source, parser.Config{FreeLines: true}))
			Expect(program.GetText()).To(HavePrefix(text))
		},
		Entry("a '-' under a call", "stage s {\nf()\n-1 -> a\n}", "stages{f()-1->a}"),
		Entry(
			"two steps on one line",
			"stage s { a -> b, c -> d }",
			"stages{a->b,c->d}",
		),
		Entry("a return", "func f() f64 {\nreturn\n5\n}", "funcf()f64{return5}"),
	)
})

// flowTexts returns the text of each flow in node, in order.
func flowTexts(node antlr.Tree) []string {
	if flow, ok := node.(parser.IFlowStatementContext); ok {
		return []string{flow.GetText()}
	}
	return lo.FlatMap(node.GetChildren(), func(c antlr.Tree, _ int) []string {
		return flowTexts(c)
	})
}
