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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/observe"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// initializeParams returns the params of an initialize request from a client that sets
// workspace.semanticTokens.refreshSupport to refresh.
func initializeParams(refresh bool) *protocol.InitializeParams {
	return &protocol.InitializeParams{
		Capabilities: protocol.ClientCapabilities{
			Workspace: &protocol.WorkspaceClientCapabilities{
				SemanticTokens: &protocol.SemanticTokensWorkspaceClientCapabilities{
					RefreshSupport: new(refresh),
				},
			},
		},
	}
}

var _ = Describe("Server Diagnostics", func() {
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)

	BeforeEach(func() {
		server, docURI, client = SetupTestServerWithClient()
	})

	Describe("Module documents", func() {
		moduleURI := uri.URI("arc://module/test")

		It("Should analyze a module document as a module", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, moduleURI, "export func f() i64 { return 1 }")
			Expect(client.Diagnostics()).To(BeEmpty())
		})

		It("Should apply the module rules to a module document", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, moduleURI, "authority 255")
			Expect(client.Diagnostics()).To(HaveLen(1))
			Expect(DiagnosticMessage(client.Diagnostics()[0])).To(
				ContainSubstring("a module cannot have an authority block"),
			)
		})

		It(
			"Should reject export in a document that is not a module",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, docURI, "export func f() i64 { return 1 }")
				Expect(client.Diagnostics()).To(HaveLen(1))
				Expect(DiagnosticMessage(client.Diagnostics()[0])).To(
					ContainSubstring("export is only valid in a module"),
				)
			},
		)
	})

	Describe("Code link", func() {
		It("Should link a diagnostic to the entry of its code", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "export func f() i64 { return 1 }")
			Expect(client.Diagnostics()).To(ConsistOf(
				HaveField("CodeDescription.Href", Equal(uri.URI(
					"https://docs.synnaxlabs.com/reference/control/arc/reference/"+
						"errors#e4008",
				))),
			))
		})

		It("Should give no link to a diagnostic with no code", func(ctx SpecContext) {
			server, docURI, client := SetupTestServerWithClient(lsp.Config{
				NewRoot: func() *symbol.Symbol { panic("analyzer failure") },
			})
			OpenArcDocument(server, ctx, docURI, "func test() {}")
			Expect(client.Diagnostics()).To(ConsistOf(SatisfyAll(
				WithTransform(DiagnosticCode, BeEmpty()),
				HaveField("CodeDescription", BeZero()),
			)))
		})
	})

	Describe("Diagnostic Range", func() {
		It(
			"Should publish diagnostics with correct end position for undefined symbol",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func test() {\n\tx := undefined_var\n}",
				)

				Expect(client.Diagnostics()).To(HaveLen(1))
				diag := client.Diagnostics()[0]
				Expect(
					DiagnosticMessage(diag),
				).To(ContainSubstring("undefined symbol: undefined_var"))
				Expect(diag.Range.Start.Line).To(Equal(uint32(1)))
				Expect(diag.Range.Start.Character).To(Equal(uint32(6)))
				Expect(diag.Range.End.Line).To(Equal(uint32(1)))
				Expect(diag.Range.End.Character).To(Equal(uint32(19)))
			},
		)

		It(
			"Should publish diagnostics with correct end position for short identifier",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := y\n}")

				Expect(client.Diagnostics()).To(HaveLen(1))
				diag := client.Diagnostics()[0]
				Expect(
					DiagnosticMessage(diag),
				).To(ContainSubstring("undefined symbol: y"))
				Expect(diag.Range.Start.Line).To(Equal(uint32(1)))
				Expect(diag.Range.Start.Character).To(Equal(uint32(6)))
				Expect(diag.Range.End.Line).To(Equal(uint32(1)))
				Expect(diag.Range.End.Character).To(Equal(uint32(7)))
			},
		)

		It(
			"Should publish diagnostics with fallback end position when no stop token",
			func(ctx SpecContext) {
				OpenArcDocument(server, ctx, docURI, "func test() i32 {\n\tx := 1\n}")

				Expect(client.Diagnostics()).To(HaveLen(1))
				diag := client.Diagnostics()[0]
				Expect(DiagnosticMessage(diag)).To(ContainSubstring("must return"))
				Expect(
					diag.Range.End.Line,
				).To(BeNumerically(">=", diag.Range.Start.Line))
				Expect(
					diag.Range.End.Character,
				).To(BeNumerically(">=", diag.Range.Start.Character))
			},
		)

		It(
			"Should handle multiple diagnostics with correct ranges",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func test() {\n\ta := undefined1\n\tb := undefined2\n}",
				)

				Expect(client.Diagnostics()).To(HaveLen(2))

				diag1 := client.Diagnostics()[0]
				Expect(
					DiagnosticMessage(diag1),
				).To(ContainSubstring("undefined symbol: undefined1"))
				Expect(diag1.Range.Start.Line).To(Equal(uint32(1)))
				Expect(diag1.Range.End.Line).To(Equal(uint32(1)))
				Expect(diag1.Range.End.Character).To(Equal(uint32(16)))

				diag2 := client.Diagnostics()[1]
				Expect(
					DiagnosticMessage(diag2),
				).To(ContainSubstring("undefined symbol: undefined2"))
				Expect(diag2.Range.Start.Line).To(Equal(uint32(2)))
				Expect(diag2.Range.End.Line).To(Equal(uint32(2)))
				Expect(diag2.Range.End.Character).To(Equal(uint32(16)))
			},
		)

		It(
			"Should handle block URI diagnostics with correct ranges",
			func(ctx SpecContext) {
				blockURI := uri.URI("arc://block/test")
				OpenArcDocument(server, ctx, blockURI, "x := undefined_var")

				Expect(client.Diagnostics()).To(HaveLen(1))
				diag := client.Diagnostics()[0]
				Expect(
					DiagnosticMessage(diag),
				).To(ContainSubstring("undefined symbol: undefined_var"))
				Expect(
					diag.Range.End.Character,
				).To(BeNumerically(">", diag.Range.Start.Character))
			},
		)
	})

	Describe("Diagnostic Severity", func() {
		It("Should set correct severity for errors", func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := undefined\n}")

			Expect(client.Diagnostics()).To(HaveLen(1))
			Expect(
				client.Diagnostics()[0].Severity,
			).To(Equal(protocol.DiagnosticSeverityError))
		})
	})

	Describe("Diagnostic Error Codes", func() {
		It(
			"Should include error code for function argument count mismatch",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func add() {x i64, y i64} i64 { return x + y }\nfunc test() { z := add(1) }",
				)

				Expect(client.Diagnostics()).To(HaveLen(1))
				Expect(DiagnosticCode(client.Diagnostics()[0])).To(Equal("E3001"))
			},
		)

		It(
			"Should include error code for an extra function argument",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func add() {x i64} i64 { return x }\nfunc test() { z := add(1, 2) }",
				)

				Expect(client.Diagnostics()).To(HaveLen(1))
				Expect(DiagnosticCode(client.Diagnostics()[0])).To(Equal("E3002"))
			},
		)

		It(
			"Should include error code for function argument type mismatch",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func process() {x i32} i32 { return x }\nfunc test() { z := process(\"hello\") }",
				)

				Expect(client.Diagnostics()).To(HaveLen(1))
				Expect(DiagnosticCode(client.Diagnostics()[0])).To(Equal("E2001"))
			},
		)
	})

	Describe("Diagnostic Related Information", func() {
		It(
			"Should include function signature in related information for argument errors",
			func(ctx SpecContext) {
				OpenArcDocument(
					server,
					ctx,
					docURI,
					"func add() {x i64, y i64} i64 { return x + y }\nfunc test() { z := add(1) }",
				)

				Expect(client.Diagnostics()).To(HaveLen(1))
				Expect(client.Diagnostics()[0].RelatedInformation).To(HaveLen(1))
				Expect(
					client.Diagnostics()[0].RelatedInformation[0].Message,
				).To(ContainSubstring("add(x i64, y i64) i64"))
			},
		)
	})
})

