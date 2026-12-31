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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Routes over records that the subject cannot retrieve",
	Ordered,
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
			layer, db = openLayer(ctx)
			svc, binder := openRoutes(db, layer)
			plan = svc.PlanHandler(binder)
			apply = svc.ApplyHandler(binder)
			proj = createProject(ctx, db, layer, "refusals")
			*r = records{db: db, layer: layer, proj: proj.Key}
		})

		createChannel, createFolder := r.createChannel, r.createFolder
		deleteShown := r.deleteShown
		createTask := func(ctx SpecContext, ch channel.Key) task.Task {
			GinkgoHelper()
			dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
			tsk := modbustestutil.NewReadTask(dev.Key, ch)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Modbus.Servers.NewWriter(tx).
					Create(ctx, &dev); err != nil {
					return err
				}
				return layer.Task.NewWriter(tx).Create(ctx, &tsk)
			})).To(Succeed())
			return tsk
		}
		createUser := r.createUserWith
		all := []access.Action{
			access.ActionRetrieve,
			access.ActionUpdate,
			access.ActionDelete,
		}

		Describe("A holder that the subject cannot retrieve", func() {
			// expectKept checks that ch and the task tsk still exist.
			expectKept := func(ctx SpecContext, ch channel.Channel, tsk task.Task) {
				GinkgoHelper()
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, db)).To(BeTrue())
				Expect(layer.Task.NewRetrieve().
					Where(task.MatchKeys(tsk.Key)).
					Exists(ctx, db)).To(BeTrue())
			}

			It("Should refuse the plan", func(ctx SpecContext) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				tsk := createTask(ctx, ch.Key())
				u := createUser(ctx, all, channel.ResourceID(ch.Key()))
				Expect(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: deleteOf(ch)},
				)).Error().To(refused(tsk.Key.String()))
				expectKept(ctx, ch, tsk)
			})

			It("Should refuse the apply, and write nothing", func(ctx SpecContext) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				tsk := createTask(ctx, ch.Key())
				u := createUser(ctx, all, channel.ResourceID(ch.Key()))
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Picks: map[string]impact.Effect{
						task.ResourceID(tsk.Key).String(): impact.EffectDelete,
					},
				})).Error().To(refused(tsk.Key.String()))
				expectKept(ctx, ch, tsk)
			})

			It("Should refuse the apply of a changed plan, and write nothing", func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				u := createUser(ctx, all, channel.ResourceID(ch.Key()))
				planned := MustSucceed(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: deleteOf(ch)},
				))
				deleted, ok := planned.Variant.(apiimpact.DeleteResponse)
				Expect(ok).To(BeTrue())
				Expect(deleted.Plan.Entries).To(BeEmpty())
				tsk := createTask(ctx, ch.Key())
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Token:  deleted.Plan.Token,
				})).Error().To(refused(tsk.Key.String()))
				expectKept(ctx, ch, tsk)
			})

			It("Should answer a pick for a hidden record as it answers a pick for no "+
				"record", func(ctx SpecContext) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				tsk := createTask(ctx, ch.Key())
				u := createUser(ctx, all, channel.ResourceID(ch.Key()))
				answers := func(guess resource.ID) []string {
					GinkgoHelper()
					picks := map[string]impact.Effect{guess.String(): impact.EffectKeep}
					planned, planErr := plan(
						AuthedCtx(ctx, u),
						apiimpact.PlanRequest{Change: deleteOf(ch), Picks: picks},
					)
					Expect(planned).To(BeZero())
					Expect(planErr).To(refused(guess.String()))
					applied, applyErr := apply(
						AuthedCtx(ctx, u),
						apiimpact.ApplyRequest{
							Change: deleteOf(ch),
							Picks:  picks,
						},
					)
					Expect(applied).To(BeZero())
					Expect(applyErr).To(refused(guess.String()))
					return []string{planErr.Error(), applyErr.Error()}
				}
				right := task.ResourceID(tsk.Key)
				wrong := task.ResourceID(uuid.New())
				Expect(answers(right)).To(Equal(answers(wrong)))
				expectKept(ctx, ch, tsk)
			})

			It("Should answer the token of a plan with a hidden holder as it answers "+
				"the token of another plan", func(ctx SpecContext) {
				ch := createChannel(ctx, UniqueChannelName(), nil)
				tsk := createTask(ctx, ch.Key())
				u := createUser(ctx, all, channel.ResourceID(ch.Key()))
				owner := createUser(
					ctx,
					all,
					channel.ResourceID(ch.Key()),
					task.ResourceID(tsk.Key),
				)
				planned := MustSucceed(plan(
					AuthedCtx(ctx, owner),
					apiimpact.PlanRequest{Change: deleteOf(ch)},
				))
				deleted, ok := planned.Variant.(apiimpact.DeleteResponse)
				Expect(ok).To(BeTrue())
				Expect(deleted.Plan.Entries).To(HaveLen(1))
				guessed := deleted.Plan
				guessed.Token = ""
				guessed.Entries = slices.Clone(guessed.Entries)
				guessed.Entries[0].Record = task.ResourceID(uuid.New())
				wrong := impact.Token(
					"delete",
					[]resource.ID{channel.ResourceID(ch.Key())},
					guessed,
					ch.Handle,
					tsk.Name,
				)
				answer := func(token string) string {
					GinkgoHelper()
					applied, err := apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
						Change: deleteOf(ch),
						Token:  token,
					})
					Expect(applied).To(BeZero())
					Expect(err).To(refused(tsk.Key.String()))
					return err.Error()
				}
				Expect(answer(deleted.Plan.Token)).To(Equal(answer(wrong)))
				expectKept(ctx, ch, tsk)
			})
		})

		Describe("A tombstone whose path passes a folder that the subject cannot "+
			"retrieve", func() {
			// setUp makes a folder top, a folder g in it, and a channel named name in g
			// that a schematic shows and that is then deleted, so its tombstone holds a
			// path through top. It then makes a channel named liveName at the top
			// level, and a user that may retrieve, update, and delete all but top.
			setUp := func(
				ctx SpecContext,
				name, liveName string,
			) (top, g group.Group, live, dead channel.Channel, u user.User) {
				GinkgoHelper()
				top = createFolder(ctx, nil)
				g = createFolder(ctx, &top)
				dead, s := deleteShown(ctx, name, g)
				live = createChannel(ctx, liveName, nil)
				u = createUser(
					ctx,
					all,
					g.ResourceID(),
					channel.ResourceID(live.Key()),
					channel.ResourceID(dead.Key()),
					schematic.ResourceID(s),
				)
				return top, g, live, dead, u
			}
			// expectKept checks that live is still at the top level and that the
			// tombstone of dead still holds its path.
			expectKept := func(ctx SpecContext, live, dead channel.Channel) {
				GinkgoHelper()
				var ch channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(live.Key())).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				Expect(ch.Group).To(BeNil())
				Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
			}

			It("Should plan the move for a subject that can retrieve the folder", func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				top, g, live, dead, u := setUp(ctx, name, name)
				MustSucceed(rbactestutil.Grant(
					ctx,
					db,
					layer.RBAC,
					layer.User,
					u.Key,
					all,
					top.ResourceID(),
				))
				planned := MustSucceed(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: moveTo(g, live)},
				))
				moved, ok := planned.Variant.(apiimpact.MoveChannelsResponse)
				Expect(ok).To(BeTrue())
				Expect(moved.Plan.Entries).To(ContainElement(SatisfyAll(
					HaveField("Record", channel.ResourceID(dead.Key())),
					HaveField("Path", HaveValue(Equal(top.Name+"."+g.Name+"."+name))),
				)))
			})

			It("Should refuse the plan", func(ctx SpecContext) {
				name := UniqueChannelName()
				top, g, live, dead, u := setUp(ctx, name, name)
				Expect(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: moveTo(g, live)},
				)).Error().To(refused(top.Key.String(), top.Name))
				expectKept(ctx, live, dead)
			})

			It("Should refuse the apply, and write nothing", func(ctx SpecContext) {
				name := UniqueChannelName()
				top, g, live, dead, u := setUp(ctx, name, name)
				// An apply with no token returns no entries to check. A token names no
				// subject, so the service's plan gives one.
				planned := MustSucceed(layer.Tree.Plan(
					ctx,
					db,
					layer.Tree.Move([]channel.Key{live.Key()}, &g.Key),
					nil,
					impact.PlanOptions{},
				))
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: moveTo(g, live),
					Token:  planned.Token,
				})).Error().To(refused(top.Key.String(), top.Name))
				expectKept(ctx, live, dead)
			})

			It("Should refuse the apply of a changed plan, and write nothing", func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				top, g, live, dead, u := setUp(ctx, name, UniqueChannelName())
				// The plan route refuses a move into g, whose path passes top.
				planned := MustSucceed(layer.Tree.Plan(
					ctx,
					db,
					layer.Tree.Move([]channel.Key{live.Key()}, &g.Key),
					nil,
					impact.PlanOptions{},
				))
				Expect(planned.Entries).To(BeEmpty())
				// Channels of a folder share no handle, so live takes the one of dead
				// only now.
				// The move then lands on the tombstone of dead.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).
						ChangeHandle(ctx, live.Key(), name, false)
				})).To(Succeed())
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: moveTo(g, live),
					Token:  planned.Token,
				})).Error().To(refused(top.Key.String(), top.Name))
				expectKept(ctx, live, dead)
			})

			It("Should refuse the plan and the apply of a rename onto its path", func(
				ctx SpecContext,
			) {
				name := UniqueChannelName()
				top, g, _, dead, u := setUp(ctx, name, UniqueChannelName())
				live := createChannel(ctx, UniqueChannelName(), &g.Key)
				MustSucceed(rbactestutil.Grant(
					ctx,
					db,
					layer.RBAC,
					layer.User,
					u.Key,
					all,
					channel.ResourceID(live.Key()),
				))
				change := apiimpact.Change{Variant: apiimpact.EditChannelChange{
					Channel: live.Key(),
					Handle:  &name,
				}}
				Expect(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: change},
				)).Error().To(refused(top.Key.String(), top.Name))
				planned := MustSucceed(layer.Tree.Plan(
					ctx,
					db,
					layer.Tree.ChangeHandle(live.Key(), name),
					nil,
					impact.PlanOptions{},
				))
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: change,
					Token:  planned.Token,
				})).Error().To(refused(top.Key.String(), top.Name))
				var ch channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(live.Key())).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				Expect(ch.Handle).To(Equal(live.Handle))
				Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
			})
		})

		Describe("A record whose path passes a folder that the subject cannot "+
			"retrieve", func() {
			type fixture struct {
				top, g, f group.Group
				ch, live  channel.Channel
				u         user.User
			}
			// setUp makes a folder top, a folder g in it, a channel ch in g, and a
			// folder f and a channel live at the top level. It then makes a user that
			// may retrieve, update, and delete all but top.
			setUp := func(ctx SpecContext) fixture {
				GinkgoHelper()
				var x fixture
				x.top = createFolder(ctx, nil)
				x.g = createFolder(ctx, &x.top)
				x.f = createFolder(ctx, nil)
				x.ch = createChannel(ctx, UniqueChannelName(), &x.g.Key)
				x.live = createChannel(ctx, UniqueChannelName(), nil)
				x.u = createUser(
					ctx,
					all,
					x.g.ResourceID(),
					x.f.ResourceID(),
					channel.ResourceID(x.ch.Key()),
					channel.ResourceID(x.live.Key()),
				)
				return x
			}
			// stored returns the channels and the folders below top of x, as the Core
			// holds them.
			stored := func(
				ctx SpecContext,
				x fixture,
			) ([]channel.Channel, []group.Group) {
				GinkgoHelper()
				var channels []channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(x.ch.Key(), x.live.Key())).
					Entries(&channels).
					Exec(ctx, db)).To(Succeed())
				var folders []group.Group
				Expect(layer.Group.NewRetrieve().
					Where(group.MatchKeys(x.g.Key, x.f.Key)).
					Entries(&folders).
					Exec(ctx, db)).To(Succeed())
				return channels, folders
			}
			// tokenOf returns the token of the tree service's plan of c, which names
			// no subject.
			tokenOf := func(ctx SpecContext, c apiimpact.Change) string {
				GinkgoHelper()
				var opts impact.PlanOptions
				var p impact.Plan
				switch v := c.Variant.(type) {
				case apiimpact.EditChannelChange:
					p = MustSucceed(
						layer.Tree.Plan(
							ctx,
							db,
							layer.Tree.ChangeHandle(v.Channel, v.Handle),
							nil,
							opts,
						),
					)
				case apiimpact.MoveChannelsChange:
					p = MustSucceed(
						layer.Tree.Plan(
							ctx, db, layer.Tree.Move(v.Channels, v.Group), nil, opts,
						),
					)
				case apiimpact.EditGroupChange:
					p = MustSucceed(
						layer.Tree.Plan(
							ctx,
							db,
							layer.Tree.ChangeGroupHandle(v.Group, v.Handle),
							nil,
							opts,
						),
					)
				case apiimpact.MoveGroupsChange:
					p = MustSucceed(
						layer.Tree.Plan(
							ctx,
							db,
							layer.Tree.MoveGroups(v.Groups, v.Parent),
							nil,
							opts,
						),
					)
				case apiimpact.MoveToTierChange:
					p = MustSucceed(
						layer.Tree.Plan(
							ctx,
							db,
							layer.Tree.MoveToTier(v.Channels, v.Groups, v.Project),
							nil,
							opts,
						),
					)
				case apiimpact.UngroupGroupsChange:
					p = MustSucceed(layer.Tree.PlanUngroup(ctx, db, v.Groups, nil, nil))
				case apiimpact.DeleteGroupsChange:
					p = MustSucceed(layer.Tree.PlanDelete(ctx, db, v.Groups))
				default:
					Fail("the change is not a change to the channel tree")
				}
				return p.Token
			}

			DescribeTable("Should refuse the plan and the apply, and write nothing",
				func(ctx SpecContext, changeOf func(fixture) apiimpact.Change) {
					x := setUp(ctx)
					c := changeOf(x)
					channels, folders := stored(ctx, x)
					Expect(plan(
						AuthedCtx(ctx, x.u),
						apiimpact.PlanRequest{Change: c},
					)).Error().To(refused(x.top.Key.String(), x.top.Name))
					Expect(apply(AuthedCtx(ctx, x.u), apiimpact.ApplyRequest{
						Change: c,
						Token:  tokenOf(ctx, c),
					})).Error().To(refused(x.top.Key.String(), x.top.Name))
					keptChannels, keptFolders := stored(ctx, x)
					Expect(keptChannels).To(ConsistOf(channels))
					Expect(keptFolders).To(ConsistOf(folders))
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						layer.RBAC,
						layer.User,
						x.u.Key,
						all,
						x.top.ResourceID(),
					))
					MustSucceed(plan(
						AuthedCtx(ctx, x.u),
						apiimpact.PlanRequest{Change: c},
					))
				},
				Entry("for a rename of a channel in the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.EditChannelChange{
							Channel: x.ch.Key(),
							Handle:  new(x.ch.Handle + "_renamed"),
						}}
					},
				),
				Entry("for a move of a channel out of the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
							Channels: []channel.Key{x.ch.Key()},
						}}
					},
				),
				Entry("for a move of a channel into the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
							Channels: []channel.Key{x.live.Key()},
							Group:    &x.g.Key,
						}}
					},
				),
				Entry("for a rename of a folder in the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.EditGroupChange{
							Group:  x.g.Key,
							Handle: new(x.g.Name + "_renamed"),
						}}
					},
				),
				Entry("for a move of a folder out of the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
							Groups: []group.Key{x.g.Key},
						}}
					},
				),
				Entry("for a move of a folder into the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
							Groups: []group.Key{x.f.Key},
							Parent: &x.g.Key,
						}}
					},
				),
				Entry("for a move of a channel out of the folder to Global",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveToTierChange{
							Channels: []channel.Key{x.ch.Key()},
						}}
					},
				),
				Entry("for a move of a folder out of the folder to Global",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.MoveToTierChange{
							Groups: []group.Key{x.g.Key},
						}}
					},
				),
				Entry("for an ungroup of a folder in the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.UngroupGroupsChange{
							Groups: []group.Key{x.g.Key},
						}}
					},
				),
				Entry("for a delete of a folder in the folder",
					func(x fixture) apiimpact.Change {
						return apiimpact.Change{Variant: apiimpact.DeleteGroupsChange{
							Groups: []group.Key{x.g.Key},
						}}
					},
				),
			)

			It("Should refuse the apply when a record moves below the folder after "+
				"the plan, and write nothing", func(ctx SpecContext) {
				x := setUp(ctx)
				c := apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
					Channels: []channel.Key{x.live.Key()},
					Group:    &x.f.Key,
				}}
				planned := MustSucceed(plan(
					AuthedCtx(ctx, x.u),
					apiimpact.PlanRequest{Change: c},
				))
				moved, ok := planned.Variant.(apiimpact.MoveChannelsResponse)
				Expect(ok).To(BeTrue())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Group.NewWriter(tx).
						SetParent(ctx, new(x.top.ResourceID()), x.f.Key)
				})).To(Succeed())
				Expect(apply(AuthedCtx(ctx, x.u), apiimpact.ApplyRequest{
					Change: c,
					Token:  moved.Plan.Token,
				})).Error().To(refused(x.top.Key.String(), x.top.Name))
				var ch channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchKeys(x.live.Key())).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				Expect(ch.Group).To(BeNil())
			})

			It(
				"Should plan a delete of a channel in the folder",
				func(ctx SpecContext) {
					x := setUp(ctx)
					MustSucceed(plan(AuthedCtx(ctx, x.u), apiimpact.PlanRequest{
						Change: apiimpact.Change{Variant: apiimpact.DeleteChange{
							Records: []resource.ID{channel.ResourceID(x.ch.Key())},
						}},
					}))
				},
			)
		})
	},
)
