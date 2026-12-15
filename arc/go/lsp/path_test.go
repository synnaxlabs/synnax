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
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Bare channel paths in the LSP", func() {
	var (
		server *lsp.Server
		docURI uri.URI
	)
	BeforeEach(func() {
		server, docURI = SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return NewRoot(nil,
					symbol.Symbol{
						Name: "stand.sensors.pt_01", Type: types.Chan(types.F64()),
						Kind: symbol.KindChannel, ID: 7,
					},
					symbol.Symbol{
						Name: "stand.trig", Type: types.Chan(types.U8()),
						Kind: symbol.KindChannel, ID: 8,
					},
				)
			},
		})
	})
	hover := func(ctx SpecContext, line, char uint32) *protocol.Hover {
		GinkgoHelper()
		return MustSucceed(server.Hover(ctx, &protocol.HoverParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: char},
		}))
	}

	DescribeTable("Should hover the channel of the whole path from any segment",
		func(ctx SpecContext, char uint32) {
			OpenArcDocument(
				server,
				ctx,
				docURI,
				"func f() {\n    y := stand.sensors.pt_01\n}\nstand.trig -> f()\n",
			)
			h := hover(ctx, 1, char)
			Expect(h).ToNot(BeNil())
			Expect(HoverContents(h)).To(ContainSubstring("stand.sensors.pt_01"))
			Expect(HoverContents(h)).To(ContainSubstring("chan"))
		},
		Entry("the first segment", uint32(10)),
		Entry("a middle segment", uint32(17)),
		Entry("the last segment", uint32(25)),
	)

	It("Should hover a module member of a dotted name as before", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, docURI, "import math\n\nx := math.inf\n")
		h := hover(ctx, 2, 11)
		Expect(h).ToNot(BeNil())
		Expect(HoverContents(h)).ToNot(ContainSubstring("chan"))
	})

	It("Should color each segment of a bare channel path as a channel", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, docURI, "stand.trig -> stand.sensors.pt_01")
		all := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
		Expect(filterByType(all, tokenTypeChannel)).To(Equal([]decodedToken{
			{Line: 0, StartChar: 0, Length: 5, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 6, Length: 4, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 14, Length: 5, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 20, Length: 7, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 28, Length: 5, TokenType: tokenTypeChannel},
		}))
	})

	It("Should read a dotted name that a call follows as a module member", func(
		ctx SpecContext,
	) {
		OpenArcDocument(
			server,
			ctx,
			docURI,
			"func f() {\n    y := stand.trig(1)\n}\nstand.trig -> f()\n",
		)
		all := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
		Expect(filterByType(all, tokenTypeChannel)).To(Equal([]decodedToken{
			{Line: 3, StartChar: 0, Length: 5, TokenType: tokenTypeChannel},
			{Line: 3, StartChar: 6, Length: 4, TokenType: tokenTypeChannel},
		}))
		Expect(HoverContents(hover(ctx, 1, 16))).ToNot(ContainSubstring("Channel"))
	})

	It("Should not color a dotted name that names no channel", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "stand.nope -> stand.trig")
		all := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
		Expect(filterByType(all, tokenTypeChannel)).To(Equal([]decodedToken{
			{Line: 0, StartChar: 14, Length: 5, TokenType: tokenTypeChannel},
			{Line: 0, StartChar: 20, Length: 4, TokenType: tokenTypeChannel},
		}))
	})
})

