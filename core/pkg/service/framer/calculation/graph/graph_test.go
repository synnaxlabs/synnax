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
			Framer:  node.Framer,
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
		return channelSvc.NewWriter(tx).Rename(ctx, key, name, false)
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
				{Name: "base1", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc1",
				DataType:   telem.Int64T,
				Expression: "return base1 * 2",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
		})

		It("Should handle nested calculated dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "base2", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc2",
				DataType:   telem.Int64T,
				Expression: "return base2 + 1",
			}))
			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc3",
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
				Name:     "circ_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "circ1",
				DataType:   telem.Int64T,
				Expression: "return circ_base",
			}))
			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "circ2",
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
				{Name: "base3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc4",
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
				{Name: "base4", DataType: telem.Int64T, Virtual: true},
				{Name: "base5", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc5",
					DataType:   telem.Int64T,
					Expression: "return base4 + 1",
				},
				{
					Name:       "calc6",
					DataType:   telem.Int64T,
					Expression: "return base4 * 2",
				},
				{
					Name:       "calc7",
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
				{Name: "splita1", DataType: telem.Int64T, Virtual: true},
				{Name: "splita2", DataType: telem.Int64T, Virtual: true},
				{Name: "splitb1", DataType: telem.Int64T, Virtual: true},
				{Name: "splitb2", DataType: telem.Int64T, Virtual: true},
				{Name: "splitb3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "splitsuma",
					DataType:   telem.Int64T,
					Expression: "return splita1 + splita2",
				},
				{
					Name:       "splitsumb",
					DataType:   telem.Int64T,
					Expression: "return splitb1 + splitb2 + splitb3",
				},
				{
					Name:       "splitest",
					DataType:   telem.Int64T,
					Expression: "return splitsuma + splitsumb",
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
				{Name: "base6", DataType: telem.Int64T, Virtual: true},
				{Name: "base7", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc8",
					DataType:   telem.Int64T,
					Expression: "return base6",
				},
				{
					Name:       "calc9",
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
					Name:     "base_order",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calculations := make([]calctestutil.Calculation, 8)
				for i := range calculations {
					calculations[i] = calctestutil.Calculation{
						Name:       fmt.Sprintf("calc_order_%d", i),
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
					Name:     "base_nested_order",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "calc_nested_order_a",
						DataType:   telem.Int64T,
						Expression: "return base_nested_order",
					},
					{
						Name:       "calc_nested_order_b",
						DataType:   telem.Int64T,
						Expression: "return base_nested_order + 1",
					},
					{
						Name:       "calc_nested_order_c",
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
				Name: name + "_base", DataType: telem.Int64T, Virtual: true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Name: name + "_inner", Expression: "return " + name + "_base + 1"},
				{Name: name + "_outer", Expression: "return " + name + "_inner * 2"},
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
					return channelSvc.NewWriter(tx).Rename(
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
					Name:     "exam_cycle_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{Name: "exam_cycle_1", Expression: "return exam_cycle_base"},
					{Name: "exam_cycle_2", Expression: "return exam_cycle_1"},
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
					Name:       "exam_between_last",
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
				{Name: "flatbase1", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "flat1",
					DataType:   telem.Int64T,
					Expression: "return flatbase1",
				},
				{
					Name:       "flat2",
					DataType:   telem.Int64T,
					Expression: "return flat1 * 2",
				},
				{
					Name:       "flat3",
					DataType:   telem.Int64T,
					Expression: "return flat2 + 1",
				},
			}))
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			flat := g.CalculateFlat()
			Expect(flat).To(HaveLen(3))
			Expect(flat[0].Channel.Name).To(Equal("flat1"))
			Expect(flat[1].Channel.Name).To(Equal("flat2"))
			Expect(flat[2].Channel.Name).To(Equal("flat3"))
		})

		It("Should return independent modules in key order", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "orderbase", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calculations := make([]calctestutil.Calculation, 8)
			for i := range calculations {
				calculations[i] = calctestutil.Calculation{
					Name:       fmt.Sprintf("order%d", i),
					DataType:   telem.Int64T,
					Expression: "return orderbase",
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
				{Name: "base8", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc10",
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
				{Name: "base9", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc11",
					DataType:   telem.Int64T,
					Expression: "return base9",
				},
				{
					Name:       "calc12",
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
				{Name: "base12", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc16",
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
					{Name: "base13", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "calc17",
						DataType:   telem.Int64T,
						Expression: "return base13",
					},
					{
						Name:       "calc18",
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
					{Name: "base14", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "calc19",
						DataType:   telem.Int64T,
						Expression: "return base14",
					},
					{
						Name:       "calc20",
						DataType:   telem.Int64T,
						Expression: "return calc19 + 1",
					},
					{
						Name:       "calc21",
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
				{Name: "base15", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc22",
					DataType:   telem.Int64T,
					Expression: "return base15",
				},
				{
					Name:       "calc23",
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
				{Name: "base16", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc24",
					DataType:   telem.Int64T,
					Expression: "return base16",
				},
				{
					Name:       "calc25",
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
				{Name: "base17", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "calc26",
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
				Name:     "contains_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "contains_calc_a",
					DataType:   telem.Int64T,
					Expression: "return contains_base",
				},
				{
					Name:       "contains_calc_b",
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
				Name:     "contains_removed_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "contains_removed_calc",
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
				{Name: "basekeys_a", DataType: telem.Int64T, Virtual: true},
				{Name: "basekeys_b", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "basekeys_calc_a",
					DataType:   telem.Int64T,
					Expression: "return basekeys_a",
				},
				{
					Name:       "basekeys_calc_b",
					DataType:   telem.Int64T,
					Expression: "return basekeys_b",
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
				{Name: "basekeys_nested", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "basekeys_inner",
				DataType:   telem.Int64T,
				Expression: "return basekeys_nested",
			}))
			outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "basekeys_outer",
				DataType:   telem.Int64T,
				Expression: "return basekeys_inner * 2",
			}))
			Expect(add(ctx, g, outer)).To(Succeed())
			Expect(MustSucceed(g.BaseKeys(outer.Key())).Slice()).
				To(ConsistOf(bases[0].Key()))
		})

		It("Should follow an update to the expression", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "basekeys_old", DataType: telem.Int64T, Virtual: true},
				{Name: "basekeys_new", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "basekeys_updated",
				DataType:   telem.Int64T,
				Expression: "return basekeys_old",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			setExpression(ctx, &calc, "return basekeys_new")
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
				{Name: "base18", DataType: telem.Int64T, Virtual: true},
				{Name: "base19", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc27",
					DataType:   telem.Int64T,
					Expression: "return base18",
				},
				{
					Name:       "calc28",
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
				{Name: "base20", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc29",
					DataType:   telem.Int64T,
					Expression: "return base20",
				},
				{
					Name:       "calc30",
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
				{Name: "base21", DataType: telem.Int64T, Virtual: true},
				{Name: "base22", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "calc31",
					DataType:   telem.Int64T,
					Expression: "return base21",
				},
				{
					Name:       "calc32",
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
					Name: "read_base", DataType: telem.Int64T, Virtual: true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "read_root",
						DataType:   telem.Int64T,
						Expression: "return read_base",
					},
					{
						Name:       "read_direct",
						DataType:   telem.Int64T,
						Expression: "return read_root * 2",
					},
					{
						Name:       "read_through",
						DataType:   telem.Int64T,
						Expression: "return read_direct * 2",
					},
					{
						Name:       "read_other",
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
					{Name: "upbase1", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "upcalc1",
					DataType:   telem.Int64T,
					Expression: "return upbase1 * 2",
				}))
				Expect(add(ctx, g, calc)).To(Succeed())

				setExpression(ctx, &calc, "return upbase1 * 4")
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
				{Name: "upbase2", DataType: telem.Int64T, Virtual: true},
				{Name: "upbase3", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "upcalc2",
				DataType:   telem.Int64T,
				Expression: "return upbase2",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return upbase2 + upbase3")
			Expect(update(ctx, g, calc)).To(Succeed())
			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(2))
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[1].Key())).To(BeTrue())
		})

		It("Should remove old dependencies when updating", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "upbase4", DataType: telem.Int64T, Virtual: true},
				{Name: "upbase5", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "upcalc3",
				DataType:   telem.Int64T,
				Expression: "return upbase4 + upbase5",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return upbase4")
			Expect(update(ctx, g, calc)).To(Succeed())
			baseKeys := g.ConcreteBaseKeys()
			Expect(baseKeys).To(HaveLen(1))
			Expect(baseKeys.Contains(bases[0].Key())).To(BeTrue())
			Expect(baseKeys.Contains(bases[1].Key())).To(BeFalse())
		})

		It("Should change group when base dependencies change", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "upbase6", DataType: telem.Int64T, Virtual: true},
				{Name: "upbase7", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "upcalc4",
					DataType:   telem.Int64T,
					Expression: "return upbase6",
				},
				{
					Name:       "upcalc5",
					DataType:   telem.Int64T,
					Expression: "return upbase7",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(2))

			setExpression(ctx, &calcs[0], "return upbase7")
			Expect(update(ctx, g, calcs[0])).To(Succeed())
			grouped = g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
		})

		It(
			"Should keep a calculation in its group when an update changes no read",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Name: "fitbase1", DataType: telem.Int64T, Virtual: true},
					{Name: "fitbase2", DataType: telem.Int64T, Virtual: true},
					{Name: "fitbase3", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{Name: "fitcalc1", Expression: "return fitbase1 + fitbase2"},
					{Name: "fitcalc2", Expression: "return fitbase1 + fitbase3"},
					{Name: "fitcalc3", Expression: "return fitbase1"},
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
				{Name: "dragbase1", DataType: telem.Int64T, Virtual: true},
				{Name: "dragbase2", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "dragsource",
					DataType:   telem.Int64T,
					Expression: "return dragbase1",
				},
				{
					Name:       "dragdependent",
					DataType:   telem.Int64T,
					Expression: "return dragsource * 2",
				},
				{
					Name:       "dragother",
					DataType:   telem.Int64T,
					Expression: "return dragbase2",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(add(ctx, g, calcs[2])).To(Succeed())
			Expect(g.CalculateGrouped()).To(HaveLen(2))
			setExpression(ctx, &calcs[0], "return dragbase2")
			Expect(update(ctx, g, calcs[0])).To(Succeed())
			grouped := g.CalculateGrouped()
			Expect(grouped).To(HaveLen(1))
			for _, mods := range grouped {
				Expect(mods).To(HaveLen(3))
			}
		})

		It("Should preserve reference counts after update", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "upbase8", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "upcalc6",
				DataType:   telem.Int64T,
				Expression: "return upbase8",
			}))
			Expect(add(ctx, g, calc)).To(Succeed())
			Expect(add(ctx, g, calc)).To(Succeed())

			setExpression(ctx, &calc, "return upbase8 * 3")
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
					{Name: "upbase9", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "upcalc7",
						DataType:   telem.Int64T,
						Expression: "return upbase9 * 2",
					},
					{
						Name:       "upcalc8",
						DataType:   telem.Int64T,
						Expression: "return upbase9",
					},
				}))
				Expect(add(ctx, g, calcs[1])).To(Succeed())

				setExpression(ctx, &calcs[1], "return upcalc7 + 1")
				Expect(update(ctx, g, calcs[1])).To(Succeed())
				flat := g.CalculateFlat()
				Expect(flat).To(HaveLen(2))
				Expect(flat[0].Channel.Name).To(Equal("upcalc7"))
				Expect(flat[1].Channel.Name).To(Equal("upcalc8"))
			},
		)

		It("Should clean up orphaned calculated dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "upbase10", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "upcalc9",
					DataType:   telem.Int64T,
					Expression: "return upbase10 * 2",
				},
				{
					Name:       "upcalc10",
					DataType:   telem.Int64T,
					Expression: "return upcalc9 + 1",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			calcKeys := g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(2))

			setExpression(ctx, &calcs[1], "return upbase10")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			calcKeys = g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(1))
			Expect(calcKeys.Contains(calcs[1].Key())).To(BeTrue())
			Expect(calcKeys.Contains(calcs[0].Key())).To(BeFalse())
		})

		It("Should fail to update non-existent channel", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "nonexistent",
				DataType:   telem.Int64T,
				Expression: "return 1 + 1",
			}))
			Expect(update(ctx, g, calc)).To(MatchError(query.ErrNotFound))
		})

		It("Should detect circular dependency during update", func(ctx SpecContext) {
			bases := []channel.Channel{
				{Name: "upbase12", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "upcirc1",
					DataType:   telem.Int64T,
					Expression: "return upbase12",
				},
				{
					Name:       "upcirc2",
					DataType:   telem.Int64T,
					Expression: "return upcirc1",
				},
			}))
			Expect(add(ctx, g, calcs[0])).To(Succeed())
			Expect(add(ctx, g, calcs[1])).To(Succeed())

			rename(ctx, bases[0].Key(), "upbase12_old")
			rename(ctx, calcs[1].Key(), "upbase12")
			Expect(update(ctx, g, calcs[0])).To(MatchError(graph.ErrCycle))
		})

		It("Should refuse a read of a dependent that waits for its own update", func(
			ctx SpecContext,
		) {
			raw := channel.Channel{
				Name:     "swap_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &raw)
			})).To(Succeed())
			low := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "swap_low",
				Expression: "return swap_raw * 2.0",
			}))
			high := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "swap_high",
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
				Name:     "via_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &raw)
			})).To(Succeed())
			low := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "via_low",
				Expression: "return via_raw * 2.0",
			}))
			high := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "via_high",
				Expression: "return f64(via_low) * 2.0",
			}))
			Expect(add(ctx, g, low)).To(Succeed())
			Expect(add(ctx, g, high)).To(Succeed())
			// low now reads high through mid, which the graph does not hold yet.
			setExpression(ctx, &high, "return via_raw")
			mid := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "via_mid",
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
				{Name: "gone_a", DataType: telem.Int64T, Virtual: true},
				{Name: "gone_x", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Name: "gone_both", Expression: "return gone_a + gone_x"},
				{Name: "gone_one", Expression: "return gone_a"},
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
				{Name: "upbase13", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{
					Name:       "upcalc11",
					DataType:   telem.Int64T,
					Expression: "return upbase13 * 2",
				},
				{
					Name:       "upcalc12",
					DataType:   telem.Int64T,
					Expression: "return upcalc11 + 1",
				},
				{
					Name:       "upcalc13",
					DataType:   telem.Int64T,
					Expression: "return upcalc11 * 3",
				},
			}))
			Expect(add(ctx, g, calcs[1])).To(Succeed())
			Expect(add(ctx, g, calcs[2])).To(Succeed())

			calcKeys := g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(3))

			setExpression(ctx, &calcs[1], "return upbase13")
			Expect(update(ctx, g, calcs[1])).To(Succeed())
			calcKeys = g.CalculatedKeys()
			Expect(calcKeys).To(HaveLen(3))
			Expect(calcKeys.Contains(calcs[0].Key())).To(BeTrue())
		})
		It(
			"Should recompile downstream calcs when upstream DataType changes",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Name:     "cascade_raw",
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "cascade_calc1",
					DataType:   telem.Float32T,
					Expression: "return f32(cascade_raw * 1)",
				}))

				calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "cascade_calc2",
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
					{Name: prefix + "_a", DataType: telem.Int64T},
					{Name: prefix + "_b", DataType: telem.Int64T},
					{Name: prefix + "_v", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
				})).To(Succeed())
				upstream := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_up",
					Expression: "return " + prefix + "_a",
				}))
				mid := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_mid",
					Expression: "return " + prefix + "_up * 2",
				}))
				down := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_down",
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
					Name:     "chain3_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "chain3_c1",
					DataType:   telem.Float64T,
					Expression: "return chain3_raw + 1.0",
				}))

				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "chain3_c2",
					DataType:   telem.Float64T,
					Expression: "return chain3_c1 + 2.0",
				}))

				calc3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "chain3_c3",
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
					Name:     "diamond_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())

				left := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "diamond_left",
					DataType:   telem.Float64T,
					Expression: "return diamond_raw * 2.0",
				}))

				right := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "diamond_right",
					DataType:   telem.Float64T,
					Expression: "return diamond_raw * 3.0",
				}))

				bottom := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "diamond_bottom",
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
					Name:     "rollback_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())
				parent := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "rollback_parent",
					DataType:   telem.Float64T,
					Expression: "return rollback_raw * 2.0",
				}))
				child := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "rollback_child",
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
					Name:     "lone_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "lone_calc",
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
					Name:     "atomic_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())
				deps := make([]channel.Channel, 2)
				for i, calc := range []calctestutil.Calculation{
					{
						Name:       "atomic_a",
						DataType:   telem.Float64T,
						Expression: "return atomic_raw * 2.0",
					},
					{
						Name:       "atomic_b",
						DataType:   telem.Float64T,
						Expression: "return atomic_raw * 3.0",
					},
				} {
					deps[i] = MustSucceed(creator.Create(ctx, calc))
				}
				sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "atomic_sum",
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
				Name:     "nocascade_raw",
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &raw)
			})).To(Succeed())

			calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "nocascade_c1",
				DataType:   telem.Float64T,
				Expression: "return nocascade_raw + 1.0",
			}))

			calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "nocascade_c2",
				DataType:   telem.Float64T,
				Expression: "return nocascade_c1 + 2.0",
			}))

			Expect(add(ctx, g, calc2)).To(Succeed())
			Expect(g.CalculateFlat()).To(HaveLen(2))

			// Change calc1's expression but keep the same DataType.
			// This should NOT trigger cascade recompilation.
			setExpression(ctx, &calc1, "return nocascade_raw + 99.0")
			Expect(update(ctx, g, calc1)).To(Succeed())
			Expect(g.CalculateFlat()).To(HaveLen(2))
		})
		It(
			"Should rollback dependent modules on mid-chain compile failure",
			func(ctx SpecContext) {
				raw := channel.Channel{
					Name:     "rb_raw",
					DataType: telem.Float64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &raw)
				})).To(Succeed())

				calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "rb_c1",
					DataType:   telem.Float64T,
					Expression: "return rb_raw + 1.0",
				}))

				// calc2 uses an explicit cast, so it compiles regardless of
				// calc1's type. Its output is always f64.
				calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "rb_c2",
					DataType:   telem.Float64T,
					Expression: "return f64(rb_c1)",
				}))

				// calc3 references both calc1 and calc2 without casting.
				// When calc1 is f64, this is f64+f64 which works. When calc1
				// changes to i64, this becomes i64+f64 which fails.
				calc3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "rb_c3",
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
				{Name: "later_a", DataType: telem.Int64T, Virtual: true},
				{Name: "later_x", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
				{Name: "later_both", Expression: "return later_a + later_x"},
				{Name: "later_one", Expression: "return later_a"},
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
				{Name: "close_x", DataType: telem.Int64T, Virtual: true},
				{Name: "close_z", DataType: telem.Int64T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &inputs)
			})).To(Succeed())
			reader := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "close_reader", Expression: "return close_x",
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
					Name:     "bad_calc_add",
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
					{Name: "err_base", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "bad_calc_update",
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
					Name:       "logged_calc_" + uuid.New().String()[:8],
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
