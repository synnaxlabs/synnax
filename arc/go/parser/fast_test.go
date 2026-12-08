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
	"math"
	"strings"
	"testing"
	"time"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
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

func (c *itemCounter) EnterStageItem(*parser.StageItemContext) { c.count++ }

func (c *itemCounter) EnterSequenceItem(*parser.SequenceItemContext) { c.count++ }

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
			2,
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

	// A parse that reads to the end of the chain at each link takes 16 times as long
	// for 4 times the links. Each length takes its fastest of three runs.
	DescribeTable(
		"Should parse in time linear in the length of a chain",
		func(
			parse func(n int),
		) {
			fastest := func(n int) time.Duration {
				best := time.Duration(math.MaxInt64)
				for range 3 {
					start := time.Now()
					parse(n)
					best = min(best, time.Since(start))
				}
				return best
			}
			short, long := fastest(1_000), fastest(4_000)
			Expect(long).To(BeNumerically("<", 8*short))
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
