// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CheckChannel", func() {
	check := func(ctx SpecContext, kind symbol.Kind, t types.Type) (
		bool,
		acontext.Context[parser.IExpressionContext],
	) {
		GinkgoHelper()
		aCtx := acontext.NewRoot(ctx, MustSucceed(parser.ParseExpression("frame")), nil)
		sym := &symbol.Symbol{Name: "frame", Kind: kind, Type: t}
		return atypes.CheckChannel(aCtx, sym), aCtx
	}

	It("Should report a channel that Arc has no type for", func(ctx SpecContext) {
		ok, aCtx := check(
			ctx,
			symbol.KindChannel,
			types.Chan(types.FromTelem(telem.BytesT)),
		)
		Expect(ok).To(BeFalse())
		Expect(*aCtx.Diagnostics).To(HaveLen(1))
		d := (*aCtx.Diagnostics)[0]
		Expect(d.Code).To(Equal(codes.UnsupportedChannel.Code))
		Expect(d.Message).To(Equal(
			"unsupported channel: Arc has no type for the data type of channel 'frame'",
		))
	})

	DescribeTable("Should accept a symbol that is not such a channel",
		func(ctx SpecContext, kind symbol.Kind, t types.Type) {
			ok, aCtx := check(ctx, kind, t)
			Expect(ok).To(BeTrue())
			Expect(aCtx.Diagnostics.Ok()).To(BeTrue(), aCtx.Diagnostics.String())
		},
		Entry("a numeric channel", symbol.KindChannel, types.Chan(types.F32())),
		Entry("a value of no type", symbol.KindVariable, types.Type{}),
	)
})
