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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folder edits", Ordered, ContinueOnFailure, func() {
	var (
		db       *gorp.DB
		groups   *group.Service
		channels *channel.Service
		svc      *tree.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		groups = OpenGroups(ctx, db)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			Framer:  node.Framer,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		svc = MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
			Channel:     channels,
			Group:       groups,
			RecordOf:    recordOf,
			DB:          db,
			TextHolders: map[resource.Type]tree.TextHolder{},
		}))
	})

	createIn := func(
		ctx SpecContext,
		scope resource.Type,
		parent *group.Group,
	) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: scope}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	createFolder := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		return createIn(ctx, resource.TypeChannel, parent)
	}
	retrieve := func(ctx SpecContext, g group.Group) group.Group {
		GinkgoHelper()
		var got group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		return got
	}
	rename := func(
		ctx SpecContext,
		g group.Group,
		name string,
		opts impact.ApplyOptions,
	) (impact.Plan, error) {
		var applied impact.Plan
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = svc.ApplyRenameGroup(ctx, tx, g.Key, name, nil, opts)
			return err
		})
		return applied, err
	}
	move := func(
		ctx SpecContext,
		keys []group.Key,
		parent *group.Key,
		opts impact.ApplyOptions,
	) (impact.Plan, error) {
		var applied impact.Plan
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = svc.ApplyMoveGroups(ctx, tx, keys, parent, nil, opts)
			return err
		})
		return applied, err
	}
	renameFolder := func(ctx SpecContext, k group.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Rename(ctx, k, UniqueChannelName())
		})).To(Succeed())
	}
	notChannelFolder := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("is not a channel folder")),
	)

	Describe("PlanRenameGroup", func() {
		It("Should plan no entries, with the folder as its record", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			planned := MustSucceed(
				svc.PlanRenameGroup(
					ctx,
					db,
					g.Key,
					UniqueChannelName(),
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(BeEmpty())
			Expect(planned.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(planned.Token).ToNot(BeEmpty())
		})

		DescribeTable("Should refuse a name that the apply refuses",
			func(
				ctx SpecContext,
				nameIn func(SpecContext, group.Group) string,
				text string,
			) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, &parent)
				Expect(svc.PlanRenameGroup(
					ctx,
					db,
					g.Key,
					nameIn(ctx, parent),
					nil,
					impact.PlanOptions{},
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(MatchRegexp(text)),
				))
			},
			Entry(
				"a name that a folder holds",
				func(ctx SpecContext, parent group.Group) string {
					return createFolder(ctx, &parent).Name
				},
				"^name: a group named .* already exists in the same group$",
			),
			Entry(
				"a name that a channel holds",
				func(ctx SpecContext, parent group.Group) string {
					ch := channel.Channel{
						Name:     UniqueChannelName(),
						DataType: telem.Float32T,
						Virtual:  true,
						Group:    &parent.Key,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channels.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch.Name
				},
				"^name: a channel named .* already exists in the same group$",
			),
			Entry(
				"a name that the folder name rule refuses",
				func(SpecContext, group.Group) string { return "a.b" },
				"must hold a visible character",
			),
		)

		It("Should refuse the apply of a name that is taken after the plan", func(
			ctx SpecContext,
		) {
			other, g := createFolder(ctx, nil), createFolder(ctx, nil)
			name := UniqueChannelName()
			planned := MustSucceed(svc.PlanRenameGroup(
				ctx, db, g.Key, name, nil, impact.PlanOptions{},
			))
			MustSucceed(rename(ctx, other, name, impact.ApplyOptions{}))
			Expect(rename(ctx, g, name, impact.ApplyOptions{Token: planned.Token})).
				Error().
				To(MatchError("name: a group named " + name + " already exists"))
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
		})

		It("Should plan a name whose holder is hidden, and refuse the apply", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			other, g := createFolder(ctx, &parent), createFolder(ctx, &parent)
			planned := MustSucceed(svc.PlanRenameGroup(
				ctx,
				db,
				g.Key,
				other.Name,
				nil,
				impact.PlanOptions{Allowed: func(id resource.ID) (bool, error) {
					return id != other.ResourceID(), nil
				}},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyRenameGroup(
					ctx,
					tx,
					g.Key,
					other.Name,
					nil,
					impact.ApplyOptions{Token: planned.Token},
				)
				return err
			})).To(MatchError(validate.ErrValidation))
		})

		It("Should give each name its own token", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			plan := func(name string) string {
				GinkgoHelper()
				return MustSucceed(
					svc.PlanRenameGroup(
						ctx,
						db,
						g.Key,
						name,
						nil,
						impact.PlanOptions{},
					),
				).Token
			}
			Expect(plan("a")).To(Equal(plan("a")))
			Expect(plan("a")).ToNot(Equal(plan("b")))
		})

		It("Should take a pick that is a choice and change nothing", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			byDefault := MustSucceed(
				svc.PlanRenameGroup(ctx, db, g.Key, name, nil, impact.PlanOptions{}),
			)
			picked := MustSucceed(
				svc.PlanRenameGroup(ctx, db, g.Key, name, nil, impact.PlanOptions{
					Picks: map[resource.ID]impact.Effect{
						g.ResourceID(): impact.EffectKeep,
					},
				}),
			)
			Expect(picked).To(Equal(byDefault))
		})

		It("Should refuse a pick that is not a choice", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			Expect(
				svc.PlanRenameGroup(
					ctx,
					db,
					g.Key,
					UniqueChannelName(),
					nil,
					impact.PlanOptions{Picks: map[resource.ID]impact.Effect{
						g.ResourceID(): impact.EffectRestrict,
					}},
				),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("restrict is not a choice")),
				))
		})

		It("Should refuse a group that is not a channel folder", func(
			ctx SpecContext,
		) {
			g := createIn(ctx, resource.TypeRange, nil)
			Expect(
				svc.PlanRenameGroup(
					ctx,
					db,
					g.Key,
					UniqueChannelName(),
					nil,
					impact.PlanOptions{},
				),
			).Error().
				To(notChannelFolder)
		})
	})

	Describe("ApplyRenameGroup", func() {
		It("Should rename the folder as the plan lists", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			planned := MustSucceed(
				svc.PlanRenameGroup(ctx, db, g.Key, name, nil, impact.PlanOptions{}),
			)
			applied := MustSucceed(rename(ctx, g, name, impact.ApplyOptions{
				Token: planned.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(retrieve(ctx, g).Name).To(Equal(name))
		})

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			Expect(rename(ctx, g, name, impact.ApplyOptions{})).To(Equal(impact.Plan{
				Records: []resource.ID{g.ResourceID()},
			}))
			Expect(retrieve(ctx, g).Name).To(Equal(name))
		})

		It("Should refuse the token of a plan for another name, before any write",
			func(ctx SpecContext) {
				g := createFolder(ctx, nil)
				other := MustSucceed(
					svc.PlanRenameGroup(
						ctx,
						db,
						g.Key,
						UniqueChannelName(),
						nil,
						impact.PlanOptions{},
					),
				)
				name := UniqueChannelName()
				_, err := rename(ctx, g, name, impact.ApplyOptions{Token: other.Token})
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Records).To(Equal([]resource.ID{g.ResourceID()}))
				Expect(changed.Plan.Token).ToNot(Equal(other.Token))
				Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
			},
		)

		It("Should refuse the token of another kind of change, before any write",
			func(ctx SpecContext) {
				g := createFolder(ctx, nil)
				deleted := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
				_, err := rename(ctx, g, UniqueChannelName(), impact.ApplyOptions{
					Token: deleted.Token,
				})
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(deleted.Token))
				Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
			},
		)

		DescribeTable(
			"Should fail with the plan as it is now when another viewer changes its path",
			func(ctx SpecContext, change func(ctx SpecContext, g, parent group.Group)) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, &parent)
				name := UniqueChannelName()
				planRename := func() impact.Plan {
					GinkgoHelper()
					return MustSucceed(svc.PlanRenameGroup(
						ctx,
						db,
						g.Key,
						name,
						nil,
						impact.PlanOptions{},
					))
				}
				planned := planRename()
				change(ctx, g, parent)
				_, err := rename(
					ctx,
					g,
					name,
					impact.ApplyOptions{Token: planned.Token},
				)
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(changed.Plan).To(Equal(planRename()))
				Expect(retrieve(ctx, g).Name).ToNot(Equal(name))
			},
			Entry("a rename of the folder", func(ctx SpecContext, g, _ group.Group) {
				renameFolder(ctx, g.Key)
			}),
			Entry(
				"a rename of its parent",
				func(ctx SpecContext, _, parent group.Group) {
					renameFolder(ctx, parent.Key)
				},
			),
		)

		It("Should refuse a name that a sibling holds", func(ctx SpecContext) {
			parent := createFolder(ctx, nil)
			a, b := createFolder(ctx, &parent), createFolder(ctx, &parent)
			Expect(rename(ctx, b, a.Name, impact.ApplyOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(MatchRegexp(
					`^name: a group named .* already exists in the same group`,
				)),
				MatchError(func(err error) bool {
					_, ok := errors.AsType[gorp.UniqueError](err)
					return ok
				}, "a gorp.UniqueError"),
			))
			Expect(retrieve(ctx, b).Name).To(Equal(b.Name))
		})

		It("Should refuse a name that the folder name rule refuses", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			Expect(rename(ctx, g, "a.b", impact.ApplyOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must hold a visible character")),
			))
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
		})

		It("Should refuse a pick that is not a choice, before any write", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			Expect(rename(ctx, g, UniqueChannelName(), impact.ApplyOptions{
				Picks: map[resource.ID]impact.Effect{
					g.ResourceID(): impact.EffectCascade,
				},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cascade is not a choice")),
			))
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
		})

		It("Should refuse a group that is not a channel folder", func(
			ctx SpecContext,
		) {
			g := createIn(ctx, resource.TypeRange, nil)
			Expect(rename(ctx, g, UniqueChannelName(), impact.ApplyOptions{})).
				Error().To(notChannelFolder)
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
		})
	})

	Describe("PlanMoveGroups", func() {
		It("Should plan no entries, with the folders and the parent as its records",
			func(ctx SpecContext) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, nil)
				planned := MustSucceed(
					svc.PlanMoveGroups(
						ctx,
						db,
						[]group.Key{g.Key},
						&parent.Key,
						nil,
						impact.PlanOptions{},
					),
				)
				Expect(planned.Entries).To(BeEmpty())
				Expect(planned.Records).To(Equal([]resource.ID{
					g.ResourceID(),
					parent.ResourceID(),
				}))
				Expect(planned.Token).ToNot(BeEmpty())
			},
		)

		It("Should hold only the folders as records for a move to the top", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			g := createFolder(ctx, &parent)
			planned := MustSucceed(
				svc.PlanMoveGroups(
					ctx,
					db,
					[]group.Key{g.Key},
					nil,
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Records).To(Equal([]resource.ID{g.ResourceID()}))
		})

		It("Should tell the parent apart from the folders in its token", func(
			ctx SpecContext,
		) {
			a, b := createFolder(ctx, nil), createFolder(ctx, nil)
			plan := func(keys []group.Key, parent *group.Key) string {
				GinkgoHelper()
				return MustSucceed(
					svc.PlanMoveGroups(
						ctx,
						db,
						keys,
						parent,
						nil,
						impact.PlanOptions{},
					),
				).Token
			}
			both := plan([]group.Key{a.Key, b.Key}, nil)
			Expect(plan([]group.Key{a.Key}, &b.Key)).ToNot(Equal(both))
			Expect(plan([]group.Key{b.Key}, &a.Key)).
				ToNot(Equal(plan([]group.Key{a.Key}, &b.Key)))
		})

		It("Should refuse a pick that is not a choice", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			Expect(svc.PlanMoveGroups(
				ctx,
				db,
				[]group.Key{g.Key},
				nil,
				nil,
				impact.PlanOptions{Picks: map[resource.ID]impact.Effect{
					g.ResourceID(): impact.EffectDetach,
				}},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("detach is not a choice")),
			))
		})

		It("Should refuse a move onto a name that the parent holds", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			g := createFolder(ctx, nil)
			held := createFolder(ctx, &parent)
			MustSucceed(rename(ctx, held, g.Name, impact.ApplyOptions{}))
			Expect(svc.PlanMoveGroups(
				ctx,
				db,
				[]group.Key{g.Key},
				&parent.Key,
				nil,
				impact.PlanOptions{},
			)).Error().To(MatchError(
				"name: a group named " + g.Name + " already exists in the same group",
			))
		})

		It("Should refuse the apply of a move onto a name that is taken after the "+
			"plan", func(ctx SpecContext) {
			parent, g := createFolder(ctx, nil), createFolder(ctx, nil)
			held := createFolder(ctx, &parent)
			keys := []group.Key{g.Key}
			planned := MustSucceed(svc.PlanMoveGroups(
				ctx, db, keys, &parent.Key, nil, impact.PlanOptions{},
			))
			MustSucceed(rename(ctx, held, g.Name, impact.ApplyOptions{}))
			Expect(move(ctx, keys, &parent.Key, impact.ApplyOptions{
				Token: planned.Token,
			})).Error().To(MatchError(
				"name: a group named " + g.Name + " already exists in the same group",
			))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})

		It("Should plan a move onto a name whose holder is hidden, and refuse the "+
			"apply", func(ctx SpecContext) {
			parent := createFolder(ctx, nil)
			g := createFolder(ctx, nil)
			held := createFolder(ctx, &parent)
			MustSucceed(rename(ctx, held, g.Name, impact.ApplyOptions{}))
			keys := []group.Key{g.Key}
			planned := MustSucceed(svc.PlanMoveGroups(
				ctx,
				db,
				keys,
				&parent.Key,
				nil,
				impact.PlanOptions{Allowed: func(id resource.ID) (bool, error) {
					return id != held.ResourceID(), nil
				}},
			))
			Expect(move(ctx, keys, &parent.Key, impact.ApplyOptions{
				Token: planned.Token,
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})

		DescribeTable(
			"Should refuse a group or parent that is not a channel folder",
			func(ctx SpecContext, otherIsParent bool) {
				folder := createFolder(ctx, nil)
				other := createIn(ctx, resource.TypeRange, nil)
				keys, parent := []group.Key{other.Key}, &folder.Key
				if otherIsParent {
					keys, parent = []group.Key{folder.Key}, &other.Key
				}
				Expect(
					svc.PlanMoveGroups(
						ctx,
						db,
						keys,
						parent,
						nil,
						impact.PlanOptions{},
					),
				).Error().
					To(notChannelFolder)
			},
			Entry("a group of another scope", false),
			Entry("a parent of another scope", true),
		)
	})

	Describe("ApplyMoveGroups", func() {
		It("Should move the folders into the parent as the plan lists", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			a, b := createFolder(ctx, nil), createFolder(ctx, nil)
			keys := []group.Key{a.Key, b.Key}
			planned := MustSucceed(
				svc.PlanMoveGroups(
					ctx,
					db,
					keys,
					&parent.Key,
					nil,
					impact.PlanOptions{},
				),
			)
			applied := MustSucceed(move(ctx, keys, &parent.Key, impact.ApplyOptions{
				Token: planned.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(retrieve(ctx, a).Parent).To(Equal(new(parent.ResourceID())))
			Expect(retrieve(ctx, b).Parent).To(Equal(new(parent.ResourceID())))
		})

		It("Should move a folder to the top and return only the records", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			g := createFolder(ctx, &parent)
			Expect(move(
				ctx,
				[]group.Key{g.Key},
				nil,
				impact.ApplyOptions{},
			)).To(Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})

		It("Should refuse the token of a move of the same folders elsewhere, "+
			"before any write", func(ctx SpecContext) {
			a, b := createFolder(ctx, nil), createFolder(ctx, nil)
			both := MustSucceed(
				svc.PlanMoveGroups(
					ctx,
					db,
					[]group.Key{a.Key, b.Key},
					nil,
					nil,
					impact.PlanOptions{},
				),
			)
			_, err := move(ctx, []group.Key{a.Key}, &b.Key, impact.ApplyOptions{
				Token: both.Token,
			})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Token).ToNot(Equal(both.Token))
			Expect(retrieve(ctx, a).Parent).To(BeNil())
		})

		DescribeTable(
			"Should fail with the plan as it is now when another viewer changes a path",
			func(ctx SpecContext, change func(ctx SpecContext, g, from, to group.Group)) {
				from, to := createFolder(ctx, nil), createFolder(ctx, nil)
				g := createFolder(ctx, &from)
				keys := []group.Key{g.Key}
				planMove := func() impact.Plan {
					GinkgoHelper()
					return MustSucceed(svc.PlanMoveGroups(
						ctx,
						db,
						keys,
						&to.Key,
						nil,
						impact.PlanOptions{},
					))
				}
				planned := planMove()
				change(ctx, g, from, to)
				_, err := move(ctx, keys, &to.Key, impact.ApplyOptions{
					Token: planned.Token,
				})
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(changed.Plan).To(Equal(planMove()))
				Expect(retrieve(ctx, g).Parent).To(Equal(new(from.ResourceID())))
			},
			Entry("a rename of the folder", func(ctx SpecContext, g, _, _ group.Group) {
				renameFolder(ctx, g.Key)
			}),
			Entry(
				"a rename of its parent",
				func(ctx SpecContext, _, from, _ group.Group) {
					renameFolder(ctx, from.Key)
				},
			),
			Entry("a rename of the folder that it moves into", func(
				ctx SpecContext,
				_, _, to group.Group,
			) {
				renameFolder(ctx, to.Key)
			}),
		)

		It("Should refuse a move into a folder's own subtree", func(ctx SpecContext) {
			outer := createFolder(ctx, nil)
			inner := createFolder(ctx, &outer)
			Expect(move(
				ctx,
				[]group.Key{outer.Key},
				&inner.Key,
				impact.ApplyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("would form a cycle")),
			))
			Expect(retrieve(ctx, outer).Parent).To(BeNil())
		})

		It("Should refuse a parent that does not exist", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			Expect(move(
				ctx,
				[]group.Key{g.Key},
				new(uuid.New()),
				impact.ApplyOptions{},
			)).Error().To(MatchError(query.ErrNotFound))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})

		It("Should refuse a parent that is not a channel folder", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			other := createIn(ctx, resource.TypeRange, nil)
			Expect(move(
				ctx,
				[]group.Key{g.Key},
				&other.Key,
				impact.ApplyOptions{},
			)).Error().To(notChannelFolder)
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})
	})

	Describe("DispatchGroup", func() {
		dispatch := func(ctx SpecContext, g group.Group, acts ...group.Action) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.DispatchGroup(ctx, tx, "dk", g.Key, nil, acts...)
			})
		}
		record := func() *Recorder[group.Key, group.Action] {
			rec := &Recorder[group.Key, group.Action]{}
			DeferCleanup(groups.Actions().OnChange(rec.Record))
			return rec
		}
		setName := func(name string) group.Action {
			return group.NewSetAction(group.SetPayload{
				Path:  []string{"name"},
				Value: name,
			})
		}

		It("Should rename a channel folder with the dispatch key on the broadcast",
			func(ctx SpecContext) {
				g := createFolder(ctx, nil)
				name := UniqueChannelName()
				rec := record()
				Expect(dispatch(ctx, g, setName(name))).To(Succeed())
				Expect(retrieve(ctx, g).Name).To(Equal(name))
				Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
					HaveField("Key", g.Key),
					HaveField("DispatchKey", "dk"),
					HaveField("Actions", []group.Action{setName(name)}),
				)))
			},
		)

		It("Should move a channel folder with the dispatch key on the broadcast",
			func(ctx SpecContext) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, nil)
				act := group.NewSetParentAction(group.SetParentPayload{
					Parent: new(parent.ResourceID()),
				})
				rec := record()
				Expect(dispatch(ctx, g, act)).To(Succeed())
				Expect(retrieve(ctx, g).Parent).To(Equal(new(parent.ResourceID())))
				Expect(rec.Snapshot()).To(ConsistOf(SatisfyAll(
					HaveField("Key", g.Key),
					HaveField("DispatchKey", "dk"),
					HaveField("Actions", []group.Action{act}),
				)))
			},
		)

		It("Should refuse a folder of another scope and write nothing", func(
			ctx SpecContext,
		) {
			g := createIn(ctx, resource.TypeRange, nil)
			rec := record()
			Expect(dispatch(ctx, g, setName(UniqueChannelName()))).
				To(notChannelFolder)
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should refuse a folder that does not exist", func(ctx SpecContext) {
			Expect(dispatch(
				ctx,
				group.Group{Key: uuid.New()},
				setName(UniqueChannelName()),
			)).To(MatchError(query.ErrNotFound))
		})
	})
})
