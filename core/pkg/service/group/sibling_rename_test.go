// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Sibling renames", Ordered, ContinueOnFailure, func() {
	var (
		db  *gorp.DB
		svc *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: nameRules,
		}))
	})
	unique := func(prefix string) string { return prefix + " " + uuid.New().String() }
	write := func(ctx context.Context, f func(w group.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error { return f(svc.NewWriter(tx)) })
	}
	create := func(
		ctx context.Context,
		name string,
		scope resource.Type,
		parent *group.Group,
	) (group.Group, error) {
		g := group.Group{Name: name, Scope: scope}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		err := write(ctx, func(w group.Writer) error { return w.Create(ctx, &g) })
		return g, err
	}
	createErr := func(ctx context.Context, name string, scope resource.Type) error {
		_, err := create(ctx, name, scope, nil)
		return err
	}
	taken := MatchError(
		MatchRegexp("a (folder|group|palette|channel) named .* already exists"),
	)

	It("Should refuse two root folders of the channel scope with one name", func(
		ctx SpecContext,
	) {
		name := unique("root")
		MustSucceed(create(ctx, name, resource.TypeChannel, nil))
		Expect(createErr(ctx, name, resource.TypeChannel)).To(taken)
		Expect(
			createErr(ctx, name, resource.TypeChannel),
		).To(MatchError(validate.ErrValidation))
	})

	It("Should call a group of symbols a group", func(ctx SpecContext) {
		held := MustSucceed(
			create(ctx, unique("held"), resource.TypeSchematicSymbol, nil),
		)
		Expect(createErr(ctx, held.Name, resource.TypeSchematicSymbol)).To(
			MatchError("name: a group named " + held.Name + " already exists"),
		)
	})

	It("Should call a group of named colors a palette", func(ctx SpecContext) {
		held := MustSucceed(create(ctx, unique("held"), resource.TypeColor, nil))
		g := MustSucceed(create(ctx, unique("live"), resource.TypeColor, nil))
		refused := MatchError("name: a palette named " + held.Name + " already exists")
		Expect(createErr(ctx, held.Name, resource.TypeColor)).To(refused)
		Expect(svc.CheckRename(ctx, db, g.Key, held.Name, nil)).To(refused)
	})

	It("Should keep a folder writable when it is renamed to its own name", func(
		ctx SpecContext,
	) {
		g := MustSucceed(create(ctx, unique("self"), resource.TypeChannel, nil))
		Expect(write(ctx, func(w group.Writer) error {
			return w.Rename(ctx, g.Key, g.Name)
		})).To(Succeed())
	})

	Describe("CheckRename", func() {
		rename := func(ctx context.Context, key group.Key, name string) error {
			return write(ctx, func(w group.Writer) error {
				return w.Rename(ctx, key, name)
			})
		}

		DescribeTable("Should return the error of the rename for a taken name",
			func(ctx SpecContext, inFolder bool, where string) {
				var parent *group.Group
				if inFolder {
					parent = new(MustSucceed(
						create(ctx, unique("parent"), resource.TypeChannel, nil),
					))
				}
				other := MustSucceed(
					create(ctx, unique("other"), resource.TypeChannel, parent),
				)
				g := MustSucceed(
					create(ctx, unique("live"), resource.TypeChannel, parent),
				)
				refused := MatchError(
					"name: a folder named " + other.Name + " already exists" + where,
				)
				Expect(svc.CheckRename(ctx, db, g.Key, other.Name, nil)).To(refused)
				Expect(rename(ctx, g.Key, other.Name)).To(refused)
			},
			Entry("at the top", false, ""),
			Entry("in a folder", true, " in the same folder"),
		)

		It("Should refuse a taken name sent in another normal form", func(
			ctx SpecContext,
		) {
			suffix := uuid.New().String()
			MustSucceed(create(ctx, "\u00C5 "+suffix, resource.TypeChannel, nil))
			g := MustSucceed(create(ctx, unique("form"), resource.TypeChannel, nil))
			Expect(svc.CheckRename(ctx, db, g.Key, "A\u030A "+suffix, nil)).To(taken)
		})

		It("Should accept a free name, and the name that the group holds", func(
			ctx SpecContext,
		) {
			g := MustSucceed(create(ctx, unique("free"), resource.TypeChannel, nil))
			Expect(svc.CheckRename(ctx, db, g.Key, unique("free"), nil)).To(Succeed())
			Expect(svc.CheckRename(ctx, db, g.Key, g.Name, nil)).To(Succeed())
		})

		It("Should accept a name that a group of a scope with no namespace shares",
			func(ctx SpecContext) {
				name := unique("shared")
				MustSucceed(create(ctx, name, resource.TypeRange, nil))
				g := MustSucceed(create(ctx, unique("range"), resource.TypeRange, nil))
				Expect(svc.CheckRename(ctx, db, g.Key, name, nil)).To(Succeed())
				Expect(rename(ctx, g.Key, name)).To(Succeed())
			},
		)

		It("Should ask allowed for the holder, and accept a hidden one", func(
			ctx SpecContext,
		) {
			other := MustSucceed(create(ctx, unique("o"), resource.TypeChannel, nil))
			g := MustSucceed(create(ctx, unique("live"), resource.TypeChannel, nil))
			var asked []resource.ID
			Expect(svc.CheckRename(ctx, db, g.Key, other.Name, func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{other.ResourceID()}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			other := MustSucceed(create(ctx, unique("o"), resource.TypeChannel, nil))
			g := MustSucceed(create(ctx, unique("live"), resource.TypeChannel, nil))
			failed := errors.New("access check failed")
			Expect(svc.CheckRename(ctx, db, g.Key, other.Name, func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should fail for a group that does not exist", func(ctx SpecContext) {
			Expect(svc.CheckRename(ctx, db, uuid.New(), unique("free"), nil)).
				To(MatchError(query.ErrNotFound))
		})
	})

	It("Should refuse a rename onto a sibling sent in another normal form", func(
		ctx SpecContext,
	) {
		suffix := uuid.New().String()
		MustSucceed(create(ctx, "\u00C5 "+suffix, resource.TypeChannel, nil))
		g := MustSucceed(create(ctx, unique("nfc"), resource.TypeChannel, nil))
		Expect(write(ctx, func(w group.Writer) error {
			return w.Rename(ctx, g.Key, "A\u030A "+suffix)
		})).To(taken)
		Expect(createErr(ctx, "A\u030A "+suffix, resource.TypeChannel)).To(taken)
	})

	It(
		"Should refuse a folder moved into a parent that holds a folder of its name",
		func(
			ctx SpecContext,
		) {
			name := unique("moved")
			parent := MustSucceed(
				create(ctx, unique("parent"), resource.TypeChannel, nil),
			)
			MustSucceed(create(ctx, name, resource.TypeChannel, &parent))
			g := MustSucceed(create(ctx, name, resource.TypeChannel, nil))
			id := parent.ResourceID()
			Expect(write(ctx, func(w group.Writer) error {
				return w.SetParent(ctx, &id, g.Key)
			})).To(taken)
			deep := MustSucceed(
				create(ctx, unique("deep"), resource.TypeChannel, &parent),
			)
			Expect(write(ctx, func(w group.Writer) error {
				return w.SetParent(ctx, nil, deep.Key)
			})).To(Succeed())
		},
	)

	It("Should take a name back after a delete in one transaction", func(
		ctx SpecContext,
	) {
		name := unique("recreate")
		g := MustSucceed(create(ctx, name, resource.TypeChannel, nil))
		Expect(write(ctx, func(w group.Writer) error {
			if err := w.Delete(ctx, g.Key); err != nil {
				return err
			}
			again := group.Group{Name: name, Scope: resource.TypeChannel}
			return w.Create(ctx, &again)
		})).To(Succeed())
	})

	It("Should swap the names of two sibling folders in one transaction", func(
		ctx SpecContext,
	) {
		a := MustSucceed(create(ctx, unique("a"), resource.TypeChannel, nil))
		b := MustSucceed(create(ctx, unique("b"), resource.TypeChannel, nil))
		Expect(write(ctx, func(w group.Writer) error {
			if err := w.Rename(ctx, a.Key, unique("tmp")); err != nil {
				return err
			}
			if err := w.Rename(ctx, b.Key, a.Name); err != nil {
				return err
			}
			return w.Rename(ctx, a.Key, b.Name)
		})).To(Succeed())
	})

	DescribeTable("Should refuse a repeated name in the groups of each other scope",
		func(ctx SpecContext, scope resource.Type) {
			name := unique("other")
			MustSucceed(create(ctx, name, scope, nil))
			Expect(createErr(ctx, name, scope)).To(taken)
		},
		Entry(nil, resource.TypeColor),
		Entry(nil, resource.TypeDevice),
		Entry(nil, resource.TypeSchematicSymbol),
	)

	It(
		"Should number a taken name for a writer that can rename",
		func(ctx SpecContext) {
			name := unique("palette")
			MustSucceed(create(ctx, name, resource.TypeColor, nil))
			second := group.Group{Name: name, Scope: resource.TypeColor}
			Expect(write(ctx, func(w group.Writer) error {
				return w.WithRenameIfTaken(true).Create(ctx, &second)
			})).To(Succeed())
			Expect(second.Name).To(Equal(name + " (1)"))
		},
	)

	It("Should refuse a taken name in a scope with a name rule for each writer", func(
		ctx SpecContext,
	) {
		name := unique("ruled")
		MustSucceed(create(ctx, name, resource.TypeChannel, nil))
		Expect(write(ctx, func(w group.Writer) error {
			return w.WithRenameIfTaken(true).Create(
				ctx, &group.Group{Name: name, Scope: resource.TypeChannel},
			)
		})).To(taken)
	})

	It(
		"Should retrieve a root folder that CreateOrRetrieve names in another normal form",
		func(
			ctx SpecContext,
		) {
			suffix := uuid.New().String()
			stored := MustSucceed(
				create(ctx, "\u00C5 "+suffix, resource.TypeChannel, nil),
			)
			got := MustSucceed(svc.CreateOrRetrieve(
				ctx, "A\u030A "+suffix, resource.TypeChannel,
			))
			Expect(got.Key).To(Equal(stored.Key))
		},
	)
})
