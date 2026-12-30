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
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// itemCounter counts the items of a program: top-level items, statements, and the
// items of stages and sequences.
type itemCounter struct {
	*parser.BaseArcParserListener
	count int
}

func (c *itemCounter) EnterTopLevelItem(*parser.TopLevelItemContext) { c.count++ }

func (c *itemCounter) EnterStatement(*parser.StatementContext) { c.count++ }

func (c *itemCounter) EnterBodyItem(*parser.BodyItemContext) { c.count++ }

func countItems(src string) int {
	GinkgoHelper()
	c := &itemCounter{BaseArcParserListener: &parser.BaseArcParserListener{}}
	antlr.ParseTreeWalkerDefault.Walk(c, MustSucceed(parser.Parse(src)))
	return c.count
}

// chain returns a function that returns n repeats of link in a return statement.
func chain(link string) func(n int) string {
	return func(n int) string {
		return "func f() f64 { return " + strings.Repeat(link, n) + "1 }"
	}
}

// nest returns a return statement with n levels of parentheses.
func nest(n int) string {
	return "func f() f64 { return " + strings.Repeat("(", n) + "1" +
		strings.Repeat(")", n) + " }"
}

var _ = Describe("Fast parse", func() {
	DescribeTable(
		"Should parse a '-', '(' or '[' after an expression as LL prediction does",
		func(src string, items int) { Expect(countItems(src)).To(Equal(items)) },
		Entry("'-' after a flow into a name", "x -> y - 1 -> z", 2),
		Entry("'-' after a flow into a call", "x -> f(y) - 1 -> z", 2),
		Entry("'-' in a flow into an expression", "x -> y * 2 - 1 -> z", 1),
		Entry(
			"'-' on the next line of a declaration",
			"func f() {\n y := a\n -b\n}",
			2,
		),
		Entry(
			"'-' that starts a flow after a declaration",
			"sequence { stage a { x := y - 1\n -1 -> z } }",
			4,
		),
		Entry(
			"'(' on the next line of a declaration",
			"func f() {\n y := a\n (b)\n}",
			3,
		),
		Entry(
			"'(' that starts a flow after a declaration",
			"sequence { stage a { x := y\n (1) -> z } }",
			4,
		),
		Entry(
			"'[' on the next line of a declaration",
			"func f() {\n y := a\n [0]\n}",
			2,
		),
		Entry(
			"'[' that starts a flow after a declaration",
			"sequence { stage a { x := y\n [1] -> z } }",
			4,
		),
	)

	// A parse that reads to the end of the chain at each link takes 256 times as long
	// for 16 times the links, and a linear parse 16 times. The bound of 64 is far from
	// both. Each length takes its fastest of five runs, each after a GC.
	DescribeTable(
		"Should parse in time linear in the length of a chain",
		func(
			parse func(n int),
		) {
			fastest := func(n int) time.Duration {
				best := time.Duration(math.MaxInt64)
				for range 5 {
					runtime.GC()
					start := time.Now()
					parse(n)
					best = min(best, time.Since(start))
				}
				return best
			}
			short, long := fastest(1_000), fastest(16_000)
			Expect(long).To(BeNumerically("<", 64*short))
		},
		Entry("'-'", func(n int) { MustSucceed(parser.Parse(chain("x - ")(n))) }),
		Entry("calls", func(n int) { MustSucceed(parser.Parse(chain("x(1) + ")(n))) }),
		Entry(
			"indexes",
			func(n int) { MustSucceed(parser.Parse(chain("x[1] + ")(n))) },
		),
		Entry("parentheses", func(n int) {
			Expect(parser.Parse(nest(10 * n))).Error().
				To(MatchError(ContainSubstring("nesting is deeper than the parser allows")))
		}),
		Entry("'-' before parentheses past the depth limit", func(n int) {
			src := "func f() f64 { return " + strings.Repeat("x - ", n) +
				strings.Repeat("(", 300) + "1" + strings.Repeat(")", 300) + " }"
			Expect(parser.Parse(src)).Error().
				To(MatchError(ContainSubstring("nesting is deeper than the parser allows")))
		}),
	)
})

// entry is a parse entry point: the public function and the grammar rule it parses.
type entry struct {
	name   string
	parse  func(string) (antlr.ParseTree, *diagnostics.Diagnostics)
	parser func(*parser.ArcParser) antlr.ParseTree
}

