// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Siblings of two tiers", func() {
	const (
		inProject = "name: a folder named pressure already exists in a project"
		inGlobal  = "name: a folder named pressure already exists in Global"
	)
	var (
		stand3, stand4 = uuid.New(), uuid.New()
		db             *gorp.DB
		svc            *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: nameRules},
		))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *project]{
			DB:   db,
			Name: "project",
		}))
		Expect(gorp.NewCreate[string, *project]().
			Entries(&[]*project{{Key: stand3.String()}, {Key: stand4.String()}}).
			Exec(ctx, db)).To(Succeed())
	})
	folderIn := func(project uuid.UUID, name string) group.Group {
		return group.Group{
			Key:    uuid.New(),
			Name:   name,
			Scope:  resource.TypeChannel,
			Parent: &resource.ID{Type: resource.TypeProject, Key: project.String()},
		}
	}
	// store creates a folder at the top of project.
	store := func(ctx context.Context, project uuid.UUID, name string) group.Key {
		GinkgoHelper()
		g := folderIn(project, name)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g.Key
	}
	create := func(ctx context.Context, name string, parent *group.Key) error {
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})
	}
	rename := func(ctx context.Context, key group.Key, name string) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, key, name)
		})
	}
	moveToTop := func(ctx context.Context, key group.Key) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetParent(ctx, nil, key)
		})
	}

	It("Should refuse a folder at the top of a project that does not exist", func(
		ctx SpecContext,
	) {
		g := folderIn(uuid.New(), "pressure")
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("does not exist")),
		))
	})

	It("Should refuse a global folder of a name at the top of a project", func(
		ctx SpecContext,
	) {
		holder := store(ctx, stand3, "pressure")
		err := create(ctx, "pressure", nil)
		Expect(err).To(MatchError(inProject))
		Expect(
			MustBeOK(errors.AsType[gorp.UniqueError](err)),
		).To(Equal(gorp.UniqueError{
			Space:  "namespace.channel",
			Holder: gorp.NewTarget("group", holder),
			Value:  group.Sibling{Name: "pressure"},
			Held:   group.Sibling{Project: stand3, Name: "pressure"},
		}))
	})

	It("Should take a name in a folder that a project holds at its top", func(
		ctx SpecContext,
	) {
		store(ctx, stand3, "pressure")
		var fridge group.Group
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			fridge = group.Group{Name: "fridge", Scope: resource.TypeChannel}
			return svc.NewWriter(tx).Create(ctx, &fridge)
		})).To(Succeed())
		Expect(create(ctx, "pressure", &fridge.Key)).To(Succeed())
	})

	It(
		"Should check a rename in a project against its own names and the global ones",
		func(ctx SpecContext) {
			g := store(ctx, stand3, "valves")
			store(ctx, stand4, "pressure")
			Expect(svc.CheckRename(ctx, db, g, "pressure", nil)).To(Succeed())
			Expect(rename(ctx, g, "pressure")).To(Succeed())
			Expect(rename(ctx, g, "valves")).To(Succeed())
			Expect(create(ctx, "heaters", nil)).To(Succeed())
			refused := MatchError(
				"name: a folder named heaters already exists in Global",
			)
			Expect(svc.CheckRename(ctx, db, g, "heaters", nil)).To(refused)
			Expect(rename(ctx, g, "heaters")).To(refused)
			store(ctx, stand3, "pumps")
			refused = MatchError("name: a folder named pumps already exists")
			Expect(svc.CheckRename(ctx, db, g, "pumps", nil)).To(refused)
			Expect(rename(ctx, g, "pumps")).To(refused)
		},
	)

	It("Should refuse a move out of a project to a name that another project holds",
		func(ctx SpecContext) {
			g := store(ctx, stand3, "pressure")
			other := store(ctx, stand4, "pressure")
			Expect(moveToTop(ctx, g)).To(MatchError(inProject))
			Expect(rename(ctx, other, "valves")).To(Succeed())
			Expect(moveToTop(ctx, g)).To(Succeed())
		},
	)

	It(
		"Should check a move with no parent at the top of the project of the group",
		func(
			ctx SpecContext,
		) {
			outer := store(ctx, stand3, "facility")
			inner := group.Group{Name: "pressure", Parent: new(group.ResourceID(outer))}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &inner)
			})).To(Succeed())
			check := func() error {
				return svc.CheckMove(ctx, db, []group.Key{inner.Key}, nil, nil)
			}
			store(ctx, stand4, "pressure")
			Expect(check()).To(Succeed())
			store(ctx, stand3, "pressure")
			Expect(
				check(),
			).To(MatchError("name: a folder named pressure already exists"))
		},
	)

	Describe("CheckArrivals", func() {
		check := func(ctx context.Context, groups ...group.Group) error {
			return group.SiblingError(svc.CheckArrivals(
				ctx, db, group.ArrivalsOf(groups...), nil, nil,
			))
		}
		top := group.Group{
			Key: uuid.New(), Name: "pressure", Scope: resource.TypeChannel,
		}

		It("Should let two projects take one name", func(ctx SpecContext) {
			Expect(create(ctx, "valves", nil)).To(Succeed())
			Expect(check(
				ctx, folderIn(stand3, "pressure"), folderIn(stand4, "pressure"),
			)).To(Succeed())
		})

		It("Should refuse two arrivals that give both tiers one name", func(
			ctx SpecContext,
		) {
			Expect(check(ctx, folderIn(stand3, "pressure"), top)).
				To(MatchError(inProject))
			Expect(check(
				ctx, folderIn(stand4, "valves"), top, folderIn(stand3, "pressure"),
			)).To(MatchError(inGlobal))
			Expect(check(
				ctx,
				folderIn(stand4, "pressure"),
				folderIn(stand3, "pressure"),
				folderIn(stand3, "pressure"),
			)).To(MatchError("name: a folder named pressure already exists"))
		})

		DescribeTable(
			"Should name the holder in one project when it passes over the other",
			func(ctx SpecContext, passed, named int) {
				keys := []group.Key{
					store(ctx, stand3, "pressure"), store(ctx, stand4, "pressure"),
				}
				namesOther := HaveField("Holder", gorp.NewTarget("group", keys[named]))
				err := svc.CheckArrivals(
					ctx,
					db,
					group.ArrivalsOf(top),
					set.New(gorp.NewTarget("group", keys[passed])),
					nil,
				)
				Expect(MustBeOK(errors.AsType[gorp.UniqueError](err))).To(namesOther)
				err = svc.CheckArrivals(
					ctx, db, group.ArrivalsOf(top), nil,
					func(id resource.ID) (bool, error) {
						return id != group.ResourceID(keys[passed]), nil
					},
				)
				Expect(MustBeOK(errors.AsType[gorp.UniqueError](err))).To(namesOther)
			},
			Entry("that was stored first", 0, 1),
			Entry("that was stored last", 1, 0),
		)
	})

	Describe("NameProject", func() {
		name := func(key uuid.UUID) (string, bool) {
			names := map[uuid.UUID]string{stand3: "stand_3"}
			n, ok := names[key]
			return n, ok
		}

		It("Should name the project that holds a global name", func(
			ctx SpecContext,
		) {
			store(ctx, stand3, "pressure")
			err := create(ctx, "pressure", nil)
			named := group.NameProject(err, name)
			Expect(named).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					"name: a folder named pressure already exists in the project stand_3",
				),
			))
			Expect(MustBeOK(errors.AsType[gorp.UniqueError](named))).
				To(Equal(MustBeOK(errors.AsType[gorp.UniqueError](err))))
		})

		It("Should send the name of the project to a client", func(ctx SpecContext) {
			store(ctx, stand3, "pressure")
			named := group.NameProject(create(ctx, "pressure", nil), name)
			codec := errors.NewCodec(validate.ErrorProvider())
			Expect(codec.Decode(codec.Encode(named, false))).To(MatchError(
				"name: a folder named pressure already exists in the project stand_3",
			))
		})

		It("Should keep the path of the error", func(ctx SpecContext) {
			store(ctx, stand3, "pressure")
			err := validate.PathedError(create(ctx, "pressure", nil), "groups", "2")
			Expect(
				group.NameProject(err, name),
			).To(MatchError(HavePrefix("groups.2.name")))
		})

		It("Should keep the text around each error that it names", func(
			ctx SpecContext,
		) {
			store(ctx, stand3, "pressure")
			clash := create(ctx, "pressure", nil)
			Expect(group.NameProject(errors.Join(
				errors.Wrap(clash, "a.json"),
				errors.New("b.json: another error"),
				errors.Wrap(clash, "c.json"),
			), name)).To(MatchError(
				"a.json: name: a folder named pressure already exists in the project " +
					"stand_3\nb.json: another error\n" +
					"c.json: name: a folder named pressure already exists in the project " +
					"stand_3",
			))
		})

		It("Should keep the text for a project with no name to show", func(
			ctx SpecContext,
		) {
			store(ctx, stand4, "pressure")
			err := create(ctx, "pressure", nil)
			Expect(group.NameProject(err, name)).To(Equal(err))
		})

		It("Should return any other error unchanged", func(ctx SpecContext) {
			asked := false
			unnamed := func(uuid.UUID) (string, bool) {
				asked = true
				return "", false
			}
			Expect(group.NameProject(nil, unnamed)).To(Succeed())
			Expect(group.NameProject(validate.ErrValidation, unnamed)).
				To(Equal(validate.ErrValidation))
			Expect(create(ctx, "pressure", nil)).To(Succeed())
			err := create(ctx, "pressure", nil)
			Expect(group.NameProject(err, unnamed)).To(Equal(err))
			g := folderIn(stand3, "pressure")
			err = db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &g)
			})
			Expect(err).To(MatchError(inGlobal))
			Expect(group.NameProject(err, unnamed)).To(Equal(err))
			Expect(asked).To(BeFalse())
		})
	})

	Describe("Sibling", func() {
		It("Should return its place without its project from Unowned", func() {
			s, owned := group.Sibling{Project: stand3, Name: "pt"}.Unowned()
			Expect(owned).To(BeTrue())
			Expect(s).To(Equal(group.Sibling{Name: "pt"}))
			in := group.Sibling{Parent: uuid.New(), Name: "pt"}
			s, owned = in.Unowned()
			Expect(owned).To(BeFalse())
			Expect(s).To(Equal(in))
		})
	})
})
