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
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// A name stored before the Core refused a repeat can name a channel in two folders. A
// bare name then resolves to the channel with the highest key.
var _ = Describe("Check: a rename of one of two channels that share a name", func() {
	const docURI uri.URI = "file:///check.arc"
	var (
		server  *lsp.Server
		renamed []int
	)
	BeforeEach(func(ctx SpecContext) {
		renamed = nil
		channel := func(name string, key int) symbol.Symbol {
			return symbol.Symbol{
				Name:       name,
				Type:       types.Chan(types.F32()),
				Kind:       symbol.KindChannel,
				ID:         key,
				Renameable: true,
			}
		}
		server = MustSucceed(lsp.New(lsp.Config{
			NewRoot: func() *symbol.Symbol {
				return NewRoot(StaticResolver{
					channel("pt_01", 8),
					channel("stand.pt_01", 7),
					channel("plant.pt_01", 8),
				})
			},
			OnRename: func(_ context.Context, sym *symbol.Symbol, _, _ string) error {
				renamed = append(renamed, sym.ID)
				return nil
			},
		}))
		server.SetClient(&MockClient{})
		OpenArcDocument(server, ctx, docURI, `func test() {
    x f32 := pt_01 + 1.0
    y := stand.pt_01 * 2.0
    z := plant.pt_01 * 3.0
}`)
	})
	edit := func(line, start uint32) protocol.TextEdit {
		return protocol.TextEdit{
			Range: protocol.Range{
				Start: protocol.Position{Line: line, Character: start},
				End:   protocol.Position{Line: line, Character: start + 5},
			},
			NewText: "pt_02",
		}
	}

	DescribeTable(
		"Should edit only the references to the renamed channel",
		func(ctx SpecContext, at protocol.Position, key int, edits []protocol.TextEdit) {
			result := MustSucceed(server.Rename(ctx, &protocol.RenameParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: docURI},
				Position:     at,
				NewName:      "pt_02",
			}))
			Expect(result).ToNot(BeNil())
			Expect(result.Changes[docURI]).To(Equal(edits))
			Expect(renamed).To(Equal([]int{key}))
		},
		Entry(
			"from the path of the channel with the lower key",
			protocol.Position{Line: 2, Character: 16},
			7,
			[]protocol.TextEdit{edit(2, 15)},
		),
		Entry(
			"from the bare name, which names the channel with the highest key",
			protocol.Position{Line: 1, Character: 14},
			8,
			[]protocol.TextEdit{edit(1, 13), edit(3, 15)},
		),
	)
})
