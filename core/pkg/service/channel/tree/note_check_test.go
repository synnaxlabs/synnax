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

	It("Should give one entry to a calculation whose bare name a delete notes, apart "+
		"from the entry of another channel", func(ctx SpecContext) {
		f := group.Group{
			Name:  `rig "` + UniqueChannelName() + `"`,
			Scope: resource.TypeChannel,
		}
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		x := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		// y is on the index of x, and the calculation does not read it.
		y := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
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
			x.LocalIndex, y.LocalIndex = idx.LocalKey, idx.LocalKey
			if err = w.Create(ctx, &x); err != nil {
				return err
			}
			if err = w.Create(ctx, &y); err != nil {
				return err
			}
			calc.Expression = "if rf\"{" + x.Name + "}\" == \"0\" {\n" +
				"    return 1.0\n}\nreturn 2.0"
			created, err = layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Name: UniqueChannelName()},
			)
			return err
		})).To(Succeed())
		// A raw format string cannot hold the path of f, so the move keeps the bare
		// name, which reads x through the reads of the calculation.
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
		Expect(created).To(HaveLen(1))
		// The delete of the index restricts y, and the delete of x notes the bare name
		// of the calculation.
		planned := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			[]resource.ID{
				channel.ResourceID(x.Key()),
				channel.ResourceID(idx.Key()),
			},
			impact.PlanOptions{},
		))
		of := func(id resource.ID) []impact.Entry {
			return lo.Filter(planned.Entries, func(e impact.Entry, _ int) bool {
				return e.Record == id
			})
		}
		noted := of(calculation.ResourceID(calc.Key))
		Expect(noted).To(HaveLen(1))
		Expect(noted[0].Notes).To(Equal([]impact.Note{impact.NoteBareRebind}))
		restricted := of(channel.ResourceID(y.Key()))
		Expect(restricted).To(HaveLen(1))
		Expect(restricted[0].Effect).To(Equal(impact.EffectRestrict))
		Expect(restricted[0].Notes).To(BeEmpty())
		Expect(of(channel.ResourceID(created[0].Key()))).To(BeEmpty())
	})
})