var entries = []entry{
	{
		name: "program",
		parse: func(src string) (antlr.ParseTree, *diagnostics.Diagnostics) {
			return parser.Parse(src)
		},
		parser: func(p *parser.ArcParser) antlr.ParseTree { return p.Program() },
	},
	{
		name: "expression",
		parse: func(src string) (antlr.ParseTree, *diagnostics.Diagnostics) {
			return parser.ParseExpression(src)
		},
		parser: func(p *parser.ArcParser) antlr.ParseTree { return p.Expression() },
	},
	{
		name: "statement",
		parse: func(src string) (antlr.ParseTree, *diagnostics.Diagnostics) {
			return parser.ParseStatement(src)
		},
		parser: func(p *parser.ArcParser) antlr.ParseTree { return p.Statement() },
	},
	{
		name: "block",
		parse: func(src string) (antlr.ParseTree, *diagnostics.Diagnostics) {
			return parser.ParseBlock(src)
		},
		parser: func(p *parser.ArcParser) antlr.ParseTree { return p.Block() },
	},
}

// longExpected matches a set of more than 3 expected tokens at the end of an ANTLR
// message, which the parser leaves out.
var longExpected = regexp.MustCompile(` expecting \{.*(, .*){3,}\}$`)

// syntaxErrors collects each syntax error as its position and message, with no long set
// of expected tokens.
type syntaxErrors struct {
	*antlr.DefaultErrorListener
	errs []string
}

func (s *syntaxErrors) SyntaxError(
	_ antlr.Recognizer,
	_ any,
	line, column int,
	msg string,
	_ antlr.RecognitionException,
) {
	msg = longExpected.ReplaceAllString(msg, "")
	s.errs = append(s.errs, fmt.Sprintf("%d:%d syntax error: %s", line-1, column, msg))
}

// markCallParens gives the type CALL_LPAREN to each '(' that touches its operand.
func markCallParens(tokens []antlr.Token) {
	var back [2]int
	var prev antlr.Token
	for i, t := range tokens {
		if t.GetChannel() != antlr.TokenDefaultChannel {
			continue
		}
		if t.GetTokenType() == parser.ArcLexerLPAREN && prev != nil &&
			prev.GetStop()+1 == t.GetStart() && endsOperand(back) {
			marked := antlr.CommonTokenFactoryDEFAULT.Create(
				t.GetSource(),
				parser.ArcParserCALL_LPAREN,
				"",
				t.GetChannel(),
				t.GetStart(),
				t.GetStop(),
				t.GetLine(),
				t.GetColumn(),
			)
			marked.SetTokenIndex(t.GetTokenIndex())
			tokens[i] = marked
		}
		back, prev = [2]int{back[1], t.GetTokenType()}, t
	}
}

// endsOperand reports whether a call can follow the last of the two types in back.
func endsOperand(back [2]int) bool {
	switch back[1] {
	case parser.ArcLexerIDENTIFIER:
		return back[0] != parser.ArcLexerFUNC && back[0] != parser.ArcLexerSTAGE &&
			back[0] != parser.ArcLexerSEQUENCE
	case parser.ArcLexerFOR:
		return back[0] == parser.ArcLexerDOT
	case parser.ArcLexerRPAREN, parser.ArcLexerRBRACKET,
		parser.ArcLexerINTEGER_LITERAL, parser.ArcLexerFLOAT_LITERAL,
		parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI,
		parser.ArcLexerCHANNEL_PATH, parser.ArcLexerTRUE, parser.ArcLexerFALSE:
		return true
	}
	return false
}

// exactParse parses src with plain SLL prediction, and again with LL prediction when
// SLL reports an error: the parse before the fast parse. It returns the tree and the
// syntax errors. It puts a break before a write only where breaks holds one, so any
// other line that starts with '-' or '[' continues the line above where it can.
func exactParse(
	src string,
	rule func(*parser.ArcParser) antlr.ParseTree,
	breaks ...antlr.Token,
) (antlr.ParseTree, []string) {
	errs := &syntaxErrors{}
	lexer := parser.NewLexer(src, parser.Config{})
	lexer.RemoveErrorListeners()
	lexer.AddErrorListener(errs)
	stream := antlr.NewCommonTokenStream(lexer, 0)
	stream.Fill()
	markCallParens(stream.GetAllTokens())
	parser.MarkStructBraces(stream.GetAllTokens())
	for _, t := range breaks {
		stream.GetAllTokens()[t.GetTokenIndex()] = t
	}
	sll := &syntaxErrors{}
	p := parser.NewArcParser(stream)
	p.RemoveErrorListeners()
	p.AddErrorListener(sll)
	p.GetInterpreter().SetPredictionMode(antlr.PredictionModeSLL)
	tree := rule(p)
	if len(sll.errs) > 0 {
		stream.Seek(0)
		p.SetTokenStream(stream)
		p.RemoveErrorListeners()
		p.AddErrorListener(errs)
		p.GetInterpreter().SetPredictionMode(antlr.PredictionModeLL)
		tree = rule(p)
	}
	if next := stream.LT(1); len(errs.errs) == 0 &&
		next.GetTokenType() != antlr.TokenEOF {
		errs.SyntaxError(
			nil,
			next,
			next.GetLine(),
			next.GetColumn(),
			"extraneous input '"+next.GetText()+"' expecting <EOF>",
			nil,
		)
	}
	return tree, errs.errs
}

