// Copyright 2027 Synnax Labs, Inc.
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
	"log"
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/lsp"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// serve runs an Oracle LSP server over an in-memory connection and returns a client
// handle to it.
func serve() protocol.Server {
	GinkgoHelper()
	serverSide, clientSide := net.Pipe()
	served := make(chan error, 1)
	logger := log.New(GinkgoWriter, "", 0)
	go func() { served <- lsp.New(logger).Serve(context.Background(), serverSide) }()
	_, conn, server := protocol.NewClient(
		context.Background(),
		&MockClient{},
		jsonrpc2.NewStream(clientSide),
	)
	DeferCleanup(func() {
		Expect(conn.Close()).To(Succeed())
		Eventually(conn.Done()).Should(BeClosed())
		Eventually(served).Should(Receive())
	})
	return server
}

var _ = Describe("Completion", func() {
	var server protocol.Server

	BeforeEach(func(ctx SpecContext) {
		server = serve()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI:     "file:///test.oracle",
				Version: 1,
				Text:    "User struct {\n  name string\n  @validate required\n}\n",
			},
		})).To(Succeed())
	})

	completionAt := func(ctx context.Context, line, col uint32) *protocol.CompletionList {
		GinkgoHelper()
		result := MustSucceed(server.Completion(ctx, &protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				URI: "file:///test.oracle",
			},
			Position: protocol.Position{Line: line, Character: col},
		}))
		list, ok := result.(*protocol.CompletionList)
		Expect(ok).To(BeTrue())
		return list
	}

	// completionFor returns the completions at col of the first line of docURI.
	completionFor := func(
		ctx context.Context,
		docURI uri.URI,
		col uint32,
	) *protocol.CompletionList {
		GinkgoHelper()
		result := MustSucceed(server.Completion(ctx, &protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Character: col},
		}))
		list, ok := result.(*protocol.CompletionList)
		Expect(ok).To(BeTrue())
		return list
	}

	labels := func(items []protocol.CompletionItem) []string {
		result := make([]string, len(items))
		for i, item := range items {
			result[i] = item.Label
		}
		return result
	}

	openDoc := func(ctx context.Context, docURI uri.URI, text string) {
		GinkgoHelper()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: docURI, Version: 1, Text: text,
			},
		})).To(Succeed())
	}

	Describe("Keyword Completions", func() {
		It(
			"should return keyword completions at the start of a line",
			func(ctx SpecContext) {
				openDoc(ctx, "file:///empty.oracle", "\n")
				list := completionFor(ctx, "file:///empty.oracle", 0)
				Expect(labels(list.Items)).To(ContainElements(
					"struct", "enum", "union", "const", "import", "extends", "map",
					"action",
				))
			},
		)
	})

	Describe("Type Completions", func() {
		It("should return primitive types after a field name", func(ctx SpecContext) {
			openDoc(ctx, "file:///field.oracle", "  name \n")
			list := completionFor(ctx, "file:///field.oracle", 7)
			Expect(labels(list.Items)).To(ContainElements(
				"string", "int32", "float64", "bool", "uuid",
			))
		})
	})

	Describe("Non-ASCII Lines", func() {
		It("should read the prefix in UTF-16 code units", func(ctx SpecContext) {
			openDoc(ctx, "file:///unicode.oracle", "  é in\n")
			list := completionFor(ctx, "file:///unicode.oracle", 6)
			Expect(labels(list.Items)).To(ContainElement("int32"))
			Expect(labels(list.Items)).ToNot(ContainElement("import"))
		})
	})

	Describe("Domain Name Completions", func() {
		It("should return domain names after the @ sigil", func(ctx SpecContext) {
			openDoc(ctx, "file:///domain.oracle", "  @\n")
			list := completionFor(ctx, "file:///domain.oracle", 3)
			Expect(labels(list.Items)).To(ContainElements(
				"key", "validate", "resource", "doc", "go", "ts", "py", "cpp",
				"pb", "filter", "response", "include", "group",
				"sensitive",
			))
		})
	})

	Describe("Validate Expression Completions", func() {
		It(
			"should return validate expressions inside validate domain",
			func(ctx SpecContext) {
				list := completionAt(ctx, 2, 12)
				Expect(labels(list.Items)).To(ContainElements(
					"required",
					"min_length",
					"max_length",
					"max_bytes",
					"min",
					"gt",
					"max",
					"unique", "multiple_of",
				))
			},
		)
	})

	Describe("Go Output Completions", func() {
		It("should return output expressions inside go domain", func(ctx SpecContext) {
			openDoc(ctx, "file:///go-domain.oracle", "  @go \n")
			list := completionFor(ctx, "file:///go-domain.oracle", 6)
			Expect(labels(list.Items)).To(ContainElements(
				"output", "omit", "marshal", "wire", "imex", "to_any",
				"request_output",
			))
		})
	})

	Describe("TS Expression Completions", func() {
		It("should return ts expressions inside ts domain", func(ctx SpecContext) {
			openDoc(ctx, "file:///ts-domain.oracle", "  @ts \n")
			list := completionFor(ctx, "file:///ts-domain.oracle", 6)
			Expect(labels(list.Items)).To(ContainElements(
				"output", "omit", "use_input", "name",
			))
		})
	})

	Describe("Resource Expression Completions", func() {
		It(
			"should return resource expressions inside resource domain",
			func(ctx SpecContext) {
				openDoc(ctx, "file:///resource-domain.oracle", "  @resource \n")
				list := completionFor(ctx, "file:///resource-domain.oracle", 12)
				Expect(labels(list.Items)).To(ContainElement("type"))
			},
		)
	})

	Describe("Unknown Document", func() {
		It("should return empty completions for unknown URI", func(ctx SpecContext) {
			list := completionFor(ctx, "file:///unknown.oracle", 0)
			Expect(list.Items).To(BeEmpty())
		})
	})

	Describe("Out of Range Position", func() {
		It(
			"should return empty completions for line beyond document",
			func(ctx SpecContext) {
				list := completionAt(ctx, 100, 0)
				Expect(list.Items).To(BeEmpty())
			},
		)
	})

	Describe("Prefix Filtering", func() {
		It("should filter completions by typed prefix", func(ctx SpecContext) {
			openDoc(ctx, "file:///prefix.oracle", "str\n")
			list := completionFor(ctx, "file:///prefix.oracle", 3)
			for _, item := range list.Items {
				Expect(item.Label).To(HavePrefix("str"))
			}
		})
	})
})

