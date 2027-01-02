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
			DB: db,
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
		MatchRegexp("a (group|palette) named .* already exists"),
	)

	It("Should refuse two root folders with one name", func(
		ctx SpecContext,
	) {
		name := unique("root")
		MustSucceed(create(ctx, name, resource.TypeDevice, nil))
		Expect(createErr(ctx, name, resource.TypeDevice)).To(taken)
		Expect(
			createErr(ctx, name, resource.TypeDevice),
		).To(MatchError(validate.ErrValidation))
	})

	It("Should call a group of named colors a palette", func(ctx SpecContext) {
		held := MustSucceed(create(ctx, unique("held"), resource.TypeColor, nil))
		g := MustSucceed(create(ctx, unique("live"), resource.TypeColor, nil))
		refused := MatchError("name: a palette named " + held.Name + " already exists")
		Expect(createErr(ctx, held.Name, resource.TypeColor)).To(refused)
		Expect(write(ctx, func(w group.Writer) error {
			return setName(ctx, w, g.Key, held.Name)
		})).To(refused)
	})

	It("Should keep a folder writable when it is renamed to its own name", func(
		ctx SpecContext,
	) {
		g := MustSucceed(create(ctx, unique("self"), resource.TypeDevice, nil))
		Expect(write(ctx, func(w group.Writer) error {
			return setName(ctx, w, g.Key, g.Name)
		})).To(Succeed())
	})

	Describe("Rename", func() {
		rename := func(ctx context.Context, key group.Key, name string) error {
			return write(ctx, func(w group.Writer) error {
				return setName(ctx, w, key, name)
			})
		}

		DescribeTable("Should refuse a taken name",
			func(ctx SpecContext, inFolder bool, where string) {
				var parent *group.Group
				if inFolder {
					parent = new(MustSucceed(
						create(ctx, unique("parent"), resource.TypeDevice, nil),
					))
				}
				other := MustSucceed(
					create(ctx, unique("other"), resource.TypeDevice, parent),
				)
				g := MustSucceed(
					create(ctx, unique("live"), resource.TypeDevice, parent),
				)
				refused := MatchError(
					"name: a group named " + other.Name + " already exists" + where,
				)
				Expect(rename(ctx, g.Key, other.Name)).To(refused)
			},
			Entry("at the top", false, ""),
			Entry("in a folder", true, " in the same group"),
		)

		It("Should accept a free name, and the name that the group holds", func(
			ctx SpecContext,
		) {
			g := MustSucceed(create(ctx, unique("free"), resource.TypeDevice, nil))
			Expect(rename(ctx, g.Key, g.Name)).To(Succeed())
			Expect(rename(ctx, g.Key, unique("free"))).To(Succeed())
		})

		It("Should accept a name that a group of a scope with no namespace shares",
			func(ctx SpecContext) {
				name := unique("shared")
				MustSucceed(create(ctx, name, resource.TypeRange, nil))
				g := MustSucceed(create(ctx, unique("range"), resource.TypeRange, nil))
				Expect(rename(ctx, g.Key, name)).To(Succeed())
			},
		)
	})

	It(
		"Should refuse a folder moved into a parent that holds a folder of its name",
		func(
			ctx SpecContext,
		) {
			name := unique("moved")
			parent := MustSucceed(
				create(ctx, unique("parent"), resource.TypeDevice, nil),
			)
			MustSucceed(create(ctx, name, resource.TypeDevice, &parent))
			g := MustSucceed(create(ctx, name, resource.TypeDevice, nil))
			id := parent.ResourceID()
			Expect(write(ctx, func(w group.Writer) error {
				return w.SetParent(ctx, &id, g.Key)
			})).To(taken)
			deep := MustSucceed(
				create(ctx, unique("deep"), resource.TypeDevice, &parent),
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
		g := MustSucceed(create(ctx, name, resource.TypeDevice, nil))
		Expect(write(ctx, func(w group.Writer) error {
			if err := w.Delete(ctx, g.Key); err != nil {
				return err
			}
			again := group.Group{Name: name, Scope: resource.TypeDevice}
			return w.Create(ctx, &again)
		})).To(Succeed())
	})

	It("Should swap the names of two sibling folders in one transaction", func(
		ctx SpecContext,
	) {
		a := MustSucceed(create(ctx, unique("a"), resource.TypeDevice, nil))
		b := MustSucceed(create(ctx, unique("b"), resource.TypeDevice, nil))
		Expect(write(ctx, func(w group.Writer) error {
			if err := setName(ctx, w, a.Key, unique("tmp")); err != nil {
				return err
			}
			if err := setName(ctx, w, b.Key, a.Name); err != nil {
				return err
			}
			return setName(ctx, w, a.Key, b.Name)
		})).To(Succeed())
	})

	DescribeTable("Should refuse a repeated name in the groups of each other scope",
		func(ctx SpecContext, scope resource.Type) {
			name := unique("other")
			MustSucceed(create(ctx, name, scope, nil))
			Expect(createErr(ctx, name, scope)).To(taken)
		},
		Entry(nil, resource.TypeColor),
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
})
