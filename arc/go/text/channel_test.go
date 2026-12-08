// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel", func() {
	resolver := []symbol.Symbol{
		{
			Name: "frame",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   951,
		},
		{
			Name: "frame_out",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.FromTelem(telem.BytesT)),
			ID:   952,
		},
		{
			Name: "level",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   953,
		},
	}
	analyze := func(ctx SpecContext, source string) (ir.IR, *xdiagnostics.Diagnostics) {
		GinkgoHelper()
		return text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: source})),
			NewRoot(nil, resolver...),
		)
	}

	DescribeTable("Should name a channel that Arc has no type for when code reads it",
		func(ctx SpecContext, source, name string) {
			_, diagnostics := analyze(ctx, source)
			Expect(*diagnostics).To(HaveLen(1), diagnostics.String())
			Expect((*diagnostics)[0].Code).To(Equal(codes.UnreadableChannel.Code))
			Expect((*diagnostics)[0].Message).To(ContainSubstring("'" + name + "'"))
		},
		Entry("a flow to a channel of the same type", "frame -> frame_out", "frame"),
		Entry("a flow to a numeric channel", "frame -> level", "frame"),
		Entry("a flow from an expression", "frame + 1 -> level", "frame"),
		Entry("a flow through an alias", "f := frame\nf -> frame_out", "f"),
		Entry("a flow in a stage", inStage("frame -> frame_out"), "frame"),
	)

	It("Should accept a flow that writes a channel that Arc has no type for",
		func(ctx SpecContext) {
			_, diagnostics := analyze(ctx, "level -> frame_out")
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		})
})