var _ = Describe("Debounced Diagnostics", func() {
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)

	BeforeEach(func() {
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			DebounceDelay:    20 * time.Millisecond,
			MaxDebounceDelay: 200 * time.Millisecond,
		})
	})

	It("Should publish diagnostics after debounce delay", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {}")
		baseline := client.PublishCount()

		ChangeDocument(server, ctx, docURI, "func test() {\n\tx := undefined\n}", 2)

		Expect(client.WaitForDiagnostics(baseline, 500*time.Millisecond)).To(BeTrue())
		Expect(client.Diagnostics()).To(HaveLen(1))
		Expect(
			DiagnosticMessage(client.Diagnostics()[0]),
		).To(ContainSubstring("undefined symbol"))
	})

	It("Should coalesce rapid changes into a single publish", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {}")
		baseline := client.PublishCount()

		for i := 2; i <= 6; i++ {
			ChangeDocument(
				server,
				ctx,
				docURI,
				"func test() {\n\tx := undefined\n}",
				int32(i),
			)
		}

		Expect(client.WaitForDiagnostics(baseline, 500*time.Millisecond)).To(BeTrue())
		time.Sleep(50 * time.Millisecond)
		// Should have far fewer publishes than changes
		Expect(client.PublishCount() - baseline).To(BeNumerically("<=", 2))
	})

	It("Should force-flush on DidSave", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {}")
		baseline := client.PublishCount()

		ChangeDocument(server, ctx, docURI, "func test() {\n\tx := undefined\n}", 2)
		// Immediately save - should flush without waiting for debounce
		Expect(server.DidSave(ctx, &protocol.DidSaveTextDocumentParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
		})).To(Succeed())

		Expect(client.PublishCount()).To(BeNumerically(">", baseline))
		Expect(client.Diagnostics()).To(HaveLen(1))
	})

	It(
		"Should refresh semantic tokens after debounced analysis",
		func(ctx SpecContext) {
			MustSucceed(server.Initialize(ctx, initializeParams(true)))
			OpenArcDocument(server, ctx, docURI, "func test() {}")
			baseline := client.SemanticRefreshCount()

			ChangeDocument(server, ctx, docURI, "func dog() {}", 2)

			Expect(
				client.WaitForSemanticRefresh(baseline, 500*time.Millisecond),
			).To(BeTrue())
		},
	)

	It("Should cancel stale analysis when new change arrives", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {}")
		baseline := client.PublishCount()

		// Send invalid code, then quickly send valid code
		ChangeDocument(server, ctx, docURI, "func test() {\n\tx := undefined\n}", 2)
		ChangeDocument(server, ctx, docURI, "func test() {\n\tx := 42\n}", 3)

		Expect(client.WaitForDiagnostics(baseline, 500*time.Millisecond)).To(BeTrue())
		time.Sleep(50 * time.Millisecond)
		// The final diagnostics should be clean (from the valid code)
		Expect(client.Diagnostics()).To(BeEmpty())
	})
})