var _ = Describe("A member of the body that a variable names in the LSP", func() {
	const (
		body = `sequence pressurize(press_vlv chan u8, vent_vlv chan u8) {
    stage press {
        1 -> press_vlv
    }
    stage vent {
        1 -> vent_vlv
    }
}
`
		declaration = "tank_a := pressurize(press_a_cmd, vent_a_cmd)\n"
		local       = body + declaration + `start_cmd == 1 => tank_a
vent_cmd == 1 => tank_a.vent
`
		imported = `import lib
start_cmd == 1 => lib.tank_a
vent_cmd == 1 => lib.tank_a.vent
`
	)
	var (
		server *lsp.Server
		docURI uri.URI
	)
	BeforeEach(func() {
		names := []string{"start_cmd", "vent_cmd", "press_a_cmd", "vent_a_cmd"}
		channels := make(StaticResolver, 0, len(names))
		for i, name := range names {
			channels = append(channels, symbol.Symbol{
				Name: name, Kind: symbol.KindChannel,
				Type: types.Chan(types.U8()), ID: i + 1,
			})
		}
		server, docURI = SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				loader := text.NewLoader(text.LoaderConfig{
					Source: func(_ context.Context, path string) (text.Text, error) {
						if path != "lib" {
							return text.Text{}, errors.Wrapf(
								symbol.ErrModuleNotFound, "%q", path,
							)
						}
						return text.Text{
							Raw: "// Fills a tank.\nexport " + body +
								"export " + declaration,
						}, nil
					},
					Channels: channels,
					Ambient:  stl.NewSymbols,
				})
				return symbol.NewRoot(
					channels, stl.NewSymbols(), symbol.WithModules(loader),
				)
			},
			ModuleURI: newModuleURI(nil),
		})
	})
	position := func(line, char uint32) protocol.TextDocumentPositionParams {
		return protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: char},
		}
	}

	DescribeTable("Should color the variable as a body variable",
		func(ctx SpecContext, content string, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			tokens := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
			Expect(tokens).To(ContainElement(decodedToken{
				Line:      line,
				StartChar: char,
				Length:    6,
				TokenType: tokenTypeBodyVariable,
			}))
		},
		Entry("at its declaration", local, uint32(8), uint32(0)),
		Entry("after a flow", local, uint32(9), uint32(18)),
		Entry("before a member", local, uint32(10), uint32(17)),
		Entry("that a module exports", imported, uint32(1), uint32(22)),
		Entry("that a module exports, before a member",
			imported, uint32(2), uint32(21)),
	)

	DescribeTable(
		"Should hover the variable with the sequence that it names",
		func(ctx SpecContext, content string, line, char uint32, title, name string) {
			OpenArcDocument(server, ctx, docURI, content)
			h := HoverContents(Hover(server, ctx, docURI, line, char))
			Expect(h).To(ContainSubstring(
				"#### " + title + "\n##### Sequence Variable",
			))
			Expect(h).To(ContainSubstring(
				"```arc\nsequence " + name +
					"(press_vlv chan u8, vent_vlv chan u8)\n```",
			))
			Expect(h).To(ContainSubstring("Stages: `press`, `vent`"))
		},
		Entry(
			"at its declaration",
			local,
			uint32(8),
			uint32(0),
			"tank_a",
			"pressurize",
		),
		Entry("after a flow", local, uint32(9), uint32(18), "tank_a", "pressurize"),
		Entry("before a member",
			local, uint32(10), uint32(17), "tank_a", "pressurize"),
		Entry("that a module exports",
			imported, uint32(1), uint32(22), "lib.tank_a", "lib.pressurize"),
		Entry("that a module exports, before a member",
			imported, uint32(2), uint32(21), "lib.tank_a", "lib.pressurize"),
	)

	DescribeTable(
		"Should describe the variable with its comment, then that of its body",
		func(ctx SpecContext, content string, line, char uint32, want string) {
			OpenArcDocument(server, ctx, docURI, content)
			h := HoverContents(Hover(server, ctx, docURI, line, char))
			Expect(h).To(HaveSuffix("`vent`\n\n---\n\n" + want))
		},
		Entry("with no comment",
			"// Fills a tank.\n"+body+declaration,
			uint32(9), uint32(0), "Fills a tank."),
		Entry("with a comment",
			"// Fills a tank.\n"+body+"// Tank A.\n"+declaration,
			uint32(10), uint32(0), "Tank A.\n\nFills a tank."),
		Entry("with a comment and a body with no comment",
			body+"// Tank A.\n"+declaration, uint32(9), uint32(0), "Tank A."),
		Entry("that a module exports",
			imported, uint32(1), uint32(22), "Fills a tank."),
	)

	It("Should add no description to a variable with no comment", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, docURI, local)
		h := HoverContents(Hover(server, ctx, docURI, 8, 0))
		Expect(h).To(HaveSuffix("Stages: `press`, `vent`"))
	})

	DescribeTable("Should color the member as a stage",
		func(ctx SpecContext, content string, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			tokens := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
			Expect(tokens).To(ContainElement(decodedToken{
				Line:      line,
				StartChar: char,
				Length:    4,
				TokenType: tokenTypeStage,
			}))
		},
		Entry("after a flow", local, uint32(10), uint32(24)),
		Entry("of a variable that a module exports", imported, uint32(2), uint32(28)),
	)

	DescribeTable("Should hover the stage",
		func(ctx SpecContext, content string, line, char uint32, title string) {
			OpenArcDocument(server, ctx, docURI, content)
			h := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocumentPositionParams: position(line, char),
			}))
			Expect(h).ToNot(BeNil())
			Expect(HoverContents(h)).To(ContainSubstring(title))
			Expect(HoverContents(h)).To(ContainSubstring("Stage"))
		},
		Entry("after a flow", local, uint32(10), uint32(25), "tank_a.vent"),
		Entry("of a variable that a module exports",
			imported, uint32(2), uint32(29), "lib.tank_a.vent"),
	)

	DescribeTable("Should go to the declaration of the stage",
		func(ctx SpecContext, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, local)
			locations := Definition(server, ctx, docURI, line, char)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(uint32(4)))
		},
		Entry("after a flow", uint32(10), uint32(25)),
	)

	DescribeTable("Should go to the declaration in the text of a module",
		func(ctx SpecContext, line, char, wantLine, wantChar uint32) {
			OpenArcDocument(server, ctx, docURI, imported)
			locations := Definition(server, ctx, docURI, line, char)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].URI).To(Equal(uri.URI("arc://module/lib")))
			Expect(locations[0].Range.Start).To(Equal(
				protocol.Position{Line: wantLine, Character: wantChar},
			))
		},
		Entry("of a variable that the module exports",
			uint32(1), uint32(22), uint32(9), uint32(7)),
		Entry("of that variable before a member",
			uint32(2), uint32(21), uint32(9), uint32(7)),
		Entry("of a stage through that variable",
			uint32(2), uint32(29), uint32(5), uint32(10)),
	)

	DescribeTable("Should complete the stages of the body",
		func(ctx SpecContext, content, typed string, labels, absent []string) {
			OpenArcDocument(server, ctx, docURI, content+typed)
			line := uint32(9)
			if content == "import lib\n" {
				line = 1
			}
			items := Completion(server, ctx, docURI, line, uint32(len(typed))).Items
			for _, label := range labels {
				Expect(HasCompletion(items, label)).To(BeTrue(), label)
			}
			for _, label := range absent {
				Expect(HasCompletion(items, label)).To(BeFalse(), label)
			}
		},
		Entry("after the dot",
			body+declaration, "vent_cmd == 1 => tank_a.",
			[]string{"press", "vent"}, nil),
		Entry("after the first letter of a stage",
			body+declaration, "vent_cmd == 1 => tank_a.v",
			[]string{"vent"}, []string{"press"}),
		Entry("of a variable that a module exports",
			"import lib\n", "vent_cmd == 1 => lib.tank_a.",
			[]string{"press", "vent"}, nil),
	)

	DescribeTable(
		"Should complete no member inside a stage",
		func(ctx SpecContext, declared, typed string) {
			content := `sequence outer {
    stage hold {
        sequence inner {
            stage low {
                1 -> press_a_cmd
            }
        }
    }
}
stage monitor {
    stage watch {
        1 -> vent_a_cmd
    }
}
` + declared + "\n"
			OpenArcDocument(server, ctx, docURI, content+typed)
			items := Completion(server, ctx, docURI, 15, uint32(len(typed))).Items
			for _, label := range []string{"watch", "inner", "low"} {
				Expect(HasCompletion(items, label)).To(BeFalse(), label)
			}
		},
		Entry("of the body of the variable", "m := monitor", "vent_cmd == 1 => m."),
		Entry("of a stage of a sequence", "a := outer", "vent_cmd == 1 => a.hold."),
		Entry(
			"two bodies into a stage",
			"a := outer",
			"vent_cmd == 1 => a.hold.inner.",
		),
	)

	It("Should complete an exported sequence as the type of a parameter", func(
		ctx SpecContext,
	) {
		typed := "sequence main(p sequence "
		OpenArcDocument(server, ctx, docURI, "import lib\n"+typed+
			") {\n    stage run {\n        1 -> press_a_cmd\n    }\n}\n")
		items := Completion(server, ctx, docURI, 1, uint32(len(typed))).Items
		item := MustBeOk(FindCompletion(items, "lib.pressurize"))
		Expect(ItemTextEdit(item).NewText).To(Equal("lib.pressurize"))
	})

	It("Should keep the variable in the text of a completion", func(ctx SpecContext) {
		typed := "vent_cmd == 1 => tank_a.v"
		OpenArcDocument(server, ctx, docURI, body+declaration+typed)
		items := Completion(server, ctx, docURI, 9, uint32(len(typed))).Items
		item := MustBeOk(FindCompletion(items, "vent"))
		Expect(ItemTextEdit(item).NewText).To(Equal("tank_a.vent"))
	})

	DescribeTable("Should rename the stage in its declaration and in each member",
		func(ctx SpecContext, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, local)
			edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocumentPositionParams: position(line, char),
				NewName:                    "relief",
			}))
			Expect(edit).ToNot(BeNil())
			starts := make([]protocol.Position, 0, 2)
			for _, e := range edit.Changes[docURI] {
				Expect(e.NewText).To(Equal("relief"))
				starts = append(starts, e.Range.Start)
			}
			Expect(starts).To(Equal([]protocol.Position{
				{Line: 4, Character: 10},
				{Line: 10, Character: 24},
			}))
		},
		Entry("from the declaration", uint32(4), uint32(11)),
		Entry("from a member", uint32(10), uint32(25)),
	)

	It("Should not rename a stage of a module", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, imported)
		Expect(server.PrepareRename(ctx, &protocol.PrepareRenameParams{
			TextDocumentPositionParams: position(2, 29),
		})).To(BeNil())
	})
})

