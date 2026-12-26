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
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folder edits", Ordered, func() {
	var e env
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		e = openEnv(ctx)
	})

	retrieve := func(ctx SpecContext, g group.Group) group.Group {
		GinkgoHelper()
		var got group.Group
		Expect(e.groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Entry(&got).
			Exec(ctx, e.db)).To(Succeed())
		return got
	}
	rename := func(
		ctx SpecContext,
		g group.Group,
		name string,
		opts impact.ApplyOptions,
	) (impact.Plan, error) {
		var applied impact.Plan
		err := e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = e.svc.Apply(
				ctx,
				tx,
				e.svc.RenameGroup(g.Key, name),
				nil,
				opts,
			)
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
		err := e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = e.svc.Apply(
				ctx,
				tx,
				e.svc.MoveGroups(keys, parent),
				nil,
				opts,
			)
			return err
		})
		return applied, err
	}
	notChannelFolder := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring("is not a channel folder")),
	)

	Describe("Plan of RenameGroup", func() {
		It("Should plan no entries, with the folder as its record", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			planned := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.RenameGroup(g.Key, UniqueChannelName()),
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
				parent := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &parent)
				Expect(e.svc.Plan(
					ctx,
					e.db,
					e.svc.RenameGroup(g.Key, nameIn(ctx, parent)),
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
					return e.createFolder(ctx, &parent).Name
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
					Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
						return e.channels.NewWriter(tx).Create(ctx, &ch)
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

		It("Should give each name its own token", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			plan := func(name string) string {
				GinkgoHelper()
				return MustSucceed(
					e.svc.Plan(
						ctx,
						e.db,
						e.svc.RenameGroup(g.Key, name),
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
			g := e.createFolder(ctx, nil)
			name := UniqueChannelName()
			byDefault := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.RenameGroup(g.Key, name),
					nil,
					impact.PlanOptions{},
				),
			)
			picked := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.RenameGroup(g.Key, name),
					nil,
					impact.PlanOptions{
						Picks: map[resource.ID]impact.Effect{
							g.ResourceID(): impact.EffectKeep,
						},
					},
				),
			)
			Expect(picked).To(Equal(byDefault))
		})
	})

	Describe("Apply of RenameGroup", func() {
		It("Should rename the folder as the plan lists", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			name := UniqueChannelName()
			planned := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.RenameGroup(g.Key, name),
					nil,
					impact.PlanOptions{},
				),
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
			g := e.createFolder(ctx, nil)
			name := UniqueChannelName()
			Expect(rename(ctx, g, name, impact.ApplyOptions{})).To(Equal(impact.Plan{
				Records: []resource.ID{g.ResourceID()},
			}))
			Expect(retrieve(ctx, g).Name).To(Equal(name))
		})

		It("Should refuse a name that a sibling holds", func(ctx SpecContext) {
			parent := e.createFolder(ctx, nil)
			a, b := e.createFolder(ctx, &parent), e.createFolder(ctx, &parent)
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
			g := e.createFolder(ctx, nil)
			Expect(rename(ctx, g, "a.b", impact.ApplyOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must hold a visible character")),
			))
			Expect(retrieve(ctx, g).Name).To(Equal(g.Name))
		})
	})

	Describe("Plan of MoveGroups", func() {
		It("Should plan no entries, with the folders and the parent as its records",
			func(ctx SpecContext) {
				parent := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, nil)
				planned := MustSucceed(
					e.svc.Plan(
						ctx,
						e.db,
						e.svc.MoveGroups([]group.Key{g.Key}, &parent.Key),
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
			parent := e.createFolder(ctx, nil)
			g := e.createFolder(ctx, &parent)
			planned := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.MoveGroups([]group.Key{g.Key}, nil),
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Records).To(Equal([]resource.ID{g.ResourceID()}))
		})

		It("Should tell the parent apart from the folders in its token", func(
			ctx SpecContext,
		) {
			a, b := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
			plan := func(keys []group.Key, parent *group.Key) string {
				GinkgoHelper()
				return MustSucceed(
					e.svc.Plan(
						ctx,
						e.db,
						e.svc.MoveGroups(keys, parent),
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
	})

	Describe("Apply of MoveGroups", func() {
		It("Should move the folders into the parent as the plan lists", func(
			ctx SpecContext,
		) {
			parent := e.createFolder(ctx, nil)
			a, b := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
			keys := []group.Key{a.Key, b.Key}
			planned := MustSucceed(
				e.svc.Plan(
					ctx,
					e.db,
					e.svc.MoveGroups(keys, &parent.Key),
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
			parent := e.createFolder(ctx, nil)
			g := e.createFolder(ctx, &parent)
			Expect(move(
				ctx,
				[]group.Key{g.Key},
				nil,
				impact.ApplyOptions{},
			)).To(Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})

		It("Should refuse a move into a folder's own subtree", func(ctx SpecContext) {
			outer := e.createFolder(ctx, nil)
			inner := e.createFolder(ctx, &outer)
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
			g := e.createFolder(ctx, nil)
			Expect(move(
				ctx,
				[]group.Key{g.Key},
				new(uuid.New()),
				impact.ApplyOptions{},
			)).Error().To(MatchError(query.ErrNotFound))
			Expect(retrieve(ctx, g).Parent).To(BeNil())
		})
	})

	Describe("DispatchGroup", func() {
		dispatch := func(ctx SpecContext, g group.Group, acts ...group.Action) error {
			return e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.svc.DispatchGroup(ctx, tx, "dk", g.Key, nil, acts...)
			})
		}
		record := func() *Recorder[group.Key, group.Action] {
			rec := &Recorder[group.Key, group.Action]{}
			DeferCleanup(e.groups.Actions().OnChange(rec.Record))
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
				g := e.createFolder(ctx, nil)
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
				parent := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, nil)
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
			g := e.createGroup(ctx, resource.TypeRange, nil)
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
