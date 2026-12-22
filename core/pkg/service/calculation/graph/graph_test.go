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
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	graph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db         *gorp.DB
	statusSvc  *status.Service
	channelSvc *channel.Service
	groupSvc   *group.Service
	creator    calctestutil.Creator
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	groupSvc = channeltestutil.OpenGroups(ctx, node.DB)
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

func openGraph(ctx context.Context) *graph.Graph {
	GinkgoHelper()
	return MustOpen(graph.Open(ctx, graph.Config{
		DB:          db,
		Channel:     channelSvc,
		Calculation: creator.Calculation,
		Status:      statusSvc,
		Group:       groupSvc,
	}))
}

func fetchStatus(ctx context.Context, key channel.Key) (calculation.Status, bool) {
	c, err := creator.CalculationOf(ctx, key)
	if err != nil {
		return calculation.Status{}, false
	}
	var statuses []calculation.Status
	err = statusSvc.NewRetrieve[struct{}]().
		Where(status.MatchOwners[struct{}](calculation.ResourceID(c.Key))).
		Entries(&statuses).
		Exec(ctx, db)
	if err != nil || len(statuses) == 0 {
		return calculation.Status{}, false
	}
	return statuses[0], true
}

func expectStatus(ctx context.Context, key channel.Key) calculation.Status {
	GinkgoHelper()
	var result calculation.Status
	Eventually(func() bool {
		s, ok := fetchStatus(ctx, key)
		if ok && s.Variant == status.VariantError {
			result = s
			return true
		}
		return false
	}, 2*time.Second, 10*time.Millisecond).Should(BeTrue(),
		"expected error status for channel %d", key)
	return result
}

// expectInfo returns the status of the calculation that writes the channel with key
// once the Graph gives it a status of variant info.
func expectInfo(ctx context.Context, key channel.Key) calculation.Status {
	GinkgoHelper()
	var s calculation.Status
	Eventually(func(g Gomega) {
		var ok bool
		s, ok = fetchStatus(ctx, key)
		g.Expect(ok).To(BeTrue())
		g.Expect(s.Variant).To(Equal(status.VariantInfo))
	}).WithTimeout(2 * time.Second).Should(Succeed())
	return s
}

// settle returns once the Graph has reconciled each change committed before it: the
// Graph reconciles changes in commit order, so the error status of a calculation broken
// after them comes last.
func settle(ctx context.Context, name string) {
	GinkgoHelper()
	expectStatus(ctx, createBrokenCalc(ctx, name, name+"_dep").Key())
}

// eventuallyExpectNoStatus asserts that the calculated channel identified by key
// settles with no error status. The graph observes channel changes through an
// asynchronous, buffered observable, so it may transiently publish a status for an
// intermediate state — for example, an update event whose expression still references a
// dependency that a later, not-yet-processed event removes — before it catches up and
// clears it. The assertion therefore polls until the status has settled to absent
// rather than reading it once; a status that never clears still fails the spec.
func eventuallyExpectNoStatus(ctx context.Context, key channel.Key) {
	GinkgoHelper()
	Eventually(func() bool {
		_, ok := fetchStatus(ctx, key)
		return ok
	}, 2*time.Second, 10*time.Millisecond).Should(BeFalse(),
		"expected status to be cleared for channel %d", key)
}

// expressionOf returns the expression of the calculation that writes the channel with
// key, which a report of its runtime names.
func expressionOf(ctx context.Context, key channel.Key) string {
	GinkgoHelper()
	return MustSucceed(creator.CalculationOf(ctx, key)).Expression
}

// setExpression applies a set of the expression of the calculated channel with key.
func setExpression(ctx context.Context, key channel.Key, expr string) {
	GinkgoHelper()
	Expect(
		creator.Apply(
			ctx,
			key,
			calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expr},
			),
		),
	).To(Succeed())
}

func retrieveChannelDataType(ctx context.Context, key channel.Key) telem.DataType {
	GinkgoHelper()
	var ch channel.Channel
	Expect(
		channelSvc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, db),
	).To(Succeed())
	return ch.DataType
}

// createBrokenCalc creates a calculated channel referencing depName, then deletes
// depName, leaving the channel with an unresolvable reference — the way a calculated
// channel actually becomes invalid at rest (an upstream channel is deleted). Strict
// creation forbids creating a channel against a name that never existed, so tests
// reproduce broken channels this way. Callers can recreate depName (see createDep) to
// heal it.
func createBrokenCalc(ctx context.Context, name, depName string) channel.Channel {
	GinkgoHelper()
	createDep(ctx, depName)
	calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
		Name: name, DataType: telem.Int64T,
		Expression: "return " + depName + " + 1",
	}))
	deleteDep(ctx, depName)
	return calc
}

// createDep creates (or recreates) a virtual Int64 base channel with the given name.
func createDep(ctx context.Context, depName string) channel.Channel {
	GinkgoHelper()
	dep := channel.Channel{Name: depName, DataType: telem.Int64T, Virtual: true}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &dep)
	})).To(Succeed())
	return dep
}

// deleteDep deletes the base channel with the given name.
func deleteDep(ctx context.Context, depName string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).DeleteManyByNames(ctx, []string{depName}, false)
	})).To(Succeed())
}

// batchWrites reports whether the change batch creates or updates a channel with the
// given name.
func batchWrites(r graph.Changes, name string) bool {
	for c := range r {
		if c.Kind != gorp.ChangeDelete && c.Value.Name == name {
			return true
		}
	}
	return false
}

// batchRestores reports whether the change batch creates or updates a channel with the
// name of prev under a different key.
func batchRestores(r graph.Changes, prev channel.Channel) bool {
	for c := range r {
		if c.Kind != gorp.ChangeDelete && c.Value.Name == prev.Name &&
			c.Key != prev.Key() {
			return true
		}
	}
	return false
}

// createStoredCalc stores output and a calculation of expression that writes it
// straight to db, past the compile of a save, as a shipped Core could leave them.
func createStoredCalc(
	ctx context.Context,
	output channel.Channel,
	expression string,
) channel.Channel {
	GinkgoHelper()
	Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
		Entry(&output).
		Exec(ctx, db)).To(Succeed())
	Expect(gorp.NewCreate[calculation.Key, *calculation.Calculation]().
		Entry(&calculation.Calculation{
			Key:        uuid.New(),
			Output:     output.Key(),
			Expression: expression,
		}).
		Exec(ctx, db)).To(Succeed())
	return output
}

// makeStale overwrites the stored DataType of an existing channel with a wrong value,
// without analysis, so the graph has something to repair. It mirrors how a stored
// DataType drifts from what a calculated channel's expression now infers.
func makeStale(ctx context.Context, ch channel.Channel, stale telem.DataType) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), stale)
	})).To(Succeed())
}

