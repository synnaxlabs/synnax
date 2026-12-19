// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Primary input status checks", func() {
	// createIndexed creates a channel named name with an index of its own, and returns
	// it.
	createIndexed := func(ctx context.Context, name string) channel.Channel {
		GinkgoHelper()
		index := channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		ch := channel.Channel{Name: name, DataType: telem.Int64T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			if err := w.Create(ctx, &index); err != nil {
				return err
			}
			ch.LocalIndex = index.LocalKey
			return w.Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	It("Should clear the primary input status when a later save changes the "+
		"expression", func(ctx SpecContext) {
		openGraph(ctx)
		createIndexed(ctx, "chk_pc_clear_a")
		createIndexed(ctx, "chk_pc_clear_b")
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "chk_pc_clear_out",
			Expression: "return chk_pc_clear_a + chk_pc_clear_b",
		}))
		setExpression(ctx, out.Key(), "return chk_pc_clear_b * 2")
		Eventually(func(g Gomega) {
			s, ok := fetchStatus(ctx, out.Key())
			g.Expect(ok).To(BeTrue())
			g.Expect(s.Message).To(Equal("Primary input changed"))
		}).Should(Succeed())
		setExpression(ctx, out.Key(), "return chk_pc_clear_b * 3")
		// The Graph reconciles changes in commit order, so the error status of a
		// calculation broken after the save comes after the reconcile of the save.
		expectStatus(
			ctx,
			createBrokenCalc(ctx, "chk_pc_clear_settle", "chk_pc_clear_dep").Key(),
		)
		_, ok := fetchStatus(ctx, out.Key())
		Expect(ok).To(BeFalse())
	})

	It("Should make a named primary automatic and announce it when the expression "+
		"stops reading it", func(ctx SpecContext) {
		openGraph(ctx)
		a := createIndexed(ctx, "chk_pc_named_a")
		createIndexed(ctx, "chk_pc_named_b")
		out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       "chk_pc_named_out",
			Expression: "return chk_pc_named_a + chk_pc_named_b",
			Primary:    new(a.Key()),
		}))
		Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).PrimaryNamed).
			To(BeTrue())
		setExpression(ctx, out.Key(), "return chk_pc_named_b * 2")
		Eventually(func(g Gomega) {
			s, ok := fetchStatus(ctx, out.Key())
			g.Expect(ok).To(BeTrue())
			g.Expect(s.Message).To(Equal("Primary input changed"))
		}).Should(Succeed())
		Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).PrimaryNamed).
			To(BeFalse())
	})
})
