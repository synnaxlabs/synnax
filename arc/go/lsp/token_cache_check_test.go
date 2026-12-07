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
	"fmt"
	"runtime"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

var _ = Describe("Check: the tokens of a request by position", func() {
	const (
		before = "func f() {\n    y := stand.a\n}\n"
		after  = "func f() {\n    y := plant.bb\n}\n"
		// functions is the size of the programs whose lex the allocation checks see. A
		// lex of 20 functions takes several times the allocations of a hover.
		functions = 20
		// lastRead is the line of the read in the last function of reads.
		lastRead = 3*(functions-1) + 1
		// analysis bounds an analysis on a CI runner under race and cover.
		analysis = 10 * time.Second
	)
	open := func(
		ctx SpecContext,
		delay time.Duration,
		content string,
	) (*lsp.Server, uri.URI, *MockClient) {
		GinkgoHelper()
		server, docURI, client := SetupTestServerWithClient(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return NewRoot(nil,
					symbol.Symbol{
						Name: "stand.a", Type: types.Chan(types.F64()),
						Kind: symbol.KindChannel, ID: 7,
					},
					symbol.Symbol{
						Name: "plant.bb", Type: types.Chan(types.F64()),
						Kind: symbol.KindChannel, ID: 8,
					},
				)
			},
			DebounceDelay:    delay,
			MaxDebounceDelay: delay,
		})
		// An analysis spec waits on a semantic tokens refresh, and the server sends one
		// only to a client that declares it takes one.
		MustSucceed(server.Initialize(ctx, &protocol.InitializeParams{
			Capabilities: protocol.ClientCapabilities{
				Workspace: &protocol.WorkspaceClientCapabilities{
					SemanticTokens: &protocol.SemanticTokensWorkspaceClientCapabilities{
						RefreshSupport: new(true),
					},
				},
			},
		}))
		OpenArcDocument(server, ctx, docURI, content)
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			})).To(Succeed())
		})
		return server, docURI, client
	}
	// pathHover returns the hover at the dotted name of before and after.
	pathHover := func(ctx SpecContext, server *lsp.Server, docURI uri.URI) string {
		GinkgoHelper()
		return HoverContents(Hover(server, ctx, docURI, 1, 11))
	}
	// hoverAllocs returns the allocations of the first and the second hover at line.
	hoverAllocs := func(
		ctx SpecContext,
		server *lsp.Server,
		docURI uri.URI,
		line uint32,
	) (uint64, uint64) {
		GinkgoHelper()
		measure := func() uint64 {
			GinkgoHelper()
			var start, end runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&start)
			Hover(server, ctx, docURI, line, 12)
			runtime.ReadMemStats(&end)
			return end.Mallocs - start.Mallocs
		}
		first := measure()
		return first, measure()
	}
	// reads returns a program of n functions that each read a channel by path.
	reads := func(n int, path string) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "func f%d() {\n    y := %s\n}\n", i, path)
		}
		return b.String()
	}

	It("Should hover the edited content before its analysis", func(ctx SpecContext) {
		server, docURI, _ := open(ctx, time.Hour, before)
		Expect(pathHover(ctx, server, docURI)).To(ContainSubstring("stand.a"))
		ChangeDocument(server, ctx, docURI, after, 2)
		Expect(pathHover(ctx, server, docURI)).To(SatisfyAll(
			ContainSubstring("plant.bb"),
			Not(ContainSubstring("stand.a")),
		))
	})

	It("Should hover the last edit while the analyses of older edits run", func(
		ctx SpecContext,
	) {
		server, docURI, _ := open(ctx, time.Millisecond, before)
		ChangeDocument(server, ctx, docURI, after, 2)
		ChangeDocument(server, ctx, docURI, before, 3)
		ChangeDocument(server, ctx, docURI, after, 4)
		Consistently(func() string {
			return pathHover(ctx, server, docURI)
		}, 300*time.Millisecond, time.Millisecond).Should(SatisfyAll(
			ContainSubstring("plant.bb"),
			Not(ContainSubstring("stand.a")),
		))
	})

	It("Should hover nothing after a close, and the new content after a reopen",
		func(ctx SpecContext) {
			server, docURI, _ := open(ctx, time.Hour, before)
			Expect(pathHover(ctx, server, docURI)).To(ContainSubstring("stand.a"))
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			})).To(Succeed())
			Expect(pathHover(ctx, server, docURI)).To(BeEmpty())
			OpenArcDocument(server, ctx, docURI, after)
			Expect(pathHover(ctx, server, docURI)).To(SatisfyAll(
				ContainSubstring("plant.bb"),
				Not(ContainSubstring("stand.a")),
			))
		})

	It("Should hover an opened document without lexing it again", func(
		ctx SpecContext,
	) {
		server, docURI, _ := open(ctx, time.Hour, reads(functions, "stand.a"))
		first, second := hoverAllocs(ctx, server, docURI, lastRead)
		Expect(first).To(BeNumerically("<=", 2*second))
	})

	It("Should hover an analyzed edit without lexing it again", func(
		ctx SpecContext,
	) {
		server, docURI, client := open(
			ctx,
			time.Millisecond,
			reads(functions, "stand.a"),
		)
		published, refreshed := client.PublishCount(), client.SemanticRefreshCount()
		ChangeDocument(server, ctx, docURI, reads(functions, "plant.bb"), 2)
		Eventually(client.PublishCount).
			WithTimeout(analysis).
			Should(BeNumerically(">", published))
		Eventually(client.SemanticRefreshCount).
			WithTimeout(analysis).
			Should(BeNumerically(">", refreshed))
		first, second := hoverAllocs(ctx, server, docURI, lastRead)
		Expect(first).To(BeNumerically("<=", 2*second))
	})
})
