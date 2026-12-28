// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"bytes"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// scanFailDB counts the scans of the calculation table, and fails the scan whose number
// is failAt. The first scan is number 1.
type scanFailDB struct {
	kv.DB
	scans, failAt atomic.Int64
}

func (d *scanFailDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if bytes.Contains(opts.LowerBound, []byte("Calculation")) &&
		d.scans.Add(1) == d.failAt.Load() {
		return nil, errRead
	}
	return d.DB.OpenIterator(opts)
}

var _ = Describe("Text holders", func() {
	Describe("Of an open layer", func() {
		var (
			n testutil.Node
			l *service.Layer
		)
		BeforeEach(func(ctx SpecContext) {
			n = testutil.NewNode(ctx)
			l = MustOpenContext(layer.Open(ctx, n))
		})

		It("Should edit the text of an Arc and of a calculation on a rename of the "+
			"channel that both read", func(ctx SpecContext) {
			in := channel.Channel{
				Name:     "th_in",
				Virtual:  true,
				DataType: telem.Float64T,
			}
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: "th_arc",
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: "func a() f64 {\n    return th_in\n}",
				}}},
			}}}
			calc := calculation.Calculation{Expression: "return th_in * 2"}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.Channel.NewWriter(tx).Create(ctx, &in); err != nil {
					return err
				}
				if err := l.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				_, err := l.Calculation.NewWriter(tx).CreateOutput(
					ctx,
					&calc,
					channel.Channel{Name: "th_out"},
				)
				return err
			})).To(Succeed())
			rename := l.Tree.Rename(in.Key(), "th_renamed")
			pass := MustSucceed(l.Tree.Prepare(ctx, rename))
			plan := MustSucceed(
				l.Tree.Plan(ctx, n.DB, rename, pass, impact.PlanOptions{}),
			)
			Expect(plan.Entries).To(ConsistOf(
				impact.Entry{Record: a.ResourceID(), Effect: impact.EffectUpdateText},
				impact.Entry{
					Record: calculation.ResourceID(calc.Key),
					Effect: impact.EffectUpdateText,
				},
			))
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := l.Tree.Apply(
					ctx, tx, rename, pass, impact.ApplyOptions{Token: plan.Token},
				)
				return err
			})).To(Succeed())
			arcText, ok := MustSucceed2(l.Arc.ReadText(ctx, n.DB, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(arcText.Source).To(Equal("func a() f64 {\n    return th_renamed\n}"))
			expression, ok := MustSucceed2(l.Calculation.ReadText(ctx, n.DB, calc.Key))
			Expect(ok).To(BeTrue())
			Expect(expression.Source).To(Equal("return th_renamed * 2"))
		})

		DescribeTable("Should refuse a holder whose key is not a UUID", func(
			ctx SpecContext,
			holder resource.Type,
		) {
			g := group.Group{Name: "th_folder", Scope: resource.TypeChannel}
			ch := channel.Channel{
				Name:     "th_in",
				Virtual:  true,
				DataType: telem.Float64T,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.Group.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				ch.Group = &g.Key
				return l.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(l.Tree.DeleteEntries(
				ctx,
				n.DB,
				[]resource.ID{channel.ResourceID(ch.Key())},
				gorp.DeleteEffects{Weak: []gorp.DeleteEffect{{
					Dependent: gorp.Dependent{
						Holder: gorp.Target{Table: string(holder), Key: "cat"},
					},
				}}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`invalid %s key "cat"`, holder)),
			))
		},
			Entry("an Arc", resource.TypeArc),
			Entry("a calculation", resource.TypeCalculation),
		)
	})

	It("Should fail the open of the layer when it cannot read the text of the "+
		"calculations", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		store := &scanFailDB{DB: n.DB.DB}
		dist := &distribution.Layer{
			DB:       gorp.Wrap(store, gorp.WithCodec(n.DB.Codec)),
			Identity: n.Identity,
			Host:     n.Host,
			Channel:  n.Channel,
			Framer:   n.Framer,
			Control:  n.Control,
		}
		StartRun(dist.DB.Run)
		// The first open also migrates the store, so the second one gives the count of
		// the scans of an open. The last of them reads the text.
		for range 2 {
			store.scans.Store(0)
			l := MustSucceed(
				layer.Open(ctx, n, service.LayerConfig{Distribution: dist}),
			)
			Expect(l.Close(ctx)).To(Succeed())
		}
		store.failAt.Store(store.scans.Swap(0))
		Expect(layer.Open(ctx, n, service.LayerConfig{Distribution: dist})).
			Error().To(MatchError(errRead))
	})
})
