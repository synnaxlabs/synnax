// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"encoding/json"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// scopedAction is a short local alias for the Arc action envelope.
type scopedAction = actions.Scoped[arc.Key, arc.Action]

// createArc persists a fresh Arc and returns it with its key populated. The write
// commits at once so access-control reads can observe the new Arc.
func createArc(ctx context.Context, name string) arc.Arc {
	GinkgoHelper()
	a := arc.Arc{Variant: arc.AutomationArc{
		Base: arc.Base{Name: name, Source: arc.Source{Variant: arc.GraphSource{}}},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return arcSvc.NewWriter(tx).Create(ctx, &a)
	})).To(Succeed())
	return a
}

// setRunning writes the status that the task t reports when it starts or stops.
func setRunning(ctx context.Context, t task.Task, running bool) {
	GinkgoHelper()
	stat := task.Status{
		Owner:   new(t.ResourceID()),
		Variant: status.VariantSuccess,
		Message: "Task status",
		Time:    telem.Now(),
		Details: task.StatusDetails{Running: running},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Status.NewWriter(tx).Set(ctx, &stat)
	})).To(Succeed())
}

// deploy binds a to the test rack as the Core, with no access check, and returns the
// task of a.
func deploy(ctx context.Context, a arc.Arc) task.Task {
	GinkgoHelper()
	return deployOn(ctx, a, testRack.Key)
}

// deployRunning binds a to a new rack, grants the author update on that rack, and marks
// the task of a as running. A new rack keeps the rack monitor from marking the task as
// not running.
func deployRunning(ctx SpecContext, a arc.Arc) task.Task {
	GinkgoHelper()
	r := rack.Rack{Name: "Driver"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	grantUpdateOn(ctx, author.ResourceID(), r.ResourceID())
	t := deployOn(ctx, a, r.Key)
	setRunning(ctx, t, true)
	return t
}

func deployOn(ctx context.Context, a arc.Arc, r rack.Key) task.Task {
	GinkgoHelper()
	var tsk *task.Task
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		tsk, err = arcSvc.NewWriter(tx).UpdateTask(
			ctx,
			a.Base().Key,
			arc.TaskUpdate{Rack: new(r)},
		)
		return err
	})).To(Succeed())
	return *tsk
}

// createOutput creates, in tx, the calculation of expression and its output named
// ch.Name, and fills ch with the output.
func createOutput(
	ctx context.Context,
	tx gorp.Tx,
	ch *channel.Channel,
	expression string,
) error {
	c := calculation.Calculation{Expression: expression}
	created, err := svc.Calculation.NewWriter(tx).
		CreateOutput(ctx, &c, channel.Channel{Name: ch.Name})
	if err == nil {
		*ch = created[0]
	}
	return err
}