var _ = Describe("A stage or sequence as a parameter in the LSP", func() {
	const content = `stage watch(target stage) {
    tank_pt > 50 => target
}
stage monitor(hf sequence) {
    skip_cmd => hf.s1
    hf
}
sequence hotfire {
    stage s1 {
        watch(s2)
    }
    stage s2 {
        1 -> vent_cmd
    }
}
x := hotfire
start_cmd => monitor(x)
`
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
			channel(1, "tank_pt", types.U8()),
			channel(2, "vent_cmd", types.U8()),
			channel(3, "skip_cmd", types.Bool()),
			channel(4, "start_cmd", types.Bool()),
		}
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return symbol.NewRoot(channels, stl.NewSymbols())
			},
		})
	})
	position := func(line, char uint32) protocol.TextDocumentPositionParams {
		return protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: char},
		}
	}

	It("Should publish only the warning for the parameter with no type", func(
		ctx SpecContext,
	) {
		OpenArcDocument(server, ctx, docURI, content)
		Expect(client.Diagnostics()).To(HaveExactElements(SatisfyAll(
			HaveField("Severity", protocol.DiagnosticSeverityWarning),
			WithTransform(DiagnosticMessage, HaveSuffix("'monitor' goes to 'hf.s1'")),
		)))
	})

	DescribeTable("Should hover the parameter with its type",
		func(ctx SpecContext, line, char uint32, name, typ string) {
			OpenArcDocument(server, ctx, docURI, content)
			h := MustSucceed(server.Hover(ctx, &protocol.HoverParams{
				TextDocumentPositionParams: position(line, char),
			}))
			Expect(h).ToNot(BeNil())
			Expect(HoverContents(h)).To(ContainSubstring("#### " + name + "\n"))
			Expect(HoverContents(h)).To(ContainSubstring("Type: `" + typ + "`"))
		},
		Entry("in the parameter list", uint32(0), uint32(13), "target", "stage"),
		Entry("after an arrow", uint32(1), uint32(21), "target", "stage"),
		Entry("before a member", uint32(4), uint32(16), "hf", "sequence"),
		Entry("on a member", uint32(4), uint32(19), "hf", "sequence"),
		Entry("alone on a line", uint32(5), uint32(4), "hf", "sequence"),
	)

	DescribeTable("Should color a member of the parameter as a stage",
		func(ctx SpecContext, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			tokens := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
			Expect(tokens).To(ContainElement(decodedToken{
				Line:      line,
				StartChar: char,
				Length:    2,
				TokenType: lsp.SemanticTokenTypeFunction,
			}))
		},
		Entry("after a flow", uint32(4), uint32(19)),
	)

	DescribeTable("Should rename the parameter in its declaration and in each use",
		func(ctx SpecContext, line, char uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocumentPositionParams: position(line, char),
				NewName:                    "run",
			}))
			Expect(edit).ToNot(BeNil())
			starts := make([]protocol.Position, 0, 3)
			for _, e := range edit.Changes[docURI] {
				Expect(e.NewText).To(Equal("run"))
				starts = append(starts, e.Range.Start)
			}
			Expect(starts).To(Equal([]protocol.Position{
				{Line: 3, Character: 14},
				{Line: 4, Character: 16},
				{Line: 5, Character: 4},
			}))
		},
		Entry("from the declaration", uint32(3), uint32(14)),
		Entry("from the name before a member", uint32(4), uint32(16)),
	)
})