var _ = Describe("Initialize", func() {
	It("should return server capabilities", func() {
		server := lsp.New(log.New(GinkgoWriter, "", 0))
		result := MustSucceed(server.Initialize(
			context.Background(),
			&protocol.InitializeParams{},
		))
		Expect(result.ServerInfo.Name).To(Equal("oracle-lsp"))
		hover, ok := result.Capabilities.HoverProvider.(protocol.Boolean)
		Expect(ok).To(BeTrue())
		Expect(bool(hover)).To(BeTrue())
		formatting, ok := result.Capabilities.
			DocumentFormattingProvider.(protocol.Boolean)
		Expect(ok).To(BeTrue())
		Expect(bool(formatting)).To(BeTrue())
	})
})

var _ = Describe("Initialized", func() {
	It("should return nil", func() {
		server := lsp.New(log.New(GinkgoWriter, "", 0))
		Expect(server.Initialized(
			context.Background(),
			&protocol.InitializedParams{},
		)).To(Succeed())
	})
})

var _ = Describe("Shutdown", func() {
	It("should return nil", func() {
		server := lsp.New(log.New(GinkgoWriter, "", 0))
		Expect(server.Shutdown(context.Background())).To(Succeed())
	})
})

var _ = Describe("DidChange", func() {
	var server protocol.Server

	BeforeEach(func() {
		server = serve()
	})

	It("should update document content", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///change.oracle", Version: 1,
				Text: "User struct {}\n",
			},
		})).To(Succeed())

		Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				URI:     "file:///change.oracle",
				Version: 2,
			},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{
				&protocol.TextDocumentContentChangeWholeDocument{
					Text: "Status enum {}\n",
				},
			},
		})).To(Succeed())

		result := MustSucceed(server.Completion(ctx, &protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				URI: "file:///change.oracle",
			},
			Position: protocol.Position{Line: 0, Character: 0},
		}))
		list, ok := result.(*protocol.CompletionList)
		Expect(ok).To(BeTrue())
		Expect(list.Items).ToNot(BeEmpty())
	})

	It("should handle empty content changes", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///empty-change.oracle", Version: 1,
				Text: "User struct {}\n",
			},
		})).To(Succeed())

		Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				URI:     "file:///empty-change.oracle",
				Version: 2,
			},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{},
		})).To(Succeed())
	})
})

