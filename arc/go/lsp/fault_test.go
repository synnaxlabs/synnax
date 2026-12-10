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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

var _ = Describe("Analysis fault guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	// hover opens a document, makes analysis panic with value, and hovers on it.
	hover := func(ctx context.Context, os string, value any) error {
		GinkgoHelper()
		var panicking atomic.Bool
		server, docURI := SetupTestServer(lsp.Config{
			FaultGuard: exits.Guard(os),
			NewRoot: func() *symbol.Symbol {
				if panicking.Load() {
					panic(value)
				}
				return NewRoot(StaticResolver{})
			},
		})
		DeferCleanup(func(ctx SpecContext) {
			Expect(server.Shutdown(ctx)).To(Succeed())
		})
		OpenArcDocument(server, ctx, docURI, "func test( {\n\tmy_value\n}")
		panicking.Store(true)
		result, err := server.Hover(ctx, &protocol.HoverParams{
			TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
			Position:     protocol.Position{Line: 1, Character: 3},
		})
		Expect(result).To(BeNil())
		return err
	}

	It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
		Expect(
			hover(ctx, "windows", HardwareFault),
		).To(MatchError(lsp.ErrAnalysisPanic))
		Expect(exits.Codes()).To(ContainElement(2))
	})

	It("Should still recover a hardware fault on other OSes", func(ctx SpecContext) {
		Expect(hover(ctx, "linux", HardwareFault)).To(MatchError(lsp.ErrAnalysisPanic))
		Expect(exits.Codes()).To(BeEmpty())
	})

	DescribeTable("Should still recover a software panic",
		func(ctx SpecContext, os string) {
			Expect(hover(ctx, os, "analyzer failure")).
				To(MatchError(lsp.ErrAnalysisPanic))
			Expect(exits.Codes()).To(BeEmpty())
		},
		Entry("on Windows", "windows"),
		Entry("on Linux", "linux"),
	)
})
