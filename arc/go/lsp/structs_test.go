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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Structs", func() {
	const source = "struct tank {\n" +
		"    pt chan f32,\n" +
		"    limit f32,\n" +
		"}\n" +
		"tank_a := tank{pt = a_pt, limit = 300}\n" +
		"func level(t tank) f32 {\n" +
		"    return t.limit\n" +
		"}\n" +
		"x := tank_a.limit + level(tank_a)\n"
	var (
		server *lsp.Server
		uri    uri.URI
	)
	BeforeEach(func(ctx SpecContext) {
		server, uri = SetupTestServer()
		OpenArcDocument(server, ctx, uri, source)
	})

	DescribeTable(
		"Should color",
		func(ctx SpecContext, line, char, length, tokenType int) {
			tokens := decodeSemanticTokens(SemanticTokens(server, ctx, uri).Data)
			Expect(tokens).To(ContainElement(decodedToken{
				Line:      uint32(line),
				StartChar: uint32(char),
				Length:    uint32(length),
				TokenType: uint32(tokenType),
			}))
		},
		Entry("the struct keyword as a keyword", 0, 0, 6, lsp.SemanticTokenTypeKeyword),
		Entry("the name of a struct as a type", 0, 7, 4, lsp.SemanticTokenTypeType),
		Entry("the struct of a value as a type", 4, 10, 4, lsp.SemanticTokenTypeType),
		Entry(
			"the struct of a parameter as a type",
			5,
			13,
			4,
			lsp.SemanticTokenTypeType,
		),
		Entry("a field of a declaration as a parameter", 1, 4, 2, 8),
		Entry("a field of a value as a parameter", 4, 26, 5, 8),
		Entry(
			"a field of a struct parameter as an input",
			6,
			13,
			5,
			int(tokenTypeInput),
		),
		Entry(
			"a field of a struct variable as a variable",
			8, 12, 5, lsp.SemanticTokenTypeVariable,
		),
	)

	DescribeTable(
		"Should hover",
		func(ctx SpecContext, line, char int, want ...string) {
			hover := Hover(server, ctx, uri, uint32(line), uint32(char))
			Expect(hover).ToNot(BeNil())
			for _, text := range want {
				Expect(HoverContents(hover)).To(ContainSubstring(text))
			}
		},
		Entry("a struct with its fields", 0, 8, "Struct", "pt chan f32,", "limit f32,"),
		Entry(
			"a struct variable with its fields",
			4,
			2,
			"Struct Variable",
			"limit f32",
		),
		Entry(
			"a struct parameter with its fields",
			5,
			11,
			"Struct Parameter",
			"pt chan",
		),
		Entry("a struct parameter in a field path", 6, 11, "Struct Parameter"),
		Entry("a field of a struct parameter", 6, 14, "t.limit", "Field", "f32"),
		Entry("a field of a struct variable", 8, 14, "tank_a.limit", "Field", "f32"),
		Entry("a field name in a struct value", 4, 27, "limit", "Field", "f32"),
	)

	DescribeTable("Should go to",
		func(ctx SpecContext, line, char int, want protocol.Range) {
			locations := Definition(server, ctx, uri, uint32(line), uint32(char))
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range).To(Equal(want))
		},
		Entry("the struct from a value", 4, 11, protocol.Range{
			Start: protocol.Position{Line: 0, Character: 7},
			End:   protocol.Position{Line: 0, Character: 11},
		}),
		Entry("the struct from a parameter", 5, 14, protocol.Range{
			Start: protocol.Position{Line: 0, Character: 7},
			End:   protocol.Position{Line: 0, Character: 11},
		}),
		Entry("the field from a field of a struct parameter", 6, 14, protocol.Range{
			Start: protocol.Position{Line: 2, Character: 4},
			End:   protocol.Position{Line: 2, Character: 9},
		}),
		Entry("the field from a field of a struct variable", 8, 14, protocol.Range{
			Start: protocol.Position{Line: 2, Character: 4},
			End:   protocol.Position{Line: 2, Character: 9},
		}),
		Entry("the field from a field name in a struct value", 4, 27, protocol.Range{
			Start: protocol.Position{Line: 2, Character: 4},
			End:   protocol.Position{Line: 2, Character: 9},
		}),
	)

	Describe("A struct variable in a function", func() {
		const local = "struct tank {\n" +
			"    pt chan f32,\n" +
			"    limit f32,\n" +
			"}\n" +
			"func f() f32 {\n" +
			"    t := tank{pt = a_pt, limit = 300}\n" +
			"    return t.limit\n" +
			"}\n"
		BeforeEach(func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, local)
		})

		It("Should hover the variable and its field", func(ctx SpecContext) {
			Expect(HoverContents(Hover(server, ctx, uri, 5, 4))).
				To(And(
					ContainSubstring("Struct Variable"),
					ContainSubstring("limit f32"),
				))
			Expect(HoverContents(Hover(server, ctx, uri, 6, 14))).
				To(ContainSubstring("t.limit"))
		})

		It("Should go to the field from a use of it", func(ctx SpecContext) {
			locations := Definition(server, ctx, uri, 6, 14)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start).
				To(Equal(protocol.Position{Line: 2, Character: 4}))
		})

		It("Should give the fields after a dot", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, strings.Replace(
				local, "return t.limit", "return t.", 1,
			))
			list := Completion(server, ctx, uri, 6, 13)
			Expect(lo.Map(list.Items, func(
				i protocol.CompletionItem, _ int,
			) string {
				return i.Label
			})).To(Equal([]string{"pt", "limit"}))
		})
	})

	Describe("Completion", func() {
		labels := func(list *protocol.CompletionList) []string {
			return lo.Map(list.Items, func(i protocol.CompletionItem, _ int) string {
				return i.Label
			})
		}

		It("Should give the fields of a struct variable after a dot", func(
			ctx SpecContext,
		) {
			OpenArcDocument(server, ctx, uri, source+"y := tank_a.")
			list := Completion(server, ctx, uri, 9, 12)
			Expect(labels(list)).To(Equal([]string{"pt", "limit"}))
			Expect(ItemDetail(list.Items[0])).To(Equal("chan f32"))
		})

		It("Should give the fields that start with the text after the dot", func(
			ctx SpecContext,
		) {
			OpenArcDocument(server, ctx, uri, source+"y := tank_a.li")
			Expect(labels(Completion(server, ctx, uri, 9, 14))).
				To(Equal([]string{"limit"}))
		})

		It("Should give a struct as the type of a parameter", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, uri, source+"func other(t ta) {\n}\n")
			Expect(labels(Completion(server, ctx, uri, 9, 15))).
				To(ContainElement("tank"))
		})
	})
})