var _ = Describe("DidClose", func() {
	It("should remove document and clear diagnostics", func(ctx SpecContext) {
		server := serve()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///close.oracle", Version: 1,
				Text: "User struct {}\n",
			},
		})).To(Succeed())

		Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
			TextDocument: protocol.TextDocumentIdentifier{
				URI: "file:///close.oracle",
			},
		})).To(Succeed())

		result := MustSucceed(server.Completion(ctx, &protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{
				URI: "file:///close.oracle",
			},
			Position: protocol.Position{Line: 0, Character: 0},
		}))
		list, ok := result.(*protocol.CompletionList)
		Expect(ok).To(BeTrue())
		Expect(list.Items).To(BeEmpty())
	})
})

var _ = Describe("Hover", func() {
	var server protocol.Server

	BeforeEach(func(ctx SpecContext) {
		server = serve()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///hover.oracle", Version: 1,
				Text: "User struct {\n    name string\n}\n",
			},
		})).To(Succeed())
	})

	hoverAt := func(ctx context.Context, docURI uri.URI, line, col uint32) *protocol.Hover {
		GinkgoHelper()
		return MustSucceed(server.Hover(ctx, &protocol.HoverParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: line, Character: col},
		}))
	}

	It("should return hover docs for struct keyword", func(ctx SpecContext) {
		hover := hoverAt(ctx, "file:///hover.oracle", 0, 6)
		Expect(hover).ToNot(BeNil())
		Expect(HoverContents(hover)).To(ContainSubstring("struct"))
	})

	It("should return hover docs for string type", func(ctx SpecContext) {
		hover := hoverAt(ctx, "file:///hover.oracle", 1, 10)
		Expect(hover).ToNot(BeNil())
		Expect(HoverContents(hover)).To(ContainSubstring("string"))
	})

	It("should describe the const keyword", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///const.oracle", Version: 1,
				Text: "Names const string[] = []\n",
			},
		})).To(Succeed())
		Expect(HoverContents(hoverAt(ctx, "file:///const.oracle", 0, 7))).
			To(HavePrefix("**const**"))
	})

	It("should tell the filter keyword from the @filter domain", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///filter.oracle", Version: 1,
				Text: "Where filter Range {}\nname string @filter\n",
			},
		})).To(Succeed())
		Expect(HoverContents(hoverAt(ctx, "file:///filter.oracle", 0, 8))).
			To(HavePrefix("**filter**"))
		Expect(HoverContents(hoverAt(ctx, "file:///filter.oracle", 1, 15))).
			To(HavePrefix("**@filter**"))
	})

	It("should return no doc for the filter namespace", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///namespace.oracle", Version: 1,
				Text: "name filter.String\n",
			},
		})).To(Succeed())
		Expect(hoverAt(ctx, "file:///namespace.oracle", 0, 7)).To(BeNil())
	})

	It("should describe request_output and a key type", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///request.oracle", Version: 1,
				Text: "@go request_output \"api\"\nKey uint32 @key\n",
			},
		})).To(Succeed())
		Expect(HoverContents(hoverAt(ctx, "file:///request.oracle", 0, 6))).
			To(HavePrefix("**request_output**"))
		Expect(HoverContents(hoverAt(ctx, "file:///request.oracle", 1, 13))).
			To(ContainSubstring("marks a key type"))
	})

	It("should read the hover column in UTF-16 code units", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///utf16.oracle", Version: 1,
				Text: "°° string\n",
			},
		})).To(Succeed())
		Expect(HoverContents(hoverAt(ctx, "file:///utf16.oracle", 0, 4))).
			To(HavePrefix("**string**"))
	})

	It("should return nil for unknown document", func(ctx SpecContext) {
		hover := hoverAt(ctx, "file:///unknown.oracle", 0, 0)
		Expect(hover).To(BeNil())
	})

	It("should return nil for non-keyword word", func(ctx SpecContext) {
		hover := hoverAt(ctx, "file:///hover.oracle", 0, 2)
		Expect(hover).To(BeNil())
	})

	It("should return nil for whitespace position", func(ctx SpecContext) {
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: "file:///spaces.oracle", Version: 1,
				Text: "    \n",
			},
		})).To(Succeed())
		hover := hoverAt(ctx, "file:///spaces.oracle", 0, 2)
		Expect(hover).To(BeNil())
	})

	It("should return nil for line beyond document", func(ctx SpecContext) {
		hover := hoverAt(ctx, "file:///hover.oracle", 100, 0)
		Expect(hover).To(BeNil())
	})
})