var _ = Describe("The type of a stage or sequence parameter in the LSP", func() {
	const (
		declarations = `sequence ox_vent {
    stage s1 {
        1 -> vent_cmd
    }
    stage s2 {
        0 -> vent_cmd
    }
}
stage safe {
    0 -> vent_cmd
}
ox := ox_vent
ox2 := ox
s := safe
`
		content = declarations +
			`sequence named(vent sequence ox_vent, done stage safe) {
    stage run {
        skip_cmd => vent.s1
        start_cmd => done
    }
}
sequence listed(vent sequence { stage s1, sequence s3 { stage close } }) {
    stage run {
        skip_cmd => vent.s1
        start_cmd => vent.s3.close
    }
}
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
			channel(1, "vent_cmd", types.U8()),
			channel(2, "skip_cmd", types.Bool()),
			channel(3, "start_cmd", types.Bool()),
		}
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return symbol.NewRoot(channels, stl.NewSymbols())
			},
		})
	})
	position := func(line, char uint32) protocol.TextDocumentPositionParams {
		return protocol.TextDocumentPositionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: char},
		}
	}
	hover := func(ctx SpecContext, line, char uint32) string {
		OpenArcDocument(server, ctx, docURI, content)
		return HoverContents(MustSucceed(server.Hover(ctx, &protocol.HoverParams{
			TextDocumentPositionParams: position(line, char),
		})))
	}

	It("Should publish no diagnostic", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, content)
		Expect(client.Diagnostics()).To(BeEmpty())
	})

	DescribeTable("Should hover the stage or sequence that a name stands for",
		func(ctx SpecContext, line, char uint32, typ, stages string) {
			h := hover(ctx, line, char)
			Expect(h).To(ContainSubstring("Type: `" + typ + "`"))
			if stages == "" {
				Expect(h).ToNot(ContainSubstring("Stages"))
			} else {
				Expect(h).To(ContainSubstring("Stages: " + stages))
			}
		},
		Entry("a parameter with a name",
			uint32(14), uint32(15), "sequence ox_vent", "`s1`, `s2`"),
		Entry("a stage parameter with a name",
			uint32(14), uint32(38), "stage safe", ""),
		Entry("a parameter before a member",
			uint32(16), uint32(20), "sequence ox_vent", "`s1`, `s2`"),
		Entry("a parameter with a list of members",
			uint32(20), uint32(16), "sequence", "`s1`"),
	)

	DescribeTable("Should hover a variable with the stage or sequence that it names",
		func(ctx SpecContext, line uint32, title, kind, signature, stages string) {
			h := hover(ctx, line, 0)
			Expect(h).To(ContainSubstring(
				"#### " + title + "\n##### " + kind + " Variable",
			))
			Expect(h).To(ContainSubstring("```arc\n" + signature + "\n```"))
			if stages == "" {
				Expect(h).ToNot(ContainSubstring("Stages"))
			} else {
				Expect(h).To(ContainSubstring("Stages: " + stages))
			}
		},
		Entry("a sequence",
			uint32(11), "ox", "Sequence", "sequence ox_vent", "`s1`, `s2`"),
		Entry("a variable",
			uint32(12), "ox2", "Sequence", "sequence ox_vent", "`s1`, `s2`"),
		Entry("a stage", uint32(13), "s", "Stage", "stage safe", ""),
	)

	DescribeTable("Should hover a member that the type has",
		func(ctx SpecContext, line, char uint32, title, kind string) {
			h := hover(ctx, line, char)
			Expect(h).To(ContainSubstring("#### " + title + "\n"))
			Expect(h).To(ContainSubstring(kind))
		},
		Entry("of a name", uint32(16), uint32(25), "vent.s1", "Stage"),
		Entry("of a list", uint32(22), uint32(25), "vent.s1", "Stage"),
		Entry("a sequence of a list", uint32(23), uint32(26), "vent.s3", "Sequence"),
		Entry("of a member of a list",
			uint32(23), uint32(29), "vent.s3.close", "Stage"),
	)

	DescribeTable("Should color a name by its kind",
		func(ctx SpecContext, line, char, length, tokenType uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			tokens := decodeSemanticTokens(SemanticTokens(server, ctx, docURI).Data)
			Expect(tokens).To(ContainElement(decodedToken{
				Line: line, StartChar: char, Length: length, TokenType: tokenType,
			}))
		},
		Entry("a sequence as a type",
			uint32(14), uint32(29), uint32(7), tokenTypeSequence),
		Entry("a stage as a type", uint32(14), uint32(49), uint32(4), tokenTypeStage),
		Entry("a member of a name", uint32(16), uint32(25), uint32(2), tokenTypeStage),
		Entry("a stage in a list", uint32(20), uint32(38), uint32(2), tokenTypeStage),
		Entry("a sequence in a list",
			uint32(20), uint32(51), uint32(2), tokenTypeSequence),
		Entry("a stage in a list of a member",
			uint32(20), uint32(62), uint32(5), tokenTypeStage),
		Entry("a member of a list", uint32(22), uint32(25), uint32(2), tokenTypeStage),
		Entry("a sequence of a list",
			uint32(23), uint32(26), uint32(2), tokenTypeSequence),
	)

	DescribeTable("Should go to the declaration of a member",
		func(ctx SpecContext, line, char, declared uint32) {
			OpenArcDocument(server, ctx, docURI, content)
			locations := Definition(server, ctx, docURI, line, char)
			Expect(locations).To(HaveLen(1))
			Expect(locations[0].Range.Start.Line).To(Equal(declared))
		},
		Entry("of a name", uint32(16), uint32(25), uint32(1)),
		Entry("of a list", uint32(22), uint32(25), uint32(20)),
	)

	DescribeTable("Should complete the members that the type has",
		func(ctx SpecContext, param, typed string, labels, absent []string) {
			OpenArcDocument(server, ctx, docURI, declarations+"sequence main("+param+
				") {\n    stage run {\n"+typed+"\n    }\n}\n")
			items := Completion(server, ctx, docURI, 16, uint32(len(typed))).Items
			for _, label := range labels {
				Expect(HasCompletion(items, label)).To(BeTrue(), label)
			}
			for _, label := range absent {
				Expect(HasCompletion(items, label)).To(BeFalse(), label)
			}
		},
		Entry("of a name",
			"vent sequence ox_vent", "        skip_cmd => vent.",
			[]string{"s1", "s2"}, nil),
		Entry("of a name, after the first letters",
			"vent sequence ox_vent", "        skip_cmd => vent.s2",
			[]string{"s2"}, []string{"s1"}),
		Entry("of a list",
			"vent sequence { stage s1, sequence s3 { stage close } }",
			"        skip_cmd => vent.",
			[]string{"s1", "s3"}, []string{"s2", "close"}),
		Entry("of a member of a list",
			"vent sequence { stage s1, sequence s3 { stage close } }",
			"        skip_cmd => vent.s3.",
			[]string{"close"}, []string{"s1"}),
		Entry("and none for a parameter with no type",
			"vent sequence", "        skip_cmd => vent.",
			nil, []string{"s1", "s2"}),
		Entry("and none for a stage",
			"done stage safe", "        skip_cmd => done.",
			nil, []string{"s1", "s2"}),
	)

	It("Should keep the parameter in the text of a completion", func(
		ctx SpecContext,
	) {
		typed := "        skip_cmd => vent.s"
		OpenArcDocument(server, ctx, docURI, declarations+
			"sequence main(vent sequence ox_vent) {\n    stage run {\n"+typed+
			"\n    }\n}\n")
		items := Completion(server, ctx, docURI, 16, uint32(len(typed))).Items
		item := MustBeOk(FindCompletion(items, "s1"))
		Expect(ItemTextEdit(item).NewText).To(Equal("vent.s1"))
	})

	DescribeTable("Should complete the names that fit after the word",
		func(ctx SpecContext, typed string, labels, absent []string) {
			OpenArcDocument(server, ctx, docURI, declarations+typed+
				") {\n    stage run {\n        0 -> vent_cmd\n    }\n}\n")
			items := Completion(server, ctx, docURI, 14, uint32(len(typed))).Items
			for _, label := range labels {
				Expect(HasCompletion(items, label)).To(BeTrue(), label)
			}
			for _, label := range absent {
				Expect(HasCompletion(items, label)).To(BeFalse(), label)
			}
		},
		Entry("sequence", "sequence main(vent sequence ",
			[]string{"ox_vent"}, []string{"safe", "ox", "ox2", "s", "vent_cmd"}),
		Entry("sequence, after the first letters", "sequence main(vent sequence ox_",
			[]string{"ox_vent"}, []string{"safe", "ox"}),
		Entry("stage", "sequence main(done stage ",
			[]string{"safe"}, []string{"ox_vent", "s", "vent_cmd"}),
		Entry("sequence, for the second parameter",
			"sequence main(limit f64, vent sequence ",
			[]string{"ox_vent"}, []string{"safe"}),
	)

	DescribeTable("Should rename a name in its declaration and in each use",
		func(ctx SpecContext, line, char uint32, starts ...protocol.Position) {
			OpenArcDocument(server, ctx, docURI, content)
			edit := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocumentPositionParams: position(line, char),
				NewName:                    "relief",
			}))
			Expect(edit).ToNot(BeNil())
			renamed := make([]protocol.Position, 0, len(starts))
			for _, e := range edit.Changes[docURI] {
				Expect(e.NewText).To(Equal("relief"))
				renamed = append(renamed, e.Range.Start)
			}
			Expect(renamed).To(Equal(starts))
		},
		Entry("the sequence that a type names", uint32(0), uint32(9),
			protocol.Position{Line: 0, Character: 9},
			protocol.Position{Line: 11, Character: 6},
			protocol.Position{Line: 14, Character: 29},
		),
		Entry("a member of the sequence that a type names",
			uint32(16), uint32(25),
			protocol.Position{Line: 1, Character: 10},
			protocol.Position{Line: 16, Character: 25},
		),
		Entry("a member of a list, from a use", uint32(22), uint32(25),
			protocol.Position{Line: 20, Character: 38},
			protocol.Position{Line: 22, Character: 25},
		),
		Entry("a member of a list, from the list", uint32(20), uint32(38),
			protocol.Position{Line: 20, Character: 38},
			protocol.Position{Line: 22, Character: 25},
		),
	)
})
