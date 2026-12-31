// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ChannelKey", func() {
	var (
		valve = symbol.Symbol{
			Name: "valve",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   100,
		}
		source = func(id int) symbol.Symbol {
			return symbol.Symbol{
				Name:     "cmd",
				Kind:     symbol.KindVariable,
				Type:     types.Chan(types.F64()),
				SourceID: &id,
			}
		}
		keyOf = func(
			ctx SpecContext,
			r symbol.Resolver,
			sym symbol.Symbol,
		) (uint32, bool, error) {
			GinkgoHelper()
			root := symbol.NewRoot(r, nil)
			return MustSucceed(root.Add(ctx, sym)).ChannelKey(ctx)
		}
	)

	DescribeTable("Should return the key of the channel that a symbol names",
		func(ctx SpecContext, sym symbol.Symbol, expected uint32, found bool) {
			key, ok := MustSucceed2(keyOf(ctx, StaticResolver{valve}, sym))
			Expect(ok).To(Equal(found))
			Expect(key).To(Equal(expected))
		},
		Entry("a channel", valve, uint32(100), true),
		Entry("an alias of a channel", source(100), uint32(100), true),
		Entry("an alias of a variable", source(0), uint32(0), false),
		Entry(
			"a variable with a value",
			symbol.Symbol{
				Name: "x",
				Kind: symbol.KindVariable,
				Type: types.I64(),
			},
			uint32(0),
			false,
		),
	)

	It("Should return the error of a lookup that fails", func(ctx SpecContext) {
		alias := source(100)
		alias.Name = ""
		_, ok, err := keyOf(ctx, failingResolver{}, alias)
		Expect(err).To(MatchError(context.Canceled))
		Expect(ok).To(BeFalse())
	})
})