var _ = Describe("SemanticTokensFull", func() {
	var server protocol.Server

	BeforeEach(func() {
		server = serve()
	})

	openDoc := func(ctx context.Context, docURI uri.URI, text string) {
		GinkgoHelper()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: docURI, Version: 1, Text: text,
			},
		})).To(Succeed())
	}

	tokensFor := func(ctx context.Context, docURI uri.URI) *protocol.SemanticTokens {
		GinkgoHelper()
		return MustSucceed(server.SemanticTokensFull(
			ctx,
			&protocol.SemanticTokensParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			},
		))
	}

	// tokenTypeAt decodes the delta-encoded token stream and returns the legend name of
	// the type of the token starting at line and char.
	tokenTypeAt := func(
		ctx context.Context,
		data []uint32,
		line, char uint32,
	) string {
		GinkgoHelper()
		res := MustSucceed(server.Initialize(ctx, &protocol.InitializeParams{}))
		opts, ok := res.Capabilities.
			SemanticTokensProvider.(*protocol.SemanticTokensOptions)
		Expect(ok).To(BeTrue())
		legend := opts.Legend.TokenTypes
		var l, c uint32
		for i := 0; i+4 < len(data); i += 5 {
			if data[i] > 0 {
				c = 0
			}
			l += data[i]
			c += data[i+1]
			if l == line && c == char {
				return legend[data[i+3]]
			}
		}
		Fail("no token starts at the given position")
		return ""
	}

	It("should return empty tokens for unknown document", func(ctx SpecContext) {
		Expect(tokensFor(ctx, "file:///unknown.oracle").Data).To(BeEmpty())
	})

	It(
		"should return tokens for a schema with keywords and types",
		func(ctx SpecContext) {
			openDoc(ctx, "file:///tokens.oracle", "User struct {\n    name string\n}\n")
			data := tokensFor(ctx, "file:///tokens.oracle").Data
			Expect(tokenTypeAt(ctx, data, 0, 5)).To(Equal("keyword"))
			Expect(tokenTypeAt(ctx, data, 1, 9)).To(Equal("type"))
		},
	)

	It("should tokenize comments", func(ctx SpecContext) {
		openDoc(ctx, "file:///comments.oracle", "// a comment\nUser struct {}\n")
		data := tokensFor(ctx, "file:///comments.oracle").Data
		Expect(tokenTypeAt(ctx, data, 0, 0)).To(Equal("comment"))
	})

	It("should split a block comment into one token per line", func(ctx SpecContext) {
		openDoc(ctx, "file:///block.oracle", "/* ab\nc */\nUser struct {}\n")
		data := tokensFor(ctx, "file:///block.oracle").Data
		Expect(data[:10]).To(Equal([]uint32{0, 0, 5, 7, 0, 1, 0, 4, 7, 0}))
	})

	It(
		"should leave the carriage return out of a block comment line",
		func(ctx SpecContext) {
			openDoc(ctx, "file:///crlf.oracle", "/* ab\r\nc */\r\nUser struct {}\r\n")
			data := tokensFor(ctx, "file:///crlf.oracle").Data
			Expect(data[:10]).To(Equal([]uint32{0, 0, 5, 7, 0, 1, 0, 4, 7, 0}))
		},
	)

	It("should tokenize string literals", func(ctx SpecContext) {
		openDoc(ctx, "file:///strings.oracle", "import \"common.oracle\"\n")
		data := tokensFor(ctx, "file:///strings.oracle").Data
		Expect(tokenTypeAt(ctx, data, 0, 7)).To(Equal("string"))
	})

	It("should tokenize enum with number literals", func(ctx SpecContext) {
		openDoc(ctx, "file:///enum.oracle", "Status enum {\n    Active = 1\n}\n")
		data := tokensFor(ctx, "file:///enum.oracle").Data
		Expect(tokenTypeAt(ctx, data, 1, 13)).To(Equal("number"))
	})

	DescribeTable(
		"should color a name that matches a primitive type as a property",
		func(ctx SpecContext, text string, line, char uint32) {
			openDoc(ctx, "file:///names.oracle", text)
			data := tokensFor(ctx, "file:///names.oracle").Data
			Expect(tokenTypeAt(ctx, data, line, char)).To(Equal("property"))
		},
		Entry(
			"field",
			"Entry struct {\n    timestamp timestamp\n}\n",
			uint32(1),
			uint32(4),
		),
		Entry(
			"field after a comment",
			"Entry struct {\n    // when\n    timestamp timestamp\n}\n",
			uint32(2),
			uint32(4),
		),
		Entry(
			"inline field",
			"Entry struct { timestamp timestamp }\n",
			uint32(0),
			uint32(15),
		),
		Entry("enum member", "Kind enum {\n    uuid = 1\n}\n", uint32(1), uint32(4)),
	)

	It("should measure tokens in UTF-16 units", func(ctx SpecContext) {
		openDoc(
			ctx,
			"file:///utf16.oracle",
			"Cfg struct {\n    a string @doc value \"é😀\" @key\n}\n",
		)
		data := tokensFor(ctx, "file:///utf16.oracle").Data
		var line, char uint32
		lengths := make(map[uint32]uint32)
		for i := 0; i+4 < len(data); i += 5 {
			if data[i] > 0 {
				char = 0
			}
			line += data[i]
			char += data[i+1]
			if line == 1 {
				lengths[char] = data[i+2]
			}
		}
		// The string literal is five UTF-16 units: two quotes, é, and a surrogate
		// pair. The decorator after it starts one unit later.
		Expect(lengths).To(HaveKeyWithValue(uint32(24), uint32(5)))
		Expect(lengths).To(HaveKeyWithValue(uint32(30), uint32(1)))
	})

	It("should color a duration literal as a number", func(ctx SpecContext) {
		openDoc(
			ctx,
			"file:///duration.oracle",
			"Cfg struct {\n    t telem.TimeSpan = 1m30s\n}\n",
		)
		data := tokensFor(ctx, "file:///duration.oracle").Data
		Expect(tokenTypeAt(ctx, data, 1, 23)).To(Equal("number"))
	})

	It("should color a rate literal as a number", func(ctx SpecContext) {
		openDoc(
			ctx,
			"file:///rate.oracle",
			"Cfg struct {\n    r telem.Rate = 1kHz\n}\n",
		)
		data := tokensFor(ctx, "file:///rate.oracle").Data
		Expect(tokenTypeAt(ctx, data, 1, 19)).To(Equal("number"))
	})

	DescribeTable(
		"should color a soft keyword by position",
		func(ctx SpecContext, text string, char uint32, expected string) {
			openDoc(ctx, "file:///filter.oracle", text)
			data := tokensFor(ctx, "file:///filter.oracle").Data
			Expect(tokenTypeAt(ctx, data, 0, char)).To(Equal(expected))
		},
		Entry(
			"after a definition name",
			"Where filter Range {}\n",
			uint32(6),
			"keyword",
		),
		Entry("as a field name", "filter string\n", uint32(0), "property"),
		Entry(
			"const after a definition name",
			"Units const Unit[] = []\n",
			uint32(6),
			"keyword",
		),
		Entry("const as a field name", "const string\n", uint32(0), "property"),
	)

	DescribeTable(
		"should color a declaration keyword as a keyword",
		func(ctx SpecContext, text string, line, char uint32) {
			openDoc(ctx, "file:///keywords.oracle", text)
			data := tokensFor(ctx, "file:///keywords.oracle").Data
			Expect(tokenTypeAt(ctx, data, line, char)).To(Equal("keyword"))
		},
		Entry("union", "Shape union on kind {}\n", uint32(0), uint32(6)),
		Entry(
			"action",
			"User struct {\n    action rename {}\n}\n",
			uint32(1),
			uint32(4),
		),
	)

	It("should not color the filter schema in a field type as a keyword", func(
		ctx SpecContext,
	) {
		openDoc(ctx, "file:///operator.oracle", "name filter.String\n")
		data := tokensFor(ctx, "file:///operator.oracle").Data
		Expect(tokenTypeAt(ctx, data, 0, 5)).ToNot(Equal("keyword"))
	})

	DescribeTable(
		"should color a primitive in type position as a type",
		func(ctx SpecContext, text string, line, char uint32) {
			openDoc(ctx, "file:///types.oracle", text)
			data := tokensFor(ctx, "file:///types.oracle").Data
			Expect(tokenTypeAt(ctx, data, line, char)).To(Equal("type"))
		},
		Entry(
			"field",
			"Entry struct {\n    timestamp timestamp\n}\n",
			uint32(1),
			uint32(14),
		),
		Entry(
			"inline field",
			"Entry struct { timestamp timestamp }\n",
			uint32(0),
			uint32(25),
		),
	)
})

