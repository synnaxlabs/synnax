// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete checks", func() {
	apply := func(
		ctx SpecContext,
		layer *service.Layer,
		tx gorp.Tx,
		keys ...channel.Key,
	) (impact.Plan, error) {
		records := channel.ResourceIDsFromKeys(keys)
		return layer.Impact.Apply(ctx, tx, records, impact.ApplyOptions{})
	}
	// emptyPlanOf returns the plan of the delete of the channels with keys that has no
	// entries.
	emptyPlanOf := func(keys ...channel.Key) impact.Plan {
		return impact.Plan{Records: channel.ResourceIDsFromKeys(keys)}
	}

	It("Should keep the input of a deleted calculation, the time channel that v0.62 "+
		"stored for the input, and the tare of a task on that channel",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			db := node.DB
			layer := MustOpenContext(svclayer.Open(ctx, node))
			oldTime := channel.Channel{
				Handle:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			input := channel.Channel{
				Handle:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := layer.Channel.NewWriter(tx)
				if err := w.Create(ctx, &oldTime); err != nil {
					return err
				}
				return w.Create(ctx, &input)
			})).To(Succeed())
			calc := MustSucceed(calctestutil.Creator{
				DB:          db,
				Channel:     layer.Channel,
				Calculation: layer.Calculation,
			}.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + input.Handle + " * 2",
			}))
			tared := createTaredTask(ctx, layer, db, oldTime.Key())
			held := taredChannelsOf(ctx, layer, db, tared.Key)
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = apply(ctx, layer, tx, calc.Key())
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(emptyPlanOf(calc.Key())))
			kept := set.New(input.Key(), oldTime.Key())
			for _, key := range []channel.Key{calc.Key(), input.Key(), oldTime.Key()} {
				Expect(MustSucceed(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(key)).
					Exists(ctx, db))).To(Equal(kept.Contains(key)))
			}
			Expect(held).To(ContainElement(oldTime.Key()))
			Expect(taredChannelsOf(ctx, layer, db, tared.Key)).To(Equal(held))
			// The delete of the time channel would take the tare off the task.
			Expect(MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				channel.ResourceIDsFromKeys([]channel.Key{oldTime.Key()}),
				impact.PlanOptions{},
			)).Entries).To(ConsistOf(SatisfyAll(
				HaveField("Record", task.ResourceID(tared.Key)),
				HaveField("Effect", impact.EffectDetach),
			)))
		},
	)
})
