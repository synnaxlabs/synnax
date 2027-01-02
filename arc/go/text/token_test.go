// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/set"
)

var _ = Describe("Tokens", func() {
	lex := func(src string) []antlr.Token {
		lexer := parser.NewLexer(src, parser.Config{})
		lexer.RemoveErrorListeners()
		return lexer.GetAllTokens()
	}
	texts := func(tokens []antlr.Token, indexes set.Set[int]) []string {
		out := []string{}
		for i, t := range tokens {
			if indexes.Contains(i) {
				out = append(out, t.GetText())
			}
		}
		return out
	}

	DescribeTable("ImportNames should hold each module name of an import",
		func(src string, names ...string) {
			tokens := lex(src)
			Expect(texts(tokens, text.ImportNames(tokens))).To(Equal(names))
		},
		Entry("a bare import", "import math\nx := pt", "math"),
		Entry("a dotted import with an alias", "import a.b as c\nx := pt",
			"a", "b", "c"),
		Entry("an import block", "import (\n    math as m\n    time\n)\nx := pt",
			"math", "m", "time"),
		Entry("no import", "x := math.inf"),
	)

	DescribeTable("IsUnit should accept only the units of numbers and types",
		func(src string, names ...string) {
			tokens := lex(src)
			found := set.New[int]()
			for i := range tokens {
				if text.IsUnit(tokens, i) {
					found.Add(i)
				}
			}
			Expect(texts(tokens, found)).To(Equal(append([]string{}, names...)))
		},
		Entry("a unit after a number", "x := 5psi + 2.5bar", "psi", "bar"),
		Entry("a name after a number and a space", "5 psi"),
		Entry("a unit in a type", "x f64 psi := p", "psi"),
		Entry("a composed unit in a type",
			"x f32 kg*m^2/s := v * w", "kg", "m", "s"),
		Entry("a composed unit with spaces", "func f(v i64 m / s) {}", "m", "s"),
		Entry("the unit of a cast", "x := f64 km/h(v) / t", "km", "h"),
		Entry("a name after a product of numbers", "x := 2 * 3 * s"),
		Entry("a name after a quotient of a unit", "x := 50km / h", "km"),
		Entry("a name after a declaration", "x := psi"),
		Entry("a name after a type with no unit", "x f64 := m / s"),
		Entry("the first name", "psi * 2"),
	)

	It("Paths should return the dotted names apart from skipped identifiers", func() {
		tokens := lex("x := a.b + c . d.e(1) + f + g.h")
		var skip set.Set[int]
		for i, t := range tokens {
			if t.GetText() == "g" {
				skip = set.New(i)
			}
		}
		paths := text.Paths(tokens, skip)
		Expect(paths).To(HaveLen(2))
		Expect(paths[0].Name.String()).To(Equal("a.b"))
		Expect(texts(tokens, set.New(paths[0].Idents...))).To(Equal([]string{"a", "b"}))
		Expect(paths[1].Name.String()).To(Equal("c.d.e"))
		Expect(paths[1].Name.Callee).To(BeTrue())
	})

	It("Paths should return a quoted path of one token", func() {
		tokens := lex(`x := 'pt-01' + 'Stand A.pt'(1) + pt`)
		paths := text.Paths(tokens, nil)
		Expect(paths).To(HaveLen(2))
		Expect(paths[0].Name).To(Equal(parser.Name{Head: "pt-01", Quoted: true}))
		Expect(texts(tokens, set.New(paths[0].Idents...))).
			To(Equal([]string{"'pt-01'"}))
		Expect(paths[1].Name).
			To(Equal(parser.Name{Head: "Stand A.pt", Quoted: true, Callee: true}))
	})

	DescribeTable("CalleeAt should report whether a call follows the name",
		func(src, ident string, callee bool) {
			tokens := lex(src)
			i := slices.IndexFunc(tokens, func(t antlr.Token) bool {
				return t.GetText() == ident
			})
			Expect(i).To(BeNumerically(">=", 0))
			Expect(text.CalleeAt(tokens, i)).To(Equal(callee))
		},
		Entry("a bare call", "x := len(y)", "len", true),
		Entry("the head of a dotted call", "x := math.avg(y)", "math", true),
		Entry("the tail of a dotted call", "x := math.avg(y)", "avg", true),
		Entry("a bare name", "x := len + y", "len", false),
		Entry("a dotted name with no call", "x := a.b + c", "a", false),
	)

	DescribeTable("ArgumentCallee should return the name that the call calls",
		func(src, ident, callee string, argument bool) {
			tokens := lex(src)
			i := slices.IndexFunc(tokens, func(t antlr.Token) bool {
				return t.GetText() == ident
			})
			Expect(i).To(BeNumerically(">=", 0))
			path, ok := text.ArgumentCallee(tokens, i)
			Expect(ok).To(Equal(argument))
			Expect(path.Name.String()).To(Equal(callee))
			Expect(path.Name.Callee).To(Equal(callee != ""))
			Expect(strings.Join(texts(tokens, set.New(path.Idents...)), ".")).
				To(Equal(callee))
		},
		Entry("the first argument", "f(a=1)", "a", "f", true),
		Entry("a later argument", "f(b=g(1), a=2)", "a", "f", true),
		Entry("an argument of a call that is an argument",
			"f(b=g(a=1))", "a", "g", true),
		Entry("a dotted callee", "x -> m.n.f(a=1)", "a", "m.n.f", true),
		Entry("spaces around the names", "m . f( a = 1)", "a", "m.f", true),
		Entry("a callee that is a member of a call", "f().g(a=1)", "a", "", true),
		Entry("a callee that is no name", "(1)(a=1)", "a", "", true),
		Entry("a value", "f(b=a)", "a", "", false),
		Entry("a positional argument", "f(a)", "a", "", false),
		Entry("an item of a body", "stage s { b = 1, a = 2 }", "a", "", false),
		Entry("an item with no bracket", "b = 1, a = 2", "a", "", false),
		Entry("the first name of the text", "a = 1", "a", "", false),
		Entry("the last name of the text", "f(a", "a", "", false),
		Entry("a token that is no identifier", "f(a=1)", "(", "", false),
	)

	It("Placeholders should place each token at its line, column, and offset", func() {
		src := "x := \"é\"\ns := f`a\n{stand.pt + 1}`"
		holders := text.Placeholders(lex(src), parser.Config{})
		Expect(holders).To(HaveLen(1))
		Expect(holders[0].Literal.Multi).To(BeTrue())
		stand := holders[0].Tokens[0]
		Expect(stand.GetText()).To(Equal("stand"))
		Expect(stand.GetLine()).To(Equal(3))
		Expect(stand.GetColumn()).To(Equal(1))
		runes := []rune(src)
		Expect(string(runes[stand.GetStart() : stand.GetStop()+1])).To(Equal("stand"))
	})

	It("Placeholders should skip a string that is not a format string", func() {
		Expect(text.Placeholders(lex(`s := "{pt}"`), parser.Config{})).To(BeEmpty())
	})
})
