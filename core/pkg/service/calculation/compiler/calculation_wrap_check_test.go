// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.lsp.dev/protocol"
)

// wrapCheckResolver resolves one float64 channel, ox, with the key 7.
type wrapCheckResolver struct{}

func (wrapCheckResolver) Resolve(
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

func (r wrapCheckResolver) ResolveKey(
	ctx context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	if key != 7 {
		return nil, errors.Wrapf(query.ErrNotFound, "channel %d", key)
	}
	return r.Resolve(ctx, "ox")
}

func (wrapCheckResolver) Search(context.Context, string) ([]*symbol.Symbol, error) {
	return nil, nil
}

func wrapCheckRange(sl, sc, el, ec uint32) protocol.Range {
	return protocol.Range{
		Start: protocol.Position{Line: sl, Character: sc},
		End:   protocol.Position{Line: el, Character: ec},
	}
}

var _ = Describe("Check: the expression of a calculated channel", func() {
	analyze := func(ctx context.Context, expression string) (
		compiler.AnalysisResult,
		error,
	) {
		GinkgoHelper()
		return compiler.NewAnalyzer(resolver.ForEvery(wrapCheckResolver{}), nil).
			AnalyzeExpression(
				ctx,
				channel.Channel{Handle: "calc"},
				expression,
				false,
				nil,
			)
	}

	DescribeTable("Should analyze an expression whose last line ends in a comment",
		func(ctx SpecContext, expression string) {
			res := MustSucceed(analyze(ctx, expression))
			Expect(res.ChanDataType).To(Equal(telem.Float64T))
			Expect(res.Deps).To(ConsistOf(channel.Key(7)))
		},
		Entry("a line comment", "return ox * 2 // double"),
		Entry(
			"a line comment after a CRLF line end",
			"a := ox\r\nreturn a * 2 // double",
		),
		Entry("a line comment and a CRLF line end", "return ox * 2 // double\r\n"),
		Entry("a line comment open to the end", "return ox * 2 // é😀 /*"),
		Entry("a comment line after the value", "return ox * 2\n// double"),
	)

	DescribeTable("Should give each error its range in the expression",
		func(ctx SpecContext, expression, message string, want protocol.Range) {
			_, err := analyze(ctx, expression)
			diags, ok := errors.AsType[*diagnostics.Diagnostics](err)
			Expect(ok).To(BeTrue(), "%v", err)
			Expect(*diags).To(HaveLen(1))
			Expect((*diags)[0].Message).To(ContainSubstring(message))
			Expect((*diags)[0].Range).To(Equal(want))
		},
		Entry(
			"a block comment open on the last line",
			"ox * 2 /* open",
			"extraneous input '*'",
			wrapCheckRange(0, 8, 0, 9),
		),
		Entry(
			"a syntax error at the end",
			"ox *",
			"the expression ends after '*'",
			wrapCheckRange(0, 4, 0, 4),
		),
		Entry(
			"multi-byte characters before a syntax error on the last line",
			"a := ox\nb := \"é😀\" )",
			"extraneous input ')'",
			wrapCheckRange(1, 10, 1, 11),
		),
		Entry(
			"an unknown name on the first line",
			"return nope * 2",
			"nope",
			wrapCheckRange(0, 7, 0, 11),
		),
		Entry(
			"an unknown name on the last line",
			"a := ox\nreturn a * nope",
			"nope",
			wrapCheckRange(1, 11, 1, 15),
		),
		Entry(
			"spaces only",
			"   ",
			"returns no value",
			wrapCheckRange(0, 0, 0, 3),
		),
		Entry(
			"a comment only",
			"// only",
			"returns no value",
			wrapCheckRange(0, 0, 0, 7),
		),
		Entry(
			"no value, and multi-byte characters in a last comment",
			"a := ox // é😀",
			"returns no value",
			wrapCheckRange(0, 0, 0, 13),
		),
		Entry(
			"no value over two lines",
			"a := ox\n// é😀",
			"returns no value",
			wrapCheckRange(0, 0, 1, 5),
		),
	)
})
