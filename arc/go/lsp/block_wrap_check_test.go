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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// blockCheckResolver resolves one float64 channel, ox, with the key 7.
type blockCheckResolver struct{}

func (blockCheckResolver) Resolve(
	_ context.Context,
	name string,
) (*symbol.Symbol, error) {
	if name != "ox" {
		return nil, errors.Wrapf(query.ErrNotFound, "channel %q", name)
	}
	return &symbol.Symbol{
		Name: "ox",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.F64()),
		ID:   7,
	}, nil
}

func (r blockCheckResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	if key != 7 {
		return nil, errors.Wrapf(query.ErrNotFound, "channel %d", key)
	}
	return r.Resolve(ctx, "ox")
}

func (blockCheckResolver) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, nil
}

// blockCheckClient keeps each set of diagnostics that the server publishes.
type blockCheckClient struct {
	protocol.Client
	mu        sync.Mutex
	published [][]protocol.Diagnostic
}

func (c *blockCheckClient) PublishDiagnostics(
	_ context.Context,
	params *protocol.PublishDiagnosticsParams,
) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published = append(c.published, params.Diagnostics)
	return nil
}

func blockCheckRange(sl, sc, el, ec uint32) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: sl, Character: sc},
		End:   protocol.Position{Line: el, Character: ec},
	}
}

var _ = Describe("Check: the diagnostics of a block document", func() {
	// open opens text as a block document and returns the ranges of the errors that
	// the server publishes for it.
	open := func(ctx context.Context, text string) []protocol.Range {
		GinkgoHelper()
		server := MustSucceed(lsp.New(lsp.Config{NewRoot: func() *symbol.Symbol {
			return symbol.NewRoot(blockCheckResolver{}, nil)
		}}))
		client := &blockCheckClient{}
		server.SetClient(client)
		doc := protocol.TextDocumentItem{URI: "arc://block/check", Text: text}
		Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
			TextDocument: doc,
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.DidClose(ctx, &protocol.DidCloseTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: doc.URI},
			})).To(Succeed())
		})
		client.mu.Lock()
		defer client.mu.Unlock()
		Expect(client.published).To(HaveLen(1))
		ranges := make([]protocol.Range, 0, len(client.published[0]))
		for _, d := range client.published[0] {
			if d.Severity == protocol.DiagnosticSeverityError {
				ranges = append(ranges, d.Range)
			}
		}
		return ranges
	}

	DescribeTable("Should publish no error for a last line that ends in a comment",
		func(ctx SpecContext, text string) {
			Expect(open(ctx, text)).To(BeEmpty())
		},
		Entry("a line comment", "return ox * 2 // double"),
		Entry("a line comment and a CRLF line end", "return ox * 2 // double\r\n"),
		Entry("a line comment after a CRLF line end", "a := ox\r\nreturn a // c"),
	)

	DescribeTable("Should publish each error at its range in the document",
		func(ctx SpecContext, text string, want protocol.Range) {
			Expect(open(ctx, text)).To(ConsistOf(want))
		},
		Entry(
			"a block comment open on the last line",
			"a := ox\nreturn a /* open",
			blockCheckRange(1, 10, 1, 11),
		),
		Entry("a syntax error on the brace line", "return ox *",
			blockCheckRange(0, 11, 0, 11)),
		Entry(
			"multi-byte characters before a syntax error on the last line",
			"a := ox\nb := \"é😀\" )",
			blockCheckRange(1, 10, 1, 11),
		),
		Entry("an unknown name on the first line", "return nope * 2",
			blockCheckRange(0, 7, 0, 11)),
		Entry("an unknown name on the last line", "a := ox\nreturn a * nope",
			blockCheckRange(1, 11, 1, 15)),
	)
})