// treeString writes every rule and token of tree in order.
func treeString(tree antlr.Tree) string {
	var b strings.Builder
	var walk func(antlr.Tree)
	walk = func(t antlr.Tree) {
		switch n := t.(type) {
		case antlr.TerminalNode:
			tok := n.GetSymbol()
			fmt.Fprintf(
				&b,
				" %d@%d%q",
				tok.GetTokenType(),
				tok.GetTokenIndex(),
				tok.GetText(),
			)
		case antlr.RuleContext:
			fmt.Fprintf(&b, " (%d", n.GetRuleIndex())
			for _, c := range n.GetChildren() {
				walk(c)
			}
			b.WriteString(")")
		}
	}
	walk(tree)
	return b.String()
}

// diagnosticStrings writes each diagnostic as its position and message.
func diagnosticStrings(diag *diagnostics.Diagnostics) []string {
	out := make([]string, 0, len(*diag))
	for _, d := range *diag {
		out = append(out, fmt.Sprintf(
			"%d:%d %s",
			d.Range.Start.Line,
			d.Range.Start.Character,
			d.Message,
		))
	}
	return out
}

// expectSameAsExact checks that the entry gives the tree and the syntax errors of the
// exact parse.
func expectSameAsExact(e entry, src string) {
	GinkgoHelper()
	tree, diag := e.parse(src)
	// A space before a paren ends the parse before the fast parse and the exact one.
	if diag != nil && (*diag)[0].Code == codes.ParenSpacing.Code {
		return
	}
	if diag != nil && (*diag)[0].Code == codes.BraceSpacing.Code {
		return
	}
	var breaks []antlr.Token
	if diag == nil {
		breaks = writeBreaks(tree)
	}
	want, wantErrs := exactParse(src, e.parser, breaks...)
	if diag != nil {
		// An error gives no tree, so it does not show the breaks in a body.
		if lineWrite.MatchString(src) {
			return
		}
		Expect(diagnosticStrings(diag)).To(
			Equal(append([]string{}, wantErrs...)),
			"%s: %q",
			e.name,
			src,
		)
		return
	}
	Expect(wantErrs).To(BeEmpty(), "%s: %q", e.name, src)
	Expect(treeString(tree)).To(Equal(treeString(want)), "%s: %q", e.name, src)
}

// specSources returns every string literal in the parser specs.
func specSources() []string {
	GinkgoHelper()
	files := MustSucceed(filepath.Glob("*_test.go"))
	Expect(files).ToNot(BeEmpty())
	seen := set.New[string]()
	var sources []string
	for _, name := range files {
		file := MustSucceed(goparser.ParseFile(token.NewFileSet(), name, nil, 0))
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			src := MustSucceed(strconv.Unquote(lit.Value))
			if !seen.Contains(src) {
				seen.Add(src)
				sources = append(sources, src)
			}
			return true
		})
	}
	return sources
}

// lineWrite matches a body with a line that starts with '-' or '[' before a '->'.
var lineWrite = regexp.MustCompile(`(^|func)[^{]*\{[\s\S]*\n\s*[-\[][^\n]*->`)

// writeBreaks returns each break before a write in tree.
func writeBreaks(tree antlr.Tree) []antlr.Token {
	if leaf, ok := tree.(antlr.TerminalNode); ok {
		if leaf.GetSymbol().GetTokenType() == parser.ArcParserWRITE_BREAK {
			return []antlr.Token{leaf.GetSymbol()}
		}
		return nil
	}
	return lo.FlatMap(tree.GetChildren(), func(c antlr.Tree, _ int) []antlr.Token {
		return writeBreaks(c)
	})
}

