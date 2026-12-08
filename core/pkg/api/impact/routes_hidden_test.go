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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Routes over records that the subject cannot retrieve",
	Ordered,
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
			layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
			svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
				RBAC:    layer.RBAC,
				Impact:  layer.Impact,
				Tree:    layer.Tree,
				Channel: layer.Channel,
			}))
			binder := MustSucceed(bind.NewService(bind.ServiceConfig{
				Holders: layer.TaskHolders,
				DB:      db,
				RBAC:    layer.RBAC,
				Held:    apiauth.HeldTables(),
				Mirrors: channel.MirrorTables(),
			}))
			plan = svc.PlanHandler(binder)
			apply = svc.ApplyHandler(binder)
			proj = project.Project{Name: "refusals"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
		})

		createChannel := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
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
		createTask := func(ctx SpecContext, ch channel.Key) task.Task {
			GinkgoHelper()
			dev := device.Device{
				Key:      UniqueChannelName(),
				Rack:     layer.Rack.EmbeddedKey,
				Name:     "plc",
				Make:     "modbus",
				Model:    "modbus",
				Location: "127.0.0.1:502",
			}
			tsk := task.Task{
				Name: "modbus_read",
				Type: "modbus_read",
				Config: msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{map[string]any{
						"type":    "coil",
						"key":     "coil-1",
						"channel": ch,
					}},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := layer.Device.NewWriter(tx).Create(ctx, &dev); err != nil {
					return err
				}
				return layer.Task.NewWriter(tx).Create(ctx, &tsk)
			})).To(Succeed())
			return tsk
		}
		createFolder := func(ctx SpecContext, parent *group.Group) group.Group {
			GinkgoHelper()
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			if parent != nil {
				g.Parent = new(parent.ResourceID())
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		// deleteShown creates a channel named name in folder g, shows it in a
		// schematic, and deletes it, so a tombstone keeps its path. It returns the
		// channel and the schematic.
		deleteShown := func(
			ctx SpecContext,
			name string,
			g group.Group,
		) (channel.Channel, schematic.Key) {
			GinkgoHelper()
			ch := createChannel(ctx, name, &g.Key)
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
		createUser := func(
			ctx SpecContext,
			actions []access.Action,
			objects ...resource.ID,
		) user.User {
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
				actions,
				objects...,
			))
			return u
		}
		all := []access.Action{
			access.ActionRetrieve,
			access.ActionUpdate,
			access.ActionDelete,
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

		Describe("A holder that the subject cannot retrieve", func() {
			deleteOf := func(ch channel.Channel) apiimpact.Change {
				return apiimpact.Change{Variant: apiimpact.DeleteChange{
					Records: []resource.ID{channel.ResourceID(ch.Key())},
				}}
			}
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
			moveTo := func(g group.Group, live channel.Channel) apiimpact.Change {
				return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
					Channels: []channel.Key{live.Key()},
					Group:    &g.Key,
				}}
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
				planned := MustSucceed(layer.Tree.PlanMove(
					ctx,
					db,
					[]channel.Key{live.Key()},
					&g.Key,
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
				planned := MustSucceed(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: moveTo(g, live)},
				))
				moved, ok := planned.Variant.(apiimpact.MoveChannelsResponse)
				Expect(ok).To(BeTrue())
				Expect(moved.Plan.Entries).To(BeEmpty())
				// Channel names are unique, so live takes the name of dead only now.
				// The move then lands on the tombstone of dead.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).
						Rename(ctx, live.Key(), name, false)
				})).To(Succeed())
				Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: moveTo(g, live),
					Token:  moved.Plan.Token,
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
				change := apiimpact.Change{Variant: apiimpact.RenameChannelChange{
					Channel: live.Key(),
					Name:    name,
				}}
				Expect(plan(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{Change: change},
				)).Error().To(refused(top.Key.String(), top.Name))
				planned := MustSucceed(layer.Tree.PlanRename(
					ctx,
					db,
					live.Key(),
					name,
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
				Expect(ch.Name).To(Equal(live.Name))
				Expect(layer.Channel.TombstonesOf(ctx, db, dead.Key())).To(HaveLen(1))
			})
		})
	},
)