// heldRefreshClient closes asked at its first semantic tokens refresh, and replies to
// none until the ctx of the request ends.
type heldRefreshClient struct {
	*MockClient
	asked chan struct{}
	once  sync.Once
}

func (c *heldRefreshClient) SemanticTokensRefresh(ctx context.Context) error {
	c.once.Do(func() { close(c.asked) })
	<-ctx.Done()
	return ctx.Err()
}

var _ = Describe("Run", func() {
	const invalid = "func test() {\n\tx := undefined\n}"
	var (
		server *lsp.Server
		docURI = uri.URI("file:///test.arc")
		client *MockClient
	)

	BeforeEach(func(ctx SpecContext) {
		server = MustSucceed(lsp.New(lsp.Config{
			NewRoot:          func() *symbol.Symbol { return NewModuleRoot(nil) },
			DebounceDelay:    time.Millisecond,
			MaxDebounceDelay: 10 * time.Millisecond,
		}))
		client = &MockClient{}
		server.SetClient(client)
		OpenArcDocument(server, ctx, docURI, "func test() {}")
		Expect(client.Diagnostics()).To(BeEmpty())
	})

	It("Should analyze a change from before Run once Run starts",
		func(ctx SpecContext) {
			ChangeDocument(server, ctx, docURI, invalid, 2)
			Expect(client.Diagnostics()).To(BeEmpty())
			StartRun(server.Run)
			Eventually(client.Diagnostics).Should(HaveLen(1))
		})

	It("Should accept a change after Run returns, and not analyze it",
		func(ctx SpecContext) {
			stop := GoRun(ctx, server.Run)
			Expect(stop()).To(Succeed())
			baseline := client.PublishCount()
			ChangeDocument(server, ctx, docURI, invalid, 2)
			Consistently(client.PublishCount, 50*time.Millisecond).
				Should(Equal(baseline))
		})

	It("Should analyze a document while the client holds the refresh of another",
		func(ctx SpecContext) {
			held := &heldRefreshClient{MockClient: client, asked: make(chan struct{})}
			server.SetClient(held)
			MustSucceed(server.Initialize(ctx, initializeParams(true)))
			StartRun(server.Run)
			ChangeDocument(server, ctx, docURI, "func dog() {}", 2)
			Eventually(held.asked).Should(BeClosed())
			other := uri.URI("file:///other.arc")
			OpenArcDocument(server, ctx, other, "func test() {}")
			ChangeDocument(server, ctx, other, invalid, 2)
			Eventually(client.Diagnostics).Should(HaveLen(1))
		})

	It("Should fail a second Run", func(ctx SpecContext) {
		StartRun(server.Run)
		Expect(server.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	Describe("Republish", func() {
		var (
			observer observe.Observer[struct{}]
			// analyses counts the analyses that ended.
			analyses atomic.Int32
			hold     atomic.Bool
			entered  chan struct{}
			release  chan struct{}
		)

		BeforeEach(func(ctx SpecContext) {
			observer = observe.New[struct{}]()
			analyses.Store(0)
			hold.Store(false)
			entered = make(chan struct{})
			release = make(chan struct{})
			server = MustSucceed(lsp.New(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					if hold.CompareAndSwap(true, false) {
						close(entered)
						<-release
					}
					analyses.Add(1)
					return NewModuleRoot(nil)
				},
				OnExternalChange: observer,
			}))
			server.SetClient(client)
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			OpenArcDocument(server, ctx, docURI, "func test() {}")
			analyses.Store(0)
		})

		It("Should republish once in Run for the changes from before it",
			func(ctx SpecContext) {
				observer.Notify(ctx, struct{}{})
				observer.Notify(ctx, struct{}{})
				Expect(analyses.Load()).To(BeZero())
				stop := GoRun(ctx, server.Run)
				Eventually(analyses.Load).Should(BeEquivalentTo(1))
				Expect(stop()).To(Succeed())
				Expect(analyses.Load()).To(BeEquivalentTo(1))
			})

		It("Should end a republish with its context, and wait for it",
			func(ctx SpecContext) {
				other := uri.URI("file:///other.arc")
				OpenArcDocument(server, ctx, other, "func test() {}")
				analyses.Store(0)
				hold.Store(true)
				runCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				errs := make(chan error, 1)
				go func() { errs <- server.Run(runCtx) }()
				observer.Notify(ctx, struct{}{})
				Eventually(entered).Should(BeClosed())
				cancel()
				close(release)
				Eventually(errs).Should(Receive(BeNil()))
				// The held analysis ended before Run returned, and the other document
				// got none.
				Expect(analyses.Load()).To(BeEquivalentTo(1))
			})
	})
})

var _ = Describe("Incremental Sync", func() {
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)

	BeforeEach(func() {
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			DebounceDelay:    5 * time.Millisecond,
			MaxDebounceDelay: 50 * time.Millisecond,
		})
	})

	It("Should apply incremental changes correctly", func(ctx SpecContext) {
		OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := 42\n}")
		baseline := client.PublishCount()

		// Send an incremental change: replace "42" with "undefined"
		// In "\tx := 42", tab=0, x=1, ' '=2, :=3, ==4, ' '=5, 4=6, 2=7
		Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				URI:     docURI,
				Version: 2,
			},
			ContentChanges: []protocol.TextDocumentContentChangeEvent{
				&protocol.TextDocumentContentChangePartial{
					Range: protocol.Range{
						Start: protocol.Position{Line: 1, Character: 6},
						End:   protocol.Position{Line: 1, Character: 8},
					},
					Text: "undefined",
				},
			},
		})).To(Succeed())

		Expect(client.WaitForDiagnostics(baseline, 500*time.Millisecond)).To(BeTrue())
		Expect(client.Diagnostics()).To(HaveLen(1))
		Expect(
			DiagnosticMessage(client.Diagnostics()[0]),
		).To(ContainSubstring("undefined symbol"))
	})

	It(
		"Should not treat a newline insertion at position (0,0) as a full replacement",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := 42\n}")
			Expect(client.Diagnostics()).To(BeEmpty())
			baseline := client.PublishCount()

			// Insert a newline at the very start of the document. The editor sends
			// Range{(0,0)-(0,0)} with Text="\n". Because the protocol library
			// deserializes an absent range to the same zero value, IsFullReplacement
			// incorrectly treats this as a full replacement, wiping the document
			// content to just "\n".
			Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
				TextDocument: protocol.VersionedTextDocumentIdentifier{
					URI:     docURI,
					Version: 2,
				},
				ContentChanges: []protocol.TextDocumentContentChangeEvent{
					&protocol.TextDocumentContentChangePartial{
						Range: protocol.Range{
							Start: protocol.Position{Line: 0, Character: 0},
							End:   protocol.Position{Line: 0, Character: 0},
						},
						Text: "\n",
					},
				},
			})).To(Succeed())

			Expect(
				client.WaitForDiagnostics(baseline, 500*time.Millisecond),
			).To(BeTrue())
			tokens := SemanticTokens(server, ctx, docURI)
			const expectedURI = "file:///expected.arc"
			OpenArcDocument(server, ctx, expectedURI, "\nfunc test() {\n\tx := 42\n}")
			expected := SemanticTokens(server, ctx, expectedURI)
			Expect(expected.Data).ToNot(BeEmpty())
			Expect(tokens.Data).To(Equal(expected.Data))
		},
	)

	It(
		"Should not break when selecting and replacing the first line",
		func(ctx SpecContext) {
			program := "sequence main() {\n    stage first {\n         1 -> ox_mpv_cmd\n    }\n}"
			OpenArcDocument(server, ctx, docURI, program)
			baseline := client.PublishCount()

			// Simulate selecting from col 0 to the end of the first line and pressing
			// Enter (replacing the selection with a newline).
			Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
				TextDocument: protocol.VersionedTextDocumentIdentifier{
					URI:     docURI,
					Version: 2,
				},
				ContentChanges: []protocol.TextDocumentContentChangeEvent{
					&protocol.TextDocumentContentChangePartial{
						Range: protocol.Range{
							Start: protocol.Position{Line: 0, Character: 0},
							End:   protocol.Position{Line: 0, Character: 16},
						},
						Text: "\n",
					},
				},
			})).To(Succeed())

			Expect(
				client.WaitForDiagnostics(baseline, 500*time.Millisecond),
			).To(BeTrue())

			tokens := SemanticTokens(server, ctx, docURI)
			const expectedURI = "file:///expected.arc"
			OpenArcDocument(server, ctx, expectedURI, "\n"+program[16:])
			expected := SemanticTokens(server, ctx, expectedURI)
			Expect(expected.Data).ToNot(BeEmpty())
			Expect(tokens.Data).To(Equal(expected.Data))
		},
	)
})

