// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// hintClient keeps the diagnostics that a language server publishes, as JSON.
type hintClient struct {
	protocol.Client
	mu        sync.Mutex
	published []string
}

func (c *hintClient) PublishDiagnostics(
	_ context.Context,
	params *protocol.PublishDiagnosticsParams,
) error {
	b, err := json.Marshal(params.Diagnostics)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.published = append(c.published, string(b))
	return nil
}

func (c *hintClient) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.published, "\n")
}

var _ = Describe("Check: the stored compile hint of a misspelled channel name", func() {
	// misspelled creates a channel and returns its name and that name without its last
	// letter.
	misspelled := func(ctx SpecContext) (string, string) {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     "hidden_hint_" + strings.ToLower(rand.Text()),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Name, ch.Name[:len(ch.Name)-1]
	}

	It("Should name no channel that the text does not write in the compile error of "+
		"an automation that misspells it", func(ctx SpecContext) {
		name, typo := misspelled(ctx)
		a := newArc(arc.TypeAutomation, arc.Base{
			Name: "hidden_hint_a",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "func g() f64 { return " + typo + " }"},
			}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		key := a.Base().Key
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		Expect(svc.CompileProgram(ctx, key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring("undefined symbol: "+typo),
			Not(ContainSubstring(name)),
		)))
	})

	It("Should name the channel in the editor hint of a block that misspells it",
		func(ctx SpecContext) {
			name, typo := misspelled(ctx)
			server := MustSucceed(svc.NewLSP(arc.LSPConfig{
				Allowed: func(context.Context) (func(resource.ID) bool, error) {
					return func(resource.ID) bool { return true }, nil
				},
				Rename: func(context.Context, channel.Key, string) error { return nil },
			}))
			DeferCleanup(func(ctx SpecContext) {
				Expect(server.Shutdown(ctx)).To(Succeed())
			})
			client := &hintClient{}
			server.SetClient(client)
			Expect(server.DidOpen(ctx, &protocol.DidOpenTextDocumentParams{
				TextDocument: protocol.TextDocumentItem{
					URI:  uri.URI("arc://block/hidden_hint"),
					Text: "return " + typo + " * 2",
				},
			})).To(Succeed())
			Eventually(client.text).
				Should(ContainSubstring("did you mean: " + name + "?"))
		},
	)
})
