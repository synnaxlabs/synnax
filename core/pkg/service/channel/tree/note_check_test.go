// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: delete notes", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
	})

	DescribeTable("Should give one entry to a calculation that the delete restricts "+
		"and whose bare name it notes",
		func(ctx SpecContext, shown bool) {
			f := group.Group{
				Name:  "rig " + UniqueChannelName(),
				Scope: resource.TypeChannel,
			}
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			x := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			calc := channel.Channel{Name: UniqueChannelName()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Group.NewWriter(tx).Create(ctx, &f); err != nil {
					return err
				}
				w := layer.Channel.NewWriter(tx)
				idx.Group, x.Group = &f.Key, &f.Key
				if err := w.Create(ctx, &idx); err != nil {
					return err
				}
				x.LocalIndex = idx.LocalKey
				if err := w.Create(ctx, &x); err != nil {
					return err
				}
				calc.Expression = "return " + x.Name
				return w.Create(ctx, &calc)
			})).To(Succeed())
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(calc.Key())).
				Entry(&calc).
				Exec(ctx, db)).To(Succeed())
			Expect(calc.LocalIndex).ToNot(BeZero())
			id := channel.ResourceID(calc.Key())
			opts := impact.PlanOptions{}
			if !shown {
				opts.Visible = func(r resource.ID) bool { return r != id }
			}
			// The delete of the calculation's index restricts the calculation, and the
			// delete of x notes its bare name.
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{
					channel.ResourceID(x.Key()),
					channel.ResourceID(calc.Index()),
				},
				opts,
			))
			of := lo.Filter(planned.Entries, func(e impact.Entry, _ int) bool {
				return e.Record == id
			})
			if shown {
				Expect(of).To(HaveLen(1))
				Expect(of[0].Effect).To(Equal(impact.EffectRestrict))
				return
			}
			Expect(of).To(BeEmpty())
			Expect(planned.Hidden.Restrict).To(BeEquivalentTo(1))
			Expect(planned.Hidden.Keep).To(BeZero())
		},
		Entry("seen by the caller", true),
		Entry("hidden from the caller", false),
	)
})