// holdsWrite reports whether tree holds a write in a function body.
func holdsWrite(tree antlr.Tree) bool {
	if stmt, ok := tree.(parser.IStatementContext); ok && stmt.ARROW() != nil {
		return true
	}
	return slices.ContainsFunc(tree.GetChildren(), holdsWrite)
}

var _ = Describe("Write breaks", func() {
	It("Should change the tree of no source that holds no write in a function", func() {
		compared := 0
		for _, src := range specSources() {
			for _, e := range entries {
				want, errs := exactParse(src, e.parser)
				if len(errs) > 0 || holdsWrite(want) {
					continue
				}
				got, diag := e.parse(src)
				if diag != nil && ((*diag)[0].Code == codes.ParenSpacing.Code ||
					(*diag)[0].Code == codes.BraceSpacing.Code) {
					continue
				}
				compared++
				Expect(diag).ToNot(HaveOccurred(), "%s: %q", e.name, src)
				Expect(treeString(got)).To(
					Equal(treeString(want)),
					"%s: %q",
					e.name,
					src,
				)
			}
		}
		Expect(compared).To(BeNumerically(">", 500))
	})
})

var _ = Describe("Fast parse differential", func() {
	It(
		"Should give the tree and errors of the exact parse for every spec source",
		func() {
			sources := specSources()
			Expect(len(sources)).To(BeNumerically(">", 500))
			for _, src := range sources {
				for _, e := range entries {
					expectSameAsExact(e, src)
				}
			}
		},
	)

	DescribeTable(
		"Should give the tree of the exact parse for the example programs",
		func(path string) {
			src := string(MustSucceed(fs.ReadFile(os.DirFS("../../.."), path)))
			MustSucceed(parser.Parse(src))
			expectSameAsExact(entries[0], src)
		},
		Entry("abort sequence", "client/py/examples/control/tpc/abort_sequence.arc"),
		Entry(
			"control sequence",
			"client/py/examples/control/tpc/control_sequence.arc",
		),
		Entry("valve timing", "client/py/examples/control/tpc/valve_timing.arc"),
		Entry("sample sequence", "console/src/feature/project/sampleSequence.arc"),
		Entry("sample simulator", "console/src/feature/project/sampleSimulator.arc"),
	)

	DescribeTable(
		"Should give the tree and errors of the exact parse",
		func(src string) {
			for _, e := range entries {
				expectSameAsExact(e, src)
				expectSameAsExact(e, "func f() f64 { return "+src+" }")
			}
		},
		Entry("'-' before a negation", "a - -b"),
		Entry("'-' before two negations", "a - - - b"),
		Entry("a chain of calls and an index", "f(1)(2)[3](4)"),
		Entry("calls, indexes, negation and powers", "a[1](2) - -3 * b ^ 2 - c"),
		Entry(
			"comments and newlines in a chain",
			"a -\n // c\n b(1)\n /* d */ [2] - c",
		),
		Entry("a unit before '-'", "5ms - 3"),
		Entry("a trailing '-'", "a -"),
		Entry("an open call", "a("),
		Entry("an open index", "a["),
		Entry("a trailing negation", "a - -"),
	)

	DescribeTable(
		"Should give the tree of the exact parse for an index after a declaration",
		func(src string) { expectSameAsExact(entries[0], src) },
		Entry("'[0]' in a function", "func f() {\n x := a\n [0]\n}"),
		Entry("'[0:1]' in a function", "func f() {\n x := a\n [0:1]\n}"),
		Entry("'[0]' in a stage", "sequence { stage s { x := y\n [0] -> z } }"),
		Entry("'[0:1]' in a stage", "sequence { stage s { x := y\n [0:1] -> z } }"),
	)
})

func BenchmarkParseChain(b *testing.B) {
	for _, bc := range []struct {
		name string
		link string
	}{
		{name: "minus", link: "x - "},
		{name: "call", link: "x(1) + "},
		{name: "index", link: "x[1] + "},
	} {
		b.Run(bc.name, func(b *testing.B) {
			src := chain(bc.link)(2_000)
			for b.Loop() {
				if _, diag := parser.Parse(src); diag != nil {
					b.Fatal(diag)
				}
			}
		})
	}
	b.Run("nesting", func(b *testing.B) {
		src := nest(10_000)
		for b.Loop() {
			if _, diag := parser.Parse(src); diag == nil {
				b.Fatal("parsed nesting past the depth limit")
			}
		}
	})
}