var _ = Describe("Graph", func() {
	Describe("Open / Hydration", func() {
		It(
			"Should open successfully with no calculated channels",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Name: "hy_base1", DataType: telem.Int64T, Virtual: true},
					{Name: "hy_base2", DataType: telem.Float64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				openGraph(ctx)
			},
		)

		It(
			"Should open with a valid calculated channel and set no status",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "hy_valid_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_valid_calc", DataType: telem.Int64T,
					Expression: "return hy_valid_base * 2",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)

		It(
			"Should set error status for an invalid expression at open",
			func(ctx SpecContext) {
				// A syntax error cannot exist at rest under strict creation; the
				// graph's handling of an invalid expression is exercised via an
				// unresolvable reference (a dependency deleted after the calc was
				// created). Syntax-error analysis itself is covered by the analyzer and
				// compiler suites.
				calc := createBrokenCalc(ctx, "hy_invalid", "hy_invalid_dep")
				openGraph(ctx)
				expectStatus(ctx, calc.Key())
			},
		)

		It(
			"Should set error status for an unresolvable reference",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name: "hy_unresolvable_base", DataType: telem.Int64T, Virtual: true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_unresolvable", DataType: telem.Int64T,
					Expression: "return hy_unresolvable_base * 2",
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
				})).To(Succeed())
				openGraph(ctx)
				expectStatus(ctx, calc.Key())
			},
		)

		It(
			"Should handle a mix of valid and invalid calculated channels",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "hy_mix_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calcOk := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_mix_ok", DataType: telem.Int64T,
					Expression: "return hy_mix_base + 1",
				}))
				calcBad := createBrokenCalc(ctx, "hy_mix_bad", "hy_mix_bad_dep")
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calcOk.Key())
				expectStatus(ctx, calcBad.Key())
			},
		)

		It(
			"Should handle an orphan calculated channel with no dependencies",
			func(ctx SpecContext) {
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_orphan", DataType: telem.Int64T,
					Expression: "return 42",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)

		Context("Dependency Topologies", func() {
			It("Should hydrate a diamond dependency graph", func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "hy_dia_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calcB := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_dia_b", DataType: telem.Int64T,
					Expression: "return hy_dia_base + 1",
				}))
				calcC := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_dia_c", DataType: telem.Int64T,
					Expression: "return hy_dia_base * 2",
				}))
				calcA := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_dia_a", DataType: telem.Int64T,
					Expression: "return hy_dia_b + hy_dia_c",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calcA.Key())
				eventuallyExpectNoStatus(ctx, calcB.Key())
				eventuallyExpectNoStatus(ctx, calcC.Key())
			})

			It("Should hydrate a deep chain (4 levels)", func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "hy_deep_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				c1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_deep_c1", DataType: telem.Int64T,
					Expression: "return hy_deep_base + 1",
				}))
				c2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_deep_c2", DataType: telem.Int64T,
					Expression: "return hy_deep_c1 + 1",
				}))
				c3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_deep_c3", DataType: telem.Int64T,
					Expression: "return hy_deep_c2 + 1",
				}))
				c4 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_deep_c4", DataType: telem.Int64T,
					Expression: "return hy_deep_c3 + 1",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, c1.Key())
				eventuallyExpectNoStatus(ctx, c2.Key())
				eventuallyExpectNoStatus(ctx, c3.Key())
				eventuallyExpectNoStatus(ctx, c4.Key())
			})

			It("Should hydrate a fan-out topology", func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "hy_fan_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				c1 := calctestutil.Calculation{
					Name: "hy_fan_c1", DataType: telem.Int64T,
					Expression: "return hy_fan_base + 1",
				}
				c2 := calctestutil.Calculation{
					Name: "hy_fan_c2", DataType: telem.Int64T,
					Expression: "return hy_fan_base * 2",
				}
				c3 := calctestutil.Calculation{
					Name: "hy_fan_c3", DataType: telem.Int64T,
					Expression: "return hy_fan_base - 1",
				}
				calcs := MustSucceed(creator.CreateMany(
					ctx,
					[]calctestutil.Calculation{c1, c2, c3},
				))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calcs[0].Key())
				eventuallyExpectNoStatus(ctx, calcs[1].Key())
				eventuallyExpectNoStatus(ctx, calcs[2].Key())
			})

			It("Should hydrate a fan-in topology", func(ctx SpecContext) {
				bases := []channel.Channel{
					{Name: "hy_fin_b1", DataType: telem.Int64T, Virtual: true},
					{Name: "hy_fin_b2", DataType: telem.Int64T, Virtual: true},
					{Name: "hy_fin_b3", DataType: telem.Int64T, Virtual: true},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "hy_fin_calc", DataType: telem.Int64T,
					Expression: "return hy_fin_b1 + hy_fin_b2 + hy_fin_b3",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calc.Key())
			})
		})

		Context("DataType Repair", func() {
			It(
				"Should not repair when DataType already matches",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "hy_norep_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "hy_norep_calc", DataType: telem.Int64T,
						Expression: "return hy_norep_base + 1",
					}))
					openGraph(ctx)
					Expect(
						retrieveChannelDataType(ctx, calc.Key()),
					).To(Equal(telem.Int64T))
				},
			)

			It(
				"Should derive the DataType of a stored channel that has none",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "hy_untyped_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					untyped := createStoredCalc(ctx, channel.Channel{
						Name:        "hy_untyped_calc",
						Leaseholder: node.KeyFree,
						LocalKey:    9101,
						Virtual:     true,
					}, "return hy_untyped_base + 1")
					openGraph(ctx)
					Expect(
						retrieveChannelDataType(ctx, untyped.Key()),
					).To(Equal(telem.Int64T))
				},
			)

			It(
				"Should give an error status to a stored channel that returns no value",
				func(ctx SpecContext) {
					untyped := createStoredCalc(ctx, channel.Channel{
						Name:        "hy_novalue_calc",
						Leaseholder: node.KeyFree,
						LocalKey:    9102,
						Virtual:     true,
					}, "1 + 1")
					openGraph(ctx)
					Expect(expectStatus(ctx, untyped.Key()).Description).
						To(ContainSubstring("returns no value"))
					Expect(
						retrieveChannelDataType(ctx, untyped.Key()),
					).To(Equal(telem.DataType("")))
				},
			)

			It(
				"Should repair a stale DataType during hydration",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "hy_rep_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "hy_rep_calc",
						DataType:   telem.Int64T,
						Expression: "return hy_rep_base + 1",
					}))
					makeStale(ctx, calc, telem.Float32T)
					Expect(
						retrieveChannelDataType(ctx, calc.Key()),
					).To(Equal(telem.Float32T))
					openGraph(ctx)
					Expect(
						retrieveChannelDataType(ctx, calc.Key()),
					).To(Equal(telem.Int64T))
				},
			)

			It(
				"Should derive a missing DataType during hydration",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "hy_missing_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "hy_missing_calc",
						Expression: "return hy_missing_base + 1",
					}))
					// A shipped Core could store a calculated channel with no type.
					calc.DataType = ""
					Expect(gorp.NewCreate[channel.Key, *channel.Channel]().
						Entry(&calc).
						Exec(ctx, db)).To(Succeed())
					Expect(retrieveChannelDataType(ctx, calc.Key())).To(BeEmpty())
					openGraph(ctx)
					Expect(
						retrieveChannelDataType(ctx, calc.Key()),
					).To(Equal(telem.Int64T))
				},
			)

			It(
				"Should repair cascaded DataType when a dependent has a lower key than its dependency",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "hy_ooo_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())

					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "hy_ooo_c1",
						DataType:   telem.Int64T,
						Expression: "return hy_ooo_base + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "hy_ooo_c2",
						DataType:   telem.Int64T,
						Expression: "return hy_ooo_c1 + 1",
					}))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, calc1.Key(), false)
					})).To(Succeed())
					calc1 = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "hy_ooo_c1",
						DataType:   telem.Int64T,
						Expression: "return hy_ooo_base + 1",
					}))

					Expect(calc2.Key()).To(BeNumerically("<", calc1.Key()))
					makeStale(ctx, calc1, telem.Float32T)
					makeStale(ctx, calc2, telem.Float32T)
					Expect(
						retrieveChannelDataType(ctx, calc1.Key()),
					).To(Equal(telem.Float32T))
					Expect(
						retrieveChannelDataType(ctx, calc2.Key()),
					).To(Equal(telem.Float32T))

					openGraph(ctx)

					Expect(
						retrieveChannelDataType(ctx, calc1.Key()),
					).To(Equal(telem.Int64T))
					Expect(
						retrieveChannelDataType(ctx, calc2.Key()),
					).To(Equal(telem.Int64T))
				},
			)
		})
	})

	Describe("Reactive Change Handling", func() {
		Context("Creating Channels", func() {
			It("Should inspect a new valid calculated channel", func(ctx SpecContext) {
				openGraph(ctx)
				base := channel.Channel{
					Name:     "rc_create_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_create_calc", DataType: telem.Int64T,
					Expression: "return rc_create_base + 1",
				}))
				eventuallyExpectNoStatus(ctx, calc.Key())
			})

			It(
				"Should set error status for a newly-invalidated calculated channel",
				func(ctx SpecContext) {
					openGraph(ctx)
					calc := createBrokenCalc(ctx, "rc_create_bad", "rc_create_bad_dep")
					expectStatus(ctx, calc.Key())
				},
			)

			It(
				"Should handle incrementally building a chain after graph open",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_chain_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_chain_c1", DataType: telem.Int64T,
						Expression: "return rc_chain_base + 1",
					}))
					eventuallyExpectNoStatus(ctx, calc1.Key())
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_chain_c2", DataType: telem.Int64T,
						Expression: "return rc_chain_c1 * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc2.Key())
				},
			)

			It(
				"Should process a batch CreateMany in a single handleChanges call",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_batch_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calcs := MustSucceed(
						creator.CreateMany(ctx, []calctestutil.Calculation{
							{
								Name:       "rc_batch_c1",
								DataType:   telem.Int64T,
								Expression: "return rc_batch_base + 1",
							},
							{
								Name:       "rc_batch_c2",
								DataType:   telem.Int64T,
								Expression: "return rc_batch_base * 2",
							},
							{
								Name:       "rc_batch_c3",
								DataType:   telem.Int64T,
								Expression: "return rc_batch_base - 1",
							},
						}),
					)
					eventuallyExpectNoStatus(ctx, calcs[0].Key())
					eventuallyExpectNoStatus(ctx, calcs[1].Key())
					eventuallyExpectNoStatus(ctx, calcs[2].Key())
				},
			)
		})

		Context("Deleting Channels", func() {
			It(
				"Should set error status when a base dependency is deleted",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_del_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_calc", DataType: telem.Int64T,
						Expression: "return rc_del_base + 1",
					}))
					eventuallyExpectNoStatus(ctx, calc.Key())

					By("Deleting the base dependency")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
					})).
						To(Succeed())
					expectStatus(ctx, calc.Key())
				},
			)

			It(
				"Should set error on downstream calc when intermediate calc is deleted",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_del_mid_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_mid_c1", DataType: telem.Int64T,
						Expression: "return rc_del_mid_base + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_mid_c2", DataType: telem.Int64T,
						Expression: "return rc_del_mid_c1 * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())

					By("Deleting the intermediate calculated channel")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, calc1.Key(), false)
					})).To(Succeed())
					expectStatus(ctx, calc2.Key())
				},
			)

			It(
				"Should leave upstream unaffected when a leaf calc is deleted",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_del_leaf_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_leaf_c1", DataType: telem.Int64T,
						Expression: "return rc_del_leaf_base + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_leaf_c2", DataType: telem.Int64T,
						Expression: "return rc_del_leaf_c1 * 2",
					}))

					By("Deleting the leaf calc")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, calc2.Key(), false)
					})).To(Succeed())
					eventuallyExpectNoStatus(ctx, calc1.Key())
				},
			)

			It(
				"Should not cascade invalidity through reconcileQueued in a diamond",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_del_dia_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calcB := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_dia_b", DataType: telem.Int64T,
						Expression: "return rc_del_dia_base + 1",
					}))
					calcC := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_dia_c", DataType: telem.Int64T,
						Expression: "return rc_del_dia_base * 2",
					}))
					calcA := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_del_dia_a", DataType: telem.Int64T,
						Expression: "return rc_del_dia_b + rc_del_dia_c",
					}))
					eventuallyExpectNoStatus(ctx, calcA.Key())

					By("Deleting the shared base dependency")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
					})).To(Succeed())

					By("Verifying calc_b and calc_c get error statuses")
					expectStatus(ctx, calcB.Key())
					expectStatus(ctx, calcC.Key())

					By("Verifying calc_a does NOT get error status because " +
						"reconcileQueued continues without enqueueing dependents on error")
					eventuallyExpectNoStatus(ctx, calcA.Key())
				},
			)
		})

		Context("Updating Channels", func() {
			It("Should clear the error of a calculation when the type error of the "+
				"calculation it reads heals", func(ctx SpecContext) {
				openGraph(ctx)
				createDep(ctx, "heal_x")
				createDep(ctx, "heal_y")
				f := channel.Channel{
					Name:     "heal_f",
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &f)
				})).To(Succeed())
				up := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "heal_up", DataType: telem.Int64T,
					Expression: "return heal_x",
				}))
				down := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "heal_down", DataType: telem.Int64T,
					Expression: "return heal_up + heal_y",
				}))
				eventuallyExpectNoStatus(ctx, down.Key())
				setExpression(ctx, up.Key(), "return heal_f")
				expectStatus(ctx, down.Key())
				setExpression(ctx, up.Key(), "return heal_x")
				eventuallyExpectNoStatus(ctx, down.Key())
			})

			It(
				"Should update deps when expression changes to use a different base",
				func(ctx SpecContext) {
					openGraph(ctx)
					base1 := channel.Channel{
						Name:     "rc_upd_b1",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					base2 := channel.Channel{
						Name:     "rc_upd_b2",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base1)
					})).To(Succeed())
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base2)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_upd_calc", DataType: telem.Int64T,
						Expression: "return rc_upd_b1 + 1",
					}))
					eventuallyExpectNoStatus(ctx, calc.Key())

					By("Updating expression to use a different base")
					setExpression(ctx, calc.Key(), "return rc_upd_b2 * 2")
					picked := expectInfo(ctx, calc.Key())
					Expect(picked.Message).To(Equal("Primary input changed"))
					Expect(picked.Description).To(Equal("The expression no longer " +
						"reads rc_upd_b1, so rc_upd_b2 is the primary input now."))

					By("Verifying old base deletion does not affect calc")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base1.Key(), false)
					})).To(Succeed())
					settle(ctx, "rc_upd_settle")
					Expect(expectInfo(ctx, calc.Key())).To(Equal(picked))

					By("Verifying new base deletion does affect calc")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base2.Key(), false)
					})).To(Succeed())
					expectStatus(ctx, calc.Key())
				},
			)

			It(
				"Should set error status when a dependency is removed",
				func(ctx SpecContext) {
					openGraph(ctx)
					createDep(ctx, "rc_upd_bad_base")
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_upd_bad_calc", DataType: telem.Int64T,
						Expression: "return rc_upd_bad_base + 1",
					}))
					eventuallyExpectNoStatus(ctx, calc.Key())

					By("Removing the dependency so the expression no longer resolves")
					deleteDep(ctx, "rc_upd_bad_base")
					expectStatus(ctx, calc.Key())
				},
			)

			It(
				"Should clear error status when a broken dependency is restored",
				func(ctx SpecContext) {
					openGraph(ctx)
					calc := createBrokenCalc(ctx, "rc_upd_fix", "rc_fix_missing_dep")
					expectStatus(ctx, calc.Key())

					By("Recreating the missing dependency")
					createDep(ctx, "rc_fix_missing_dep")
					eventuallyExpectNoStatus(ctx, calc.Key())
				},
			)
		})

		Context("Cascading Reconciliation", func() {
			It(
				"Should not cascade invalidity from reconcileQueued to further dependents",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_cas_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_cas_c1", DataType: telem.Int64T,
						Expression: "return rc_cas_base + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_cas_c2", DataType: telem.Int64T,
						Expression: "return rc_cas_c1 * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())

					By("Deleting the base. calc1 becomes invalid. " +
						"calc2 should NOT get error because reconcileQueued " +
						"does not enqueue dependents when a node errors")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
					})).To(Succeed())
					expectStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())
				},
			)

			It("Should cascade deletion through a long chain", func(ctx SpecContext) {
				openGraph(ctx)
				base := channel.Channel{
					Name:     "rc_long_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				c1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_long_c1", DataType: telem.Int64T,
					Expression: "return rc_long_base + 1",
				}))
				c2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_long_c2", DataType: telem.Int64T,
					Expression: "return rc_long_c1 + 1",
				}))
				c3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_long_c3", DataType: telem.Int64T,
					Expression: "return rc_long_c2 + 1",
				}))
				c4 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_long_c4", DataType: telem.Int64T,
					Expression: "return rc_long_c3 + 1",
				}))

				By("Deleting c2 from the middle of the chain")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, c2.Key(), false)
				})).To(Succeed())

				By("c1 is upstream and unaffected")
				eventuallyExpectNoStatus(ctx, c1.Key())

				By("c3 depends on c2 which is gone, so it gets error")
				expectStatus(ctx, c3.Key())

				By("c4 does not get error because reconcileQueued does not " +
					"cascade invalidity from c3's failure")
				eventuallyExpectNoStatus(ctx, c4.Key())
			})

			It(
				"Should re-inspect dependents when a calculated channel is updated",
				func(ctx SpecContext) {
					openGraph(ctx)
					base := channel.Channel{
						Name:     "rc_reins_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_reins_c1", DataType: telem.Int64T,
						Expression: "return rc_reins_base + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_reins_c2", DataType: telem.Int64T,
						Expression: "return rc_reins_c1 * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())

					By(
						"Updating calc1 expression - calc2 should be re-inspected via BFS",
					)
					setExpression(ctx, calc1.Key(), "return rc_reins_base + 100")
					eventuallyExpectNoStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())
				},
			)
		})

		Context("DataType Persistence", func() {
			It(
				"Should persist DataType changes to the DB when a dependency type changes",
				func(ctx SpecContext) {
					openGraph(ctx)

					By("Creating a base channel and a calc that depends on it")
					base := channel.Channel{
						Name:     "rc_dtp_base",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_dtp_calc", DataType: telem.Float32T,
						Expression: "return rc_dtp_base * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc.Key())

					By("Updating the calc expression to return a different type")
					setExpression(ctx, calc.Key(), "return i64(rc_dtp_base)")
					eventuallyExpectNoStatus(ctx, calc.Key())

					By("Verifying the DataType was persisted to the DB")
					Eventually(func() telem.DataType {
						return retrieveChannelDataType(ctx, calc.Key())
					}, 2*time.Second, 10*time.Millisecond).Should(Equal(telem.Int64T))
				},
			)

			It(
				"Should persist cascaded DataType changes through a chain",
				func(ctx SpecContext) {
					openGraph(ctx)

					By("Building a chain: base -> calc1 -> calc2")
					base := channel.Channel{
						Name:     "rc_dtpc_base",
						DataType: telem.Float32T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_dtpc_c1", DataType: telem.Float32T,
						Expression: "return rc_dtpc_base * 2",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "rc_dtpc_c2", DataType: telem.Float32T,
						Expression: "return rc_dtpc_c1 + 1",
					}))

					By(
						"Updating calc1 to return a different type, which should cascade to calc2",
					)
					setExpression(ctx, calc1.Key(), "return i64(rc_dtpc_base)")

					By("Verifying calc1 DataType was persisted")
					Eventually(func() telem.DataType {
						return retrieveChannelDataType(ctx, calc1.Key())
					}, 2*time.Second, 10*time.Millisecond).Should(Equal(telem.Int64T))

					By("Verifying calc2 DataType was also updated via cascade")
					Eventually(func() telem.DataType {
						return retrieveChannelDataType(ctx, calc2.Key())
					}, 2*time.Second, 10*time.Millisecond).Should(Equal(telem.Int64T))
				},
			)
		})

		Context("Unresolved Name Auto-Heal", func() {
			It(
				"Should auto-fix a broken calc when its deleted dependency is recreated",
				func(ctx SpecContext) {
					openGraph(ctx)
					calc := createBrokenCalc(ctx, "rc_unres_calc", "rc_unres_missing")
					expectStatus(ctx, calc.Key())

					By("Recreating the previously deleted dependency")
					createDep(ctx, "rc_unres_missing")

					By("Verifying calc is auto-fixed")
					eventuallyExpectNoStatus(ctx, calc.Key())
				},
			)

			It(
				"Should auto-fix multiple calcs waiting on the same restored name",
				func(ctx SpecContext) {
					openGraph(ctx)
					createDep(ctx, "rc_unres_shared_dep")
					calc1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "rc_unres_multi_c1",
						DataType:   telem.Int64T,
						Expression: "return rc_unres_shared_dep + 1",
					}))
					calc2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "rc_unres_multi_c2",
						DataType:   telem.Int64T,
						Expression: "return rc_unres_shared_dep * 2",
					}))

					By("Deleting the shared dependency so both calcs break")
					deleteDep(ctx, "rc_unres_shared_dep")
					expectStatus(ctx, calc1.Key())
					expectStatus(ctx, calc2.Key())

					By("Recreating the shared dependency")
					createDep(ctx, "rc_unres_shared_dep")

					By("Both calcs should auto-heal")
					eventuallyExpectNoStatus(ctx, calc1.Key())
					eventuallyExpectNoStatus(ctx, calc2.Key())
				},
			)

			It(
				"Should auto-fix a calc when a deleted calculated dependency is recreated",
				func(ctx SpecContext) {
					openGraph(ctx)
					createDep(ctx, "rc_unres_calc_dep_base")
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "rc_unres_calc_dep",
						Expression: "return rc_unres_calc_dep_base * 2",
					}))
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "rc_unres_calc_dep_top",
						Expression: "return rc_unres_calc_dep + 1",
					}))

					By("Deleting the calculated dependency")
					deleteDep(ctx, "rc_unres_calc_dep")
					expectStatus(ctx, calc.Key())

					By("Recreating the calculated dependency")
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "rc_unres_calc_dep",
						Expression: "return rc_unres_calc_dep_base * 2",
					}))
					eventuallyExpectNoStatus(ctx, calc.Key())
				},
			)

			It(
				"Should auto-fix a chain when a deleted base is recreated",
				func(ctx SpecContext) {
					openGraph(ctx)
					calc1 := createBrokenCalc(
						ctx,
						"rc_unres_chain_c1",
						"rc_unres_chain_base",
					)
					expectStatus(ctx, calc1.Key())

					By("Recreating the deleted base")
					createDep(ctx, "rc_unres_chain_base")

					By("calc1 should auto-heal")
					eventuallyExpectNoStatus(ctx, calc1.Key())
				},
			)
		})

		Context("Multiple Independent Subgraphs", func() {
			It("Should isolate failures to their own subgraph", func(ctx SpecContext) {
				openGraph(ctx)
				baseA := channel.Channel{
					Name:     "rc_iso_base_a",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &baseA)
				})).To(Succeed())
				calcA := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_iso_calc_a", DataType: telem.Int64T,
					Expression: "return rc_iso_base_a + 1",
				}))

				baseB := channel.Channel{
					Name:     "rc_iso_base_b",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &baseB)
				})).To(Succeed())
				calcB := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rc_iso_calc_b", DataType: telem.Int64T,
					Expression: "return rc_iso_base_b + 1",
				}))

				By("Deleting base_a should only affect calc_a")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, baseA.Key(), false)
				})).To(Succeed())
				expectStatus(ctx, calcA.Key())
				eventuallyExpectNoStatus(ctx, calcB.Key())
			})
		})
	})

	Describe("Status Communication", func() {
		It(
			"Should set status with correct structure and details",
			func(ctx SpecContext) {
				calc := createBrokenCalc(ctx, "st_detail", "st_missing_detail_dep")
				openGraph(ctx)

				s := expectStatus(ctx, calc.Key())
				Expect(s.Variant).To(Equal(status.VariantError))
				Expect(s.Message).To(Equal("Failed to compile calculation"))
				Expect(s.Description).ToNot(BeEmpty())
				c := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
				Expect(s.Owner).To(HaveValue(Equal(calculation.ResourceID(c.Key))))
				Expect(s.Name).To(Equal("st_detail"))
			},
		)

		It(
			"Should rename the status of a calculation when its output is renamed",
			func(ctx SpecContext) {
				openGraph(ctx)
				calc := createBrokenCalc(ctx, "st_rename", "st_rename_dep")
				expectStatus(ctx, calc.Key())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(
						ctx,
						calc.Key(),
						channel.NewRenameAction(channel.RenamePayload{Name: "st_renamed"}),
					)
					return err
				})).To(Succeed())
				Eventually(func() string {
					s, _ := fetchStatus(ctx, calc.Key())
					return s.Name
				}).Should(Equal("st_renamed"))
			},
		)

		It(
			"Should clear status when a broken dependency is restored",
			func(ctx SpecContext) {
				openGraph(ctx)
				calc := createBrokenCalc(ctx, "st_clear", "st_clear_dep")
				expectStatus(ctx, calc.Key())

				By("Recreating the dependency")
				createDep(ctx, "st_clear_dep")
				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)

		It(
			"Should leave a cleared status out of the status resources",
			func(ctx SpecContext) {
				openGraph(ctx)
				calc := createBrokenCalc(ctx, "st_resource", "st_resource_dep")
				id := status.ResourceID(expectStatus(ctx, calc.Key()).Key)
				Expect(statusSvc.Resources().Retrieve(ctx, db, []resource.ID{id})).
					To(HaveLen(1))

				By("Restoring the dependency so the graph clears the status")
				createDep(ctx, "st_resource_dep")
				eventuallyExpectNoStatus(ctx, calc.Key())
				Expect(statusSvc.Resources().Retrieve(ctx, db, []resource.ID{id})).
					To(BeEmpty())
			},
		)

		It(
			"Should clear the status when the calculated channel is deleted",
			func(ctx SpecContext) {
				openGraph(ctx)
				calc := createBrokenCalc(ctx, "st_del", "st_del_dep")
				expectStatus(ctx, calc.Key())

				By("Deleting the calculated channel")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, calc.Key(), false)
				})).To(Succeed())

				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)

		It("Should overwrite status when the error changes", func(ctx SpecContext) {
			openGraph(ctx)
			createDep(ctx, "st_ow_a")
			createDep(ctx, "st_ow_b")
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "st_overwrite", DataType: telem.Int64T,
				Expression: "return st_ow_a + st_ow_b",
			}))
			eventuallyExpectNoStatus(ctx, calc.Key())

			By("Deleting st_ow_a so the calc breaks on a missing st_ow_a")
			deleteDep(ctx, "st_ow_a")
			s1 := expectStatus(ctx, calc.Key())

			By(
				"Restoring st_ow_a and deleting st_ow_b so the error becomes a different one",
			)
			createDep(ctx, "st_ow_a")
			deleteDep(ctx, "st_ow_b")
			var s2 calculation.Status
			Eventually(func() bool {
				s, ok := fetchStatus(ctx, calc.Key())
				if ok && s.Description != s1.Description {
					s2 = s
					return true
				}
				return false
			}, 2*time.Second, 10*time.Millisecond).Should(BeTrue(),
				"expected status description to change")
			Expect(s2.Variant).To(Equal(status.VariantError))
		})

		It(
			"Should keep a status it did not set when re-inspecting a valid channel",
			func(ctx SpecContext) {
				createDep(ctx, "st_keep_dep")
				mid := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "st_keep_mid", DataType: telem.Int64T,
					Expression: "return st_keep_dep + 1",
				}))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "st_keep", DataType: telem.Int64T,
					Expression: "return st_keep_mid * 2",
				}))
				g := openGraph(ctx)

				By("Reporting a runtime status the way the calculation framer does")
				Expect(
					g.SetRuntimeStatus(
						ctx,
						calc.Key(),
						expressionOf(ctx, calc.Key()),
						&calculation.Status{
							Name:    "st_keep",
							Variant: status.VariantInfo,
							Message: "calculating",
							Time:    telem.Now(),
						},
					),
				).To(Succeed())
				expectRuntimeStatusHeld := func() {
					GinkgoHelper()
					Consistently(func() bool {
						st, ok := fetchStatus(ctx, calc.Key())
						return ok && st.Variant == status.VariantInfo
					}, 300*time.Millisecond, 10*time.Millisecond).Should(BeTrue(),
						"expected the runtime status to survive re-inspection")
				}

				By("Renaming the channel so the graph re-inspects a still-valid node")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						Rename(ctx, calc.Key(), "st_keep_renamed", false)
				})).
					To(Succeed())
				expectRuntimeStatusHeld()

				By("Retyping the upstream node so the graph reconciles a dependent")
				makeStale(ctx, mid, telem.Float64T)
				expectRuntimeStatusHeld()
			},
		)

		It(
			"Should clear a runtime status when the expression changes",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createDep(ctx, "st_expr_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "st_expr", DataType: telem.Int64T,
					Expression: "return st_expr_dep + 1",
				}))
				eventuallyExpectNoStatus(ctx, calc.Key())

				By("Reporting a runtime error the way the calculation framer does")
				Expect(
					g.SetRuntimeStatus(
						ctx,
						calc.Key(),
						expressionOf(ctx, calc.Key()),
						&calculation.Status{
							Name:    "st_expr",
							Variant: status.VariantError,
							Message: "Failed to run calculation",
							Time:    telem.Now(),
						},
					),
				).To(Succeed())
				expectStatus(ctx, calc.Key())

				By("Editing the expression to a different valid one")
				setExpression(ctx, calc.Key(), "return st_expr_dep * 2")
				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)

		It(
			"Should not create any status entry for valid channels",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     "st_none_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "st_none_calc", DataType: telem.Int64T,
					Expression: "return st_none_base + 1",
				}))
				openGraph(ctx)
				eventuallyExpectNoStatus(ctx, calc.Key())
			},
		)
	})

	Describe("Primary input changed", func() {
		// createStored creates a channel named name with an index of its own.
		createStored := func(ctx context.Context, name string) channel.Channel {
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

		DescribeTable(
			"Should say why a save picked a new primary input",
			func(ctx SpecContext, prefix, first, next, description string) {
				openGraph(ctx)
				createDep(ctx, prefix+"_v")
				createStored(ctx, prefix+"_a")
				createStored(ctx, prefix+"_b")
				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_s",
					Expression: "return " + prefix + "_v * 2",
				}))
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_out",
					Expression: first,
				}))
				setExpression(ctx, out.Key(), next)
				s := expectInfo(ctx, out.Key())
				Expect(s.Message).To(Equal("Primary input changed"))
				Expect(s.Description).To(Equal(description))
				Expect(s.Name).To(Equal(prefix + "_out"))
				c := MustSucceed(creator.CalculationOf(ctx, out.Key()))
				Expect(s.Owner).To(HaveValue(Equal(calculation.ResourceID(c.Key))))
			},
			Entry(
				"when the expression no longer reads it",
				"pc_drop",
				"return pc_drop_a + pc_drop_b",
				"return pc_drop_b * 2",
				"The expression no longer reads pc_drop_a, so pc_drop_b is the "+
					"primary input now.",
			),
			Entry(
				"when the expression reads no channel",
				"pc_none",
				"return pc_none_a",
				"return 1",
				"The expression no longer reads pc_none_a, and it reads no other "+
					"channel, so the calculation has no primary input.",
			),
			Entry(
				"when it is virtual beside an input that stores its samples",
				"pc_clock",
				"return pc_clock_v",
				"return pc_clock_v + pc_clock_a",
				"Channel pc_clock_v has no stored timestamps while another input has "+
					"them, so pc_clock_a is the primary input now.",
			),
			Entry(
				"when it is a calculation that reads no stored channel beside an input "+
					"that stores its samples",
				"pc_calc",
				"return pc_calc_s",
				"return pc_calc_s + pc_calc_a",
				"Channel pc_calc_s has no stored timestamps while another input has "+
					"them, so pc_calc_a is the primary input now.",
			),
		)

		// applyTwice applies first, then next, to the calculation that writes output,
		// in one transaction, so the Graph reconciles both saves at once.
		applyTwice := func(
			ctx context.Context,
			output channel.Key,
			first, next []calculation.Action,
		) {
			GinkgoHelper()
			c := MustSucceed(creator.CalculationOf(ctx, output))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := creator.Calculation.NewWriter(tx)
				if _, err := w.Apply(ctx, c.Key, first...); err != nil {
					return err
				}
				_, err := w.Apply(ctx, c.Key, next...)
				return err
			})).To(Succeed())
		}
		expressionAction := func(expression string) calculation.Action {
			return calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{Expression: expression},
			)
		}

		It("Should name the first and the last primary input of two new picks", func(
			ctx SpecContext,
		) {
			openGraph(ctx)
			createStored(ctx, "pc_twice_a")
			createStored(ctx, "pc_twice_b")
			createStored(ctx, "pc_twice_c")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_twice_out",
				Expression: "return pc_twice_a + pc_twice_b + pc_twice_c",
			}))
			applyTwice(
				ctx,
				out.Key(),
				[]calculation.Action{
					expressionAction("return pc_twice_b + pc_twice_c"),
				},
				[]calculation.Action{expressionAction("return pc_twice_c * 2")},
			)
			Expect(expectInfo(ctx, out.Key()).Description).To(Equal(
				"The expression no longer reads pc_twice_a, so pc_twice_c is the " +
					"primary input now.",
			))
		})

		It("Should set no status when new picks return to the first primary input",
			func(ctx SpecContext) {
				openGraph(ctx)
				a := createStored(ctx, "pc_back_a")
				createStored(ctx, "pc_back_b")
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "pc_back_out",
					Expression: "return pc_back_a + pc_back_b",
				}))
				applyTwice(
					ctx,
					out.Key(),
					[]calculation.Action{expressionAction("return pc_back_b * 2")},
					[]calculation.Action{expressionAction("return pc_back_a * 2")},
				)
				settle(ctx, "pc_back_settle")
				Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
					To(Equal(new(a.Key())))
				_, ok := fetchStatus(ctx, out.Key())
				Expect(ok).To(BeFalse())
			})

		It("Should set no status when the expression reads the first primary input "+
			"again", func(ctx SpecContext) {
			openGraph(ctx)
			createStored(ctx, "pc_again_a")
			b := createStored(ctx, "pc_again_b")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_again_out",
				Expression: "return pc_again_a + pc_again_b",
			}))
			applyTwice(
				ctx,
				out.Key(),
				[]calculation.Action{expressionAction("return pc_again_b * 2")},
				[]calculation.Action{
					expressionAction("return pc_again_a + pc_again_b"),
				},
			)
			settle(ctx, "pc_again_settle")
			Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
				To(Equal(new(b.Key())))
			_, ok := fetchStatus(ctx, out.Key())
			Expect(ok).To(BeFalse())
		})

		It("Should set no status when a save names the primary after a new pick",
			func(ctx SpecContext) {
				openGraph(ctx)
				createStored(ctx, "pc_after_a")
				createStored(ctx, "pc_after_b")
				named := createStored(ctx, "pc_after_c")
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "pc_after_out",
					Expression: "return pc_after_a + pc_after_b",
				}))
				applyTwice(
					ctx,
					out.Key(),
					[]calculation.Action{expressionAction("return pc_after_b * 2")},
					[]calculation.Action{
						expressionAction("return pc_after_b + pc_after_c"),
						calculation.NewSetAction(calculation.SetPayload{
							Path:  []string{"primary"},
							Value: new(named.Key()),
						}),
					},
				)
				settle(ctx, "pc_after_settle")
				Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
					To(Equal(new(named.Key())))
				_, ok := fetchStatus(ctx, out.Key())
				Expect(ok).To(BeFalse())
			})

		It("Should keep the status when the save is the last change", func(
			ctx SpecContext,
		) {
			openGraph(ctx)
			createStored(ctx, "pc_keep_a")
			createStored(ctx, "pc_keep_b")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_keep_out",
				Expression: "return pc_keep_a + pc_keep_b",
			}))
			setExpression(ctx, out.Key(), "return pc_keep_b * 2")
			expectInfo(ctx, out.Key())
			settle(ctx, "pc_keep_settle")
			Expect(
				expectInfo(ctx, out.Key()).Message,
			).To(Equal("Primary input changed"))
		})

		It("Should keep the status when a calculation start clears the runtime status",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createStored(ctx, "pc_start_a")
				createStored(ctx, "pc_start_b")
				out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "pc_start_out",
					Expression: "return pc_start_a + pc_start_b",
				}))
				setExpression(ctx, out.Key(), "return pc_start_b * 2")
				picked := expectInfo(ctx, out.Key())
				Expect(g.ClearRuntimeStatus(ctx, out.Key())).To(Succeed())
				Expect(MustBeOk(fetchStatus(ctx, out.Key()))).To(Equal(picked))
			})

		It("Should keep the status when the Graph opens again", func(ctx SpecContext) {
			g := MustSucceed(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     channelSvc,
				Calculation: creator.Calculation,
				Status:      statusSvc,
				Group:       groupSvc,
			}))
			createStored(ctx, "pc_open_a")
			createStored(ctx, "pc_open_b")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_open_out",
				Expression: "return pc_open_a + pc_open_b",
			}))
			setExpression(ctx, out.Key(), "return pc_open_b * 2")
			picked := expectInfo(ctx, out.Key())
			Expect(g.Close()).To(Succeed())
			openGraph(ctx)
			Expect(MustBeOk(fetchStatus(ctx, out.Key()))).To(Equal(picked))
		})

		Describe("A save that names another primary input", func() {
			var (
				g   *graph.Graph
				out channel.Channel
			)
			// open makes out pick a new primary input, and returns the key of an input
			// that a save can name instead.
			open := func(ctx context.Context, prefix string) channel.Key {
				GinkgoHelper()
				g = openGraph(ctx)
				createStored(ctx, prefix+"_a")
				createStored(ctx, prefix+"_b")
				named := createStored(ctx, prefix+"_c")
				out = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: prefix + "_out",
					Expression: fmt.Sprintf(
						"return %s_a + %s_b + %s_c", prefix, prefix, prefix,
					),
				}))
				setExpression(
					ctx,
					out.Key(),
					fmt.Sprintf("return %s_b + %s_c", prefix, prefix),
				)
				expectInfo(ctx, out.Key())
				return named.Key()
			}
			name := func(ctx context.Context, primary channel.Key, settled string) {
				GinkgoHelper()
				Expect(creator.Apply(ctx, out.Key(), calculation.NewSetAction(
					calculation.SetPayload{Path: []string{"primary"}, Value: primary},
				))).To(Succeed())
				settle(ctx, settled)
				Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
					To(Equal(new(primary)))
			}

			It("Should clear the status that names the new pick", func(
				ctx SpecContext,
			) {
				named := open(ctx, "pc_other")
				name(ctx, named, "pc_other_settle")
				_, ok := fetchStatus(ctx, out.Key())
				Expect(ok).To(BeFalse())
			})

			It("Should keep a runtime error", func(ctx SpecContext) {
				named := open(ctx, "pc_other_err")
				failed := &calculation.Status{
					Name:    out.Name,
					Variant: status.VariantError,
					Message: "Failed to run calculation",
					Time:    telem.Now(),
				}
				Expect(g.SetRuntimeStatus(
					ctx,
					out.Key(),
					expressionOf(ctx, out.Key()),
					failed,
				)).To(Succeed())
				name(ctx, named, "pc_other_err_settle")
				Expect(MustBeOk(fetchStatus(ctx, out.Key())).Variant).
					To(Equal(status.VariantError))
			})
		})

		It("Should set no status when the save names the new primary input", func(
			ctx SpecContext,
		) {
			openGraph(ctx)
			createStored(ctx, "pc_named_a")
			b := createStored(ctx, "pc_named_b")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_named_out",
				Expression: "return pc_named_a + pc_named_b",
			}))
			Expect(creator.Apply(
				ctx,
				out.Key(),
				calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
					Expression: "return pc_named_b * 2",
				}),
				calculation.NewSetAction(calculation.SetPayload{
					Path:  []string{"primary"},
					Value: new(b.Key()),
				}),
			)).To(Succeed())
			settle(ctx, "pc_named_settle")
			Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
				To(Equal(new(b.Key())))
			_, ok := fetchStatus(ctx, out.Key())
			Expect(ok).To(BeFalse())
		})

		It("Should set no status when the upgrade picks a primary input", func(
			ctx SpecContext,
		) {
			openGraph(ctx)
			a := createStored(ctx, "pc_up_a")
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "pc_up_out",
				Expression: "return pc_up_a",
			}))
			c := MustSucceed(creator.CalculationOf(ctx, out.Key()))
			Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
				Where(gorp.MatchKeys[calculation.Key, *calculation.Calculation](c.Key)).
				Change(func(
					_ gorp.Context,
					c *calculation.Calculation,
				) *calculation.Calculation {
					c.Primary = nil
					return c
				}).
				Exec(ctx, db)).To(Succeed())
			settle(ctx, "pc_up_settle_none")
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "pc_up",
				Migrations: []gorp.Migration{creator.Calculation.PrimaryMigration()},
			})).To(Succeed())
			Expect(MustSucceed(creator.CalculationOf(ctx, out.Key())).Primary).
				To(Equal(new(a.Key())))
			settle(ctx, "pc_up_settle_picked")
			_, ok := fetchStatus(ctx, out.Key())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Observe", func() {
		It(
			"Should fire with the batch once its statuses are committed",
			func(ctx SpecContext) {
				createDep(ctx, "obs_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "obs_calc", DataType: telem.Int64T,
					Expression: "return obs_dep + 1",
				}))
				g := openGraph(ctx)
				statusCommitted := make(chan bool, 16)
				g.Observe().OnChange(func(ctx context.Context, r graph.Changes) {
					for range r {
					}
					_, ok := fetchStatus(ctx, calc.Key())
					statusCommitted <- ok
				})

				By("Deleting the dependency so the graph statuses the calculation")
				deleteDep(ctx, "obs_dep")

				Eventually(statusCommitted).Should(Receive(BeTrue()))
			},
		)

		It(
			"Should hold each calculation the batch re-inspects and finds valid",
			func(ctx SpecContext) {
				dep := createDep(ctx, "obs_repair_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "obs_repair", DataType: telem.Int64T,
					Expression: "return obs_repair_dep + 1",
				}))
				g := openGraph(ctx)
				repaired := make(chan bool, 16)
				g.Observe().OnChange(func(_ context.Context, r graph.Changes) {
					if batchWrites(r, "obs_repair_dep") {
						repaired <- batchWrites(r, "obs_repair")
					}
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						Rename(ctx, dep.Key(), "obs_repair_moved", false)
				})).
					To(Succeed())
				expectStatus(ctx, calc.Key())

				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						Rename(ctx, dep.Key(), "obs_repair_dep", false)
				})).
					To(Succeed())

				Eventually(repaired).Should(Receive(BeTrue()))
			},
		)
	})

	Describe("SetRuntimeStatus", func() {
		It("Should persist the reported status", func(ctx SpecContext) {
			g := openGraph(ctx)
			createDep(ctx, "rt_set_dep")
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "rt_set", DataType: telem.Int64T,
				Expression: "return rt_set_dep + 1",
			}))

			Expect(
				g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					&calculation.Status{
						Name:    "rt_set",
						Variant: status.VariantError,
						Message: "Failed to run calculation",
						Time:    telem.Now(),
					},
				),
			).To(Succeed())

			s := expectStatus(ctx, calc.Key())
			Expect(s.Message).To(Equal("Failed to run calculation"))
		})

		It(
			"Should write only reports that change the stored status",
			func(ctx SpecContext) {
				createDep(ctx, "rt_change_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_change", DataType: telem.Int64T,
					Expression: "return rt_change_dep + 1",
				}))
				// The graph opens over the calculation, so no change of its creation
				// clears a status that the spec reports.
				g := openGraph(ctx)
				report := func(variant status.Variant, at telem.TimeStamp) {
					GinkgoHelper()
					Expect(
						g.SetRuntimeStatus(
							ctx,
							calc.Key(),
							expressionOf(ctx, calc.Key()),
							&calculation.Status{
								Name:    "rt_change",
								Variant: variant,
								Message: "Message",
								Time:    at,
							},
						),
					).To(Succeed())
				}
				storedTime := func() telem.TimeStamp {
					GinkgoHelper()
					s, ok := fetchStatus(ctx, calc.Key())
					Expect(ok).To(BeTrue())
					return s.Time
				}

				By("Skipping a success when nothing failed")
				report(status.VariantSuccess, 1)
				_, ok := fetchStatus(ctx, calc.Key())
				Expect(ok).To(BeFalse())

				By("Skipping an error that repeats the stored error")
				report(status.VariantError, 2)
				report(status.VariantError, 3)
				Expect(storedTime()).To(Equal(telem.TimeStamp(2)))

				By("Writing a success over the stored error once")
				report(status.VariantSuccess, 4)
				report(status.VariantSuccess, 5)
				Expect(storedTime()).To(Equal(telem.TimeStamp(4)))

				By("Writing a success over a stored warning once")
				report(status.VariantWarning, 6)
				Expect(storedTime()).To(Equal(telem.TimeStamp(6)))
				report(status.VariantSuccess, 7)
				report(status.VariantSuccess, 8)
				Expect(storedTime()).To(Equal(telem.TimeStamp(7)))
			},
		)

		It(
			"Should not wait for the write lock on a report that changes nothing",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createDep(ctx, "rt_repeat_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_repeat", DataType: telem.Int64T,
					Expression: "return rt_repeat_dep + 1",
				}))
				report := func() {
					GinkgoHelper()
					Expect(
						g.SetRuntimeStatus(
							ctx,
							calc.Key(),
							expressionOf(ctx, calc.Key()),
							&calculation.Status{
								Name:    "rt_repeat",
								Variant: status.VariantError,
								Message: "Failed to run calculation",
								Time:    telem.Now(),
							},
						),
					).To(Succeed())
				}
				report()
				// reportsUnderSnapshot reports whether a report finishes while another
				// goroutine holds a snapshot for up to 100 ms. A writer that waits for
				// the lock can hold the report back, so Eventually retries.
				reportsUnderSnapshot := func() bool {
					GinkgoHelper()
					held, reported := make(chan struct{}), make(chan struct{})
					timedOut := make(chan bool, 1)
					go func() {
						defer GinkgoRecover()
						Expect(db.WithSnapshot(ctx, func(gorp.Snapshot) error {
							close(held)
							select {
							case <-reported:
								timedOut <- false
							case <-time.After(100 * time.Millisecond):
								timedOut <- true
							}
							return nil
						})).To(Succeed())
					}()
					Eventually(held).Should(BeClosed())
					report()
					close(reported)
					var expired bool
					Eventually(timedOut).Should(Receive(&expired))
					return !expired
				}
				Eventually(reportsUnderSnapshot, 2*time.Second).Should(BeTrue())
			},
		)

		It(
			"Should drop a report for a channel it holds as invalid",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				calc := createBrokenCalc(ctx, "rt_invalid", "rt_invalid_dep")
				expectStatus(ctx, calc.Key())

				Expect(
					g.SetRuntimeStatus(
						ctx,
						calc.Key(),
						expressionOf(ctx, calc.Key()),
						&calculation.Status{
							Name:    "rt_invalid",
							Variant: status.VariantSuccess,
							Message: "Calculation running",
							Time:    telem.Now(),
						},
					),
				).To(Succeed())

				s, ok := fetchStatus(ctx, calc.Key())
				Expect(ok).To(BeTrue())
				Expect(s.Message).To(Equal("Failed to compile calculation"))
			},
		)

		It(
			"Should drop reports for a rejected definition until the rejection clears",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createDep(ctx, "rt_reject_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_reject", DataType: telem.Int64T,
					Expression: "return rt_reject_dep + 1",
				}))
				report := func(message string) *calculation.Status {
					return &calculation.Status{
						Name:    "rt_reject",
						Variant: status.VariantError,
						Message: message,
						Time:    telem.Now(),
					}
				}

				Expect(g.RejectDefinition(
					ctx, calc.Key(), report("Failed to compile calculation"),
				)).To(Succeed())
				Expect(g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					report("Failed to run calculation"),
				)).To(Succeed())
				Expect(expectStatus(ctx, calc.Key()).Message).
					To(Equal("Failed to compile calculation"))

				By("Clearing the rejection")
				Expect(g.ClearRuntimeStatus(ctx, calc.Key())).To(Succeed())
				Expect(g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					report("Failed to run calculation"),
				)).To(Succeed())
				Expect(expectStatus(ctx, calc.Key()).Message).
					To(Equal("Failed to run calculation"))
			},
		)

		It(
			"Should keep a report made from an Observe subscriber on the same batch",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				broken := createDep(ctx, "rt_keep_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_keep", DataType: telem.Int64T,
					Expression: "return rt_keep_dep + 1",
				}))
				deleteDep(ctx, "rt_keep_dep")
				expectStatus(ctx, calc.Key())
				reports := make(chan error, 16)
				// The graph observable lags the writer, so the batch that created the
				// first dependency can still arrive here, after the graph marked the
				// channel invalid. Only the batch that restores the dependency carries
				// the clear this spec must outlive.
				g.Observe().OnChange(func(ctx context.Context, r graph.Changes) {
					if !batchRestores(r, broken) {
						return
					}
					reports <- g.SetRuntimeStatus(ctx, calc.Key(), expressionOf(ctx, calc.Key()), &calculation.Status{
						Name:    "rt_keep",
						Variant: status.VariantInfo,
						Message: "calculating",
						Time:    telem.Now(),
					})
				})

				By("Restoring the dependency so the graph clears its own status")
				createDep(ctx, "rt_keep_dep")

				Eventually(reports, 2*time.Second).Should(Receive(BeNil()))
				Consistently(func() bool {
					st, ok := fetchStatus(ctx, calc.Key())
					return ok && st.Variant == status.VariantInfo
				}, 300*time.Millisecond, 10*time.Millisecond).Should(BeTrue(),
					"expected the runtime report to survive the clear")
			},
		)

		It(
			"Should drop a report for a channel deleted in the meantime",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createDep(ctx, "rt_gone_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_gone", DataType: telem.Int64T,
					Expression: "return rt_gone_dep + 1",
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, calc.Key(), false)
				})).To(Succeed())

				Expect(
					g.SetRuntimeStatus(
						ctx,
						calc.Key(),
						"return rt_gone_dep + 1",
						&calculation.Status{
							Name:    "rt_gone",
							Variant: status.VariantError,
							Message: "Failed to run calculation",
							Time:    telem.Now(),
						},
					),
				).To(Succeed())

				_, ok := fetchStatus(ctx, calc.Key())
				Expect(ok).To(BeFalse())
			},
		)
	})

	Describe("ClearRuntimeStatus", func() {
		It("Should remove a status the runtime reported", func(ctx SpecContext) {
			g := openGraph(ctx)
			createDep(ctx, "rt_clear_dep")
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "rt_clear", DataType: telem.Int64T,
				Expression: "return rt_clear_dep + 1",
			}))
			Expect(
				g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					&calculation.Status{
						Name:    "rt_clear",
						Variant: status.VariantError,
						Message: "Failed to run calculation",
						Time:    telem.Now(),
					},
				),
			).To(Succeed())
			expectStatus(ctx, calc.Key())

			Expect(g.ClearRuntimeStatus(ctx, calc.Key())).To(Succeed())

			_, ok := fetchStatus(ctx, calc.Key())
			Expect(ok).To(BeFalse())
		})

		It(
			"Should keep the status of a channel with an invalid expression",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				dep := createDep(ctx, "rt_hold_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_hold", DataType: telem.Int64T,
					Expression: "return rt_hold_dep + 1",
				}))
				// The graph can write the status once per batch, and each write can
				// carry a different note. Waiting for the last batch leaves no write to
				// race the clear.
				var (
					depDeleted = make(chan struct{})
					once       sync.Once
				)
				g.Observe().OnChange(func(_ context.Context, r graph.Changes) {
					for c := range r {
						if c.Kind == gorp.ChangeDelete && c.Key == dep.Key() {
							once.Do(func() { close(depDeleted) })
						}
					}
				})
				deleteDep(ctx, "rt_hold_dep")
				Eventually(depDeleted).Should(BeClosed())
				st := expectStatus(ctx, calc.Key())

				Expect(g.ClearRuntimeStatus(ctx, calc.Key())).To(Succeed())

				held := MustBeOk(fetchStatus(ctx, calc.Key()))
				Expect(held.Description).To(Equal(st.Description))
			},
		)
	})

	Describe("AcceptDefinition", func() {
		It("Should keep a status the runtime reported", func(ctx SpecContext) {
			g := openGraph(ctx)
			createDep(ctx, "rt_accept_keep_dep")
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "rt_accept_keep", DataType: telem.Int64T,
				Expression: "return rt_accept_keep_dep + 1",
			}))
			Expect(
				g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					&calculation.Status{
						Name:    "rt_accept_keep",
						Variant: status.VariantError,
						Message: "Failed to run calculation",
						Time:    telem.Now(),
					},
				),
			).To(Succeed())

			Expect(g.AcceptDefinition(ctx, calc.Key())).To(Succeed())

			Expect(expectStatus(ctx, calc.Key()).Message).
				To(Equal("Failed to run calculation"))
		})

		It(
			"Should remove a rejection and resume runtime reports",
			func(ctx SpecContext) {
				g := openGraph(ctx)
				createDep(ctx, "rt_accept_dep")
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "rt_accept", DataType: telem.Int64T,
					Expression: "return rt_accept_dep + 1",
				}))
				Expect(g.RejectDefinition(ctx, calc.Key(), &calculation.Status{
					Name:    "rt_accept",
					Variant: status.VariantError,
					Message: "Failed to compile calculation",
					Time:    telem.Now(),
				})).To(Succeed())

				Expect(g.AcceptDefinition(ctx, calc.Key())).To(Succeed())
				_, ok := fetchStatus(ctx, calc.Key())
				Expect(ok).To(BeFalse())

				Expect(
					g.SetRuntimeStatus(
						ctx,
						calc.Key(),
						expressionOf(ctx, calc.Key()),
						&calculation.Status{
							Name:    "rt_accept",
							Variant: status.VariantError,
							Message: "Failed to run calculation",
							Time:    telem.Now(),
						},
					),
				).To(Succeed())
				Expect(expectStatus(ctx, calc.Key()).Message).
					To(Equal("Failed to run calculation"))
			},
		)
	})

	Describe("Failed", func() {
		var (
			g    *graph.Graph
			calc channel.Channel
		)
		open := func(ctx context.Context, name string) {
			GinkgoHelper()
			g = openGraph(ctx)
			createDep(ctx, name+"_dep")
			calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name,
				DataType:   telem.Int64T,
				Expression: "return " + name + "_dep + 1",
			}))
		}
		report := func(ctx context.Context, variant status.Variant) {
			GinkgoHelper()
			Expect(
				g.SetRuntimeStatus(
					ctx,
					calc.Key(),
					expressionOf(ctx, calc.Key()),
					&calculation.Status{
						Name:    calc.Name,
						Variant: variant,
						Message: "Calculation status",
						Time:    telem.Now(),
					},
				),
			).To(Succeed())
		}

		It("Should return false for a channel with no status", func(ctx SpecContext) {
			open(ctx, "failed_none")
			Expect(g.Failed(ctx, calc.Key())).To(BeFalse())
		})

		It(
			"Should return false for a channel with a success status",
			func(ctx SpecContext) {
				open(ctx, "failed_success")
				report(ctx, status.VariantError)
				report(ctx, status.VariantSuccess)
				Expect(MustBeOk(fetchStatus(ctx, calc.Key())).Variant).
					To(Equal(status.VariantSuccess))
				Expect(g.Failed(ctx, calc.Key())).To(BeFalse())
			},
		)

		It(
			"Should return true for a channel with an error status",
			func(ctx SpecContext) {
				open(ctx, "failed_error")
				report(ctx, status.VariantError)
				Expect(g.Failed(ctx, calc.Key())).To(BeTrue())
			},
		)

		It(
			"Should return true for a channel with a warning status",
			func(ctx SpecContext) {
				open(ctx, "failed_warning")
				report(ctx, status.VariantWarning)
				Expect(g.Failed(ctx, calc.Key())).To(BeTrue())
			},
		)
	})

	Describe("Folder changes", func() {
		folder := func(ctx SpecContext, name string) group.Group {
			GinkgoHelper()
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		renameFolder := func(ctx SpecContext, key group.Key, name string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Rename(ctx, key, name)
			})).To(Succeed())
		}
		createIn := func(ctx SpecContext, name string, key group.Key) {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Int64T,
				Virtual:  true,
				Group:    &key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
		}

		It("Should clear the status when a renamed folder takes its name back",
			func(ctx SpecContext) {
				openGraph(ctx)
				f := folder(ctx, "fc_back")
				createIn(ctx, "fc_back_x", f.Key)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "fc_back_calc", DataType: telem.Int64T,
					Expression: "return fc_back.fc_back_x + 1",
				}))
				Consistently(func() bool {
					_, ok := fetchStatus(ctx, calc.Key())
					return ok
				}, 200*time.Millisecond).Should(BeFalse())
				renameFolder(ctx, f.Key, "fc_back_2")
				expectStatus(ctx, calc.Key())
				renameFolder(ctx, f.Key, "fc_back")
				eventuallyExpectNoStatus(ctx, calc.Key())
			})

		// A v0.62 Core moved a folder with no check of its own chain, so an upgraded
		// store can hold a cycle of folders.
		It("Should keep reconciling after an update to a folder in a stored cycle",
			func(ctx SpecContext) {
				openGraph(ctx)
				f := folder(ctx, "fc_loop_stand")
				createIn(ctx, "fc_loop_x", f.Key)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "fc_loop_calc", DataType: telem.Int64T,
					Expression: "return fc_loop_stand.fc_loop_x + 1",
				}))
				first, second := folder(ctx, "fc_loop_a"), folder(ctx, "fc_loop_b")
				first.Parent = new(group.ResourceID(second.Key))
				second.Parent = new(group.ResourceID(first.Key))
				Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(
					ctx,
					&first,
					&second,
				)).To(Succeed())
				renameFolder(ctx, f.Key, "fc_loop_stand_2")
				expectStatus(ctx, calc.Key())
			})
	})

	Describe("Lifecycle", func() {
		It("Should open and close without error", func(ctx SpecContext) {
			Expect(MustOpen(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     channelSvc,
				Calculation: creator.Calculation,
				Status:      statusSvc,
				Group:       groupSvc,
			}))).ToNot(BeNil())
		})

		It("Should disconnect observer on Close", func(ctx SpecContext) {
			g := MustSucceed(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     channelSvc,
				Calculation: creator.Calculation,
				Status:      statusSvc,
				Group:       groupSvc,
			}))
			base := channel.Channel{
				Name:     "lc_disc_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "lc_disc_calc", DataType: telem.Int64T,
				Expression: "return lc_disc_base + 1",
			}))
			eventuallyExpectNoStatus(ctx, calc.Key())

			By("Closing the graph to disconnect the observer")
			Expect(g.Close()).To(Succeed())

			By("Deleting the base after close should not set error status")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
			})).To(Succeed())
			eventuallyExpectNoStatus(ctx, calc.Key())
		})

		It("Should fail to open with missing config", func(ctx SpecContext) {
			Expect(
				graph.Open(ctx),
			).Error().
				To(MatchError(ContainSubstring("must be non-nil")))
		})

		It("Should fail to open with nil Channel", func(ctx SpecContext) {
			Expect(
				graph.Open(ctx, graph.Config{Status: statusSvc}),
			).Error().
				To(MatchError(ContainSubstring("channel: must be non-nil")))
		})

		It("Should fail to open with nil Status", func(ctx SpecContext) {
			Expect(
				graph.Open(ctx, graph.Config{Channel: channelSvc}),
			).Error().
				To(MatchError(ContainSubstring("status: must be non-nil")))
		})

		It("Should fail to open with nil DB", func(ctx SpecContext) {
			Expect(graph.Open(ctx, graph.Config{
				Channel: channelSvc,
				Status:  statusSvc,
				Group:   groupSvc,
			})).Error().To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should fail to open with nil Group", func(ctx SpecContext) {
			Expect(graph.Open(ctx, graph.Config{
				DB:      db,
				Channel: channelSvc,
				Status:  statusSvc,
			})).Error().To(MatchError(ContainSubstring("group: must be non-nil")))
		})

		It("Should handle Close being called twice", func(ctx SpecContext) {
			g := MustOpen(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     channelSvc,
				Calculation: creator.Calculation,
				Status:      statusSvc,
				Group:       groupSvc,
			}))
			Expect(g.Close()).To(Succeed())
		})
	})

	Describe("Concurrency", func() {
		It("Should handle concurrent channel creation", func(ctx SpecContext) {
			openGraph(ctx)
			var wg sync.WaitGroup
			const n = 5
			bases := make([]channel.Channel, n)
			calcs := make([]channel.Channel, n)
			for i := range n {
				bases[i] = channel.Channel{
					Name: fmt.Sprintf(
						"cc_base_%d",
						i,
					),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &bases[i])
				})).To(Succeed())
			}
			wg.Add(n)
			for i := range n {
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					calcs[i] = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       fmt.Sprintf("cc_calc_%d", i),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return cc_base_%d + 1", i),
					}))
				}()
			}
			wg.Wait()
			for i := range n {
				eventuallyExpectNoStatus(ctx, calcs[i].Key())
			}
		})

		It(
			"Should produce a consistent state under concurrent create and delete",
			func(ctx SpecContext) {
				openGraph(ctx)
				base := channel.Channel{
					Name:     "cc_race_base",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				stable := channel.Channel{
					Name:     "cc_race_stable",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &stable)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "cc_race_calc", DataType: telem.Int64T,
					Expression: "return cc_race_base + 1",
				}))
				eventuallyExpectNoStatus(ctx, calc.Key())

				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
					})).To(Succeed())
				}()
				go func() {
					defer GinkgoRecover()
					defer wg.Done()
					// References a stable base (not the one being deleted) so strict
					// creation always succeeds regardless of how it races with the
					// delete.
					MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "cc_race_calc2", DataType: telem.Int64T,
						Expression: "return cc_race_stable * 2",
					}))
				}()
				wg.Wait()
			},
		)

		It("Should handle rapid sequential updates", func(ctx SpecContext) {
			openGraph(ctx)
			base := channel.Channel{
				Name:     "cc_rapid_base",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base)
			})).To(Succeed())
			base2 := channel.Channel{
				Name:     "cc_rapid_base2",
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &base2)
			})).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "cc_rapid_calc", DataType: telem.Int64T,
				Expression: "return cc_rapid_base + 1",
			}))

			// Apply refuses an invalid expression, so the updates alternate between two
			// valid dependencies.
			for i := range 10 {
				expr := "return cc_rapid_base + 1"
				if i%2 == 1 {
					expr = "return cc_rapid_base2 * 2"
				}
				setExpression(ctx, calc.Key(), expr)
			}
			setExpression(ctx, calc.Key(), "return cc_rapid_base + 1")
			// The Graph may take the updates in one batch, in which the primary input
			// ends where it started, or in several, in which it says that the primary
			// input changed. An expression change that keeps the primary input clears
			// either status.
			settle(ctx, "cc_rapid_settle")
			setExpression(ctx, calc.Key(), "return cc_rapid_base + 2")
			eventuallyExpectNoStatus(ctx, calc.Key())
		})
	})

	Describe("Complex Dependency Topologies", Ordered, func() {
		Context("Build and Tear Down a 3-Level Diamond", func() {
			var (
				base1, base2 channel.Channel
				mid1, mid2   channel.Channel
				top          channel.Channel
			)

			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				openGraph(ctx)
				base1 = channel.Channel{
					Name:     "topo_dia_b1",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				base2 = channel.Channel{
					Name:     "topo_dia_b2",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base1)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base2)
				})).To(Succeed())
				mid1 = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "topo_dia_m1", DataType: telem.Int64T,
					Expression: "return topo_dia_b1 + topo_dia_b2",
				}))
				mid2 = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "topo_dia_m2", DataType: telem.Int64T,
					Expression: "return topo_dia_b1 * 2",
				}))
				top = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "topo_dia_top", DataType: telem.Int64T,
					Expression: "return topo_dia_m1 + topo_dia_m2",
				}))
			})

			It("Should set up all levels as valid", func(ctx SpecContext) {
				eventuallyExpectNoStatus(ctx, mid1.Key())
				eventuallyExpectNoStatus(ctx, mid2.Key())
				eventuallyExpectNoStatus(ctx, top.Key())
			})

			It("Should only affect mid1 when base2 is deleted", func(ctx SpecContext) {
				By("Deleting base2 which is only used by mid1")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, base2.Key(), false)
				})).To(Succeed())

				By("mid1 depends on base2 so it gets error")
				expectStatus(ctx, mid1.Key())

				By("mid2 only depends on base1 so it stays valid")
				eventuallyExpectNoStatus(ctx, mid2.Key())

				By("top is not re-inspected because reconcileQueued " +
					"does not cascade invalidity from mid1")
				eventuallyExpectNoStatus(ctx, top.Key())
			})

			It("Should break top when mid1 is deleted", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, mid1.Key(), false)
				})).To(Succeed())
				expectStatus(ctx, top.Key())
			})
		})

		Context("Long Chain With Mid-Chain Deletion", func() {
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				openGraph(ctx)
			})
			It(
				"Should only error the immediate dependent of a deleted node",
				func(ctx SpecContext) {
					base := channel.Channel{
						Name:     "topo_lc_base",
						DataType: telem.Int64T,
						Virtual:  true,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &base)
					})).To(Succeed())
					c1 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "topo_lc_c1", DataType: telem.Int64T,
						Expression: "return topo_lc_base + 1",
					}))
					c2 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "topo_lc_c2", DataType: telem.Int64T,
						Expression: "return topo_lc_c1 + 1",
					}))
					c3 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "topo_lc_c3", DataType: telem.Int64T,
						Expression: "return topo_lc_c2 + 1",
					}))
					c4 := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: "topo_lc_c4", DataType: telem.Int64T,
						Expression: "return topo_lc_c3 + 1",
					}))

					By("Deleting c2 from the middle")
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, c2.Key(), false)
					})).To(Succeed())

					By("c1 is upstream of deletion and unaffected")
					eventuallyExpectNoStatus(ctx, c1.Key())

					By("c3 directly depended on c2 and gets error")
					expectStatus(ctx, c3.Key())

					By(
						"c4 is not re-inspected because invalidity does not cascade from c3",
					)
					eventuallyExpectNoStatus(ctx, c4.Key())
				},
			)
		})
	})
})