var _ = Describe("Service", func() {
	Describe("Retrieve", func() {
		It("Should leave out the automations that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			u := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				rbacSvc,
				userSvc,
				user.User{Name: "leave-out"},
			))
			granted := createArc(ctx, "leave-out-granted")
			createArc(ctx, "leave-out-denied")
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, granted.ResourceID())
			res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiarc.RetrieveRequest{}))
			Expect(res.Arcs).To(HaveExactElements(WithTransform(
				func(a arc.Arc) arc.Key { return a.Base().Key },
				Equal(granted.Base().Key),
			)))
		})

		It("Should include a module's compile status", func(ctx SpecContext) {
			module := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
				Name: "status_m",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "export func f() i64 { return 1 }"},
				}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return arcSvc.NewWriter(tx).Create(ctx, &module)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Delete(ctx, module.Base().Key)
				})).To(Succeed())
			})
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionRetrieve,
				module.ResourceID(),
			)
			req := apiarc.RetrieveRequest{
				Where: &arc.Where{
					Key: &filter.Set[arc.Key]{In: []arc.Key{module.Base().Key}},
				},
			}
			res := MustSucceed(retrieve(AuthedCtx(ctx, author), req))
			mod, ok := res.Arcs[0].Variant.(arc.ModuleArc)
			Expect(ok).To(BeTrue())
			Expect(mod.Status).To(BeNil())
			req.IncludeStatus = true
			Eventually(func(g Gomega) {
				res, err := retrieve(AuthedCtx(ctx, author), req)
				g.Expect(err).ToNot(HaveOccurred())
				mod, ok := res.Arcs[0].Variant.(arc.ModuleArc)
				g.Expect(ok).To(BeTrue())
				stat := mod.Status
				g.Expect(stat).ToNot(BeNil())
				g.Expect(stat.Message).To(Equal("Compiled"))
			}).WithTimeout(5 * time.Second).Should(Succeed())
		})

		It("Should include what changed in a deployed automation", func(
			ctx SpecContext,
		) {
			a := createArc(ctx, "changes_a")
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
			req := apiarc.RetrieveRequest{
				Where: &arc.Where{
					Key: &filter.Set[arc.Key]{In: []arc.Key{a.Base().Key}},
				},
				IncludeChanges: true,
			}
			tsk := deploy(ctx, a)
			res := MustSucceed(retrieve(AuthedCtx(ctx, author), req))
			automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
			Expect(ok).To(BeTrue())
			Expect(automation.Changes).To(BeEmpty())
			stat := &task.Status{
				Owner:   new(task.ResourceID(tsk.Key)),
				Variant: status.VariantSuccess,
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: true, ConfigHash: tsk.ConfigHash},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, stat)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return arcSvc.NewWriter(tx).Apply(
					ctx,
					a.Base().Key,
					arc.NewSetNodeAction(arc.SetNodePayload{Node: graph.Node{Key: "n1"}}),
				)
			})).To(Succeed())
			Eventually(func(g Gomega) {
				res, err := retrieve(AuthedCtx(ctx, author), req)
				g.Expect(err).ToNot(HaveOccurred())
				automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				g.Expect(ok).To(BeTrue())
				g.Expect(automation.Changes).To(Equal(
					[]arc.Change{
						{Type: arc.TypeAutomation, Kind: arc.ChangeKindChanged},
					},
				))
			}).Should(Succeed())
			req.IncludeChanges = false
			res = MustSucceed(retrieve(AuthedCtx(ctx, author), req))
			automation, ok = res.Arcs[0].Variant.(arc.AutomationArc)
			Expect(ok).To(BeTrue())
			Expect(automation.Changes).To(BeEmpty())
		})

		It(
			"Should compile the graph of a graph-mode automation",
			func(ctx SpecContext) {
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "compiled_graph",
					Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
						Functions: []ir.Function{{
							Key: "add",
							Inputs: types.Params{
								{Name: "a", Type: types.I64()},
								{Name: "b", Type: types.I64()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: "{ return a + b }"},
						}},
					}}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return arcSvc.NewWriter(tx).Delete(ctx, a.Base().Key)
					})).To(Succeed())
				})
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where: &arc.Where{
							Key: &filter.Set[arc.Key]{In: []arc.Key{a.Base().Key}},
						},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				Expect(ok).To(BeTrue())
				Expect(automation.Program).ToNot(BeNil())
				Expect(automation.Program.Functions).To(HaveLen(1))
			},
		)

		It(
			"Should return an automation's program with its module code",
			func(ctx SpecContext) {
				module := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
					Name: "um_api_m",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "export func f() i64 { return 1 }"},
					}},
				}}}
				automation := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "um_api_a",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{
							Raw: "import um_api_m\n\nfunc g() i64 { return um_api_m.f() }",
						},
					}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := arcSvc.NewWriter(tx)
					if err := w.Create(ctx, &module); err != nil {
						return err
					}
					return w.Create(ctx, &automation)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return arcSvc.NewWriter(tx).Delete(
							ctx, automation.Base().Key, module.Base().Key,
						)
					})).To(Succeed())
				})
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					automation.ResourceID(),
				)
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where: &arc.Where{
							Key: &filter.Set[arc.Key]{
								In: []arc.Key{automation.Base().Key},
							},
						},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				a, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				Expect(ok).To(BeTrue())
				_, found := a.Program.Functions.Find("um_api_m.f")
				Expect(found).To(BeTrue())
				Expect(a.Program.WASM).ToNot(BeEmpty())
			},
		)

		It("Should return the diagnostics of each failed module and of the automation "+
			"when its program does not compile", func(ctx SpecContext) {
			module := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
				Name: "um_api_bad",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "export func f() i64 { return nope }"},
				}},
			}}}
			automation := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: "um_api_bad_a",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{
						Raw: "import um_api_bad\n\nfunc g() i64 { return um_api_bad.f() }",
					},
				}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := arcSvc.NewWriter(tx)
				if err := w.Create(ctx, &module); err != nil {
					return err
				}
				return w.Create(ctx, &automation)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Delete(
						ctx, automation.Base().Key, module.Base().Key,
					)
				})).To(Succeed())
			})
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionRetrieve,
				automation.ResourceID(),
			)
			Expect(retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
				Where: &arc.Where{
					Key: &filter.Set[arc.Key]{In: []arc.Key{automation.Base().Key}},
				},
				IncludeProgram: true,
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(apiarc.CompileError{}),
				MatchError(ContainSubstring(
					`module "um_api_bad": 1:29 error [E4004]: undefined symbol: nope`,
				)),
				MatchError(ContainSubstring(
					`1:7 error [E4000]: import failed: module "um_api_bad" does not compile`,
				)),
			))
		})

		It("Should record the deployed channels when a rack takes an automation's "+
			"program, and not when a user reads it", func(ctx SpecContext) {
			in := channel.Channel{Name: "dl_in", DataType: telem.Float64T}
			out := channel.Channel{Name: "dl_out", DataType: telem.Float64T}
			in.Virtual, out.Virtual = true, true
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				for _, ch := range []*channel.Channel{&in, &out} {
					if err := w.Create(ctx, ch); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: "dl_automation",
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "dl_in * 2.0 -> dl_out"},
				}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := arcSvc.NewWriter(tx)
				if err := w.Create(ctx, &a); err != nil {
					return err
				}
				_, err := w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(testRack.Key)},
				)
				return err
			})).To(Succeed())
			key := a.Base().Key
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := arcSvc.NewWriter(tx).Delete(ctx, key); err != nil {
						return err
					}
					w := channelSvc.NewWriter(tx)
					for _, k := range []channel.Key{in.Key(), out.Key()} {
						if err := w.Delete(ctx, k, false); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
			})
			deployed := func() [2][]channel.Key {
				rec := MustSucceed(arcSvc.RetrieveDrift(ctx, db, key))[key]
				return [2][]channel.Key{rec.Reads, rec.Writes}
			}
			req := apiarc.RetrieveRequest{
				Where: &arc.Where{
					Key: &filter.Set[arc.Key]{In: []arc.Key{key}},
				},
				IncludeProgram: true,
			}
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
			MustSucceed(retrieve(AuthedCtx(ctx, author), req))
			Expect(deployed()).To(Equal([2][]channel.Key{nil, nil}))
			MustSucceed(retrieve(SubjectCtx(ctx, testRack.ResourceID()), req))
			Expect(deployed()).To(Equal([2][]channel.Key{{in.Key()}, {out.Key()}}))
		})

		It(
			"Should return the calculated channels that an automation reads",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name: "cc_base", DataType: telem.Int64T, Virtual: true,
				}
				out := channel.Channel{
					Name: "cc_out", DataType: telem.Int64T, Virtual: true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					for _, ch := range []*channel.Channel{&base, &out} {
						if err := w.Create(ctx, ch); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       "cc_inner",
						DataType:   telem.Int64T,
						Expression: "return cc_base + 1",
					},
					{
						Name:       "cc_outer",
						DataType:   telem.Int64T,
						Expression: "return cc_inner * 2",
					},
				}))
				inner, outer := calcs[0], calcs[1]
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "cc_automation",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "cc_outer -> cc_out"},
					}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := arcSvc.NewWriter(tx).Delete(
							ctx, a.Base().Key,
						); err != nil {
							return err
						}
						return channeltestutil.Delete(
							ctx,
							channelSvc,
							tx,
							outer.Key(), inner.Key(), out.Key(), base.Key(),
						)
					})).To(Succeed())
				})
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				key := a.Base().Key
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where:          &arc.Where{Key: &filter.Set[arc.Key]{Eq: &key}},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				Expect(ok).To(BeTrue())
				Expect(automation.Calculations).To(HaveLen(2))
				Expect(automation.Calculations[0].Channel).To(Equal(inner.Key()))
				Expect(automation.Calculations[1].Channel).To(Equal(outer.Key()))
				for _, c := range automation.Calculations {
					Expect(c.Program.WASM).ToNot(BeEmpty())
				}
			},
		)

		It(
			"Should leave out a calculated channel that does not compile",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name: "cb_base", DataType: telem.Int64T, Virtual: true,
				}
				out := channel.Channel{
					Name: "cb_out", DataType: telem.Int64T, Virtual: true,
				}
				inner := channel.Channel{Name: "cb_inner"}
				outer := channel.Channel{Name: "cb_outer"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					for _, ch := range []*channel.Channel{&base, &out} {
						if err := w.Create(ctx, ch); err != nil {
							return err
						}
					}
					if err := createOutput(
						ctx,
						tx,
						&inner,
						"return cb_base + 1",
					); err != nil {
						return err
					}
					if err := createOutput(
						ctx,
						tx,
						&outer,
						"return cb_inner * 2",
					); err != nil {
						return err
					}
					return w.Delete(ctx, base.Key(), false)
				})).To(Succeed())
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "cb_automation",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "cb_outer -> cb_out"},
					}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := arcSvc.NewWriter(tx).Delete(
							ctx, a.Base().Key,
						); err != nil {
							return err
						}
						return channeltestutil.Delete(
							ctx,
							channelSvc,
							tx,
							outer.Key(), inner.Key(), out.Key(),
						)
					})).To(Succeed())
				})
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				key := a.Base().Key
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where:          &arc.Where{Key: &filter.Set[arc.Key]{Eq: &key}},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				automation, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				Expect(ok).To(BeTrue())
				Expect(automation.Program).ToNot(BeNil())
				Expect(automation.Calculations).To(BeEmpty())
				Eventually(func(g Gomega) {
					var stat status.Status[struct{}]
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](calculation.ResourceID(
							MustSucceed(creator.CalculationOf(ctx, inner.Key())).Key,
						))).
						Entry(&stat).
						Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(Equal(status.VariantError))
				}).Should(Succeed())
			},
		)

		It(
			"Should leave out calculated channels that read each other",
			func(ctx SpecContext) {
				// base holds the name cy_a until a takes it, which closes a cycle that
				// no save writes.
				base := channel.Channel{
					Name: "cy_a", DataType: telem.Int64T, Virtual: true,
				}
				out := channel.Channel{
					Name: "cy_out", DataType: telem.Int64T, Virtual: true,
				}
				b := channel.Channel{Name: "cy_b"}
				a := channel.Channel{Name: "cy_a_next"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					for _, ch := range []*channel.Channel{&base, &out} {
						if err := w.Create(ctx, ch); err != nil {
							return err
						}
					}
					if err := createOutput(ctx, tx, &b, "return cy_a + 1"); err != nil {
						return err
					}
					return createOutput(ctx, tx, &a, "return cy_b * 2")
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					if err := w.Rename(ctx, base.Key(), "cy_base", false); err != nil {
						return err
					}
					return w.Rename(ctx, a.Key(), "cy_a", false)
				})).To(Succeed())
				automation := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "cy_automation",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "cy_a -> cy_out"},
					}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &automation)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := arcSvc.NewWriter(tx).Delete(
							ctx, automation.Base().Key,
						); err != nil {
							return err
						}
						return channeltestutil.Delete(
							ctx,
							channelSvc,
							tx,
							a.Key(), b.Key(), out.Key(), base.Key(),
						)
					})).To(Succeed())
				})
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					automation.ResourceID(),
				)
				key := automation.Base().Key
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where:          &arc.Where{Key: &filter.Set[arc.Key]{Eq: &key}},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				v, ok := res.Arcs[0].Variant.(arc.AutomationArc)
				Expect(ok).To(BeTrue())
				Expect(v.Program).ToNot(BeNil())
				Expect(v.Calculations).To(BeEmpty())
			},
		)

		It(
			"Should compile automations and leave modules uncompiled",
			func(ctx SpecContext) {
				automation := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "compiled",
					Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: "func f() {}"}},
					},
				}}}
				module := arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
					Name: "not_compiled",
					Source: arc.Source{
						Variant: arc.TextSource{
							Text: text.Text{Raw: "this does not compile"},
						},
					},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &automation)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &module)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return arcSvc.NewWriter(tx).Delete(
							ctx, automation.Base().Key, module.Base().Key,
						)
					})).To(Succeed())
				})
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					automation.ResourceID(),
					module.ResourceID(),
				)
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where: &arc.Where{
							Key: &filter.Set[arc.Key]{
								In: []arc.Key{automation.Base().Key, module.Base().Key},
							},
						},
						IncludeProgram: true,
					}),
				)
				Expect(res.Arcs).To(HaveLen(2))
				for _, a := range res.Arcs {
					switch v := a.Variant.(type) {
					case arc.AutomationArc:
						Expect(v.Program).ToNot(BeNil())
					case arc.ModuleArc:
						Expect(v.Name).To(Equal("not_compiled"))
					default:
						Fail("unexpected variant")
					}
				}
			},
		)

		It(
			"Should omit missing keys from a multi-key retrieve instead of failing",
			func(ctx SpecContext) {
				a := createArc(ctx, "partial-survivor")
				missing := uuid.New()
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					arc.ResourceID(a.Base().Key),
					arc.ResourceID(missing),
				)
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where: &arc.Where{
							Key: &filter.Set[arc.Key]{
								In: []arc.Key{a.Base().Key, missing},
							},
						},
					}),
				)
				Expect(res.Arcs).To(HaveLen(1))
				Expect(res.Arcs[0].Base().Key).To(Equal(a.Base().Key))
			},
		)

		It(
			"Should return an empty result when every requested key is missing",
			func(ctx SpecContext) {
				missing := uuid.New()
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					arc.ResourceID(missing),
				)
				res := MustSucceed(
					retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
						Where: &arc.Where{
							Key: &filter.Set[arc.Key]{In: []arc.Key{missing}},
						},
					}),
				)
				Expect(res.Arcs).To(BeEmpty())
			},
		)

		It(
			"Should deny the retrieve before compiling the program",
			func(ctx SpecContext) {
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "uncompilable",
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Doc: text.Create("a ->")},
					}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return arcSvc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				key := a.Base().Key
				Expect(retrieve(AuthedCtx(ctx, author), apiarc.RetrieveRequest{
					Where:          &arc.Where{Key: &filter.Set[arc.Key]{Eq: &key}},
					IncludeProgram: true,
				})).Error().To(MatchError(access.ErrDenied))
			},
		)
	})

	Describe("Calculations", func() {
		// createCalculated creates a base channel and the calculated channels
		// inner = base + 1 and outer = inner * 2, named with prefix.
		createCalculated := func(
			ctx SpecContext,
			prefix string,
		) (base, inner, outer channel.Channel) {
			GinkgoHelper()
			base = channel.Channel{
				Name: prefix + "_base", DataType: telem.Int64T, Virtual: true,
			}
			inner = channel.Channel{Name: prefix + "_inner"}
			outer = channel.Channel{Name: prefix + "_outer"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := channelSvc.NewWriter(tx).Create(ctx, &base); err != nil {
					return err
				}
				err := createOutput(ctx, tx, &inner, "return "+prefix+"_base + 1")
				if err != nil {
					return err
				}
				return createOutput(ctx, tx, &outer, "return "+prefix+"_inner * 2")
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					for _, key := range []channel.Key{
						outer.Key(), inner.Key(), base.Key(),
					} {
						if err := w.Delete(ctx, key, false); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
			})
			return base, inner, outer
		}
		// grantChannels grants the author retrieve on each channel and its index.
		grantChannels := func(ctx SpecContext, channels ...channel.Channel) {
			GinkgoHelper()
			var ids []resource.ID
			for _, ch := range channels {
				ids = append(ids, channel.ResourceID(ch.Key()))
				if ch.Index() != 0 {
					ids = append(ids, channel.ResourceID(ch.Index()))
				}
			}
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, ids...)
		}

		It(
			"Should compile the calculations that the channels read, dependencies first",
			func(ctx SpecContext) {
				base, inner, outer := createCalculated(ctx, "calc_ok")
				grantChannels(ctx, base, inner, outer)
				res := MustSucceed(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{Channels: channel.Keys{outer.Key()}},
				))
				Expect(res.Calculations).To(HaveLen(2))
				Expect(res.Calculations[0].Channel).To(Equal(inner.Key()))
				Expect(res.Calculations[1].Channel).To(Equal(outer.Key()))
				Expect(res.Channels).To(ContainElements(
					outer.Key(),
					inner.Key(),
					base.Key(),
				))
				Expect(res.Omitted).To(BeEmpty())
			},
		)

		It(
			"Should return the channels and the omission of a calculation that it leaves out",
			func(ctx SpecContext) {
				base, inner, outer := createCalculated(ctx, "calc_out")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(
						ctx,
						base.Key(),
						"calc_out_renamed",
						false,
					)
				})).To(Succeed())
				grantChannels(ctx, inner, outer)
				res := MustSucceed(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{Channels: channel.Keys{outer.Key()}},
				))
				Expect(res.Calculations).To(BeEmpty())
				Expect(res.Channels).To(ContainElements(outer.Key(), inner.Key()))
				Expect(res.Channels).ToNot(ContainElement(base.Key()))
				Expect(res.Omitted).To(ConsistOf(outer.Key()))
			},
		)

		It(
			"Should leave out a requested channel that does not exist",
			func(ctx SpecContext) {
				base, inner, outer := createCalculated(ctx, "calc_missing")
				grantChannels(ctx, base, inner, outer)
				missing := channel.Key(1 << 30)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					channel.ResourceID(missing),
				)
				res := MustSucceed(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{
						Channels: channel.Keys{outer.Key(), missing},
					},
				))
				Expect(res.Calculations).To(HaveLen(2))
			},
		)

		It(
			"Should deny a subject that cannot retrieve a requested channel",
			func(ctx SpecContext) {
				_, _, outer := createCalculated(ctx, "calc_req_denied")
				Expect(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{Channels: channel.Keys{outer.Key()}},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should deny a subject that cannot retrieve a channel that a calculation reads",
			func(ctx SpecContext) {
				base, inner, outer := createCalculated(ctx, "calc_denied")
				grantChannels(ctx, outer)
				Expect(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{Channels: channel.Keys{outer.Key()}},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					Not(MatchError(ContainSubstring(inner.Key().String()))),
					Not(MatchError(ContainSubstring(base.Key().String()))),
				))
			},
		)

		It(
			"Should return empty lists for channels that read no calculation",
			func(ctx SpecContext) {
				base, _, _ := createCalculated(ctx, "calc_none")
				grantChannels(ctx, base)
				res := MustSucceed(calculations(
					AuthedCtx(ctx, author),
					apiarc.CalculationsRequest{Channels: channel.Keys{base.Key()}},
				))
				Expect(string(MustSucceed(json.Marshal(res)))).To(Equal(
					`{"calculations":[],"channels":[],"omitted":[]}`,
				))
			},
		)
	})

	Describe("Create", func() {
		newArc := func(name string) apiarc.Arc {
			return apiarc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Key:    uuid.New(),
				Name:   name,
				Source: arc.Source{Variant: arc.GraphSource{}},
			}}}
		}
		// grantCreate grants what a create of a new Arc needs: create on the Arc and
		// update on the root directory, which the Arc sits in.
		grantCreate := func(ctx SpecContext) {
			GinkgoHelper()
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionCreate,
				resource.ID{Type: resource.TypeArc},
			)
			grantUpdateOn(ctx, author.ResourceID(), directory.ResourceID(root))
		}

		Describe("With an idempotency key", func() {
			var (
				arcKey uuid.UUID
				key    string
			)
			BeforeEach(func(ctx SpecContext) {
				grantCreate(ctx)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionRetrieve,
					resource.ID{Type: resource.TypeArc},
				)
				arcKey = uuid.New()
				key = uuid.New().String()
			})
			send := func(ctx context.Context, name string) (apiarc.CreateResponse, error) {
				a := apiarc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Key:  arcKey,
					Name: name,
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Doc: text.Create("a -> b"), Raw: "a -> c"},
					}},
				}}}
				return create(
					KeyedCtx(AuthedCtx(ctx, author), key),
					apiarc.CreateRequest{Arcs: []apiarc.Arc{a}},
				)
			}

			It("Should return the same materialized Arc for a retry", func(
				ctx SpecContext,
			) {
				MustSucceed(send(ctx, key))
				second := MustSucceed(send(ctx, key))
				Expect(second.Arcs).To(HaveLen(1))
				Expect(second.Arcs[0].GorpKey()).To(Equal(arcKey))
				Expect(textOf(second.Arcs[0].Base()).Raw).To(Equal("a -> b"))
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				Expect(send(ctx, "other")).Error().
					To(MatchError(idempotency.ErrMismatch))
			})

			It("Should fail a replay of an Arc that no longer exists", func(
				ctx SpecContext,
			) {
				tx := DeferClose(db.OpenTx())
				Expect(apiSvc.Replay().Retrieve(
					ctx,
					tx,
					gorp.IdempotencyRecord[arc.Key]{Keys: []arc.Key{uuid.New()}},
				)).Error().To(MatchError(query.ErrNotFound))
			})
		})

		It(
			"Should materialize the stored document, not echo a client-supplied Raw",
			func(ctx SpecContext) {
				grantCreate(ctx)
				a := apiarc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: "lying-raw",
					Source: arc.Source{
						Variant: arc.TextSource{
							Text: text.Text{Doc: text.Create("a -> b"), Raw: "a -> c"},
						},
					},
				}}}
				res := MustSucceed(
					create(AuthedCtx(ctx, author), apiarc.CreateRequest{
						Arcs: []apiarc.Arc{a},
					}),
				)
				Expect(textOf(res.Arcs[0].Base()).Raw).To(Equal("a -> b"))
			},
		)

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantCreate(ctx)
			rec := &Recorder[arc.Key, arc.Action]{}
			DeferCleanup(arcSvc.OnAction(rec.Record))
			res := MustSucceed(
				create(AuthedCtx(ctx, author), apiarc.CreateRequest{
					Arcs:        []apiarc.Arc{newArc("broadcast")},
					DispatchKey: "dk-create",
				}),
			)
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].Key).To(Equal(res.Arcs[0].Base().Key))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		})

		It("Should deny a caller without create access", func(ctx SpecContext) {
			grantUpdateOn(ctx, author.ResourceID(), directory.ResourceID(root))
			a := newArc("create-denied")
			Expect(create(AuthedCtx(ctx, author), apiarc.CreateRequest{
				Arcs: []apiarc.Arc{a},
			})).Error().To(denied(author, access.ActionCreate, a.ResourceID()))
			Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It(
			"Should deny a caller without update access to the root directory",
			func(ctx SpecContext) {
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionCreate,
					resource.ID{Type: resource.TypeArc},
				)
				a := newArc("create-no-root")
				Expect(create(AuthedCtx(ctx, author), apiarc.CreateRequest{
					Arcs: []apiarc.Arc{a},
				})).Error().To(
					denied(author, access.ActionUpdate, directory.ResourceID(root)),
				)
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeFalse())
			},
		)
	})

	Describe("Delete", func() {
		It(
			"Should delete an Arc with delete access and update on its parent",
			func(ctx SpecContext) {
				a := createArc(ctx, "delete-ok")
				grantOn(ctx, author.ResourceID(), access.ActionDelete, a.ResourceID())
				grantUpdateOn(ctx, author.ResourceID(), directory.ResourceID(root))
				MustSucceed(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				}))
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeFalse())
			},
		)

		It("Should deny a caller without delete access", func(ctx SpecContext) {
			a := createArc(ctx, "delete-denied")
			grantUpdateOn(ctx, author.ResourceID(), directory.ResourceID(root))
			Expect(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
				Keys: []arc.Key{a.Base().Key},
			})).Error().To(denied(author, access.ActionDelete, a.ResourceID()))
			Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Exists(ctx, db)).To(BeTrue())
		})

		It(
			"Should deny a caller without update access to the directory of the Arc",
			func(ctx SpecContext) {
				a := createArc(ctx, "delete-no-root")
				grantOn(ctx, author.ResourceID(), access.ActionDelete, a.ResourceID())
				Expect(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				})).Error().To(
					denied(author, access.ActionUpdate, directory.ResourceID(root)),
				)
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeTrue())
			},
		)

		Describe("an Arc with a task", func() {
			// grantAllButTaskDelete grants what deleting a deployed Arc needs except
			// delete on its task: delete on the Arc and the task's status, and update
			// on the directory, the task that holds the status, and the rack.
			grantAllButTaskDelete := func(ctx SpecContext, a arc.Arc) {
				GinkgoHelper()
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionDelete,
					a.ResourceID(),
					resource.ID{Type: resource.TypeStatus},
				)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					directory.ResourceID(root),
					resource.ID{Type: resource.TypeTask},
					testRack.ResourceID(),
				)
			}

			It("Should deny a caller without delete access to the task", func(
				ctx SpecContext,
			) {
				a := createArc(ctx, "delete-deployed-denied")
				tsk := deploy(ctx, a)
				grantAllButTaskDelete(ctx, a)
				Expect(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				})).Error().To(
					denied(author, access.ActionDelete, task.ResourceID(tsk.Key)),
				)
				Expect(taskSvc.NewRetrieve().
					Where(task.MatchKeys(tsk.Key)).
					Exists(ctx, db)).To(BeTrue())
			})

			It("Should delete the Arc and its task with delete access to both", func(
				ctx SpecContext,
			) {
				a := createArc(ctx, "delete-deployed-ok")
				tsk := deploy(ctx, a)
				grantAllButTaskDelete(ctx, a)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionDelete,
					task.ResourceID(tsk.Key),
				)
				MustSucceed(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				}))
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeFalse())
				Expect(taskSvc.NewRetrieve().
					Where(task.MatchKeys(tsk.Key)).
					Exists(ctx, db)).To(BeFalse())
			})

			It("Should not stop a running task without delete access to it", func(
				ctx SpecContext,
			) {
				a := createArc(ctx, "delete-running-denied")
				tsk := deployRunning(ctx, a)
				grantAllButTaskDelete(ctx, a)
				// The stop clock never moves, so a delete that waited for the stop
				// would not return.
				Expect(del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				})).Error().To(
					denied(author, access.ActionDelete, task.ResourceID(tsk.Key)),
				)
			})

			It("Should take no write lock while it waits for a task to stop", func(
				ctx SpecContext,
			) {
				a := createArc(ctx, "delete-running-ok")
				tsk := deployRunning(ctx, a)
				grantAllButTaskDelete(ctx, a)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionDelete,
					task.ResourceID(tsk.Key),
				)
				stops := stopClock.Pending()
				deleted := make(chan error, 1)
				go func() {
					_, err := del(AuthedCtx(ctx, author), apiarc.DeleteRequest{
						Keys: []arc.Key{a.Base().Key},
					})
					deleted <- err
				}()
				// A write lock held while the delete waits for the stop would block the
				// status write, so the delete would never see the stop.
				Eventually(stopClock.Pending).Should(Equal(stops + 1))
				Expect(deleted).ToNot(Receive())
				setRunning(ctx, tsk, false)
				Eventually(deleted).Should(Receive(Not(HaveOccurred())))
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeFalse())
			})

			It("Should keep the Arc when the caller cancels", func(ctx SpecContext) {
				a := createArc(ctx, "delete-running-canceled")
				tsk := deployRunning(ctx, a)
				grantAllButTaskDelete(ctx, a)
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionDelete,
					task.ResourceID(tsk.Key),
				)
				reqCtx, cancel := context.WithCancel(ctx)
				defer time.AfterFunc(50*time.Millisecond, cancel).Stop()
				Expect(del(AuthedCtx(reqCtx, author), apiarc.DeleteRequest{
					Keys: []arc.Key{a.Base().Key},
				})).Error().To(MatchError(context.Canceled))
				Expect(arcSvc.NewRetrieve().
					Where(arc.MatchKeys(a.Base().Key)).
					Exists(ctx, db)).To(BeTrue())
			})
		})
	})

	Describe("Dispatch", func() {
		Describe("access control", func() {
			It(
				"Should reject the request with access.ErrDenied when the subject has no policy",
				func(ctx SpecContext) {
					a := createArc(ctx, "no-policy")
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         a.Base().Key,
							DispatchKey: "sess-1",
							Actions: []arc.Action{
								arc.NewRemoveNodeAction(arc.RemoveNodePayload{
									Key: "n1",
								}),
							},
						},
					)).Error().To(MatchError(access.ErrDenied))
				},
			)

			It(
				"Should accept the request when the subject's policy permits update on the target Arc",
				func(ctx SpecContext) {
					a := createArc(ctx, "with-policy")
					grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         a.Base().Key,
							DispatchKey: "sess-1",
							Actions: []arc.Action{
								arc.NewSetNodeAction(arc.SetNodePayload{
									Node: graph.Node{
										Key:      "n1",
										Position: spatial.XY{X: 1, Y: 2},
									},
								}),
							},
						},
					)).Error().To(Succeed())
					var res arc.Arc
					Expect(arcSvc.NewRetrieve().
						Where(arc.MatchKeys(a.Base().Key)).
						Entry(&res).Exec(ctx, db)).To(Succeed())
					Expect(graphOf(res.Base()).Nodes).To(HaveLen(1))
					Expect(
						graphOf(res.Base()).Nodes[0].Position,
					).To(Equal(spatial.XY{X: 1, Y: 2}))
				},
			)

			It(
				"Should reject when the subject's policy targets a different Arc",
				func(ctx SpecContext) {
					a := createArc(ctx, "policy-target")
					b := createArc(ctx, "no-policy-target")
					grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         b.Base().Key,
							DispatchKey: "sess-1",
							Actions: []arc.Action{
								arc.NewRemoveNodeAction(arc.RemoveNodePayload{
									Key: "n1",
								}),
							},
						},
					)).Error().To(MatchError(access.ErrDenied))
				},
			)
		})

		Describe("delegation to Writer.Apply", func() {
			It(
				"Should apply a multi-action sequence to the target Arc",
				func(ctx SpecContext) {
					a := createArc(ctx, "multi-action")
					grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         a.Base().Key,
							DispatchKey: "sess-1",
							Actions: []arc.Action{
								arc.NewSetNodeAction(
									arc.SetNodePayload{Node: graph.Node{Key: "n1"}},
								),
								arc.NewSetNodeAction(
									arc.SetNodePayload{Node: graph.Node{Key: "n2"}},
								),
								arc.NewSetAction(
									arc.SetPayload{
										Path:  []string{"name"},
										Value: "renamed-multi",
									},
								),
							},
						},
					)).Error().To(Succeed())
					var res arc.Arc
					Expect(arcSvc.NewRetrieve().
						Where(arc.MatchKeys(a.Base().Key)).
						Entry(&res).Exec(ctx, db)).To(Succeed())
					Expect(graphOf(res.Base()).Nodes).To(HaveLen(2))
					Expect(res.Base().Name).To(Equal("renamed-multi"))
				},
			)

			It(
				"Should bubble up query.ErrNotFound when the target Arc does not exist",
				func(ctx SpecContext) {
					missing := uuid.New()
					grantUpdateOn(ctx, author.ResourceID(), arc.ResourceID(missing))
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         missing,
							DispatchKey: "sess-1",
							Actions: []arc.Action{
								arc.NewSetAction(
									arc.SetPayload{
										Path:  []string{"name"},
										Value: "ghost",
									},
								),
							},
						},
					)).Error().To(MatchError(query.ErrNotFound))
				},
			)
		})

		Describe("subject identity propagation", func() {
			It(
				"Should pass the DispatchKey verbatim into the action observer",
				func(ctx SpecContext) {
					a := createArc(ctx, "session-propagation")
					grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
					seen := make(chan scopedAction, 1)
					DeferCleanup(
						arcSvc.OnAction(func(_ context.Context, sa scopedAction) {
							seen <- sa
						}),
					)
					Expect(dispatch(
						AuthedCtx(ctx, author), apiarc.DispatchRequest{
							Key:         a.Base().Key,
							DispatchKey: "session-marker-xyz",
							Actions: []arc.Action{
								arc.NewSetNodeAction(arc.SetNodePayload{
									Node: graph.Node{Key: "n1"},
								}),
							},
						},
					)).Error().To(Succeed())
					var got scopedAction
					Eventually(seen).Should(Receive(&got))
					Expect(got.Key).To(Equal(a.Base().Key))
					Expect(got.DispatchKey).To(Equal("session-marker-xyz"))
					Expect(got.Seq).To(BeNumerically(">", uint64(0)))
					Expect(got.Actions).To(HaveLen(1))
				},
			)
		})
	})

	Describe("UpdateTask", func() {
		// grantTask grants what a bind needs other than retrieve on the arc: create on
		// the task and its status, and update on the rack, which the task sits in.
		grantTask := func(ctx SpecContext) {
			GinkgoHelper()
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionCreate,
				resource.ID{Type: resource.TypeTask},
				resource.ID{Type: resource.TypeStatus},
			)
			grantUpdateOn(ctx, author.ResourceID(), testRack.ResourceID())
		}
		bind := func(ctx SpecContext, a arc.Arc) (apiarc.UpdateTaskResponse, error) {
			return updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
				Key:  a.Base().Key,
				Rack: new(testRack.Key),
			})
		}

		It(
			"Should reject the request when the subject has no policy",
			func(ctx SpecContext) {
				a := createArc(ctx, "set-rack-no-policy")
				Expect(bind(ctx, a)).Error().To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should reject when the subject may update the arc but not create tasks",
			func(ctx SpecContext) {
				a := createArc(ctx, "set-rack-no-task-policy")
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
				Expect(bind(ctx, a)).Error().To(denied(
					author,
					access.ActionCreate,
					resource.ID{Type: resource.TypeTask},
				))
			},
		)

		It(
			"Should reject a bind without retrieve access to the arc",
			func(ctx SpecContext) {
				a := createArc(ctx, "set-rack-no-arc-retrieve")
				grantTask(ctx)
				Expect(bind(ctx, a)).Error().
					To(denied(author, access.ActionRetrieve, a.ResourceID()))
			},
		)

		It(
			"Should reject a bind without update access to the rack",
			func(ctx SpecContext) {
				a := createArc(ctx, "set-rack-no-rack-update")
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				grantOn(
					ctx,
					author.ResourceID(),
					access.ActionCreate,
					resource.ID{Type: resource.TypeTask},
					resource.ID{Type: resource.TypeStatus},
				)
				Expect(bind(ctx, a)).Error().
					To(denied(author, access.ActionUpdate, testRack.ResourceID()))
			},
		)

		It("Should bind the rack and return the task", func(ctx SpecContext) {
			a := createArc(ctx, "set-rack-ok")
			grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
			grantTask(ctx)
			res := MustSucceed(bind(ctx, a))
			Expect(res.Task).ToNot(BeNil())
			Expect(res.Task.Rack).To(Equal(testRack.Key))
			Expect(
				res.Task.Config,
			).To(HaveKeyWithValue("arc_key", a.Base().Key.String()))
			Expect(res.Task.Config).To(HaveKey("hash"))
		})

		It("Should clear the rack with task delete permission", func(ctx SpecContext) {
			a := createArc(ctx, "clear-rack-ok")
			deploy(ctx, a)
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionDelete,
				resource.ID{Type: resource.TypeTask},
				resource.ID{Type: resource.TypeStatus},
			)
			grantUpdateOn(ctx, author.ResourceID(), testRack.ResourceID())
			res := MustSucceed(
				updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
					Key:    a.Base().Key,
					Unbind: true,
				}),
			)
			Expect(res.Task).To(BeNil())
			Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(a.Base().Key)).
				Exec(ctx, db)).To(Succeed())
		})

		It(
			"Should reject a clear without task delete permission",
			func(ctx SpecContext) {
				a := createArc(ctx, "clear-rack-no-task-delete")
				deploy(ctx, a)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					resource.ID{Type: resource.TypeTask},
					testRack.ResourceID(),
				)
				Expect(updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
					Key:    a.Base().Key,
					Unbind: true,
				})).Error().To(MatchError(access.ErrDenied))
			},
		)

		DescribeTable(
			"Should reject a malformed request with a validation error",
			func(ctx SpecContext, req apiarc.UpdateTaskRequest, msg string) {
				a := createArc(ctx, "malformed-update-task")
				req.Key = a.Base().Key
				Expect(updateTask(AuthedCtx(ctx, author), req)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry(
				"rack of 0",
				apiarc.UpdateTaskRequest{Rack: new(rack.Key(0))},
				"rack: must be a rack, not 0",
			),
			Entry(
				"unbind with a rack",
				apiarc.UpdateTaskRequest{Unbind: true, Rack: new(rack.Key(1))},
				"rack: must be empty when unbinding",
			),
		)

		It(
			"Should reject a performance change without task update permission",
			func(ctx SpecContext) {
				a := createArc(ctx, "performance-no-task-policy")
				deploy(ctx, a)
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				grantUpdateOn(ctx, author.ResourceID(), a.ResourceID())
				Expect(
					updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
						Key:         a.Base().Key,
						Performance: new(arctask.PerformanceHigh),
					}),
				).Error().To(denied(
					author,
					access.ActionUpdate,
					resource.ID{Type: resource.TypeTask},
				))
			},
		)

		It(
			"Should reject a performance change without retrieve access to the arc",
			func(ctx SpecContext) {
				a := createArc(ctx, "performance-no-arc-retrieve")
				deploy(ctx, a)
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					resource.ID{Type: resource.TypeTask},
				)
				Expect(
					updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
						Key:         a.Base().Key,
						Performance: new(arctask.PerformanceHigh),
					}),
				).Error().To(denied(author, access.ActionRetrieve, a.ResourceID()))
			},
		)

		It(
			"Should set the performance with task update permission",
			func(ctx SpecContext) {
				a := createArc(ctx, "performance-ok")
				deploy(ctx, a)
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					resource.ID{Type: resource.TypeTask},
				)
				res := MustSucceed(
					updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
						Key:         a.Base().Key,
						Performance: new(arctask.PerformanceHigh),
					}),
				)
				Expect(res.Task.Rack).To(Equal(testRack.Key))
				Expect(res.Task.Config).To(HaveKeyWithValue("performance", "high"))
			},
		)

		It(
			"Should set auto start with task update permission",
			func(ctx SpecContext) {
				a := createArc(ctx, "auto-start-ok")
				deploy(ctx, a)
				grantOn(ctx, author.ResourceID(), access.ActionRetrieve, a.ResourceID())
				grantUpdateOn(
					ctx,
					author.ResourceID(),
					resource.ID{Type: resource.TypeTask},
				)
				res := MustSucceed(
					updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
						Key:       a.Base().Key,
						AutoStart: new(true),
					}),
				)
				Expect(res.Task.Config).To(HaveKeyWithValue("auto_start", true))
			},
		)

		It("Should bubble up not found for a nonexistent arc", func(ctx SpecContext) {
			grantOn(
				ctx,
				author.ResourceID(),
				access.ActionRetrieve,
				resource.ID{Type: resource.TypeArc},
			)
			Expect(updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
				Key:  uuid.New(),
				Rack: new(testRack.Key),
			})).Error().To(MatchError(query.ErrNotFound))
		})

		It(
			"Should deny a missing arc to a subject that cannot retrieve it",
			func(ctx SpecContext) {
				key := uuid.New()
				Expect(updateTask(AuthedCtx(ctx, author), apiarc.UpdateTaskRequest{
					Key:  key,
					Rack: new(testRack.Key),
				})).Error().To(denied(
					author,
					access.ActionRetrieve,
					arc.ResourceID(key),
				))
			},
		)
	})
})