var _ = Describe("Formatting", func() {
	var server protocol.Server

	BeforeEach(func() {
		server = serve()
	})

	openDoc := func(ctx context.Context, docURI uri.URI, text string) {
		GinkgoHelper()
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: protocol.TextDocumentItem{
				URI: docURI, Version: 1, Text: text,
			},
		})).To(Succeed())
	}

	formatDoc := func(ctx context.Context, docURI uri.URI) []protocol.TextEdit {
		GinkgoHelper()
		return MustSucceed(server.Formatting(ctx, &protocol.DocumentFormattingParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		}))
	}

	It("should return no edits for an unknown document", func(ctx SpecContext) {
		Expect(formatDoc(ctx, "file:///unknown.oracle")).To(BeEmpty())
	})

	It(
		"should return no edits when content is already formatted",
		func(ctx SpecContext) {
			openDoc(ctx, "file:///formatted.oracle", "User struct {}\n")
			Expect(formatDoc(ctx, "file:///formatted.oracle")).To(BeEmpty())
		},
	)

	It(
		"should return text edit when formatting changes content",
		func(ctx SpecContext) {
			openDoc(
				ctx,
				"file:///unformatted.oracle",
				"User struct {\n  x int32\n  longName string\n}\n",
			)
			edits := formatDoc(ctx, "file:///unformatted.oracle")
			Expect(edits).To(HaveLen(1))
			Expect(edits[0].Range.Start.Line).To(Equal(uint32(0)))
			Expect(edits[0].NewText).To(ContainSubstring("x        int32"))
		},
	)

	It("should format while the document changes", func(ctx SpecContext) {
		const docURI = "file:///changing.oracle"
		openDoc(ctx, docURI, "User struct {\n  x int32\n  longName string\n}\n")
		formatted := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(formatted)
			for range 50 {
				formatDoc(ctx, docURI)
			}
		}()
		for i := range 50 {
			Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
				TextDocument: protocol.VersionedTextDocumentIdentifier{
					URI:     docURI,
					Version: int32(i + 2),
				},
				ContentChanges: []protocol.TextDocumentContentChangeEvent{
					&protocol.TextDocumentContentChangeWholeDocument{
						Text: "User struct {\n  x int32\n  y string\n}\n",
					},
				},
			})).To(Succeed())
		}
		Eventually(formatted).Should(BeClosed())
	})
})
