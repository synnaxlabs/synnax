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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Rename", func() {
	var (
		server *lsp.Server
		docURI uri.URI
	)

	BeforeEach(func() {
		server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
			return NewRoot(nil)
		}}))
		server.SetClient(&MockClient{})
		docURI = "file:///test.arc"
	})

	Describe("PrepareRename", func() {
		It("should return range for renameable variable", func(ctx SpecContext) {
			content := `func test() {
    x i32 := 42
    y := x + 10
}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(
				server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 4},
				}),
			)
			Expect(result).ToNot(BeNil())
			r, ok := result.(*protocol.Range)
			Expect(ok).To(BeTrue(), "expected a *protocol.Range, got %T", result)
			Expect(r.Start.Line).To(Equal(uint32(1)))
			Expect(r.Start.Character).To(Equal(uint32(4)))
		})

		It("should return nil for keywords", func(ctx SpecContext) {
			content := `func test() {
    return 42
}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(
				server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: docURI,
					},
					Position: protocol.Position{
						Line:      1,
						Character: 5,
					},
				}),
			)
			Expect(result).To(BeNil())
		})

		It("should return nil for global/builtin symbols", func(ctx SpecContext) {
			server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
				return NewRoot(nil, symbol.Symbol{
					Name: "myGlobal",
					Type: types.I32(),
					Kind: symbol.KindVariable,
				})
			}}))
			server.SetClient(&MockClient{})

			content := "func test() i32 {\n    return myGlobal\n}"
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(
				server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: docURI,
					},
					Position: protocol.Position{
						Line:      1,
						Character: 12,
					},
				}),
			)
			Expect(result).To(BeNil())
		})

		It("should return nil when document not found", func(ctx SpecContext) {
			result := MustSucceed(
				server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: "file:///nonexistent.arc",
					},
					Position: protocol.Position{Line: 0, Character: 0},
				}),
			)
			Expect(result).To(BeNil())
		})
	})

	Describe("Rename", func() {
		It("should rename variable with multiple references", func(ctx SpecContext) {
			content := `func test() {
    x i32 := 42
    y := x + 10
    z := x * 2
}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{Line: 1, Character: 4},
				NewName:  "value",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes).To(HaveKey(docURI))
			edits := result.Changes[docURI]
			Expect(edits).To(HaveLen(3)) // declaration + 2 usages
			for _, edit := range edits {
				Expect(edit.NewText).To(Equal("value"))
			}
		})

		It(
			"should rename a variable in a placeholder of a format string",
			func(ctx SpecContext) {
				content := `func test() {
    count i32 := 42
    s := f"{count}"
}`
				OpenArcDocument(server, ctx, docURI, content)
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 4},
					NewName:      "total",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes[docURI]).To(Equal([]protocol.TextEdit{
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 4},
							End:   protocol.Position{Line: 1, Character: 9},
						},
						NewText: "total",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 12},
							End:   protocol.Position{Line: 2, Character: 17},
						},
						NewText: "total",
					},
				}))
			},
		)

		It("should rename function parameter", func(ctx SpecContext) {
			content := `func multiply() {x f64, y f64} f64 {
    return x * y
}`
			OpenArcDocument(server, ctx, docURI, content)

			// Click on 'x' in return statement
			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{Line: 1, Character: 11},
				NewName:  "first",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes).To(HaveKey(docURI))
			edits := result.Changes[docURI]
			Expect(edits).To(HaveLen(2)) // parameter + usage
			for _, edit := range edits {
				Expect(edit.NewText).To(Equal("first"))
			}
		})

		It("should rename a sequence parameter", func(ctx SpecContext) {
			content := `sequence main(x f32) {
    stage s {
        x -> out
    }
}`
			OpenArcDocument(server, ctx, docURI, content)
			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     protocol.Position{Line: 2, Character: 8},
				NewName:      "limit",
			}))
			Expect(result.Changes[docURI]).To(HaveLen(2))
			for _, edit := range result.Changes[docURI] {
				Expect(edit.NewText).To(Equal("limit"))
			}
		})

		DescribeTable("should rename a parameter and its second name apart",
			func(ctx SpecContext, line, character uint32, lines ...uint32) {
				OpenArcDocument(server, ctx, docURI, `stage watch(run sequence) {
    r := run
    r
}`)
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: line, Character: character},
					NewName:      "target",
				}))
				edits := result.Changes[docURI]
				Expect(edits).To(HaveLen(len(lines)))
				for i, edit := range edits {
					Expect(edit.NewText).To(Equal("target"))
					Expect(edit.Range.Start.Line).To(Equal(lines[i]))
				}
			},
			Entry("the second name", uint32(2), uint32(4), uint32(1), uint32(2)),
			Entry("the parameter", uint32(1), uint32(9), uint32(0), uint32(1)),
		)

		It(
			"should not rename variables across different functions",
			func(ctx SpecContext) {
				content := `func first() {
    x := 10
    y := x + 1
}

func second() {
    x := 20
    z := x + 2
}`
				OpenArcDocument(server, ctx, docURI, content)

				// Rename x in first function
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: docURI,
					},
					Position: protocol.Position{
						Line:      1,
						Character: 4,
					},
					NewName: "value",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes).To(HaveKey(docURI))
				edits := result.Changes[docURI]
				// Should only rename x in first function (declaration + usage)
				// NOT the x in second function
				Expect(edits).To(HaveLen(2))
				// Verify edits are on lines 1 and 2 (first function only)
				for _, edit := range edits {
					Expect(edit.Range.Start.Line).To(BeNumerically("<=", 2))
					Expect(edit.NewText).To(Equal("value"))
				}
			},
		)

		It("should rename stateful variable", func(ctx SpecContext) {
			content := `func counter() u32 {
    count u32 $= 0
    count = count + 1
    return count
}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{
					Line:      1,
					Character: 4,
				},
				NewName: "total",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes).To(HaveKey(docURI))
			edits := result.Changes[docURI]
			// count is used: declaration, assignment (left), addition (right), return
			Expect(edits).To(HaveLen(4))
			for _, edit := range edits {
				Expect(edit.NewText).To(Equal("total"))
			}
		})

		It("should rename function", func(ctx SpecContext) {
			content := `func add() {x i32, y i32} i32 {
    return x + y
}

func main() {
    result := add(1, 2)
}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{Line: 0, Character: 6},
				NewName:  "sum",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes).To(HaveKey(docURI))
			edits := result.Changes[docURI]
			Expect(edits).To(HaveLen(2)) // definition + call site
			for _, edit := range edits {
				Expect(edit.NewText).To(Equal("sum"))
			}
		})

		It("should return nil for global/builtin symbols", func(ctx SpecContext) {
			server = MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
				return NewRoot(nil, symbol.Symbol{
					Name: "myGlobal",
					Type: types.I32(),
					Kind: symbol.KindVariable,
				})
			}}))
			server.SetClient(&MockClient{})

			content := "func test() i32 {\n    return myGlobal\n}"
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{
					Line:      1,
					Character: 12,
				},
				NewName: "renamed",
			}))
			Expect(result).To(BeNil())
		})

		It("should return nil when document not found", func(ctx SpecContext) {
			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///nonexistent.arc",
				},
				Position: protocol.Position{Line: 0, Character: 0},
				NewName:  "newName",
			}))
			Expect(result).To(BeNil())
		})

		It(
			"should not edit the prefix of a dashed channel name",
			func(ctx SpecContext) {
				dashed := []symbol.Symbol{{
					Name: "sensor-1",
					Type: types.Chan(types.F32()),
					Kind: symbol.KindChannel,
					ID:   44,
				}}
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:          func() *symbol.Symbol { return NewRoot(nil, dashed...) },
					AllowDashedNames: true,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, "func test() {\n"+
					"    sensor f32 := 1.0\n"+
					"    y := sensor + sensor-1\n"+
					"}")
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 4},
					NewName:      "s",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes[docURI]).To(ConsistOf(
					protocol.TextEdit{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 4},
							End:   protocol.Position{Line: 1, Character: 10},
						},
						NewText: "s",
					},
					protocol.TextEdit{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 9},
							End:   protocol.Position{Line: 2, Character: 15},
						},
						NewText: "s",
					},
				))
			},
		)

		It("should rename a whole dashed variable name", func(ctx SpecContext) {
			server = MustSucceed(lsp.New(lsp.Config{
				NewRoot:          func() *symbol.Symbol { return NewRoot(nil) },
				AllowDashedNames: true,
			}))
			server.SetClient(&MockClient{})
			OpenArcDocument(server, ctx, docURI, "func test() {\n"+
				"    ox-pt-1 f64 := 1.0\n"+
				"    y := ox-pt-1 + 1.0\n"+
				"}")
			position := protocol.Position{Line: 2, Character: 13}
			prepared := MustSucceed(
				server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     position,
				}),
			)
			Expect(prepared).To(Equal(&protocol.Range{
				Start: protocol.Position{Line: 2, Character: 9},
				End:   protocol.Position{Line: 2, Character: 16},
			}))
			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     position,
				NewName:      "ox",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes[docURI]).To(ConsistOf(
				protocol.TextEdit{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 4},
						End:   protocol.Position{Line: 1, Character: 11},
					},
					NewText: "ox",
				},
				protocol.TextEdit{
					Range: protocol.Range{
						Start: protocol.Position{Line: 2, Character: 9},
						End:   protocol.Position{Line: 2, Character: 16},
					},
					NewText: "ox",
				},
			))
		})

		It("should return nil for empty word", func(ctx SpecContext) {
			content := `func test() {

}`
			OpenArcDocument(server, ctx, docURI, content)

			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: docURI,
				},
				Position: protocol.Position{
					Line:      1,
					Character: 0,
				},
				NewName: "newName",
			}))
			Expect(result).To(BeNil())
		})
	})

	Describe("OnRename", func() {
		channelSymbols := []symbol.Symbol{
			{
				Name:       "sensor",
				Type:       types.Chan(types.F32()),
				Kind:       symbol.KindChannel,
				ID:         42,
				Renameable: true,
			},
			{
				Name: "internal_sensor",
				Type: types.Chan(types.F32()),
				Kind: symbol.KindChannel,
				ID:   43,
			},
		}
		newRootWithChannels := func() *symbol.Symbol {
			return NewRoot(nil, channelSymbols...)
		}
		channelContent := `func test() {
    x f32 := sensor + 1.0
    y := sensor * 2.0
}`

		It(
			"should invoke OnRename with the resolved symbol and names",
			func(ctx SpecContext) {
				var (
					gotSym     *symbol.Symbol
					gotOldName string
					gotNewName string
					callCount  int
				)
				onRename := func(_ context.Context, sym *symbol.Symbol, oldName, newName string) error {
					callCount++
					gotSym = sym
					gotOldName = oldName
					gotNewName = newName
					return nil
				}
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:  newRootWithChannels,
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, channelContent)

				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: docURI,
					},
					Position: protocol.Position{
						Line:      1,
						Character: 14,
					},
					NewName: "renamed_sensor",
				}))
				Expect(result).ToNot(BeNil())
				Expect(callCount).To(Equal(1))
				Expect(gotSym).ToNot(BeNil())
				Expect(gotSym.Kind).To(Equal(symbol.KindChannel))
				Expect(gotSym.ID).To(Equal(42))
				Expect(gotOldName).To(Equal("sensor"))
				Expect(gotNewName).To(Equal("renamed_sensor"))
			},
		)

		It(
			"should produce text edits for every channel reference in the document",
			func(ctx SpecContext) {
				onRename := func(context.Context, *symbol.Symbol, string, string) error { return nil }
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:  newRootWithChannels,
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, channelContent)

				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 14},
					NewName:      "renamed_sensor",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes).To(HaveKey(docURI))
				edits := result.Changes[docURI]
				Expect(edits).To(HaveLen(2))
				for _, edit := range edits {
					Expect(edit.NewText).To(Equal("renamed_sensor"))
				}
			},
		)

		It(
			"should not rename the channel from the first character of a call that "+
				"shares its name",
			func(ctx SpecContext) {
				calls := 0
				onRename := func(context.Context, *symbol.Symbol, string, string) error {
					calls++
					return nil
				}
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot: func() *symbol.Symbol {
						return NewRoot(StaticResolver{{
							Name:       "len",
							Type:       types.Chan(types.I64()),
							Kind:       symbol.KindChannel,
							ID:         44,
							Renameable: true,
						}})
					},
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, "func test() {s str} i64 {\n"+
					"    x := len\n"+
					"    return len(s)\n"+
					"}")
				Expect(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 2, Character: 11},
					NewName:      "size",
				})).To(BeNil())
				Expect(calls).To(BeZero())
			},
		)

		It(
			"should not rename a call of a built-in func that the channel shares a name with",
			func(ctx SpecContext) {
				onRename := func(context.Context, *symbol.Symbol, string, string) error { return nil }
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot: func() *symbol.Symbol {
						return NewRoot(StaticResolver{{
							Name:       "len",
							Type:       types.Chan(types.I64()),
							Kind:       symbol.KindChannel,
							ID:         44,
							Renameable: true,
						}})
					},
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, "func test() {s str} i64 {\n"+
					"    x := len\n"+
					"    return len(s)\n"+
					"}")
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 9},
					NewName:      "size",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes[docURI]).To(ConsistOf(protocol.TextEdit{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 9},
						End:   protocol.Position{Line: 1, Character: 12},
					},
					NewText: "size",
				}))
			},
		)

		It(
			"should abort the rename when OnRename returns an error",
			func(ctx SpecContext) {
				renameErr := errors.New("channel rename rejected")
				onRename := func(context.Context, *symbol.Symbol, string, string) error {
					return renameErr
				}
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:  newRootWithChannels,
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, channelContent)

				Expect(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 14},
					NewName:      "renamed_sensor",
				})).Error().To(MatchError(renameErr))
			},
		)

		It(
			"should invoke OnRename for source-defined symbols too",
			func(ctx SpecContext) {
				callCount := 0
				onRename := func(_ context.Context, _ *symbol.Symbol, _, _ string) error {
					callCount++
					return nil
				}
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:  func() *symbol.Symbol { return NewRoot(nil) },
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, `func test() {
    x i32 := 42
    y := x + 10
}`)

				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{
						URI: docURI,
					},
					Position: protocol.Position{Line: 1, Character: 4},
					NewName:  "value",
				}))
				Expect(result).ToNot(BeNil())
				Expect(callCount).To(Equal(1))
			},
		)

		It(
			"should reject rename on symbols not marked Renameable",
			func(ctx SpecContext) {
				onRename := func(context.Context, *symbol.Symbol, string, string) error { return nil }
				server = MustSucceed(lsp.New(lsp.Config{
					NewRoot:  newRootWithChannels,
					OnRename: onRename,
				}))
				server.SetClient(&MockClient{})
				OpenArcDocument(server, ctx, docURI, `func test() {
    x f32 := internal_sensor + 1.0
}`)

				prepared := MustSucceed(
					server.PrepareRename(ctx, &protocol.PrepareRenameParams{
						TextDocument: protocol.TextDocumentIdentifier{
							URI: docURI,
						},
						Position: protocol.Position{
							Line:      1,
							Character: 14,
						},
					}),
				)
				Expect(prepared).To(BeNil())

				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 14},
					NewName:      "renamed",
				}))
				Expect(result).To(BeNil())
			},
		)
	})

	Describe("A channel that a path names", func() {
		var renamed []int
		pathContent := `func test() {
    x f32 := pt_01 + 1.0
    y := stand.pt_01 * 2.0
    s := f"{pt_01} {stand.pt_01}"
}`
		BeforeEach(func(ctx SpecContext) {
			renamed = nil
			pt01 := symbol.Symbol{
				Name:       "pt_01",
				Type:       types.Chan(types.F32()),
				Kind:       symbol.KindChannel,
				ID:         7,
				Renameable: true,
			}
			inStand := pt01
			inStand.Name = "stand.pt_01"
			server = MustSucceed(lsp.New(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return NewRoot(StaticResolver{pt01, inStand})
				},
				OnRename: func(
					_ context.Context,
					sym *symbol.Symbol,
					_, _ string,
				) error {
					renamed = append(renamed, sym.ID)
					return nil
				},
			}))
			server.SetClient(&MockClient{})
			OpenArcDocument(server, ctx, docURI, pathContent)
		})

		DescribeTable(
			"Should rename the bare name and the last segment of the path",
			func(ctx SpecContext, at protocol.Position) {
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     at,
					NewName:      "pt_02",
				}))
				Expect(result).ToNot(BeNil())
				Expect(result.Changes[docURI]).To(Equal([]protocol.TextEdit{
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 13},
							End:   protocol.Position{Line: 1, Character: 18},
						},
						NewText: "pt_02",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 15},
							End:   protocol.Position{Line: 2, Character: 20},
						},
						NewText: "pt_02",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 12},
							End:   protocol.Position{Line: 3, Character: 17},
						},
						NewText: "pt_02",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 26},
							End:   protocol.Position{Line: 3, Character: 31},
						},
						NewText: "pt_02",
					},
				}))
				Expect(renamed).To(Equal([]int{7}))
			},
			Entry("from the bare name", protocol.Position{Line: 1, Character: 14}),
			Entry("from the path", protocol.Position{Line: 2, Character: 16}),
			Entry(
				"from the bare name in a placeholder",
				protocol.Position{Line: 3, Character: 13},
			),
			Entry(
				"from the path in a placeholder",
				protocol.Position{Line: 3, Character: 27},
			),
		)

		It(
			"Should quote a name that a local takes after the rename",
			func(ctx SpecContext) {
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 2, Character: 16},
					NewName:      "x",
				}))
				Expect(result.Changes[docURI]).To(Equal([]protocol.TextEdit{
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 13},
							End:   protocol.Position{Line: 1, Character: 18},
						},
						NewText: "'x'",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 15},
							End:   protocol.Position{Line: 2, Character: 20},
						},
						NewText: "x",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 12},
							End:   protocol.Position{Line: 3, Character: 17},
						},
						NewText: "'x'",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 26},
							End:   protocol.Position{Line: 3, Character: 31},
						},
						NewText: "x",
					},
				}))
				Expect(renamed).To(Equal([]int{7}))
			},
		)

		DescribeTable(
			"Should write each name in quotes when the new name needs them",
			func(ctx SpecContext, name string) {
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     protocol.Position{Line: 1, Character: 14},
					NewName:      name,
				}))
				bare, path := "'"+name+"'", "'stand."+name+"'"
				Expect(result.Changes[docURI]).To(Equal([]protocol.TextEdit{
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 1, Character: 13},
							End:   protocol.Position{Line: 1, Character: 18},
						},
						NewText: bare,
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 2, Character: 9},
							End:   protocol.Position{Line: 2, Character: 20},
						},
						NewText: path,
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 12},
							End:   protocol.Position{Line: 3, Character: 17},
						},
						NewText: bare,
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 3, Character: 20},
							End:   protocol.Position{Line: 3, Character: 31},
						},
						NewText: path,
					},
				}))
				Expect(renamed).To(Equal([]int{7}))
			},
			Entry("a name with a space", "pt 02"),
			Entry("a name with a leading digit", "1pt"),
		)

		DescribeTable(
			"Should give a document that a stored query marks no edits of a channel "+
				"rename, since the host edits its stored text",
			func(ctx SpecContext, stored uri.URI) {
				OpenArcDocument(server, ctx, stored, pathContent)
				Expect(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: stored},
					Position:     protocol.Position{Line: 1, Character: 14},
					NewName:      "pt_02",
				})).To(Equal(&protocol.WorkspaceEdit{}))
				Expect(renamed).To(Equal([]int{7}))
			},
			Entry("an automation", uri.URI("arc://automation/a?stored")),
			Entry("a module", uri.URI("arc://module/m?stored")),
		)

		It(
			"Should rename a local variable in a stored document",
			func(ctx SpecContext) {
				stored := uri.URI("arc://automation/a?stored")
				OpenArcDocument(server, ctx, stored, pathContent)
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: stored},
					Position:     protocol.Position{Line: 2, Character: 4},
					NewName:      "z",
				}))
				Expect(result.Changes[stored]).To(Equal([]protocol.TextEdit{{
					Range: protocol.Range{
						Start: protocol.Position{Line: 2, Character: 4},
						End:   protocol.Position{Line: 2, Character: 5},
					},
					NewText: "z",
				}}))
			},
		)

		It("Should rename the channel in a block, at its place in the document",
			func(ctx SpecContext) {
				block := generateBlockURI("rename")
				OpenArcDocument(server, ctx, block, "return pt_01 + stand.pt_01")
				result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: block},
					Position:     protocol.Position{Line: 0, Character: 8},
					NewName:      "pt_02",
				}))
				Expect(result.Changes[block]).To(Equal([]protocol.TextEdit{
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 0, Character: 7},
							End:   protocol.Position{Line: 0, Character: 12},
						},
						NewText: "pt_02",
					},
					{
						Range: protocol.Range{
							Start: protocol.Position{Line: 0, Character: 21},
							End:   protocol.Position{Line: 0, Character: 26},
						},
						NewText: "pt_02",
					},
				}))
				Expect(renamed).To(Equal([]int{7}))
			})

		It("Should give a block that a stored query marks no edits of a channel rename",
			func(ctx SpecContext) {
				block := uri.URI("arc://block/stored?stored#eyJpc19ibG9jayI6dHJ1ZX0=")
				OpenArcDocument(server, ctx, block, "return pt_01 + stand.pt_01")
				Expect(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: block},
					Position:     protocol.Position{Line: 0, Character: 8},
					NewName:      "pt_02",
				})).To(Equal(&protocol.WorkspaceEdit{}))
				Expect(renamed).To(Equal([]int{7}))
			})

		DescribeTable(
			"Should not rename the channel from the folder segment of its path",
			func(ctx SpecContext, at protocol.Position) {
				Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     at,
				})).To(BeNil())
				Expect(server.Rename(ctx, &protocol.RenameParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
					Position:     at,
					NewName:      "bay",
				})).To(BeNil())
				Expect(renamed).To(BeEmpty())
			},
			Entry("in code", protocol.Position{Line: 2, Character: 10}),
			Entry("in a placeholder", protocol.Position{Line: 3, Character: 21}),
		)
	})
})
