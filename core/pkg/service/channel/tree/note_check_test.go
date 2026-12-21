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
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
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
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	It("Should give no entry to a calculation whose text names a deleted channel, and "+
		"restrict its output with no note", func(ctx SpecContext) {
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
		calc := calculation.Calculation{}
		var created []channel.Channel
		// x starts at the top, so the bare name of the calculation reads it.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if err = layer.Group.NewWriter(tx).Create(ctx, &f); err != nil {
				return err
			}
			w := layer.Channel.NewWriter(tx)
			if err = w.Create(ctx, &idx); err != nil {
				return err
			}
			x.LocalIndex = idx.LocalKey
			if err = w.Create(ctx, &x); err != nil {
				return err
			}
			calc.Expression = "return " + x.Name
			created, err = layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Name: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		// The move writes the path of x, in quotes, in the text of the calculation.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Tree.ApplyMove(
				ctx,
				tx,
				[]channel.Key{x.Key()},
				&f.Key,
				nil,
				impact.ApplyOptions{},
			)
			return err
		})).To(Succeed())
		Expect(created).To(HaveLen(2))
		output, index := created[0], created[1]
		// The delete of the output's index restricts the output. The path that names x
		// fails at the next compile, so the delete of x gives the calculation no entry.
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(x.Key()),
				channel.ResourceID(index.Key()),
			},
			impact.PlanOptions{},
		))
		of := func(id resource.ID) []impact.Entry {
			return lo.Filter(planned.Entries, func(e impact.Entry, _ int) bool {
				return e.Record == id
			})
		}
		Expect(of(calculation.ResourceID(calc.Key))).To(BeEmpty())
		restricted := of(channel.ResourceID(output.Key()))
		Expect(restricted).To(HaveLen(1))
		Expect(restricted[0].Effect).To(Equal(impact.EffectRestrict))
		Expect(restricted[0].Notes).To(BeEmpty())
	})
})
