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
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

var (
	db         *gorp.DB
	channelSvc *channel.Service
	creator    calctestutil.Creator
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groupSvc := channeltestutil.OpenGroups(ctx, node.DB)
	channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	creator = calctestutil.Creator{
		DB:      db,
		Channel: channelSvc,
		Calculation: MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      db,
			Channel: channelSvc,
		})),
	}
})

// add adds ch to g with the calculation that writes it.
func add(ctx context.Context, g *graph.Graph, ch channel.Channel) error {
	GinkgoHelper()
	return g.Add(ctx, ch, MustSucceed(creator.CalculationOf(ctx, ch.Key())))
}

// update updates ch in g with the calculation that writes it.
func update(ctx context.Context, g *graph.Graph, ch channel.Channel) error {
	GinkgoHelper()
	return g.Update(ctx, ch, MustSucceed(creator.CalculationOf(ctx, ch.Key())))
}

// rename gives the channel with key the name name.
func rename(ctx context.Context, key channel.Key, name string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).ChangeHandle(ctx, key, name, false)
	})).To(Succeed())
}

// setExpression applies a set of expr to the expression of ch, then reads ch back.
func setExpression(ctx context.Context, ch *channel.Channel, expr string) {
	GinkgoHelper()
	Expect(
		creator.Apply(
			ctx,
			ch.Key(),
			calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expr},
			),
		),
	).To(Succeed())
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchKeys(ch.Key())).
		Entry(ch).
		Exec(ctx, db)).To(Succeed())
}

