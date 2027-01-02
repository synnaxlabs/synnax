// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// site is what an edit changes: channel ch and folder g in folder from. A rename gives
// name to one of them, and a move puts one into folder to.
type site struct {
	from, to, g group.Group
	ch          channel.Channel
	name        string
}

func (s site) channelID() resource.ID { return s.ch.ResourceID() }

func (s site) folderID() resource.ID { return s.g.ResourceID() }

// edit is one kind of change of the tree on a site.
type edit struct {
	plan  func(context.Context, site, impact.PlanOptions) (impact.Plan, error)
	apply func(context.Context, gorp.Tx, site, impact.ApplyOptions) (impact.Plan, error)
}

var _ = Describe("Every edit", Ordered, func() {
	var e env
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		e = openEnv(ctx)
	})

	newSite := func(ctx SpecContext) site {
		GinkgoHelper()
		s := site{name: UniqueChannelName()}
		s.from, s.to = e.createFolder(ctx, nil), e.createFolder(ctx, nil)
		s.g = e.createFolder(ctx, &s.from)
		s.ch = e.createChannel(ctx, UniqueChannelName(), &s.from)
		return s
	}

	editOf := func(of func(site) tree.Edit) edit {
		return edit{
			plan: func(
				ctx context.Context,
				s site,
				opts impact.PlanOptions,
			) (impact.Plan, error) {
				return e.plan(ctx, of(s), opts)
			},
			apply: func(
				ctx context.Context,
				tx gorp.Tx,
				s site,
				opts impact.ApplyOptions,
			) (impact.Plan, error) {
				return e.svc.Apply(ctx, tx, of(s), nil, opts)
			},
		}
	}
	rename := editOf(func(s site) tree.Edit {
		return e.svc.ChangeHandle(s.ch.Key(), s.name)
	})
	move := editOf(func(s site) tree.Edit {
		return e.svc.Move([]channel.Key{s.ch.Key()}, &s.to.Key)
	})
	renameGroup := editOf(func(s site) tree.Edit {
		return e.svc.ChangeGroupHandle(s.g.Key, s.name)
	})
	moveGroup := editOf(func(s site) tree.Edit {
		return e.svc.MoveGroups([]group.Key{s.g.Key}, &s.to.Key)
	})
	channelToTop := editOf(func(s site) tree.Edit {
		return e.svc.MoveToTier([]channel.Key{s.ch.Key()}, nil, nil)
	})
	folderToTop := editOf(func(s site) tree.Edit {
		return e.svc.MoveToTier(nil, []group.Key{s.g.Key}, nil)
	})
	ungroup := edit{
		plan: func(
			ctx context.Context,
			s site,
			opts impact.PlanOptions,
		) (impact.Plan, error) {
			keys := []group.Key{s.g.Key}
			return e.svc.PlanUngroup(ctx, e.db, keys, nil, opts.Allowed)
		},
		apply: func(
			ctx context.Context,
			tx gorp.Tx,
			s site,
			opts impact.ApplyOptions,
		) (impact.Plan, error) {
			keys := []group.Key{s.g.Key}
			return e.svc.ApplyUngroup(ctx, tx, keys, nil, nil, opts.Token)
		},
	}
	del := edit{
		plan: func(
			ctx context.Context,
			s site,
			_ impact.PlanOptions,
		) (impact.Plan, error) {
			return e.svc.PlanDelete(ctx, e.db, []group.Key{s.g.Key})
		},
		apply: func(
			ctx context.Context,
			tx gorp.Tx,
			s site,
			opts impact.ApplyOptions,
		) (impact.Plan, error) {
			return e.svc.ApplyDelete(ctx, tx, []group.Key{s.g.Key}, opts.Token)
		},
	}

	// refuse applies ed and expects no plan, an error that matches err, and no write in
	// the transaction of the apply.
	refuse := func(
		ctx SpecContext,
		ed edit,
		s site,
		opts impact.ApplyOptions,
		err types.GomegaMatcher,
	) {
		GinkgoHelper()
		before := e.stored(ctx, e.db)
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			applied, applyErr := ed.apply(ctx, tx, s, opts)
			Expect(applied).To(BeZero())
			Expect(e.stored(ctx, tx)).To(Equal(before))
			return applyErr
		})).To(err)
	}
	// refuseToken expects ed to refuse the token with the plan of ed as it is now.
	refuseToken := func(ctx SpecContext, ed edit, s site, token string) {
		GinkgoHelper()
		now := MustSucceed(ed.plan(ctx, s, impact.PlanOptions{}))
		Expect(now.Token).ToNot(Equal(token))
		refuse(ctx, ed, s, impact.ApplyOptions{Token: token}, WithTransform(
			func(err error) impact.Plan {
				return MustBeOK(errors.AsType[impact.PlanChangedError](err)).Plan
			},
			Equal(now),
		))
	}

	channelItself := func(ctx SpecContext, s site) {
		e.renameChannel(ctx, s.ch.Key(), UniqueChannelName())
	}
	folderItself := func(ctx SpecContext, s site) {
		e.renameFolder(ctx, s.g.Key, UniqueChannelName())
	}
	parent := func(ctx SpecContext, s site) {
		e.renameFolder(ctx, s.from.Key, UniqueChannelName())
	}
	target := func(ctx SpecContext, s site) {
		e.renameFolder(ctx, s.to.Key, UniqueChannelName())
	}
	DescribeTable("Should fail with the plan as it is now when another viewer renames",
		func(ctx SpecContext, ed edit, change func(SpecContext, site)) {
			s := newSite(ctx)
			planned := MustSucceed(ed.plan(ctx, s, impact.PlanOptions{}))
			change(ctx, s)
			refuseToken(ctx, ed, s, planned.Token)
		},
		Entry("the channel of a rename", rename, channelItself),
		Entry("the folder of a channel rename", rename, parent),
		Entry("the channel of a move", move, channelItself),
		Entry("the folder of a channel move", move, parent),
		Entry("the target of a channel move", move, target),
		Entry("the folder of a folder rename", renameGroup, folderItself),
		Entry("the parent of a folder rename", renameGroup, parent),
		Entry("the folder of a folder move", moveGroup, folderItself),
		Entry("the parent of a folder move", moveGroup, parent),
		Entry("the target of a folder move", moveGroup, target),
		Entry("the channel of a move to a tier", channelToTop, channelItself),
		Entry("the folder of a move to a tier", folderToTop, folderItself),
		Entry("the parent of a move to a tier", folderToTop, parent),
		Entry("the folder of an ungroup", ungroup, folderItself),
		Entry("the parent of an ungroup", ungroup, parent),
		Entry("the folder of a delete", del, folderItself),
		Entry("the parent of a delete", del, parent),
	)

	DescribeTable("Should refuse the token of another change",
		func(ctx SpecContext, ed, other edit) {
			s := newSite(ctx)
			elsewhere := s
			elsewhere.name, elsewhere.to = UniqueChannelName(), e.createFolder(ctx, nil)
			refuseToken(ctx, ed, s, MustSucceed(
				other.plan(ctx, elsewhere, impact.PlanOptions{}),
			).Token)
		},
		Entry("a channel rename to another name", rename, rename),
		Entry("a channel move elsewhere", move, move),
		Entry("a folder rename to another name", renameGroup, renameGroup),
		Entry("a folder move elsewhere", moveGroup, moveGroup),
		Entry("a move to a tier of a folder", channelToTop, folderToTop),
		Entry("a move to a tier for a channel move", move, channelToTop),
		Entry("a move to a tier for a folder move", moveGroup, folderToTop),
		Entry("a delete for a folder rename", renameGroup, del),
		Entry("a delete for an ungroup", ungroup, del),
		Entry("an ungroup for a delete", del, ungroup),
	)

	DescribeTable("Should refuse a group that is not a channel folder",
		func(ctx SpecContext, ed edit, change func(s *site, g group.Group)) {
			s := newSite(ctx)
			g := e.createGroup(ctx, resource.TypeRange, nil)
			change(&s, g)
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					g.ResourceID().String()+" is not a channel folder",
				)),
			)
			Expect(ed.plan(ctx, s, impact.PlanOptions{})).Error().To(refused)
			refuse(ctx, ed, s, impact.ApplyOptions{}, refused)
		},
		Entry("a channel move", move, func(s *site, g group.Group) { s.to = g }),
		Entry("a folder rename", renameGroup, func(s *site, g group.Group) { s.g = g }),
		Entry("a folder move", moveGroup, func(s *site, g group.Group) { s.g = g }),
		Entry("the parent of a folder move", moveGroup, func(s *site, g group.Group) {
			s.to = g
		}),
		Entry("a move to a tier", folderToTop, func(s *site, g group.Group) {
			s.g = g
		}),
		Entry("an ungroup", ungroup, func(s *site, g group.Group) { s.g = g }),
		Entry("a delete", del, func(s *site, g group.Group) { s.g = g }),
	)

	DescribeTable("Should refuse a pick that is not a choice",
		func(ctx SpecContext, ed edit, id func(site) resource.ID) {
			s := newSite(ctx)
			picks := map[resource.ID]impact.Effect{id(s): impact.EffectRestrict}
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("\"restrict\" is not a choice")),
			)
			Expect(ed.plan(ctx, s, impact.PlanOptions{Picks: picks})).
				Error().To(refused)
			refuse(ctx, ed, s, impact.ApplyOptions{Picks: picks}, refused)
		},
		Entry("a channel rename", rename, site.channelID),
		Entry("a channel move", move, site.channelID),
		Entry("a folder rename", renameGroup, site.folderID),
		Entry("a folder move", moveGroup, site.folderID),
		Entry("a move of a channel to a tier", channelToTop, site.channelID),
		Entry("a move of a folder to a tier", folderToTop, site.folderID),
	)

	// hold gives the name that the edit needs to another channel or folder where the
	// edit lands. It returns that record and the error of the edit.
	DescribeTableSubtree("Should refuse a name that another record holds",
		func(ed edit, hold func(SpecContext, site) (resource.ID, string)) {
			apply := func(
				ctx SpecContext,
				s site,
				token string,
			) (applied impact.Plan, err error) {
				err = e.db.WithTx(ctx, func(tx gorp.Tx) error {
					applied, err = ed.apply(
						ctx,
						tx,
						s,
						impact.ApplyOptions{Token: token},
					)
					return err
				})
				return applied, err
			}

			It("Should refuse the plan", func(ctx SpecContext) {
				s := newSite(ctx)
				_, msg := hold(ctx, s)
				Expect(ed.plan(ctx, s, impact.PlanOptions{})).
					Error().To(MatchError(msg))
			})

			It("Should refuse the apply when the name is taken after the plan", func(
				ctx SpecContext,
			) {
				s := newSite(ctx)
				planned := MustSucceed(ed.plan(ctx, s, impact.PlanOptions{}))
				_, msg := hold(ctx, s)
				before := e.stored(ctx, e.db)
				Expect(apply(ctx, s, planned.Token)).Error().To(MatchError(msg))
				Expect(e.stored(ctx, e.db)).To(Equal(before))
			})

			It("Should plan the name when its holder is hidden, and refuse the apply",
				func(ctx SpecContext) {
					s := newSite(ctx)
					holder, msg := hold(ctx, s)
					planned := MustSucceed(ed.plan(ctx, s, impact.PlanOptions{
						Allowed: func(id resource.ID) (bool, error) {
							return id != holder, nil
						},
					}))
					Expect(apply(ctx, s, planned.Token)).Error().To(MatchError(msg))
				},
			)
		},
		Entry("a channel rename", rename,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createChannel(ctx, s.name, &s.from)
				return holder.ResourceID(), "0.handle: a channel with the handle " + s.name +
					" already exists in the same group"
			}),
		Entry("a channel move", move,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createChannel(ctx, s.ch.Handle, &s.to)
				return holder.ResourceID(), "0.handle: a channel with the handle " + s.ch.Handle +
					" already exists in the same group"
			}),
		Entry("a folder rename", renameGroup,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createNamedFolder(ctx, s.name, &s.from)
				return holder.ResourceID(), "handle: a group with the handle " + s.name +
					" already exists in the same group"
			}),
		Entry("a folder move", moveGroup,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createNamedFolder(ctx, s.g.Name, &s.to)
				return holder.ResourceID(), "handle: a group with the handle " + s.g.Name +
					" already exists in the same group"
			}),
		Entry("a move of a channel to a tier", channelToTop,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createChannel(ctx, s.ch.Handle, nil)
				return holder.ResourceID(), "0.handle: a channel with the handle " + s.ch.Handle +
					" already exists"
			}),
		Entry("a move of a folder to a tier", folderToTop,
			func(ctx SpecContext, s site) (resource.ID, string) {
				holder := e.createNamedFolder(ctx, s.g.Name, nil)
				return holder.ResourceID(), "handle: a group with the handle " + s.g.Name +
					" already exists"
			}),
	)
})
