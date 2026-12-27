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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: one answer for a hidden record and a missing record",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			r     = &records{}
			layer *service.Layer
			db    *gorp.DB
			proj  project.Project
			plan  freighter.UnaryHandler[apiimpact.PlanRequest, apiimpact.Response]
			apply freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			layer = MustOpenContext(svclayer.Open(ctx, node))
			svc, binder := openRoutes(db, layer)
			plan = svc.PlanHandler(binder)
			apply = svc.ApplyHandler(binder)
			proj = project.Project{Name: "answers"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
			*r = records{db: db, layer: layer, proj: proj.Key}
		})

		createChannel, createFolder := r.createChannel, r.createFolder
		deleteShown, shown, groupOf := r.deleteShown, r.shown, r.groupOf
		createUser := r.createUser
		// expectHeld checks that ch and the task t still exist.
		expectHeld := func(ctx SpecContext, ch channel.Channel, t task.Task) {
			GinkgoHelper()
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, db)).To(BeTrue())
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Exists(ctx, db)).To(BeTrue())
		}
		pickOf := func(id resource.ID, pick impact.Effect) map[string]impact.Effect {
			return map[string]impact.Effect{id.String(): pick}
		}
		// answerOf returns the error of a refused request, and expects the request to
		// give no response with it, so a denial carries no plan.
		answerOf := func(res apiimpact.Response, err error) error {
			GinkgoHelper()
			Expect(res).To(BeZero(), "a refused request gave a response")
			return err
		}
		// expectOneAnswer expects the answer to a request about a hidden record and the
		// answer to the same request about a missing record to be one denial, which
		// names none of hidden.
		expectOneAnswer := func(ofHidden, ofMissing error, hidden ...string) {
			GinkgoHelper()
			Expect(ofHidden).To(refused(hidden...))
			Expect(ofMissing).To(refused(hidden...))
			Expect(ofHidden.Error()).To(Equal(ofMissing.Error()))
		}

		Describe("A pick in a delete", func() {
			DescribeTable(
				"Should answer a plan that picks a hidden holder as it answers the "+
					"pick of a missing record",
				func(ctx SpecContext, pick impact.Effect) {
					ch := createChannel(ctx, UniqueChannelName(), nil)
					t := createRunningTask(ctx, db, layer, ch.Key())
					u := createUser(ctx, channel.ResourceID(ch.Key()))
					ofHidden := answerOf(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
						Change: deleteOf(ch),
						Picks:  pickOf(t.ResourceID(), pick),
					}))
					ofMissing := answerOf(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
						Change: deleteOf(ch),
						Picks:  pickOf(task.ResourceID(uuid.New()), pick),
					}))
					expectOneAnswer(ofHidden, ofMissing, t.Key.String())
					expectHeld(ctx, ch, t)
				},
				Entry("keep", impact.EffectKeep),
				Entry("delete", impact.EffectDelete),
			)

			DescribeTable(
				"Should answer an apply that picks a hidden running holder as it "+
					"answers the pick of a missing record, and stop and delete nothing",
				func(ctx SpecContext, pick impact.Effect) {
					hiddenCh := createChannel(ctx, UniqueChannelName(), nil)
					hiddenTask := createRunningTask(ctx, db, layer, hiddenCh.Key())
					missingCh := createChannel(ctx, UniqueChannelName(), nil)
					missingTask := createRunningTask(ctx, db, layer, missingCh.Key())
					u := createUser(
						ctx,
						channel.ResourceID(hiddenCh.Key()),
						channel.ResourceID(missingCh.Key()),
					)
					commands := streamCommands(ctx, layer)
					ofHidden := answerOf(
						apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
							Change: deleteOf(hiddenCh),
							Picks:  pickOf(hiddenTask.ResourceID(), pick),
						}),
					)
					ofMissing := answerOf(
						apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
							Change: deleteOf(missingCh),
							Picks:  pickOf(task.ResourceID(uuid.New()), pick),
						}),
					)
					expectOneAnswer(
						ofHidden,
						ofMissing,
						hiddenTask.Key.String(),
						missingTask.Key.String(),
					)
					Consistently(commands).
						WithTimeout(500 * time.Millisecond).
						ShouldNot(Receive())
					expectHeld(ctx, hiddenCh, hiddenTask)
					expectHeld(ctx, missingCh, missingTask)
				},
				Entry("keep", impact.EffectKeep),
				Entry("delete", impact.EffectDelete),
			)
		})

		Describe("A pick in a move", func() {
			// setUp makes a folder g, a channel dead in g that the schematic s shows
			// and that is then deleted, and a channel live at the top level with the
			// name of dead, so a move of live to g heals s.
			setUp := func(ctx SpecContext) (
				g group.Group,
				dead, live channel.Channel,
				s schematic.Key,
			) {
				GinkgoHelper()
				g = createFolder(ctx, nil)
				dead, s = deleteShown(ctx, UniqueChannelName(), g)
				live = createChannel(ctx, dead.Name, nil)
				return g, dead, live, s
			}
			// seen returns the records of a setUp that the subject can retrieve: all
			// but the schematic.
			seen := func(g group.Group, dead, live channel.Channel) []resource.ID {
				return []resource.ID{
					g.ResourceID(),
					channel.ResourceID(dead.Key()),
					channel.ResourceID(live.Key()),
				}
			}
			// expectKept checks that live is still at the top level, that dead still
			// has its tombstone, and that s still shows dead.
			expectKept := func(
				ctx SpecContext,
				dead, live channel.Channel,
				s schematic.Key,
			) {
				GinkgoHelper()
				Expect(groupOf(ctx, live.Key())).To(BeNil())
				Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
				Expect(shown(ctx, s)).To(Equal(dead.Key()))
			}

			DescribeTable(
				"Should answer a plan that picks a hidden holder as it answers the "+
					"pick of a missing record",
				func(ctx SpecContext, pick impact.Effect) {
					g, dead, live, s := setUp(ctx)
					u := createUser(ctx, seen(g, dead, live)...)
					ofHidden := answerOf(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
						Change: moveTo(g, live),
						Picks:  pickOf(schematic.ResourceID(s), pick),
					}))
					ofMissing := answerOf(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
						Change: moveTo(g, live),
						Picks:  pickOf(schematic.ResourceID(uuid.New()), pick),
					}))
					expectOneAnswer(ofHidden, ofMissing, s.String())
					expectKept(ctx, dead, live, s)
				},
				Entry("keep", impact.EffectKeep),
				Entry("delete", impact.EffectDelete),
			)

			DescribeTable(
				"Should refuse an apply with no token that picks a hidden holder as "+
					"it refuses the pick of a missing record, and write nothing",
				func(ctx SpecContext, pick impact.Effect) {
					hiddenG, hiddenDead, hiddenLive, hiddenS := setUp(ctx)
					missingG, missingDead, missingLive, missingS := setUp(ctx)
					u := createUser(ctx, append(
						seen(hiddenG, hiddenDead, hiddenLive),
						seen(missingG, missingDead, missingLive)...,
					)...)
					ofHidden := answerOf(
						apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
							Change: moveTo(hiddenG, hiddenLive),
							Picks:  pickOf(schematic.ResourceID(hiddenS), pick),
						}),
					)
					ofMissing := answerOf(
						apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
							Change: moveTo(missingG, missingLive),
							Picks:  pickOf(schematic.ResourceID(uuid.New()), pick),
						}),
					)
					expectOneAnswer(
						ofHidden,
						ofMissing,
						hiddenS.String(),
						missingS.String(),
					)
					expectKept(ctx, hiddenDead, hiddenLive, hiddenS)
					expectKept(ctx, missingDead, missingLive, missingS)
				},
				Entry("keep", impact.EffectKeep),
				Entry("delete", impact.EffectDelete),
			)

			It("Should apply a keep with no token on a schematic that the subject can "+
				"retrieve", func(ctx SpecContext) {
				g, dead, live, s := setUp(ctx)
				u := createUser(
					ctx,
					append(seen(g, dead, live), schematic.ResourceID(s))...,
				)
				MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: moveTo(g, live),
					Picks:  pickOf(schematic.ResourceID(s), impact.EffectKeep),
				}))
				Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
				Expect(shown(ctx, s)).To(Equal(dead.Key()))
			})
		})

		Describe("A token", func() {
			It("Should answer an apply whose token guesses a hidden holder as it "+
				"answers a wrong guess", func(ctx SpecContext) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				t := createRunningTask(ctx, db, layer, ch.Key())
				u := createUser(ctx, channel.ResourceID(ch.Key()))
				records := []resource.ID{channel.ResourceID(ch.Key())}
				guess := func(holder resource.ID, holderName string) string {
					return impact.Token(
						"delete",
						records,
						impact.Plan{Entries: []impact.Entry{{
							Record: holder,
							Effect: impact.EffectRestrict,
						}}},
						ch.Name,
						holderName,
					)
				}
				right := guess(t.ResourceID(), t.Name)
				Expect(right).To(Equal(MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					records,
					impact.PlanOptions{},
				)).Token))
				ofRight := answerOf(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Token:  right,
				}))
				ofWrongKey := answerOf(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Token:  guess(task.ResourceID(uuid.New()), t.Name),
				}))
				expectOneAnswer(ofRight, ofWrongKey, t.Key.String())
				ofWrongName := answerOf(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Token:  guess(t.ResourceID(), "not_"+t.Name),
				}))
				expectOneAnswer(ofRight, ofWrongName, t.Key.String())
				expectHeld(ctx, ch, t)
			})
		})
	},
)