var _ = Describe("External Change Notifications", func() {
	var (
		server   *lsp.Server
		docURI   uri.URI
		client   *MockClient
		resolver StaticResolver
		observer observe.Observer[struct{}]
	)

	BeforeEach(func() {
		resolver = StaticResolver{}
		observer = observe.New[struct{}]()
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			NewRoot:          func() *symbol.Symbol { return NewRoot(resolver) },
			OnExternalChange: observer,
		})
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
	})

	It(
		"Should republish diagnostics when external state changes",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			Expect(
				DiagnosticMessage(client.Diagnostics()[0]),
			).To(ContainSubstring("undefined symbol: my_channel"))
			resolver = resolver.With(symbol.Symbol{
				Name: "my_channel",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			})
			observer.Notify(ctx, struct{}{})
			Eventually(
				func() []protocol.Diagnostic { return client.Diagnostics() },
			).Should(BeEmpty())
		},
	)

	It(
		"Should republish diagnostics after the context of the change ends",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			resolver = resolver.With(symbol.Symbol{
				Name: "my_channel",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			})
			changeCtx, cancel := context.WithCancel(ctx)
			cancel()
			observer.Notify(changeCtx, struct{}{})
			Eventually(
				func() []protocol.Diagnostic { return client.Diagnostics() },
			).Should(BeEmpty())
		},
	)

	It(
		"Should refresh semantic tokens when external state changes",
		func(ctx SpecContext) {
			MustSucceed(server.Initialize(ctx, initializeParams(true)))
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			baseline := client.SemanticRefreshCount()

			resolver = resolver.With(symbol.Symbol{
				Name: "my_channel",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			})
			observer.Notify(ctx, struct{}{})

			Eventually(
				func() int { return client.SemanticRefreshCount() },
			).Should(BeNumerically(">", baseline))
		},
	)

	DescribeTable(
		"Should not refresh semantic tokens for a client that does not take them",
		func(ctx SpecContext, params *protocol.InitializeParams) {
			if params != nil {
				MustSucceed(server.Initialize(ctx, params))
			}
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			published := client.PublishCount()
			observer.Notify(ctx, struct{}{})
			Eventually(client.PublishCount).Should(BeNumerically(">", published))
			Consistently(client.SemanticRefreshCount).Should(BeZero())
		},
		Entry("a client that sent no initialize", nil),
		Entry("a client with no workspace capabilities", &protocol.InitializeParams{}),
		Entry("a client that declares no refresh support", initializeParams(false)),
	)

	It(
		"Should not refresh semantic tokens when no document is open",
		func(ctx SpecContext) {
			MustSucceed(server.Initialize(ctx, initializeParams(true)))
			observer.Notify(ctx, struct{}{})
			Consistently(client.SemanticRefreshCount).Should(BeZero())
		},
	)

	It(
		"Should show errors when a previously valid symbol is removed",
		func(ctx SpecContext) {
			resolver = resolver.With(symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
			})
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := sensor\n}")
			Expect(client.Diagnostics()).To(BeEmpty())
			resolver = resolver.Without("sensor")
			observer.Notify(ctx, struct{}{})
			Eventually(func() int { return len(client.Diagnostics()) }).Should(Equal(1))
			Expect(
				DiagnosticMessage(client.Diagnostics()[0]),
			).To(ContainSubstring("undefined symbol: sensor"))
		},
	)

	It(
		"Should republish diagnostics for multiple open documents",
		func(ctx SpecContext) {
			docURI2 := uri.URI("file:///test2.arc")
			OpenArcDocument(server, ctx, docURI, "func test1() {\n\tx := channel_a\n}")
			OpenArcDocument(server, ctx, docURI2, "func test2() {\n\ty := channel_b\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			resolver = resolver.With(symbol.Symbol{
				Name: "channel_a",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I32()),
			})
			resolver = resolver.With(symbol.Symbol{
				Name: "channel_b",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
			})
			observer.Notify(ctx, struct{}{})
			Eventually(
				func() []protocol.Diagnostic { return client.Diagnostics() },
			).Should(BeEmpty())
		},
	)

	It(
		"Should not race feature queries against a concurrent republish",
		func(ctx SpecContext) {
			resolver = resolver.With(symbol.Symbol{
				Name: "my_channel",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
			})
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")

			const workers = 8
			var wg sync.WaitGroup
			done := make(chan struct{})
			wg.Add(workers)
			for range workers {
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					params := &protocol.PrepareRenameParams{
						TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
						Position:     protocol.Position{Line: 1, Character: 6},
					}
					for {
						select {
						case <-done:
							return
						default:
							// The race detector checks that no query reads the IR as it
							// changes.
							MustSucceed(server.PrepareRename(ctx, params))
						}
					}
				}()
			}
			for range 50 {
				observer.Notify(ctx, struct{}{})
			}
			close(done)
			wg.Wait()
		},
	)
})

