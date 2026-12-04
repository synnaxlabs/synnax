// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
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

	It("Placeholders should place each token at its line, column, and offset", func() {
		src := "x := \"é\"\ns := f`a\n{stand.pt + 1}`"
		holders := text.Placeholders(lex(src), parser.Config{})
		Expect(holders).To(HaveLen(1))
		stand := holders[0][0]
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
