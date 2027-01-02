// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	runtimetestutil "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Store", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(core.DB.OpenTx()) })

	It("Should store a new rule, and then change it", func(ctx SpecContext) {
		r := replication.Rule{
			Link: plant, Everything: true,
			Samples: replication.Samples{Variant: replication.AllSamples{}},
		}
		Expect(testutil.Store(ctx, core.Replication, tx, &r)).To(Succeed())
		Expect(r.Key).ToNot(Equal(uuid.Nil()))
		Expect(r.Policy).ToNot(Equal(uuid.Nil()))
		changed := r
		changed.Samples = replication.Samples{Variant: replication.ReducedSamples{
			Every: 10, Aggregation: telem.AggregationAverage,
		}}
		Expect(testutil.Store(ctx, core.Replication, tx, &changed)).To(Succeed())
		Expect(changed.Key).To(Equal(r.Key))
		var stored []replication.Rule
		Expect(core.Replication.NewRetrieve().Entries(&stored).Exec(ctx, tx)).
			To(Succeed())
		Expect(stored).To(Equal([]replication.Rule{changed}))
	})

	It("Should return the reason of a refused rule", func(ctx SpecContext) {
		r := replication.Rule{
			Link:    plant,
			Samples: replication.Samples{Variant: replication.AllSamples{}},
		}
		Expect(testutil.Store(ctx, core.Replication, tx, &r)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("must name something to copy")),
		))
	})
})

var _ = Describe("Pair", func() {
	// names returns the name of the link with key on c, and of the one on to.
	names := func(
		ctx context.Context,
		c, to runtimetestutil.Core,
		p runtimetestutil.Pair,
	) []string {
		GinkgoHelper()
		nameOf := func(c runtimetestutil.Core, key link.Key) string {
			GinkgoHelper()
			var l link.Link
			Expect(c.Link.NewRetrieve().
				Where(link.MatchKeys(key)).
				Entry(&l).
				Exec(ctx, c.DB)).To(Succeed())
			return l.Name
		}
		return []string{nameOf(c, p.Here), nameOf(to, p.There)}
	}

	It("Should link two Cores twice, by the name of each and by given names", func(
		ctx SpecContext,
	) {
		keeper := runtimetestutil.Serve(ctx, "Plant Core")
		sender := runtimetestutil.Serve(ctx, "Test bench")
		Expect(names(ctx, keeper, sender, keeper.Pair(ctx, sender))).
			To(Equal([]string{"Test bench", "Plant Core"}))
		second := keeper.PairAs(ctx, sender, "Second way out", "Second way in")
		Expect(names(ctx, keeper, sender, second)).
			To(Equal([]string{"Second way out", "Second way in"}))
	})
})