var _ = Describe("Analysis Panics", func() {
	It(
		"Should publish an error diagnostic when analysis panics during a republish",
		func(ctx SpecContext) {
			var panicking atomic.Bool
			observer := observe.New[struct{}]()
			server, docURI, client := SetupTestServerWithClient(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					if panicking.Load() {
						panic("analyzer failure")
					}
					return NewRoot(StaticResolver{})
				},
				OnExternalChange: observer,
			})
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			OpenArcDocument(server, ctx, docURI, "func test() {}")
			Expect(client.Diagnostics()).To(BeEmpty())
			panicking.Store(true)
			observer.Notify(ctx, struct{}{})
			Eventually(client.Diagnostics).Should(ConsistOf(
				WithTransform(DiagnosticMessage, ContainSubstring("internal error")),
			))
		},
	)

	It("Should return an error when completion panics", func(ctx SpecContext) {
		var panicking atomic.Bool
		server, docURI := SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				if panicking.Load() {
					panic("analyzer failure")
				}
				return NewRoot(StaticResolver{})
			},
		})
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := \n}")
		panicking.Store(true)
		Expect(server.Completion(ctx, &protocol.CompletionParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: 1, Character: 6},
		})).Error().To(MatchError(lsp.ErrAnalysisPanic))
	})

	It("Should return an error when hover panics", func(ctx SpecContext) {
		var panicking atomic.Bool
		server, docURI := SetupTestServer(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				if panicking.Load() {
					panic("analyzer failure")
				}
				return NewRoot(StaticResolver{})
			},
		})
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		OpenArcDocument(server, ctx, docURI, "func test( {\n\tmy_value\n}")
		panicking.Store(true)
		Expect(server.Hover(ctx, &protocol.HoverParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: 1, Character: 3},
		})).Error().To(MatchError(lsp.ErrAnalysisPanic))
	})
})

