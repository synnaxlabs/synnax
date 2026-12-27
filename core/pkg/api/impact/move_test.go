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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channel moves", Ordered, func() {
	var (
		r     = &records{}
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
		// answer plans with the route's own response.
		answer freighter.UnaryHandler[apiimpact.PlanRequest, apiimpact.Response]
		// applyAnswer applies with the route's own response.
		applyAnswer freighter.UnaryHandler[apiimpact.ApplyRequest, apiimpact.Response]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder := openRoutes(db, layer)
		answer = svc.PlanHandler(binder)
		plan = movePlanOf(answer)
		applyAnswer = svc.ApplyHandler(binder)
		apply = movePlanOf(applyAnswer)
		proj = project.Project{Name: "moves"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		*r = records{db: db, layer: layer, proj: proj.Key}
	})

	createFolder, createChannel := r.createFolder, r.createChannel
	deleteShown, shown, groupOf := r.deleteShown, r.shown, r.groupOf
	createUser := r.createUserWith
	moveChannels := func(g group.Group, keys ...channel.Key) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
			Channels: keys,
			Group:    &g.Key,
		}}
	}
	all := []access.Action{
		access.ActionRetrieve,
		access.ActionUpdate,
		access.ActionDelete,
	}
	// setUp makes a channel at the root that takes the path of a deleted channel in
	// folder g when it moves there, and a schematic that shows the deleted channel. It
	// returns them, and a user that may retrieve, update, and delete g, both channels,
	// and the schematic.
	setUp := func(ctx SpecContext) (
		g group.Group,
		dead, live channel.Channel,
		s schematic.Key,
		u user.User,
	) {
		GinkgoHelper()
		g = createFolder(ctx, nil)
		dead, s = deleteShown(ctx, UniqueChannelName(), g)
		live = createChannel(ctx, dead.Name, nil)
		u = createUser(
			ctx,
			all,
			g.ResourceID(),
			channel.ResourceID(dead.Key()),
			channel.ResourceID(live.Key()),
			schematic.ResourceID(s),
		)
		return g, dead, live, s, u
	}

	It("Should plan a format_split note on a move and apply the move with the plan's "+
		"token", func(ctx SpecContext) {
		g := group.Group{
			Name:  `rig "` + UniqueChannelName() + `"`,
			Scope: resource.TypeChannel,
		}
		ch := createChannel(ctx, UniqueChannelName(), nil)
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "func a() str {\n    return rf\"{" + ch.Name + "}\"\n}",
			}}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Group.NewWriter(tx).Create(ctx, &g); err != nil {
				return err
			}
			return layer.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		u := createUser(ctx, all, channel.ResourceID(ch.Key()), g.ResourceID())
		Grant(ctx, db, layer, u, []access.Action{access.ActionRetrieve}, a.ResourceID())
		noted := impact.Entry{
			Record: a.ResourceID(),
			Effect: impact.EffectKeep,
			Notes:  []impact.Note{impact.NoteFormatSplit},
		}
		change := moveChannels(g, ch.Key())
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change},
		))
		Expect(planned.Entries).To(ConsistOf(noted))
		applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  planned.Token,
		}))
		Expect(applied).To(Equal(planned))
		Expect(groupOf(ctx, ch.Key())).To(Equal(&g.Key))
	})

	It("Should plan and apply a move that heals, moving a schematic onto the channel",
		func(ctx SpecContext) {
			g, dead, live, s, u := setUp(ctx)
			change := moveChannels(g, live.Key())
			planned := MustSucceed(plan(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: change},
			))
			Expect(planned.Entries).To(HaveLen(2))
			Expect(planned.Entries[1].Record).To(Equal(schematic.ResourceID(s)))
			Expect(planned.Entries[1].Effect).To(Equal(impact.EffectRetarget))
			applied := MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  planned.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
			Expect(shown(ctx, s)).To(Equal(live.Key()))
			Expect(MustSucceed(layer.Channel.Tombstones(ctx, db, g.Key))).
				ToNot(ContainElement(HaveField("Key", dead.Key())))
		},
	)

	It("Should leave a schematic that the subject picks to keep", func(
		ctx SpecContext,
	) {
		g, dead, live, s, u := setUp(ctx)
		change := moveChannels(g, live.Key())
		picks := map[string]impact.Effect{
			schematic.ResourceID(s).String(): impact.EffectKeep,
		}
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change, Picks: picks},
		))
		MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  planned.Token,
			Picks:  picks,
		}))
		Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
		Expect(shown(ctx, s)).To(Equal(dead.Key()))
	})

	It("Should refuse a heal of a schematic the subject may only retrieve", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx, nil)
		dead, s := deleteShown(ctx, UniqueChannelName(), g)
		live := createChannel(ctx, dead.Name, nil)
		u := createUser(
			ctx,
			all,
			g.ResourceID(),
			channel.ResourceID(dead.Key()),
			channel.ResourceID(live.Key()),
		)
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			schematic.ResourceID(s),
		))
		change := moveChannels(g, live.Key())
		planned := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: change},
		))
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: change,
			Token:  planned.Token,
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(schematic.ResourceID(s).String())),
		))
		Expect(groupOf(ctx, live.Key())).To(BeNil())
		Expect(shown(ctx, s)).To(Equal(dead.Key()))
	})

	It("Should refuse to plan a move into a folder the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx, nil)
		live := createChannel(ctx, UniqueChannelName(), nil)
		u := createUser(ctx, all, channel.ResourceID(live.Key()))
		Expect(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: moveChannels(g, live.Key())},
		)).Error().To(MatchError(access.ErrDenied))
	})

	Describe("Rename", func() {
		renameChannel := func(k channel.Key, name string) apiimpact.Change {
			return apiimpact.Change{Variant: apiimpact.RenameChannelChange{
				Channel: k,
				Name:    name,
			}}
		}
		nameOf := func(ctx SpecContext, k channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch.Name
		}

		It("Should plan and apply a rename that heals, under its own type", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, s := deleteShown(ctx, UniqueChannelName(), g)
			live := createChannel(ctx, UniqueChannelName(), &g.Key)
			u := createUser(
				ctx,
				all,
				g.ResourceID(),
				channel.ResourceID(dead.Key()),
				channel.ResourceID(live.Key()),
				schematic.ResourceID(s),
			)
			change := renameChannel(live.Key(), dead.Name)
			res := MustSucceed(answer(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: change},
			))
			renamed, ok := res.Variant.(apiimpact.RenameChannelResponse)
			Expect(ok).To(BeTrue())
			Expect(renamed.Plan.Records).To(Equal([]resource.ID{
				channel.ResourceID(live.Key()),
			}))
			Expect(renamed.Plan.Entries).To(HaveLen(2))
			Expect(renamed.Plan.Entries[1].Record).To(Equal(schematic.ResourceID(s)))
			Expect(renamed.Plan.Entries[1].Effect).To(Equal(impact.EffectRetarget))
			applied := MustSucceed(applyAnswer(
				AuthedCtx(ctx, u),
				apiimpact.ApplyRequest{Change: change, Token: renamed.Plan.Token},
			))
			Expect(applied).To(Equal(res))
			Expect(nameOf(ctx, live.Key())).To(Equal(dead.Name))
			Expect(shown(ctx, s)).To(Equal(live.Key()))
		})

		It("Should plan and apply a rename with a description and a data type", func(
			ctx SpecContext,
		) {
			live := createChannel(ctx, UniqueChannelName(), nil)
			u := createUser(ctx, all, channel.ResourceID(live.Key()))
			name, description := UniqueChannelName(), "Inlet pressure"
			dt := telem.Float64T
			Expect(live.DataType).ToNot(Equal(dt))
			change := apiimpact.Change{Variant: apiimpact.RenameChannelChange{
				Channel:     live.Key(),
				Name:        name,
				Description: &description,
				DataType:    &dt,
			}}
			res := MustSucceed(answer(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: change},
			))
			planned, ok := res.Variant.(apiimpact.RenameChannelResponse)
			Expect(ok).To(BeTrue())
			MustSucceed(applyAnswer(
				AuthedCtx(ctx, u),
				apiimpact.ApplyRequest{Change: change, Token: planned.Plan.Token},
			))
			var ch channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(live.Key())).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			Expect(ch.Name).To(Equal(name))
			Expect(ch.Description).To(Equal(description))
			Expect(ch.DataType).To(Equal(dt))
		})

		It("Should refuse to plan the rename of a channel the subject cannot retrieve",
			func(ctx SpecContext) {
				live := createChannel(ctx, UniqueChannelName(), nil)
				u := createUser(ctx, all, createFolder(ctx, nil).ResourceID())
				Expect(answer(
					AuthedCtx(ctx, u),
					apiimpact.PlanRequest{
						Change: renameChannel(live.Key(), UniqueChannelName()),
					},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)

		// createArc creates a text-mode Arc whose function returns body.
		createArc := func(ctx SpecContext, body string) resource.ID {
			GinkgoHelper()
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: "func a() f64 {\n    return " + body + "\n}",
				}}},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			return a.ResourceID()
		}
		returns := func(ctx SpecContext, id resource.ID) string {
			GinkgoHelper()
			keys := MustSucceed(arc.KeysFromResourceIDs([]resource.ID{id}))
			src, ok := MustSucceed2(layer.Arc.ReadText(ctx, db, keys[0]))
			Expect(ok).To(BeTrue())
			return src.Source
		}
		fn := func(body string) string { return "func a() f64 {\n    return " + body + "\n}" }
		// renamed returns the plan of the rename that res carries.
		renamed := func(res apiimpact.Response) impact.Plan {
			GinkgoHelper()
			r, ok := res.Variant.(apiimpact.RenameChannelResponse)
			Expect(ok).To(BeTrue())
			return r.Plan
		}

		It("Should plan and apply the edit of an Arc that names the channel", func(
			ctx SpecContext,
		) {
			live := createChannel(ctx, UniqueChannelName(), nil)
			a := createArc(ctx, live.Name)
			u := createUser(ctx, all, channel.ResourceID(live.Key()), a)
			name := UniqueChannelName()
			change := renameChannel(live.Key(), name)
			planned := renamed(MustSucceed(answer(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: change},
			)))
			Expect(planned.Entries).To(ConsistOf(SatisfyAll(
				HaveField("Record", a),
				HaveField("Effect", impact.EffectUpdateText),
			)))
			MustSucceed(applyAnswer(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  planned.Token,
			}))
			Expect(nameOf(ctx, live.Key())).To(Equal(name))
			Expect(returns(ctx, a)).To(Equal(fn(name)))
		})

		It("Should refuse the edit of an Arc that the subject may only retrieve", func(
			ctx SpecContext,
		) {
			live := createChannel(ctx, UniqueChannelName(), nil)
			a := createArc(ctx, live.Name)
			u := createUser(ctx, all, channel.ResourceID(live.Key()))
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				layer.RBAC,
				layer.User,
				u.Key,
				[]access.Action{access.ActionRetrieve},
				a,
			))
			name := UniqueChannelName()
			change := renameChannel(live.Key(), name)
			planned := renamed(MustSucceed(answer(
				AuthedCtx(ctx, u),
				apiimpact.PlanRequest{Change: change},
			)))
			Expect(applyAnswer(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: change,
				Token:  planned.Token,
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(a.String())),
			))
			Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
			Expect(returns(ctx, a)).To(Equal(fn(live.Name)))
		})

		DescribeTable(
			"Should list each Arc that a folder edit with a pick and no token "+
				"edits, and refuse one that the subject cannot retrieve",
			func(
				ctx SpecContext,
				// edit returns the edit of folder, a folder in from, and the path of
				// the folder after it.
				edit func(from, folder, other group.Group) (apiimpact.Change, string),
			) {
				from, other := createFolder(ctx, nil), createFolder(ctx, nil)
				folder := createFolder(ctx, &from)
				ch := createChannel(ctx, UniqueChannelName(), &folder.Key)
				before := from.Name + "." + folder.Name + "." + ch.Name
				a := createArc(ctx, before)
				u := createUser(
					ctx,
					all,
					from.ResourceID(),
					folder.ResourceID(),
					other.ResourceID(),
					ch.ResourceID(),
				)
				change, path := edit(from, folder, other)
				req := apiimpact.ApplyRequest{
					Change: change,
					// The plan lists no entry of the channel, so the pick has no
					// effect.
					Picks: map[string]impact.Effect{
						ch.ResourceID().String(): impact.EffectKeep,
					},
				}
				Expect(applyAnswer(AuthedCtx(ctx, u), req)).Error().To(refused(a.Key))
				Expect(returns(ctx, a)).To(Equal(fn(before)))
				MustSucceed(rbactestutil.Grant(
					ctx, db, layer.RBAC, layer.User, u.Key, all, a,
				))
				res := MustSucceed(applyAnswer(AuthedCtx(ctx, u), req))
				Expect(res.Variant).To(HaveField(
					"Plan.Entries", ConsistOf(HaveField("Record", a)),
				))
				Expect(returns(ctx, a)).To(Equal(fn(path + "." + ch.Name)))
			},
			Entry("of a rename", func(
				from, folder, _ group.Group,
			) (apiimpact.Change, string) {
				name := UniqueChannelName()
				return apiimpact.Change{Variant: apiimpact.RenameGroupChange{
					Group: folder.Key,
					Name:  name,
				}}, from.Name + "." + name
			}),
			Entry("of a move into a folder", func(
				_, folder, other group.Group,
			) (apiimpact.Change, string) {
				return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
					Groups: []group.Key{folder.Key},
					Parent: &other.Key,
				}}, other.Name + "." + folder.Name
			}),
			Entry("of a move to the top", func(
				_, folder, _ group.Group,
			) (apiimpact.Change, string) {
				return apiimpact.Change{Variant: apiimpact.MoveGroupsChange{
					Groups: []group.Key{folder.Key},
				}}, folder.Name
			}),
		)

		It("Should refuse a rename of a channel the subject may only retrieve", func(
			ctx SpecContext,
		) {
			live := createChannel(ctx, UniqueChannelName(), nil)
			u := createUser(
				ctx,
				[]access.Action{access.ActionRetrieve},
				channel.ResourceID(live.Key()),
			)
			Expect(applyAnswer(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: renameChannel(live.Key(), UniqueChannelName()),
			})).Error().To(MatchError(access.ErrDenied))
			Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
		})
	})

	It("Should answer a move under its own type", func(ctx SpecContext) {
		g := createFolder(ctx, nil)
		live := createChannel(ctx, UniqueChannelName(), nil)
		u := createUser(
			ctx,
			[]access.Action{access.ActionRetrieve},
			g.ResourceID(),
			channel.ResourceID(live.Key()),
		)
		res := MustSucceed(answer(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: moveChannels(g, live.Key())},
		))
		Expect(res.Variant).To(BeAssignableToTypeOf(apiimpact.MoveChannelsResponse{}))
	})
})
