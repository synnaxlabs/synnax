// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	dnode "github.com/synnaxlabs/synnax/pkg/distribution/node"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Check: the order in which an upgrade picks primaries", func() {
	var (
		node     disttestutil.Node
		channels *channel.Service
		svc      *calculation.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node, channels, svc = openService(ctx)
	})
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	// record is a stored calculation, by the names of its channels. Its primary is
	// empty for none.
	type record struct {
		output     string
		expression string
		primary    string
	}
	const (
		low  = "00000000-0000-4000-8000-000000000001"
		mid  = "77777777-7777-4777-8777-777777777777"
		high = "ffffffff-ffff-4fff-bfff-fffffffffffe"
	)
	// The upgrade reads the calculations in the order of their keys.
	orders := [][]string{
		{low, mid, high},
		{low, high, mid},
		{mid, low, high},
		{mid, high, low},
		{high, low, mid},
		{high, mid, low},
	}

	DescribeTable("Should pick the same primaries in each order of the keys, and "+
		"change nothing a second time", func(
		ctx SpecContext,
		records []record,
		want map[string]string,
	) {
		keys := make(map[string]channel.Key)
		for _, name := range []string{"a", "b"} {
			index := create(ctx, channel.Channel{
				Name:     name + "_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
			keys[name] = create(ctx, channel.Channel{
				Name:       name,
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}).Key()
		}
		// The live channel has a clock that nothing stores.
		index := create(ctx, channel.Channel{
			Name:        "live_time",
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: dnode.KeyFree,
		})
		keys["live"] = create(ctx, channel.Channel{
			Name:        "live",
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: dnode.KeyFree,
			LocalIndex:  index.LocalKey,
		}).Key()
		for _, r := range records {
			keys[r.output] = create(ctx, channel.Channel{
				Name:     r.output,
				DataType: telem.Float32T,
				Virtual:  true,
			}).Key()
		}
		names := make(map[channel.Key]string, len(keys))
		for name, key := range keys {
			names[key] = name
		}
		migrate := func() {
			GinkgoHelper()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.PrimaryMigration().Run(ctx, tx, alamos.Instrumentation{})
			})).To(Succeed())
		}
		picked := func() map[string]string {
			GinkgoHelper()
			var calcs []calculation.Calculation
			Expect(gorp.BindValues(
				gorp.NewRetrieve[calculation.Key, *calculation.Calculation](),
				&calcs,
			).Exec(ctx, node.DB)).To(Succeed())
			got := make(map[string]string, len(calcs))
			for _, c := range calcs {
				got[names[c.Output]] = ""
				if c.Primary != nil {
					got[names[c.Output]] = names[*c.Primary]
				}
			}
			return got
		}
		for _, order := range orders {
			By("Storing the calculations")
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := gorp.WrapWriter[calculation.Key, *calculation.Calculation](tx)
				for _, k := range []string{low, mid, high} {
					if err := w.Delete(ctx, uuid.MustParse(k)); err != nil {
						return err
					}
				}
				for i, r := range records {
					c := calculation.Calculation{
						Key:        uuid.MustParse(order[i]),
						Output:     keys[r.output],
						Expression: r.expression,
					}
					if r.primary != "" {
						c.Primary = new(keys[r.primary])
					}
					if err := w.Set(ctx, &c); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			migrate()
			Expect(picked()).To(Equal(want), "with the keys %v", order)
			migrate()
			Expect(picked()).To(Equal(want), "a second time with the keys %v", order)
		}
	},
		Entry(
			"of three levels with no primary",
			[]record{
				{output: "inner", expression: "return a + b"},
				{output: "middle", expression: "return inner + live"},
				{output: "outer", expression: "return middle + live"},
			},
			map[string]string{"inner": "a", "middle": "inner", "outer": "middle"},
		),
		Entry(
			"of two that read the same inner one",
			[]record{
				{output: "inner", expression: "return a + b"},
				{output: "left", expression: "return inner + live"},
				{output: "right", expression: "return inner * live"},
			},
			map[string]string{"inner": "a", "left": "inner", "right": "inner"},
		),
		Entry(
			"of three levels where an earlier build picked only the middle one",
			[]record{
				{output: "inner", expression: "return a + b"},
				{output: "middle", expression: "return inner * 2", primary: "inner"},
				{output: "outer", expression: "return middle + live"},
			},
			map[string]string{"inner": "a", "middle": "inner", "outer": "middle"},
		),
		Entry(
			"of a chain whose inner one does not analyze",
			[]record{
				{output: "inner", expression: "return a + missing"},
				{output: "middle", expression: "return inner + live"},
				{output: "outer", expression: "return middle + b"},
			},
			map[string]string{"inner": "", "middle": "live", "outer": "b"},
		),
		Entry(
			"of two that read each other",
			[]record{
				{output: "inner", expression: "return middle + a"},
				{output: "middle", expression: "return inner + b"},
				{output: "outer", expression: "return middle + live"},
			},
			map[string]string{"inner": "a", "middle": "b", "outer": "middle"},
		),
		Entry(
			"of one that holds a primary its text does not read",
			[]record{
				{output: "inner", expression: "return a + b", primary: "live"},
				{output: "middle", expression: "return inner + live", primary: "b"},
				{output: "outer", expression: "return middle + live"},
			},
			map[string]string{"inner": "a", "middle": "inner", "outer": "middle"},
		),
	)
})