var _ = Describe("Server Lifecycle", func() {
	var (
		server *lsp.Server
		docURI uri.URI
		client *MockClient
	)

	BeforeEach(func() {
		server, docURI, client = SetupTestServerWithClient()
	})

	Describe("New", func() {
		It("Should reject a config without NewRoot", func() {
			Expect(lsp.New()).Error().To(MatchError(ContainSubstring("new_root")))
		})
	})

	Describe("Initialized", func() {
		It("Should accept the initialized notification", func(ctx SpecContext) {
			Expect(server.Initialized(ctx, &protocol.InitializedParams{})).To(Succeed())
		})
	})

	Describe("Symbol requests", func() {
		It("Should return an empty documentSymbol result", func(ctx SpecContext) {
			Expect(
				MustSucceed(server.DocumentSymbol(ctx, &protocol.DocumentSymbolParams{
					TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				})),
			).To(BeNil())
		})

		It("Should return an empty workspace/symbol result", func(ctx SpecContext) {
			Expect(MustSucceed(server.Symbols(ctx, &protocol.WorkspaceSymbolParams{
				Query: "test",
			}))).To(BeNil())
		})
	})

	Describe("DidClose", func() {
		It("Should drop the document and clear its diagnostics", func(ctx SpecContext) {
			OpenArcDocument(
				server,
				ctx,
				docURI,
				"func test() {\n\tx := undefined_var\n}",
			)
			Expect(client.Diagnostics()).ToNot(BeEmpty())
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			})).To(Succeed())
			Expect(client.Diagnostics()).To(BeEmpty())
		})

		It("Should tolerate closing an unopened document", func(ctx SpecContext) {
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///unknown.arc",
				},
			})).To(Succeed())
		})
	})

	Describe("Unopened documents", func() {
		It("Should ignore a change for an unopened document", func(ctx SpecContext) {
			Expect(server.DidChange(ctx, &protocol.DidChangeTextDocumentParams{
				TextDocument: protocol.VersionedTextDocumentIdentifier{
					URI:     "file:///unknown.arc",
					Version: 2,
				},
				ContentChanges: []protocol.TextDocumentContentChangeEvent{
					&protocol.TextDocumentContentChangeWholeDocument{Text: "x:=1"},
				},
			})).To(Succeed())
			Expect(server.Formatting(ctx, &protocol.DocumentFormattingParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///unknown.arc",
				},
			})).To(BeNil())
		})

		It("Should ignore a save for an unopened document", func(ctx SpecContext) {
			Expect(server.DidSave(ctx, &protocol.DidSaveTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{
					URI: "file:///unknown.arc",
				},
			})).To(Succeed())
		})
	})
})

