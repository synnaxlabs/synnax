// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("A write with an arrow in a function", func() {
	const source = "struct tank {\n" +
		"    vlv chan f64,\n" +
		"    limit f64,\n" +
		"}\n" +
		"func shut(t tank, cmd chan f64, gain f64) {\n" +
		"    held := cmd\n" +
		"    y := gain\n" +
		"    y -> cmd\n" +
		"    1.0 -> t.vlv\n" +
		"    2.0 -> held\n" +
		"    3.0 -> pump\n" +
		"    \n" +
		"}\n"
	var (
		server *lsp.Server
		doc    uri.URI
		client *MockClient
	)
	calc := symbol.Symbol{
		Name: "calc",
		Kind: symbol.KindChannel,
		Type: types.ReadChan(types.F64()),
		ID:   3,
	}
	BeforeEach(func() {
		server, doc, client = SetupChannelServer(
			Channel(1, "pump", types.F64()),
			Channel(2, "rig.tank 1", types.F64()),
			calc,
		)
	})

	at := func(line, start, end uint32) protocol.Range {
		return protocol.Range{
			Start: protocol.Position{Line: line, Character: start},
			End:   protocol.Position{Line: line, Character: end},
		}
	}

	It("Should report no problem", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, source)
		Expect(client.Diagnostics()).To(BeEmpty())
	})

	It("Should color the arrow and the target", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, source)
		tokens := decodeSemanticTokens(SemanticTokens(server, ctx, doc).Data)
		Expect(tokens).To(ContainElements(
			decodedToken{
				Line: 10, StartChar: 8, Length: 2,
				TokenType: lsp.SemanticTokenTypeEdgeContinuous,
			},
			decodedToken{
				Line: 10, StartChar: 11, Length: 4,
				TokenType: lsp.SemanticTokenTypeChannel,
			},
		))
	})

	It("Should hover the target", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, source)
		hover := Hover(server, ctx, doc, 7, 10)
		Expect(HoverContents(hover)).To(ContainSubstring("chan f64"))
	})

	DescribeTable("Should go to the declaration of the target",
		func(ctx SpecContext, line, char int, want protocol.Range) {
			OpenArcDocument(server, ctx, doc, source)
			locations := Definition(server, ctx, doc, uint32(line), uint32(char))
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start).To(Equal(want.Start))
		},
		Entry("an input", 7, 10, at(4, 18, 21)),
		Entry("a field", 8, 14, at(1, 4, 7)),
		Entry("an alias", 9, 12, at(5, 4, 8)),
	)

	It("Should rename the target with its declaration", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, source)
		edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: doc},
			Position:     protocol.Position{Line: 9, Character: 12},
			NewName:      "valve",
		}))
		Expect(edit.Changes[doc]).To(ConsistOf(
			protocol.TextEdit{Range: at(5, 4, 8), NewText: "valve"},
			protocol.TextEdit{Range: at(9, 11, 15), NewText: "valve"},
		))
	})

	DescribeTable("Should complete only names that the statement can write",
		func(ctx SpecContext, line string, want ...string) {
			OpenArcDocument(server, ctx, doc, source)
			content := source[:len(source)-len("    \n}\n")]
			OpenArcDocument(server, ctx, doc, content+line+"\n}\n")
			list := Completion(server, ctx, doc, 11, uint32(len(line)))
			Expect(lo.Map(list.Items, func(i protocol.CompletionItem, _ int) string {
				return i.Label
			})).To(ConsistOf(want))
		},
		Entry("a partial name of a channel", "    1.0 -> pu", "pump"),
		Entry("a partial name of an input", "    1.0 -> cm", "cmd"),
		Entry("a partial name of an alias", "    1.0 -> he", "held"),
		Entry("a partial name of a value", "    1.0 -> ga"),
		Entry("a partial name of a channel that is read-only", "    1.0 -> ca"),
		Entry("a partial name of a function or a module", "    1.0 -> ma"),
		Entry("a struct", "    1.0 -> t", "t", "t.vlv", "rig.tank 1"),
		Entry("the fields of a struct", "    1.0 -> t.", "vlv"),
		Entry("a partial name of a field", "    1.0 -> t.v", "vlv"),
		Entry("the fields of a module", "    1.0 -> math."),
	)

	It("Should offer no keyword right after the arrow", func(ctx SpecContext) {
		content := source[:len(source)-len("    \n}\n")] + "    1.0 -> \n}\n"
		OpenArcDocument(server, ctx, doc, content)
		labels := lo.Map(
			Completion(server, ctx, doc, 11, 11).Items,
			func(i protocol.CompletionItem, _ int) string { return i.Label },
		)
		Expect(labels).To(ContainElement("pump"))
		Expect(labels).ToNot(ContainElements("true", "if", "len"))
	})

	It("Should complete a statement after the target", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, source)
		labels := lo.Map(
			Completion(server, ctx, doc, 11, 4).Items,
			func(i protocol.CompletionItem, _ int) string { return i.Label },
		)
		Expect(labels).To(ContainElements("if", "return"))
	})

	It("Should change a write of a variable to an assignment", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, doc, "func f() {\n    y := 1\n    y + 2 -> y\n}\n")
		diags := client.Diagnostics()
		Expect(diags).To(HaveLen(1))
		actions := asCodeActions(MustSucceed(server.CodeAction(
			ctx,
			&protocol.CodeActionParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: doc},
				Range:        diags[0].Range,
				Context:      protocol.CodeActionContext{Diagnostics: diags},
			},
		)))
		Expect(actions).To(HaveLen(1))
		Expect(actions[0].Title).To(Equal("Change to `y = y + 2`"))
		Expect(actions[0].Edit.Changes[doc]).To(ConsistOf(
			protocol.TextEdit{Range: at(2, 4, 14), NewText: "y = y + 2"},
		))
	})
})