var _ = Describe("Graph", func() {
	var g *graph.Graph
	BeforeEach(func() {
		g = MustSucceed(graph.New(graph.Config{
			Channel:     channelSvc,
			Calculation: creator.Calculation,
			DB:          db,
		}))
	})
	Describe("Add", func() {
		It("Should compile and add a simple channel", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base1", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc1",
				DataType:   telem.Int64T,
				Expression: "return base1 * 2",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
		})

		It("Should handle nested calculated dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base2", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc2",
				DataType:   telem.Int64T,
				Expression: "return base2 + 1",
			}))
			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc3",
				DataType:   telem.Int64T,
				Expression: "return calc2 * 2",
			}))
			Expect(add(ctx, g, calc2)).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			Expect(grouped[0]).To(HaveLen(2))
		})

		It("Should detect circular dependencies", func(ctx SpecContext) {
			base := channel.Channel{
				Handle:   "circ_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &base)
			calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "circ1",
				DataType:   telem.Int64T,
				Expression: "return circ_base",
			}))
			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "circ2",
				DataType:   telem.Int64T,
				Expression: "return circ1",
			}))
			// A save refuses a cycle, but renames can still close one.
			rename(ctx, base.Key(), "circ_base_old")
			rename(ctx, calc2.Key(), "circ_base")
			Expect(
				add(ctx, g, calc1),
			).To(MatchError(graph.ErrCycle))
		})

		It("Should not re-add existing channel", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc4",
				DataType:   telem.Int64T,
				Expression: "return base3",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(add(ctx, g, calc)).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			for _, mods := range grouped {
				Expect(mods).To(HaveLen(1))
			}
		})
	})

	Describe("CalculateGrouped", func() {
		It("Should group channels by base dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base4", DataType: telem.Int64T, Virtual: true},
				{Handle: "base5", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc5",
					DataType:   telem.Int64T,
					Expression: "return base4 + 1",
				},
				{
					Handle:     "calc6",
					DataType:   telem.Int64T,
					Expression: "return base4 * 2",
				},
				{
					Handle:     "calc7",
					DataType:   telem.Int64T,
					Expression: "return base5 - 1",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(2))
		})

		It("Should group a channel with the calculated channels it reads", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{
				{Handle: "split_a1", DataType: telem.Int64T, Virtual: true},
				{Handle: "split_a2", DataType: telem.Int64T, Virtual: true},
				{Handle: "split_b1", DataType: telem.Int64T, Virtual: true},
				{Handle: "split_b2", DataType: telem.Int64T, Virtual: true},
				{Handle: "split_b3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "split_sum_a",
					DataType:   telem.Int64T,
					Expression: "return split_a1 + split_a2",
				},
				{
					Handle:     "split_sum_b",
					DataType:   telem.Int64T,
					Expression: "return split_b1 + split_b2 + split_b3",
				},
				{
					Handle:     "split_est",
					DataType:   telem.Int64T,
					Expression: "return split_sum_a + split_sum_b",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(2))
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			for _, mods := range grouped {
				Expect(mods).To(HaveLen(3))
				Expect(mods[2].Channel.Key()).To(Equal(calcs[2].Key()))
			}
		})

		It("Should reuse groups with superset dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base6", DataType: telem.Int64T, Virtual: true},
				{Handle: "base7", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc8",
					DataType:   telem.Int64T,
					Expression: "return base6",
				},
				{
					Handle:     "calc9",
					DataType:   telem.Int64T,
					Expression: "return base6 + base7",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
		})

		It(
			"Should order the independent members of a group by key",
			func(ctx SpecContext) {
				base := channel.Channel{
					Handle:   "base_order",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &base)
				calculations := make([]calctestutil.Calculation, 8)
				for i := range calculations {
					calculations[i] = calctestutil.Calculation{
						Handle:     fmt.Sprintf("calc_order_%d", i),
						DataType:   telem.Int64T,
						Expression: "return base_order + 1",
					}
				}
				calcs := MustSucceed(creator.CreateMany(ctx, calculations))
				for _, calc := range calcs {
					Expect(add(ctx, g, calc)).To(Succeed())
				}
				keys := channel.KeysFromChannels(calcs)
				slices.Sort(keys)
				for range 10 {
					grouped := g.CalculateGrouped()
					Expect(grouped).To(HaveLen(1))
					for _, mods := range grouped {
						Expect(lo.Map(mods, func(m compiler.Module, _ int) channel.Key {
							return m.Channel.Key()
						})).To(Equal([]channel.Key(keys)))
					}
				}
			},
		)

		It(
			"Should order the dependencies of a nested member by key",
			func(ctx SpecContext) {
				base := channel.Channel{
					Handle:   "base_nested_order",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &base)
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Handle:     "calc_nested_order_a",
						DataType:   telem.Int64T,
						Expression: "return base_nested_order",
					},
					{
						Handle:     "calc_nested_order_b",
						DataType:   telem.Int64T,
						Expression: "return base_nested_order + 1",
					},
					{
						Handle:     "calc_nested_order_c",
						DataType:   telem.Int64T,
						Expression: "return base_nested_order + 2",
					},
				}))
				for _, calc := range calcs {
					Expect(add(ctx, g, calc)).To(Succeed())
				}
				setExpression(
					ctx,
					&calcs[0],
					"return calc_nested_order_b + calc_nested_order_c",
				)
				Expect(update(ctx, g, calcs[0])).To(Succeed())
				order := func() []channel.Key {
					GinkgoHelper()
					grouped := g.CalculateGrouped()
					Expect(grouped).To(HaveLen(1))
					for _, mods := range grouped {
						return lo.Map(mods, func(m compiler.Module, _ int) channel.Key {
							return m.Channel.Key()
						})
					}
					return nil
				}
				first := order()
				Expect(slices.Index(first, calcs[1].Key())).
					To(BeNumerically("<", slices.Index(first, calcs[2].Key())))
				Expect(slices.Index(first, calcs[2].Key())).
					To(BeNumerically("<", slices.Index(first, calcs[0].Key())))
				for range 20 {
					Expect(order()).To(Equal(first))
				}
			},
		)
	})

	Describe("TakeExamined", func() {
		// createNested creates exam_<prefix>_base, the calculated channel
		// exam_<prefix>_inner = base + 1, and exam_<prefix>_outer = inner * 2.
		createNested := func(
			ctx SpecContext,
			prefix string,
		) (base, inner, outer channel.Channel) {
			GinkgoHelper()
			name := "exam_" + prefix
			base = channel.Channel{
				Handle: name + "_base", DataType: telem.Int64T, Virtual: true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &base)
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Handle: name + "_inner", Expression: "return " + name + "_base + 1"},
				{Handle: name + "_outer", Expression: "return " + name + "_inner * 2"},
			}))
			return base, calcs[0], calcs[1]
		}

		It(
			"Should hold a channel, its nested dependency, and their inputs",
			func(ctx SpecContext) {
				base, inner, outer := createNested(ctx, "ok")
				Expect(add(ctx, g, outer)).To(Succeed())
				examined := g.TakeExamined()
				Expect(examined).To(HaveKey(outer.Key()))
				Expect(examined).To(HaveKey(inner.Key()))
				Expect(examined).To(HaveKey(base.Key()))
			},
		)

		It(
			"Should hold the channels of an Add that fails analysis",
			func(ctx SpecContext) {
				base, inner, outer := createNested(ctx, "invalid")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).ChangeHandle(
						ctx,
						base.Key(),
						"exam_invalid_renamed",
						false,
					)
				})).To(Succeed())
				_, invalid := errors.AsType[*diagnostics.Diagnostics](
					add(ctx, g, outer),
				)
				Expect(invalid).To(BeTrue())
				Expect(g.CalculatedKeys()).To(BeEmpty())
				examined := g.TakeExamined()
				Expect(examined).To(HaveKey(outer.Key()))
				Expect(examined).To(HaveKey(inner.Key()))
				Expect(examined).ToNot(HaveKey(base.Key()))
			},
		)

		It(
			"Should hold the reads of an expression that analyzes but does not compile",
			func(ctx SpecContext) {
				_, inner, outer := createNested(ctx, "uncompiled")
				compileErr := errors.New("bad program")
				g = MustSucceed(graph.New(graph.Config{
					Channel:     channelSvc,
					Calculation: creator.Calculation,
					DB:          db,
					Compile: func(
						context.Context,
						*gorp.DB,
						...compiler.Config,
					) (compiler.Module, error) {
						return compiler.Module{}, compileErr
					},
				}))
				Expect(add(ctx, g, outer)).To(MatchError(compileErr))
				Expect(g.TakeExamined().Slice()).
					To(ConsistOf(outer.Key(), inner.Key()))
			},
		)

		It(
			"Should hold the channels of an Add that finds a cycle",
			func(ctx SpecContext) {
				base := channel.Channel{
					Handle:   "exam_cycle_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &base)
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{Handle: "exam_cycle_1", Expression: "return exam_cycle_base"},
					{Handle: "exam_cycle_2", Expression: "return exam_cycle_1"},
				}))
				first, second := calcs[0], calcs[1]
				// A save refuses a cycle, but renames can still close one.
				rename(ctx, base.Key(), "exam_cycle_base_old")
				rename(ctx, second.Key(), "exam_cycle_base")
				Expect(add(ctx, g, first)).To(MatchError(graph.ErrCycle))
				examined := g.TakeExamined()
				Expect(examined).To(HaveKey(first.Key()))
				Expect(examined).To(HaveKey(second.Key()))
			},
		)

		It(
			"Should hold the channels between the ends of a cycle",
			func(ctx SpecContext) {
				base, inner, outer := createNested(ctx, "between")
				last := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "exam_between_last",
					Expression: "return exam_between_outer",
				}))
				Expect(add(ctx, g, last)).To(Succeed())
				g.TakeExamined()
				rename(ctx, base.Key(), "exam_between_old")
				rename(ctx, last.Key(), "exam_between_base")
				// inner now reads last, which reads it through outer.
				Expect(update(ctx, g, inner)).To(MatchError(graph.ErrCycle))
				Expect(g.TakeExamined()).To(HaveKey(outer.Key()))
			},
		)

		It("Should hold nothing after a call", func(ctx SpecContext) {
			_, _, outer := createNested(ctx, "taken")
			Expect(add(ctx, g, outer)).To(Succeed())
			Expect(g.TakeExamined()).ToNot(BeEmpty())
			Expect(g.TakeExamined()).To(BeEmpty())
		})
	})

	Describe("CalculateFlat", func() {
		It("Should return all modules in topological order", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "flat_base1", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "flat1",
					DataType:   telem.Int64T,
					Expression: "return flat_base1",
				},
				{
					Handle:     "flat2",
					DataType:   telem.Int64T,
					Expression: "return flat1 * 2",
				},
				{
					Handle:     "flat3",
					DataType:   telem.Int64T,
					Expression: "return flat2 + 1",
				},
			}))
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			flat := g.CalculateFlat()
			Expect(flat).To(HaveLen(3))
			Expect(flat[0].Channel.Handle).To(Equal("flat1"))
			Expect(flat[1].Channel.Handle).To(Equal("flat2"))
			Expect(flat[2].Channel.Handle).To(Equal("flat3"))
		})

		It("Should return independent modules in key order", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "order_base", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calculations := make([]calctestutil.Calculation, 8)
			for i := range calculations {
				calculations[i] = calctestutil.Calculation{
					Handle:     fmt.Sprintf("order%d", i),
					DataType:   telem.Int64T,
					Expression: "return order_base",
				}
			}
			calcs := MustSucceed(creator.CreateMany(ctx, calculations))
			for _, c := range calcs {
				Expect(add(ctx, g, c)).To(Succeed())
			}
			keys := func() []channel.Key {
				return lo.Map(
					g.CalculateFlat(),
					func(m compiler.Module, _ int) channel.Key { return m.Channel.Key() },
				)
			}
			first := keys()
			Expect(slices.IsSorted(first)).To(BeTrue())
			for range 20 {
				Expect(keys()).To(Equal(first))
			}
		})

		It("Should return empty list when no channels", func() {
			flat := g.CalculateFlat()
			Expect(flat).To(BeEmpty())
		})
	})

	Describe("Remove", func() {
		It("Should remove a channel from allocator", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base8", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc10",
				DataType:   telem.Int64T,
				Expression: "return base8",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(g.Remove(calc.Key())).To(BeTrue())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(BeEmpty())
		})

		It("Should clean up empty groups", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base9", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc11",
					DataType:   telem.Int64T,
					Expression: "return base9",
				},
				{
					Handle:     "calc12",
					DataType:   telem.Int64T,
					Expression: "return base9 * 2",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.Remove(calcs[0].Key())).To(BeTrue())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			Expect(g.Remove(calcs[1].Key())).To(BeTrue())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(BeEmpty())
		})

		It("Should return false for non-existent channel", func() {
			Expect(g.Remove(channel.Key(99999))).To(BeFalse())
		})
	})

	Describe("Reference Counting", func() {
		It("Should increment explicit count on multiple adds", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base12", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc16",
				DataType:   telem.Int64T,
				Expression: "return base12",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(g.Remove(calc.Key())).To(BeTrue())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			Expect(g.Remove(calc.Key())).To(BeTrue())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(BeEmpty())
		})
		It(
			"Should cascade remove dependencies when parent removed",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "base13", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Handle:     "calc17",
						DataType:   telem.Int64T,
						Expression: "return base13",
					},
					{
						Handle:     "calc18",
						DataType:   telem.Int64T,
						Expression: "return calc17 * 2",
					},
				}))
				Expect(add(ctx, g, calcs[1])).To(Succeed())
				grouped := g.CalculateGrouped()
				Expect(grouped[0]).To(HaveLen(2))
				Expect(g.Remove(calcs[1].Key())).To(BeTrue())
				grouped = g.CalculateGrouped()
				Expect(grouped).To(BeEmpty())
			},
		)
		It(
			"Should not remove dep if still referenced by another channel",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "base14", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Handle:     "calc19",
						DataType:   telem.Int64T,
						Expression: "return base14",
					},
					{
						Handle:     "calc20",
						DataType:   telem.Int64T,
						Expression: "return calc19 + 1",
					},
					{
						Handle:     "calc21",
						DataType:   telem.Int64T,
						Expression: "return calc19 * 2",
					},
				}))
				Expect(add(ctx, g, calcs[1])).To(Succeed())
				Expect(add(ctx, g, calcs[2])).To(Succeed())
				grouped := g.CalculateGrouped()
				Expect(grouped[0]).To(HaveLen(3))
				Expect(g.Remove(calcs[1].Key())).To(BeTrue())
				grouped = g.CalculateGrouped()
				Expect(grouped[0]).To(HaveLen(2))
				Expect(g.Remove(calcs[2].Key())).To(BeTrue())
				grouped = g.CalculateGrouped()
				Expect(grouped).To(BeEmpty())
			},
		)
		It("Should handle explicit request on dependency", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base15", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc22",
					DataType:   telem.Int64T,
					Expression: "return base15",
				},
				{
					Handle:     "calc23",
					DataType:   telem.Int64T,
					Expression: "return calc22 + 1",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.Remove(calcs[1].Key())).To(BeTrue())
			grouped := g.CalculateGrouped()
			Expect(grouped[0]).To(HaveLen(1))
			Expect(g.Remove(calcs[0].Key())).To(BeTrue())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(BeEmpty())
		})
	})

	Describe("CalculatedKeys", func() {
		It("Should return all calculated channel keys", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base16", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc24",
					DataType:   telem.Int64T,
					Expression: "return base16",
				},
				{
					Handle:     "calc25",
					DataType:   telem.Int64T,
					Expression: "return calc24 * 2",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			keys := g.CalculatedKeys()
			Expect(keys).To(HaveLen(2))
			Expect(keys.Contains(calcs[0].Key())).To(BeTrue())
			Expect(keys.Contains(calcs[1].Key())).To(BeTrue())
			Expect(keys.Contains(bases[0].Key())).To(BeFalse())
		})

		It("Should return empty set when no channels", func() {
			keys := g.CalculatedKeys()
			Expect(keys).To(BeEmpty())
		})

		It("Should update after channel removal", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base17", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "calc26",
				DataType:   telem.Int64T,
				Expression: "return base17",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())

			keys := g.CalculatedKeys()
			Expect(keys).To(HaveLen(1))
			Expect(keys.Contains(calc.Key())).To(BeTrue())

			Expect(g.Remove(calc.Key())).To(BeTrue())
			keys = g.CalculatedKeys()
			Expect(keys).To(BeEmpty())
		})
	})

	Describe("Contains", func() {
		It("Should hold an added calculation and its dependencies", func(
			ctx SpecContext,
		) {
			base := channel.Channel{
				Handle:   "contains_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &base)
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "contains_calc_a",
					DataType:   telem.Int64T,
					Expression: "return contains_base",
				},
				{
					Handle:     "contains_calc_b",
					DataType:   telem.Int64T,
					Expression: "return contains_calc_a * 2",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.Contains(calcs[0].Key())).To(BeTrue())
			Expect(g.Contains(calcs[1].Key())).To(BeTrue())
			Expect(g.Contains(base.Key())).To(BeFalse())
		})

		It("Should not hold a removed calculation", func(ctx SpecContext) {
			base := channel.Channel{
				Handle:   "contains_removed_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &base)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "contains_removed_calc",
				DataType:   telem.Int64T,
				Expression: "return contains_removed_base",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(g.Remove(calc.Key())).To(BeTrue())
			Expect(g.Contains(calc.Key())).To(BeFalse())
		})
	})

	Describe("BaseKeys", func() {
		It("Should return the concrete channels of one calculation", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{
				{Handle: "base_keys_a", DataType: telem.Int64T, Virtual: true},
				{Handle: "base_keys_b", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "base_keys_calc_a",
					DataType:   telem.Int64T,
					Expression: "return base_keys_a",
				},
				{
					Handle:     "base_keys_calc_b",
					DataType:   telem.Int64T,
					Expression: "return base_keys_b",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(MustSucceed(g.BaseKeys(calcs[0].Key())).Slice()).
				To(ConsistOf(bases[0].Key()))
			Expect(MustSucceed(g.BaseKeys(calcs[1].Key())).Slice()).
				To(ConsistOf(bases[1].Key()))
		})

		It("Should resolve the channels read through a nested calculation", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{
				{Handle: "base_keys_nested", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "base_keys_inner",
				DataType:   telem.Int64T,
				Expression: "return base_keys_nested",
			}))
			outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "base_keys_outer",
				DataType:   telem.Int64T,
				Expression: "return base_keys_inner * 2",
			}))
			Expect(add(ctx, g, outer)).To(Succeed())
			Expect(MustSucceed(g.BaseKeys(outer.Key())).Slice()).
				To(ConsistOf(bases[0].Key()))
		})

		It("Should follow an update to the expression", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base_keys_old", DataType: telem.Int64T, Virtual: true},
				{Handle: "base_keys_new", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "base_keys_updated",
				DataType:   telem.Int64T,
				Expression: "return base_keys_old",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			setExpression(ctx, &calc, "return base_keys_new")
			Expect(update(ctx, g, calc)).To(Succeed())
			Expect(MustSucceed(g.BaseKeys(calc.Key())).Slice()).
				To(ConsistOf(bases[1].Key()))
		})

		It("Should return an error for a channel the graph does not hold", func() {
			Expect(g.BaseKeys(channel.Key(12345))).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("ConcreteBaseKeys", func() {
		It("Should return all concrete base channel keys", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base18", DataType: telem.Int64T, Virtual: true},
				{Handle: "base19", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc27",
					DataType:   telem.Int64T,
					Expression: "return base18",
				},
				{
					Handle:     "calc28",
					DataType:   telem.Int64T,
					Expression: "return base18 + base19",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(2))
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[1].Key())).To(BeTrue())
			Expect(baseKeys.Contains(calcs[0].Key())).To(BeFalse())
			Expect(baseKeys.Contains(calcs[1].Key())).To(BeFalse())
		})

		It("Should handle nested calculated channels", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base20", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc29",
					DataType:   telem.Int64T,
					Expression: "return base20",
				},
				{
					Handle:     "calc30",
					DataType:   telem.Int64T,
					Expression: "return calc29 * 2",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(calcs[0].Key())).To(BeFalse())
			Expect(baseKeys.Contains(calcs[1].Key())).To(BeFalse())
		})

		It("Should return empty set when no channels", func() {
			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(BeEmpty())
		})

		It("Should update after channel removal", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "base21", DataType: telem.Int64T, Virtual: true},
				{Handle: "base22", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "calc31",
					DataType:   telem.Int64T,
					Expression: "return base21",
				},
				{
					Handle:     "calc32",
					DataType:   telem.Int64T,
					Expression: "return base22",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(2))

			Expect(g.Remove(calcs[0].Key())).To(BeTrue())
			baseKeys = g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(1))
			Expect(baseKeys.Contains(bases[1].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[0].Key())).To(BeFalse())
		})
	})

	Describe("Dependents", func() {
		It("Should return each reader of a calculated channel, dependencies first",
			func(ctx SpecContext) {
				base := channel.Channel{
					Handle: "read_base", DataType: telem.Int64T, Virtual: true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &base)
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Handle:     "read_root",
						DataType:   telem.Int64T,
						Expression: "return read_base",
					},
					{
						Handle:     "read_direct",
						DataType:   telem.Int64T,
						Expression: "return read_root * 2",
					},
					{
						Handle:     "read_through",
						DataType:   telem.Int64T,
						Expression: "return read_direct * 2",
					},
					{
						Handle:     "read_other",
						DataType:   telem.Int64T,
						Expression: "return read_base * 2",
					},
				}))
				Expect(g.Dependents(calcs[0].Key())).To(BeEmpty())
				for _, calc := range calcs[1:] {
					Expect(add(ctx, g, calc)).To(Succeed())
				}
				Expect(g.Dependents(calcs[0].Key())).
					To(Equal(channel.Keys{calcs[1].Key(), calcs[2].Key()}))
				Expect(g.Dependents(calcs[2].Key())).To(BeEmpty())
			},
		)
	})

	Describe("Update", func() {
		It(
			"Should update channel expression without changing dependencies",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "up_base1", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "up_calc1",
					DataType:   telem.Int64T,
					Expression: "return up_base1 * 2",
				}))
				Expect(add(ctx, g, calc)).To(Succeed())

				setExpression(ctx, &calc, "return up_base1 * 4")
				Expect(update(ctx, g, calc)).To(Succeed())
				grouped := g.CalculateGrouped()
				Expect(grouped).To(HaveLen(1))
				baseKeys := g.ConcreteBaseKeys()
				Expect(baseKeys).To(HaveLen(1))
				Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			},
		)

		It("Should add new dependencies when updating", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base2", DataType: telem.Int64T, Virtual: true},
				{Handle: "up_base3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "up_calc2",
				DataType:   telem.Int64T,
				Expression: "return up_base2",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return up_base2 + up_base3")
			Expect(update(ctx, g, calc)).To(Succeed())
			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(2))
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[1].Key())).To(BeTrue())
		})

		It("Should remove old dependencies when updating", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base4", DataType: telem.Int64T, Virtual: true},
				{Handle: "up_base5", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "up_calc3",
				DataType:   telem.Int64T,
				Expression: "return up_base4 + up_base5",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return up_base4")
			Expect(update(ctx, g, calc)).To(Succeed())
			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(1))
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[1].Key())).To(BeFalse())
		})

		It("Should change group when base dependencies change", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base6", DataType: telem.Int64T, Virtual: true},
				{Handle: "up_base7", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "up_calc4",
					DataType:   telem.Int64T,
					Expression: "return up_base6",
				},
				{
					Handle:     "up_calc5",
					DataType:   telem.Int64T,
					Expression: "return up_base7",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(2))

			setExpression(ctx, &calcs[0], "return up_base7")
			Expect(update(ctx, g, calcs[0])).To(Succeed())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
		})

		It(
			"Should keep a calculation in its group when an update changes no read",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "fit_base1", DataType: telem.Int64T, Virtual: true},
					{Handle: "fit_base2", DataType: telem.Int64T, Virtual: true},
					{Handle: "fit_base3", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{Handle: "fit_calc1", Expression: "return fit_base1 + fit_base2"},
					{Handle: "fit_calc2", Expression: "return fit_base1 + fit_base3"},
					{Handle: "fit_calc3", Expression: "return fit_base1"},
				}))
				for _, calc := range calcs {
					Expect(add(ctx, g, calc)).To(Succeed())
				}
				before := g.CalculateGrouped()
				Expect(before).To(HaveLen(2))
				// Both groups fit the third calculation equally well.
				for range 20 {
					Expect(update(ctx, g, calcs[2])).To(Succeed())
					for id, mods := range g.CalculateGrouped() {
						Expect(mods).To(HaveLen(len(before[id])))
					}
				}
			},
		)

		It("Should move the dependents of a channel that changes group", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{
				{Handle: "drag_base1", DataType: telem.Int64T, Virtual: true},
				{Handle: "drag_base2", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "drag_source",
					DataType:   telem.Int64T,
					Expression: "return drag_base1",
				},
				{
					Handle:     "drag_dependent",
					DataType:   telem.Int64T,
					Expression: "return drag_source * 2",
				},
				{
					Handle:     "drag_other",
					DataType:   telem.Int64T,
					Expression: "return drag_base2",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(2))
			setExpression(ctx, &calcs[0], "return drag_base2")
			Expect(update(ctx, g, calcs[0])).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			for _, mods := range grouped {
				Expect(mods).To(HaveLen(3))
			}
		})

		It("Should preserve reference counts after update", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base8", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "up_calc6",
				DataType:   telem.Int64T,
				Expression: "return up_base8",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return up_base8 * 3")
			Expect(update(ctx, g, calc)).To(Succeed())
			Expect(g.Remove(calc.Key())).To(BeTrue())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			Expect(g.Remove(calc.Key())).To(BeTrue())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(BeEmpty())
		})

		It(
			"Should handle updating with calculated dependencies",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "up_base9", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Handle:     "up_calc7",
						DataType:   telem.Int64T,
						Expression: "return up_base9 * 2",
					},
					{
						Handle:     "up_calc8",
						DataType:   telem.Int64T,
						Expression: "return up_base9",
					},
				}))
				Expect(add(ctx, g, calcs[1])).To(Succeed())

				setExpression(ctx, &calcs[1], "return up_calc7 + 1")
				Expect(update(ctx, g, calcs[1])).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(2))
				Expect(flat[0].Channel.Handle).To(Equal("up_calc7"))
				Expect(flat[1].Channel.Handle).To(Equal("up_calc8"))
			},
		)

		It("Should clean up orphaned calculated dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base10", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "up_calc9",
					DataType:   telem.Int64T,
					Expression: "return up_base10 * 2",
				},
				{
					Handle:     "up_calc10",
					DataType:   telem.Int64T,
					Expression: "return up_calc9 + 1",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			calcKeys := g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(2))

			setExpression(ctx, &calcs[1], "return up_base10")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			calcKeys = g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(1))
			Expect(calcKeys.Contains(calcs[1].Key())).To(BeTrue())
			Expect(calcKeys.Contains(calcs[0].Key())).To(BeFalse())
		})

		It("Should fail to update non-existent channel", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "nonexistent",
				DataType:   telem.Int64T,
				Expression: "return 1 + 1",
			}))
			Expect(update(ctx, g, calc)).To(MatchError(query.ErrNotFound))
		})

		It("Should detect circular dependency during update", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base12", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "up_circ1",
					DataType:   telem.Int64T,
					Expression: "return up_base12",
				},
				{
					Handle:     "up_circ2",
					DataType:   telem.Int64T,
					Expression: "return up_circ1",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			rename(ctx, bases[0].Key(), "up_base12_old")
			rename(ctx, calcs[1].Key(), "up_base12")
			Expect(update(ctx, g, calcs[0])).To(MatchError(graph.ErrCycle))
		})

		It("Should refuse a read of a dependent that waits for its own update", func(
			ctx SpecContext,
		) {
			raw := channel.Channel{
				Handle:   "swap_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &raw)
			low := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "swap_low",
				Expression: "return swap_raw * 2.0",
			}))
			high := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "swap_high",
				Expression: "return f64(swap_low) * 2.0",
			}))
			Expect(add(ctx, g, high)).To(Succeed())
			// The two calculations trade places, and low changes its type, so its
			// update compiles high again.
			setExpression(ctx, &high, "return swap_raw")
			setExpression(ctx, &low, "return f32(swap_high)")
			Expect(update(ctx, g, low)).To(MatchError(graph.ErrCycle))
			Expect(update(ctx, g, high)).To(Succeed())
			Expect(g.CalculatedKeys().Slice()).To(ConsistOf(high.Key()))
		})

		It("Should refuse a new input that reads a dependent that waits", func(
			ctx SpecContext,
		) {
			raw := channel.Channel{
				Handle:   "via_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &raw)
			low := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "via_low",
				Expression: "return via_raw * 2.0",
			}))
			high := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "via_high",
				Expression: "return f64(via_low) * 2.0",
			}))
			Expect(add(ctx, g, low)).To(Succeed())
			Expect(add(ctx, g, high)).To(Succeed())
			// low now reads high through mid, which the graph does not hold yet.
			setExpression(ctx, &high, "return via_raw")
			mid := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "via_mid",
				Expression: "return via_high * 2.0",
			}))
			setExpression(ctx, &low, "return f32(via_mid)")
			Expect(update(ctx, g, low)).To(MatchError(graph.ErrCycle))
			Expect(g.CalculatedKeys().Slice()).To(ConsistOf(low.Key(), high.Key()))
			Expect(update(ctx, g, high)).To(Succeed())
			Expect(update(ctx, g, low)).To(Succeed())
			Expect(g.CalculatedKeys().Slice()).To(ConsistOf(
				low.Key(),
				mid.Key(),
				high.Key(),
			))
		})

		It("Should update a channel when an input of another member is deleted", func(
			ctx SpecContext,
		) {
			inputs := []channel.Channel{
				{Handle: "gone_a", DataType: telem.Int64T, Virtual: true},
				{Handle: "gone_x", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Handle: "gone_both", Expression: "return gone_a + gone_x"},
				{Handle: "gone_one", Expression: "return gone_a"},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(1))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, inputs[1].Key(), false)
			})).To(Succeed())
			setExpression(ctx, &calcs[1], "return gone_a * 3")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(1))
		})

		It("Should not remove shared calculated dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Handle: "up_base13", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Handle:     "up_calc11",
					DataType:   telem.Int64T,
					Expression: "return up_base13 * 2",
				},
				{
					Handle:     "up_calc12",
					DataType:   telem.Int64T,
					Expression: "return up_calc11 + 1",
				},
				{
					Handle:     "up_calc13",
					DataType:   telem.Int64T,
					Expression: "return up_calc11 * 3",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(add(ctx, g, calcs[2])).To(Succeed())

			calcKeys := g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(3))

			setExpression(ctx, &calcs[1], "return up_base13")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			calcKeys = g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(3))
			Expect(calcKeys.Contains(calcs[0].Key())).To(BeTrue())
		})
		It(
			"Should recompile downstream calcs when upstream DataType changes",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Handle:   "cascade_raw",
					DataType: telem.Float32T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "cascade_calc1",
					DataType:   telem.Float32T,
					Expression: "return f32(cascade_raw * 1)",
				}))

				calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "cascade_calc2",
					DataType:   telem.Float32T,
					Expression: "return cascade_calc1 * 2",
				}))

				Expect(add(ctx, g, calc2)).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(2))

				// Update calc1 to return f64 instead of f32
				setExpression(ctx, &calc1, "return f64(cascade_raw * 1.0)")
				// The update should trigger recompilation of calc2. Since calc2's
				// stored DataType is f32 but calc1 now provides f64, the expression
				// `cascade_calc1 * 2` resolves to f64 which doesn't match calc2's
				// f32 return type. The graph should surface this as an error.
				Expect(update(ctx, g, calc1)).
					Error().To(MatchError(ContainSubstring("cannot return")))
			},
		)
		// timing is what times the output of a module.
		type timing struct{ clock, primary channel.Key }
		DescribeTable(
			"Should recompile downstream calcs when the upstream clock changes",
			func(
				ctx SpecContext,
				prefix, expression string,
				want func(up, mid channel.Key) []timing,
			) {
				inputs := []channel.Channel{
					{Handle: prefix + "_a", DataType: telem.Int64T},
					{Handle: prefix + "_b", DataType: telem.Int64T},
					{Handle: prefix + "_v", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
				})).To(Succeed())
				upstream := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_up",
					Expression: "return " + prefix + "_a",
				}))
				mid := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_mid",
					Expression: "return " + prefix + "_up * 2",
				}))
				down := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_down",
					Expression: "return " + prefix + "_mid * 2",
				}))
				timings := func() []timing {
					flat := g.CalculateFlat()
					out := make([]timing, len(flat))
					for i, m := range flat {
						out[i] = timing{clock: m.Clock, primary: m.Primary}
					}
					return out
				}
				// A stored channel times the chain. No module names its clock, since
				// storage can move the channel to another one.
				stored := []timing{
					{primary: inputs[0].Key()},
					{primary: upstream.Key()},
					{primary: mid.Key()},
				}
				Expect(add(ctx, g, down)).To(Succeed())
				Expect(timings()).To(Equal(stored))
				setExpression(ctx, &upstream, expression)
				Expect(update(ctx, g, upstream)).To(Succeed())
				Expect(timings()).To(Equal(want(upstream.Key(), mid.Key())))
				setExpression(ctx, &upstream, "return "+prefix+"_a")
				Expect(update(ctx, g, upstream)).To(Succeed())
				Expect(timings()).To(Equal(stored))
			},
			Entry(
				"to a clock of its own",
				"clock_own",
				"return clock_own_a + clock_own_b",
				func(up, mid channel.Key) []timing {
					own := compiler.OwnClock(up)
					return []timing{
						{
							clock: own,
						},
						{clock: own, primary: up},
						{clock: own, primary: mid},
					}
				},
			),
			Entry(
				"to none",
				"clock_none",
				"return clock_none_v",
				func(_, _ channel.Key) []timing { return make([]timing, 3) },
			),
		)
		It(
			"Should cascade recompilation through a three-level chain",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Handle:   "chain3_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "chain3_c1",
					DataType:   telem.Float64T,
					Expression: "return chain3_raw + 1.0",
				}))

				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "chain3_c2",
					DataType:   telem.Float64T,
					Expression: "return chain3_c1 + 2.0",
				}))

				calc3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "chain3_c3",
					DataType:   telem.Float64T,
					Expression: "return chain3_c2 + 3.0",
				}))

				Expect(add(ctx, g, calc3)).To(Succeed())
				Expect(g.CalculateFlat()).To(HaveLen(3))

				// Change calc1 to f32 output. This should cascade through
				// calc2 and calc3 and fail because calc2 declares f64 return
				// but calc1 now provides f32.
				setExpression(ctx, &calc1, "return f32(chain3_raw)")
				Expect(update(ctx, g, calc1)).To(MatchError(ContainSubstring(
					"failed to recompile dependent channel",
				)))
			},
		)
		It(
			"Should cascade recompilation through a diamond dependency",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Handle:   "diamond_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)

				left := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "diamond_left",
					DataType:   telem.Float64T,
					Expression: "return diamond_raw * 2.0",
				}))

				right := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "diamond_right",
					DataType:   telem.Float64T,
					Expression: "return diamond_raw * 3.0",
				}))

				bottom := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "diamond_bottom",
					DataType:   telem.Float64T,
					Expression: "return diamond_left + diamond_right",
				}))

				Expect(add(ctx, g, bottom)).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(3))

				// Change left to f32 output. This should cascade to bottom
				// but not affect right, since right depends on raw, not left.
				setExpression(ctx, &left, "return f32(diamond_raw)")
				Expect(update(ctx, g, left)).To(MatchError(ContainSubstring(
					"failed to recompile dependent channel",
				)))

				// right should still be in the graph unchanged
				Expect(g.CalculatedKeys().Contains(right.Key())).To(BeTrue())
			},
		)
		It(
			"Should leave the graph unchanged when a dependent fails to compile",
			func(ctx SpecContext) {
				var (
					failing  channel.Key
					compiled []channel.Key
				)
				g = MustSucceed(graph.New(graph.Config{
					Channel:     channelSvc,
					Calculation: creator.Calculation,
					DB:          db,
					Compile: func(
						ctx context.Context,
						db *gorp.DB,
						cfgs ...compiler.Config,
					) (compiler.Module, error) {
						compiled = append(compiled, cfgs[0].Channel.Key())
						if cfgs[0].Channel.Key() == failing {
							return compiler.Module{}, resolver.ErrLookupsChanged
						}
						return compiler.Compile(ctx, db, cfgs...)
					},
				}))
				raw := channel.Channel{
					Handle:   "rollback_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)
				parent := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "rollback_parent",
					DataType:   telem.Float64T,
					Expression: "return rollback_raw * 2.0",
				}))
				child := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "rollback_child",
					DataType:   telem.Float64T,
					Expression: "return f64(rollback_parent) * 2.0",
				}))
				Expect(add(ctx, g, child)).To(Succeed())
				dataTypes := func() map[channel.Key]telem.DataType {
					return lo.SliceToMap(
						g.CalculateFlat(),
						func(m compiler.Module) (channel.Key, telem.DataType) {
							return m.Channel.Key(), m.Channel.DataType
						},
					)
				}
				before := dataTypes()

				setExpression(ctx, &parent, "return f32(rollback_raw)")
				failing = child.Key()
				Expect(update(ctx, g, parent)).
					To(MatchError(resolver.ErrLookupsChanged))
				Expect(dataTypes()).To(Equal(before))

				failing, compiled = 0, nil
				Expect(update(ctx, g, parent)).To(Succeed())
				Expect(compiled).To(Equal([]channel.Key{parent.Key(), child.Key()}))
				Expect(dataTypes()[parent.Key()]).To(Equal(telem.Float32T))
			},
		)
		It(
			"Should change the DataType of a channel with no dependents",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Handle:   "lone_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "lone_calc",
					DataType:   telem.Float64T,
					Expression: "return lone_raw * 2.0",
				}))
				Expect(add(ctx, g, calc)).To(Succeed())
				setExpression(ctx, &calc, "return f32(lone_raw)")
				Expect(update(ctx, g, calc)).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(1))
				Expect(flat[0].Channel.DataType).To(Equal(telem.Float32T))
			},
		)
		It(
			"Should leave the graph unchanged when an added dependency fails to compile",
			func(ctx SpecContext) {
				var failing channel.Key
				g = MustSucceed(graph.New(graph.Config{
					Channel:     channelSvc,
					Calculation: creator.Calculation,
					DB:          db,
					Compile: func(
						ctx context.Context,
						db *gorp.DB,
						cfgs ...compiler.Config,
					) (compiler.Module, error) {
						if cfgs[0].Channel.Key() == failing {
							return compiler.Module{}, resolver.ErrLookupsChanged
						}
						return compiler.Compile(ctx, db, cfgs...)
					},
				}))
				raw := channel.Channel{
					Handle:   "atomic_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)
				deps := make([]channel.Channel, 2)
				for i, calc := range []calctestutil.Calculation{
					{
						Handle:     "atomic_a",
						DataType:   telem.Float64T,
						Expression: "return atomic_raw * 2.0",
					},
					{
						Handle:     "atomic_b",
						DataType:   telem.Float64T,
						Expression: "return atomic_raw * 3.0",
					},
				} {
					deps[i] = MustSucceed(creator.Create(ctx, calc))
				}
				sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "atomic_sum",
					DataType:   telem.Float64T,
					Expression: "return atomic_a + atomic_b",
				}))

				for _, dep := range deps {
					failing = dep.Key()
					Expect(add(ctx, g, sum)).To(MatchError(resolver.ErrLookupsChanged))
					Expect(g.CalculatedKeys()).To(BeEmpty())
				}
				failing = 0
				Expect(add(ctx, g, sum)).To(Succeed())
				Expect(g.CalculatedKeys()).To(HaveLen(3))
				Expect(g.Remove(sum.Key())).To(BeTrue())
				Expect(g.CalculatedKeys()).To(BeEmpty())
			},
		)
		It("Should not cascade when DataType stays the same", func(ctx SpecContext) {
			raw := channel.Channel{
				Handle:   "no_cascade_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			channeltestutil.Create(ctx, db, channelSvc, &raw)

			calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "no_cascade_c1",
				DataType:   telem.Float64T,
				Expression: "return no_cascade_raw + 1.0",
			}))

			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "no_cascade_c2",
				DataType:   telem.Float64T,
				Expression: "return no_cascade_c1 + 2.0",
			}))

			Expect(add(ctx, g, calc2)).To(Succeed())
			Expect(g.CalculateFlat()).To(HaveLen(2))

			// Change calc1's expression but keep the same DataType.
			// This should NOT trigger cascade recompilation.
			setExpression(ctx, &calc1, "return no_cascade_raw + 99.0")
			Expect(update(ctx, g, calc1)).To(Succeed())
			Expect(g.CalculateFlat()).To(HaveLen(2))
		})
		It(
			"Should rollback dependent modules on mid-chain compile failure",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Handle:   "rb_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				channeltestutil.Create(ctx, db, channelSvc, &raw)

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "rb_c1",
					DataType:   telem.Float64T,
					Expression: "return rb_raw + 1.0",
				}))

				// calc2 uses an explicit cast, so it compiles regardless of
				// calc1's type. Its output is always f64.
				calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "rb_c2",
					DataType:   telem.Float64T,
					Expression: "return f64(rb_c1)",
				}))

				// calc3 references both calc1 and calc2 without casting.
				// When calc1 is f64, this is f64+f64 which works. When calc1
				// changes to i64, this becomes i64+f64 which fails.
				calc3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "rb_c3",
					DataType:   telem.Float64T,
					Expression: "return rb_c1 + rb_c2",
				}))

				Expect(add(ctx, g, calc3)).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(3))

				// Save calc2's original WASM bytecode before the cascade.
				var origWASM []byte
				for _, mod := range flat {
					if mod.Channel.Key() == calc2.Key() {
						origWASM = make([]byte, len(mod.WASM))
						copy(origWASM, mod.WASM)
					}
				}
				Expect(origWASM).To(HavePrefix("\x00asm"))

				// Change calc1 from f64 to i64. This triggers cascade:
				// calc2 recompiles successfully (explicit cast handles i64),
				// but calc3 fails (i64 + f64 is a type mismatch).
				setExpression(ctx, &calc1, "return i64(rb_raw)")
				Expect(update(ctx, g, calc1)).To(MatchError(ContainSubstring(
					"failed to recompile dependent channel",
				)))

				// calc2's module should be rolled back to its original state
				// since the cascade failed partway through.
				flat = g.CalculateFlat()
				for _, mod := range flat {
					if mod.Channel.Key() == calc2.Key() {
						Expect(mod.WASM).To(Equal(origWASM))
					}
				}
			},
		)
	})

	Describe("A read that a calculation writes later", func() {
		// calculate makes expression the calculation that writes ch.
		calculate := func(ctx SpecContext, ch channel.Channel, expression string) {
			GinkgoHelper()
			c := calculation.Calculation{Output: ch.Key(), Expression: expression}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return creator.Calculation.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
		}

		It("Should not stop the update of another member of the group", func(
			ctx SpecContext,
		) {
			inputs := []channel.Channel{
				{Handle: "later_a", DataType: telem.Int64T, Virtual: true},
				{Handle: "later_x", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Handle: "later_both", Expression: "return later_a + later_x"},
				{Handle: "later_one", Expression: "return later_a"},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(1))
			calculate(ctx, inputs[1], "return later_a * 2")
			setExpression(ctx, &calcs[1], "return later_a * 3")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(1))
		})

		It("Should refuse a calculation that closes a cycle through it", func(
			ctx SpecContext,
		) {
			inputs := []channel.Channel{
				{Handle: "close_x", DataType: telem.Int64T, Virtual: true},
				{Handle: "close_z", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			reader := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle: "close_reader", Expression: "return close_x",
			}))
			Expect(add(ctx, g, reader)).To(Succeed())
			// A save refuses a cycle, but renames can still close one.
			calculate(ctx, inputs[0], "return close_z")
			rename(ctx, inputs[1].Key(), "close_z_old")
			rename(ctx, reader.Key(), "close_z")
			Expect(add(ctx, g, inputs[0])).To(MatchError(graph.ErrCycle))
			Expect(g.CalculateGrouped()).To(HaveLen(1))
		})
	})

	Describe("Error Messages", func() {
		It(
			"Should include channel name in Add compilation errors",
			func(ctx SpecContext) {
				calc := channel.Channel{
					Handle:   "bad_calc_add",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(g.Add(ctx, calc, calculation.Calculation{
					Expression: "return invalid_syntax {{",
				})).To(MatchError(ContainSubstring("bad_calc_add")))
			},
		)

		It(
			"Should include channel name in Update compilation errors",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Handle: "err_base", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "bad_calc_update",
					DataType:   telem.Int64T,
					Expression: "return err_base * 2",
				}))
				Expect(add(ctx, g, calc)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, bases[0].Key(), false)
				})).To(Succeed())
				Expect(
					update(ctx, g, calc),
				).Error().
					To(MatchError(ContainSubstring("bad_calc_update")))
			},
		)

		DescribeTable(
			"Should log a compile error that the caller does not retry",
			func(ctx SpecContext, compileErr error, logged int) {
				ins, logs := ObservedInstrumentation(zapcore.ErrorLevel)
				g = MustSucceed(graph.New(graph.Config{
					Instrumentation: ins,
					Channel:         channelSvc,
					Calculation:     creator.Calculation,
					DB:              db,
					Compile: func(
						context.Context,
						*gorp.DB,
						...compiler.Config,
					) (compiler.Module, error) {
						return compiler.Module{}, compileErr
					},
				}))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "logged_calc_" + uuid.New().String()[:8],
					DataType:   telem.Float64T,
					Expression: "return 1.0",
				}))
				Expect(add(ctx, g, calc)).To(MatchError(compileErr))
				failures := logs.FilterMessage("failed to compile calculated channel")
				Expect(failures.Len()).To(Equal(logged))
			},
			Entry("a compile failure", errors.New("bad expression"), 1),
			Entry("changed lookups", resolver.ErrLookupsChanged, 0),
		)
	})
})
