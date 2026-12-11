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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: one answer for a hidden record and a missing record",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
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
			svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
				RBAC:     layer.RBAC,
				Impact:   layer.Impact,
				Tree:     layer.Tree,
				Channel:  layer.Channel,
				Resource: layer.Resource,
			}))
			binder := MustSucceed(bind.NewService(bind.ServiceConfig{
				IdempotencySecret: []byte("secret"),
				Holders:           layer.TaskHolders,
				DB:                db,
				RBAC:              layer.RBAC,
				Held:              apiauth.HeldTables(),
				Mirrors:           channel.MirrorTables(),
			}))
			plan = bind.Read(binder, svc.Plan)
			apply = svc.ApplyHandler(binder)
			proj = project.Project{Name: "answers"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
		})

		createChannel := func(
			ctx SpecContext,
			name string,
			g *group.Key,
		) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		// createRunningTask creates a task that reads ch and reports running, on a new
		// rack, because the rack monitor marks the tasks of a silent rack as not
		// running.
		createRunningTask := func(ctx SpecContext, ch channel.Key) task.Task {
			GinkgoHelper()
			r := rack.Rack{Name: "Driver"}
			dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			t := task.Task{
				Name: "modbus_read",
				Type: "modbus_read",
				Rack: r.Key,
				Config: msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{map[string]any{
						"type":    "coil",
						"key":     "coil-1",
						"channel": ch,
					}},
				},
				Status: &task.Status{
					Variant: status.VariantSuccess,
					Message: "Task is running",
					Time:    telem.Now(),
					Details: task.StatusDetails{Running: true},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t
		}
		createFolder := func(ctx SpecContext) group.Group {
			GinkgoHelper()
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		// deleteShown creates a channel in folder g, shows it in a schematic, and
		// deletes it, so a tombstone keeps its path. It returns the channel and the
		// schematic.
		deleteShown := func(
			ctx SpecContext,
			g group.Group,
		) (channel.Channel, schematic.Key) {
			GinkgoHelper()
			ch := createChannel(ctx, UniqueChannelName(), &g.Key)
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = ch.Key()
			s := schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Schematic.NewWriter(tx).Create(ctx, &s); err != nil {
					return err
				}
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			return ch, s.Key
		}
		shown := func(ctx SpecContext, k schematic.Key) channel.Key {
			GinkgoHelper()
			var s schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(k)).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			value, ok := s.Nodes[0].Config.Variant.(schematic.ValueNodeConfig)
			Expect(ok).To(BeTrue())
			return value.Channel
		}
		groupOf := func(ctx SpecContext, k channel.Key) *group.Key {
			GinkgoHelper()
			var ch channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch.Group
		}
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
		// createUser creates a user that may retrieve, update, and delete objects.
		createUser := func(ctx SpecContext, objects ...resource.ID) user.User {
			GinkgoHelper()
			u := MustSucceed(rbactestutil.CreateUser(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				user.User{Name: uuid.New().String()},
			))
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				u.Key,
				[]access.Action{
					access.ActionRetrieve,
					access.ActionUpdate,
					access.ActionDelete,
				},
				objects...,
			))
			return u
		}
		// streamCommands sends each command written to the task command channel on
		// the returned channel. It returns once the stream is live.
		streamCommands := func(ctx SpecContext) <-chan task.Command {
			GinkgoHelper()
			streamer := MustSucceed(layer.Framer.NewStreamer(
				ctx,
				framer.StreamerConfig{
					Keys:        channel.Keys{layer.Task.CommandChannelKey()},
					SendOpenAck: true,
				},
			))
			requests, responses := confluencetestutil.Attach(streamer, 2)
			sCtx, cancel := signal.Isolated()
			shutdown := signal.NewHardShutdown(sCtx, cancel)
			streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(responses.Outlet()).Should(Receive())
			commands := make(chan task.Command, 16)
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				for res := range responses.Outlet() {
					for series := range res.Frame.Series() {
						for sample := range series.Samples() {
							var cmd task.Command
							Expect(json.Unmarshal(sample, &cmd)).To(Succeed())
							commands <- cmd
						}
					}
				}
			}()
			DeferCleanup(func() {
				requests.Close()
				Eventually(done).Should(BeClosed())
				Expect(shutdown.Close()).To(Succeed())
			})
			return commands
		}
		deleteOf := func(ch channel.Channel) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.DeleteChange{
				Records: []resource.ID{channel.ResourceID(ch.Key())},
			}}
		}
		pickOf := func(id resource.ID, pick impact.Effect) map[string]impact.Effect {
			return map[string]impact.Effect{id.String(): pick}
		}
		// refused matches the denial of a record that the subject cannot retrieve,
		// which holds none of hidden.
		refused := func(hidden ...string) types.GomegaMatcher {
			matchers := make([]types.GomegaMatcher, 0, 2+len(hidden))
			matchers = append(
				matchers,
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("a record that it cannot retrieve")),
			)
			for _, h := range hidden {
				matchers = append(matchers, Not(MatchError(ContainSubstring(h))))
			}
			return SatisfyAll(matchers...)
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
					t := createRunningTask(ctx, ch.Key())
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
					hiddenTask := createRunningTask(ctx, hiddenCh.Key())
					missingCh := createChannel(ctx, UniqueChannelName(), nil)
					missingTask := createRunningTask(ctx, missingCh.Key())
					u := createUser(
						ctx,
						channel.ResourceID(hiddenCh.Key()),
						channel.ResourceID(missingCh.Key()),
					)
					commands := streamCommands(ctx)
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
				g = createFolder(ctx)
				dead, s = deleteShown(ctx, g)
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
			moveTo := func(g group.Group, live channel.Channel) apiimpact.Change {
				return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
					Channels: []channel.Key{live.Key()},
					Group:    &g.Key,
				}}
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
				t := createRunningTask(ctx, ch.Key())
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
