// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter_test

import (
	"github.com/antlr4-go/antlr/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	xlsp "github.com/synnaxlabs/x/lsp"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// rootOf returns the root scope of the analyzed source.
func rootOf(ctx SpecContext, source string) *symbol.Symbol {
	GinkgoHelper()
	aCtx := acontext.NewRoot(ctx, MustSucceed(parser.Parse(source)), NewRoot(nil))
	analyzer.AnalyzeProgram(aCtx)
	return aCtx.Scope.Root()
}

var _ = Describe("AddImport", func() {
	It("Should add a loose import to a file with no import", func(ctx SpecContext) {
		edits := formatter.AddImport(rootOf(ctx, "func f() {}\n"), "time")
		Expect(edits).To(Equal([]protocol.TextEdit{{NewText: "import time\n\n"}}))
	})

	It("Should add a loose import with no root scope", func() {
		Expect(formatter.AddImport(nil, "time")).
			To(Equal([]protocol.TextEdit{{NewText: "import time\n\n"}}))
	})

	It(
		"Should put an existing import and the new one in one block",
		func(ctx SpecContext) {
			edits := formatter.AddImport(rootOf(ctx, "import math as m\n"), "time")
			Expect(edits).To(Equal([]protocol.TextEdit{{
				Range:   protocol.Range{End: protocol.Position{Character: 16}},
				NewText: "import (\n    math as m\n    time\n)\n",
			}}))
		},
	)

	It("Should remove each import statement after the first", func(ctx SpecContext) {
		edits := formatter.AddImport(
			rootOf(ctx, "import math\nimport stable\n"),
			"time",
		)
		Expect(edits).To(Equal([]protocol.TextEdit{
			{
				Range:   protocol.Range{End: protocol.Position{Character: 11}},
				NewText: "import (\n    math\n    stable\n    time\n)\n",
			},
			{Range: protocol.Range{
				Start: protocol.Position{Line: 1},
				End:   protocol.Position{Line: 2},
			}},
		}))
	})

	DescribeTable("Should give no edit for a module the file imports",
		func(ctx SpecContext, source string) {
			Expect(formatter.AddImport(rootOf(ctx, source), "time")).To(BeEmpty())
		},
		Entry("by its name", "import time\n"),
		Entry("with an alias", "import time as t\n"),
	)
})

var _ = Describe("RemoveImport", func() {
	DescribeTable("Should remove the import",
		func(ctx SpecContext, source, alias, expected string) {
			item, ok := rootOf(ctx, source).FindChild(alias).AST.(parser.IImportItemContext)
			Expect(ok).To(BeTrue())
			edit := formatter.RemoveImport(item)
			Expect(xlsp.ApplyIncrementalChange(
				source,
				&protocol.TextDocumentContentChangePartial{
					Range: edit.Range,
					Text:  edit.NewText,
				},
			)).To(Equal(expected))
		},
		Entry(
			"with its statement when it is alone",
			"import time\n\nfunc f() {}\n",
			"time",
			"\nfunc f() {}\n",
		),
		Entry(
			"when it is the first of a block",
			"import (\n    math\n    time\n)\n",
			"math",
			"import (\n    time\n)\n",
		),
		Entry(
			"when it is the last of a block",
			"import (\n    math\n    time\n)\n",
			"time",
			"import (\n    math\n)\n",
		),
	)
})

// applied returns source with edit made.
func applied(source string, edit protocol.TextEdit) string {
	return xlsp.ApplyIncrementalChange(
		source,
		&protocol.TextDocumentContentChangePartial{
			Range: edit.Range,
			Text:  edit.NewText,
		},
	)
}

var _ = Describe("RemoveToken", func() {
	DescribeTable("Should remove the token and the white space after it",
		func(source, expected string) {
			token := MustSucceed(parser.Parse(source)).
				TopLevelItem(0).
				StageDeclaration().
				IDENTIFIER().
				GetSymbol()
			Expect(applied(source, formatter.RemoveToken(token))).To(Equal(expected))
		},
		Entry("with a space after it", "stage s {}", "stage {}"),
		Entry("with no space after it", "stage s{}", "stage {}"),
		Entry("with a newline after it", "stage s\n  {}", "stage {}"),
		Entry("with a comment after it", "stage s // c\n{}", "stage // c\n{}"),
	)
})

var _ = Describe("ReplaceToken", func() {
	It("Should change the token to the text", func() {
		source := "stage s() {}\nx := 1"
		token := MustSucceed(parser.Parse(source)).
			TopLevelItem(1).
			VariableDeclaration().
			LocalVariable().
			DECLARE().
			GetSymbol()
		Expect(
			applied(source, formatter.ReplaceToken(token, "$=")),
		).To(Equal("stage s() {}\nx $= 1"))
	})

	It("Should give a token with no place in the source an empty range at 0", func() {
		token := antlr.NewCommonToken(&antlr.TokenSourceCharStreamPair{}, 0, 0, -1, -1)
		token.SetText("<missing '='>")
		Expect(formatter.ReplaceToken(token, "$=").Range).To(Equal(protocol.Range{}))
	})
})

var _ = Describe("RemoveStatement", func() {
	DescribeTable("Should remove the statement",
		func(source, expected string) {
			stmt := MustSucceed(parser.Parse(source)).TopLevelItem(0).AuthorityBlock()
			Expect(applied(source, formatter.RemoveStatement(stmt))).To(Equal(expected))
		},
		Entry("with the newline after it", "authority 1\nx := 1\n", "x := 1\n"),
		Entry("at the end of the source", "authority 1", ""),
		Entry(
			"on more than one line",
			"authority (\n    1\n)\nx := 1\n",
			"x := 1\n",
		),
	)

	DescribeTable(
		"Should remove a statement in a block",
		func(source, expected string) {
			stmt := MustSucceed(parser.Parse(source)).
				TopLevelItem(0).
				FunctionDeclaration().
				Block().
				Statement(0)
			Expect(applied(source, formatter.RemoveStatement(stmt))).To(Equal(expected))
		},
		Entry(
			"with its indent when it is alone on its line",
			"func f() {\n    break\n    x := 1\n}",
			"func f() {\n    x := 1\n}",
		),
		Entry(
			"with its line when the line ends in CRLF",
			"func f() {\r\n    break\r\n    x := 1\r\n}",
			"func f() {\r\n    x := 1\r\n}",
		),
		Entry(
			"with no other code of its line",
			"func f() { break\n    x := 1\n}",
			"func f() {     x := 1\n}",
		),
		Entry(
			"with nothing more when code follows it",
			"func f() { break }",
			"func f() {  }",
		),
	)
})

var _ = Describe("InsertBefore", func() {
	It("Should add the text before the node", func() {
		source := "func f() {\n    return 1\n}"
		block := MustSucceed(parser.Parse(source)).
			TopLevelItem(0).
			FunctionDeclaration().
			Block()
		Expect(
			applied(source, formatter.InsertBefore(block, "i64 ")),
		).To(Equal("func f() i64 {\n    return 1\n}"))
	})
})

var _ = Describe("Replace", func() {
	It("Should change the code at the node to the text", func() {
		source := "x := 1 + 2\ny := 3"
		expr := MustSucceed(parser.Parse(source)).
			TopLevelItem(0).
			VariableDeclaration().
			LocalVariable().
			Expression()
		Expect(
			applied(source, formatter.Replace(expr, "f(1 + 2)")),
		).To(Equal("x := f(1 + 2)\ny := 3"))
	})
})