var _ = Describe("Republish Races", func() {
	var (
		server    *lsp.Server
		docURI    uri.URI
		client    *MockClient
		observer  observe.Observer[struct{}]
		resolver  atomic.Pointer[StaticResolver]
		gated     atomic.Bool
		entered   chan struct{}
		release   func()
		myChannel = symbol.Symbol{
			Name: "my_channel",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
		}
	)

	BeforeEach(func() {
		gated.Store(false)
		resolver.Store(&StaticResolver{})
		entered = make(chan struct{})
		released := make(chan struct{})
		release = sync.OnceFunc(func() { close(released) })
		observer = observe.New[struct{}]()
		server, docURI, client = SetupTestServerWithClient(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				r := *resolver.Load()
				// The first analysis after the gate opens waits for release, then
				// returns the root of the state it read before the wait.
				if gated.CompareAndSwap(true, false) {
					close(entered)
					<-released
				}
				return NewRoot(r)
			},
			OnExternalChange: observer,
			DebounceDelay:    time.Millisecond,
		})
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		// Runs before the shutdown, so a failed spec does not leave an analysis
		// waiting.
		DeferCleanup(func() { release() })
	})

	startRepublish := func(ctx context.Context) {
		GinkgoHelper()
		gated.Store(true)
		observer.Notify(ctx, struct{}{})
		Eventually(entered).Should(BeClosed())
	}

	It(
		"Should not publish diagnostics of content that changed during a republish",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			startRepublish(ctx)
			baseline := client.PublishCount()
			ChangeDocument(server, ctx, docURI, "func test() {}", 2)
			Eventually(client.PublishCount).Should(BeNumerically(">", baseline))
			Expect(client.Diagnostics()).To(BeEmpty())
			release()
			Consistently(client.Diagnostics, 200*time.Millisecond).Should(BeEmpty())
		},
	)

	It(
		"Should not publish diagnostics of a document closed during a republish",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			startRepublish(ctx)
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			})).To(Succeed())
			Expect(client.Diagnostics()).To(BeEmpty())
			release()
			Consistently(client.Diagnostics, 200*time.Millisecond).Should(BeEmpty())
		},
	)

	It(
		"Should not publish diagnostics of an analysis that read old external state",
		func(ctx SpecContext) {
			OpenArcDocument(server, ctx, docURI, "func test() {\n\tx := my_channel\n}")
			Expect(client.Diagnostics()).To(HaveLen(1))
			gated.Store(true)
			ChangeDocument(
				server,
				ctx,
				docURI,
				"func test() {\n\ty := my_channel\n}",
				2,
			)
			Eventually(entered).Should(BeClosed())
			resolver.Store(new(resolver.Load().With(myChannel)))
			observer.Notify(ctx, struct{}{})
			Eventually(client.Diagnostics).Should(BeEmpty())
			release()
			Consistently(client.Diagnostics, 200*time.Millisecond).Should(BeEmpty())
		},
	)
})
