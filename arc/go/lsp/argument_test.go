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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// unmark returns src without its § marks, and the position of each name after a mark.
func unmark(src string) (string, []protocol.Position) {
	var (
		marks []protocol.Position
		pos   protocol.Position
	)
	for _, r := range src {
		switch r {
		case '§':
			marks = append(marks, pos)
		case '\n':
			pos.Line++
			pos.Character = 0
		default:
			pos.Character++
		}
	}
	return strings.ReplaceAll(src, "§", ""), marks
}

var _ = Describe("The name of an argument", func() {
	const (
		value = `func scale(§gain f64, bias f64) f64 {
    return §gain + bias
}
tank_pt -> scale(bias=1.0, §gain=2.0) -> out
`
		channel = `func copy(§source chan f64) {
    out = §source
}
start_cmd => copy(§source=tank_pt)
`
		stage = `stage vent() {
    1 -> vent_cmd
}
stage watch(§target stage) {
    tank_pt > 50 => §target
}
start_cmd => watch(§target=vent())
`
		sequence = `sequence hot() {
    stage s1 { 1 -> vent_cmd }
}
sequence monitor(§hf sequence) {
    stage a { start_cmd => §hf.s1 }
}
start_cmd => monitor(§hf=hot())
`
		nested = `stage hold(§level f64) {
    tank_pt > §level => next
}
stage watch(target stage) {
    tank_pt > 50 => target
}
start_cmd => watch(target=hold(§level=5.0))
`
		body = `stage hold(§level f64) {
    §level -> out
}
sequence main() {
    stage first {
        start_cmd => hold(§level=5.0)
    }
}
start_cmd => main()
`
		sameName = `stage hold(§level f64) {
    §level -> out
}
stage keep(level f64) {
    level -> out
}
start_cmd => hold(§level=5.0)
start_cmd => keep(level=6.0)
`
		argumentOfSameName = `stage hold(level f64) {
    level -> out
}
stage outer(§level f64) {
    hold(level=§level)
}
start_cmd => outer(§level=5.0)
`
		variable = `stage hold(level f64) {
    level -> out
}
sequence main() {
    §level := 5.0
    stage first {
        start_cmd => hold(level=§level)
    }
}
start_cmd => main()
`
	)
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)
	BeforeEach(func() {
		channel := func(id int, name string, t types.Type) symbol.Symbol {
			return symbol.Symbol{
				Name: name, Kind: symbol.KindChannel, Type: types.Chan(t), ID: id,
			}
		}
		channels := StaticResolver{
			channel(1, "tank_pt", types.F64()),
			channel(2, "vent_cmd", types.U8()),
			channel(3, "start_cmd", types.Bool()),
			channel(4, "out", types.F64()),
		}
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return symbol.NewRoot(channels, stl.NewSymbols())
			},
		})
	})
	at := func(pos protocol.Position) protocol.TextDocumentPositionParams {
		return protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     pos,
		}
	}

	DescribeTable("Should be renamed with the symbol that it names, and no other",
		func(ctx SpecContext, src string) {
			content, marks := unmark(src)
			OpenArcDocument(server, ctx, docURI, content)
			Expect(client.Diagnostics()).To(BeEmpty())
			for _, from := range marks {
				edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
					TextDocumentPositionParams: at(from), NewName: "renamed",
				}))
				Expect(edit).ToNot(BeNil())
				starts := make([]protocol.Position, 0, len(marks))
				for _, e := range edit.Changes[docURI] {
					Expect(e.NewText).To(Equal("renamed"))
					starts = append(starts, e.Range.Start)
				}
				Expect(starts).To(Equal(marks), "from %v", from)
			}
		},
		Entry("a value parameter of a function", value),
		Entry("a channel parameter of a function", channel),
		Entry("a stage parameter of a stage", stage),
		Entry("a sequence parameter of a sequence", sequence),
		Entry("a call that is an argument", nested),
		Entry("a call in a body", body),
		Entry("another callee with a parameter of the same name", sameName),
		Entry("a parameter passed to one of the same name", argumentOfSameName),
		Entry("a variable passed to a parameter of the same name", variable),
	)

	DescribeTable("Should go to the declaration of the parameter",
		func(ctx SpecContext, src string) {
			content, marks := unmark(src)
			OpenArcDocument(server, ctx, docURI, content)
			last := marks[len(marks)-1]
			locations := Definition(server, ctx, docURI, last.Line, last.Character)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start).To(Equal(marks[0]))
		},
		Entry("of a function", value),
		Entry("of a stage", stage),
		Entry("of a sequence", sequence),
		Entry("of a call that is an argument", nested),
		Entry("of a stage and not of one with the same parameter", sameName),
	)

	DescribeTable("Should hover the parameter",
		func(ctx SpecContext, src, name, typ string) {
			content, marks := unmark(src)
			OpenArcDocument(server, ctx, docURI, content)
			h := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocumentPositionParams: at(marks[len(marks)-1]),
			}))
			Expect(HoverContents(h)).To(ContainSubstring("#### " + name + "\n"))
			Expect(HoverContents(h)).To(ContainSubstring("Input Parameter"))
			Expect(HoverContents(h)).To(ContainSubstring("Type: `" + typ + "`"))
		},
		Entry("of a function", value, "gain", "f64"),
		Entry("of a sequence", sequence, "hf", "sequence"),
		Entry("of the standard library",
			"interval(§period=1s) -> out", "period", "i64 ns"),
	)

	DescribeTable("Should name no symbol when the callee has no such parameter",
		func(ctx SpecContext, src string) {
			content, marks := unmark("level := 5.0\n" + src)
			OpenArcDocument(server, ctx, docURI, content)
			Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
				TextDocumentPositionParams: at(marks[0]),
			})).To(BeNil())
			Expect(server.Hover(ctx, &protocol.HoverParams{
				TextDocumentPositionParams: at(marks[0]),
			})).To(BeNil())
			Expect(Definition(
				server, ctx, docURI, marks[0].Line, marks[0].Character,
			)).To(BeNil())
		},
		Entry("a stage", "stage hold() {}\nstart_cmd => hold(§level=1.0)"),
		Entry("an undefined callee", "start_cmd => hold(§level=1.0)"),
		Entry("a call with no name", "start_cmd => hold().first(§level=1.0)"),
	)

	It("Should not be renamed for the standard library", func(ctx SpecContext) {
		content, marks := unmark("period := 5.0\ninterval(§period=1s) -> out")
		OpenArcDocument(server, ctx, docURI, content)
		params := at(marks[0])
		Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
			TextDocumentPositionParams: params,
		})).To(BeNil())
		Expect(server.Rename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: params, NewName: "renamed",
		})).To(BeNil())
		Expect(Definition(
			server, ctx, docURI, params.Position.Line, params.Position.Character,
		)).To(BeNil())
	})

	It("Should not be renamed for an imported module", func(ctx SpecContext) {
		server, docURI = SetupTestServer(lsp.Config{NewRoot: func() *symbol.Symbol {
			return NewModuleRoot(map[string]string{
				"lib": "export func f(gain i64) i64 {\n    return gain\n}",
			})
		}})
		content, marks := unmark("import lib\ninterval(period=1s) -> lib.f(§gain=1)")
		OpenArcDocument(server, ctx, docURI, content)
		params := at(marks[0])
		Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
			TextDocumentPositionParams: params,
		})).To(BeNil())
		Expect(server.Rename(ctx, &protocol.RenameParams{
			TextDocumentPositionParams: params, NewName: "renamed",
		})).To(BeNil())
		Expect(Definition(
			server, ctx, docURI, params.Position.Line, params.Position.Character,
		)).To(BeNil())
		h := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
			TextDocumentPositionParams: params,
		}))
		Expect(HoverContents(h)).To(ContainSubstring("Type: `i64`"))
	})

	It("Should not be a read of a channel of the same name", func(ctx SpecContext) {
		var reads []protocol.Range
		server, docURI, _ = SetupTestServerWithClient(lsp.Config{
			NewDocumentRoot: func(
				context.Context, uri.URI,
			) (*symbol.Symbol, lsp.Check, error) {
				root := symbol.NewRoot(StaticResolver{{
					Name: "gain",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   1,
				}}, stl.NewSymbols())
				return root, func(
					_ context.Context, locate func(string) []protocol.Range,
				) error {
					reads = locate("gain")
					return nil
				}, nil
			},
		})
		content, marks := unmark(`stage hold(gain chan f64) {
    gain > 1.0 => next
}
interval(period=1s) => hold(gain=§gain)
`)
		OpenArcDocument(server, ctx, docURI, content)
		Expect(reads).To(HaveLen(1))
		Expect(reads[0].Start).To(Equal(marks[0]))
	})
})
