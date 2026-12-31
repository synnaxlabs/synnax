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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("CheckMove", Ordered, ContinueOnFailure, func() {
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
	unique := func() string { return "folder " + uuid.New().String() }
	create := func(
		ctx SpecContext,
		name string,
		scope resource.Type,
		parent *group.Key,
	) group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: scope}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g.Key
	}
	folder := func(ctx SpecContext, name string, parent *group.Key) group.Key {
		GinkgoHelper()
		return create(ctx, name, resource.TypeSchematicSymbol, parent)
	}
	move := func(ctx context.Context, parent *group.Key, keys ...group.Key) error {
		var to *resource.ID
		if parent != nil {
			to = new(group.ResourceID(*parent))
		}
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetParent(ctx, to, keys...)
		})
	}
	check := func(ctx context.Context, parent *group.Key, keys ...group.Key) error {
		return svc.CheckMove(ctx, db, keys, parent, nil)
	}

	It("Should return the error of a move into a group that holds the name", func(
		ctx SpecContext,
	) {
		name, parent := unique(), folder(ctx, unique(), nil)
		folder(ctx, name, &parent)
		g := folder(ctx, name, nil)
		refused := MatchError(
			"name: a group named " + name + " already exists in the same group",
		)
		Expect(check(ctx, &parent, g)).To(refused)
		Expect(move(ctx, &parent, g)).To(refused)
	})

	It("Should return the error of a move to the top, which holds the name", func(
		ctx SpecContext,
	) {
		name, parent := unique(), folder(ctx, unique(), nil)
		folder(ctx, name, nil)
		g := folder(ctx, name, &parent)
		refused := MatchError("name: a group named " + name + " already exists")
		Expect(check(ctx, nil, g)).To(refused)
		Expect(move(ctx, nil, g)).To(refused)
	})

	It("Should refuse two groups of one name", func(ctx SpecContext) {
		name := unique()
		parent, other := folder(ctx, unique(), nil), folder(ctx, unique(), nil)
		a, b := folder(ctx, name, nil), folder(ctx, name, &other)
		refused := MatchError(
			"name: a group named " + name + " already exists in the same group",
		)
		Expect(check(ctx, &parent, a, b)).To(refused)
		Expect(move(ctx, &parent, a, b)).To(refused)
	})

	It("Should accept a free name, and a group that is in the parent", func(
		ctx SpecContext,
	) {
		parent := folder(ctx, unique(), nil)
		there, g := folder(ctx, unique(), &parent), folder(ctx, unique(), nil)
		Expect(check(ctx, &parent, there, g)).To(Succeed())
		Expect(move(ctx, &parent, there, g)).To(Succeed())
	})

	It("Should accept a shared name in a scope with no namespace", func(
		ctx SpecContext,
	) {
		name, parent := unique(), create(ctx, unique(), resource.TypeRange, nil)
		create(ctx, name, resource.TypeRange, &parent)
		g := create(ctx, name, resource.TypeRange, nil)
		Expect(check(ctx, &parent, g)).To(Succeed())
		Expect(move(ctx, &parent, g)).To(Succeed())
	})

	It("Should ask allowed for the holder, and pass over a hidden one", func(
		ctx SpecContext,
	) {
		name, parent := unique(), folder(ctx, unique(), nil)
		holder, g := folder(ctx, name, &parent), folder(ctx, name, nil)
		var asked []resource.ID
		Expect(svc.CheckMove(ctx, db, []group.Key{g}, &parent, func(
			id resource.ID,
		) (bool, error) {
			asked = append(asked, id)
			return false, nil
		})).To(Succeed())
		// The holder has both the name and the handle of the group that moves.
		id := group.ResourceID(holder)
		Expect(asked).To(Equal([]resource.ID{id, id}))
	})

	It("Should return the error of allowed", func(ctx SpecContext) {
		name, parent := unique(), folder(ctx, unique(), nil)
		folder(ctx, name, &parent)
		g := folder(ctx, name, nil)
		failed := errors.New("access check failed")
		Expect(svc.CheckMove(ctx, db, []group.Key{g}, &parent, func(
			resource.ID,
		) (bool, error) {
			return false, failed
		})).To(MatchError(failed))
	})

	It("Should fail for a group that does not exist", func(ctx SpecContext) {
		Expect(check(ctx, nil, uuid.New())).To(MatchError(query.ErrNotFound))
	})

	Describe("CheckArrivals", func() {
		// arriving returns the arrival of g at name in parent.
		arriving := func(g group.Key, name string, parent group.Key) group.Arrival {
			GinkgoHelper()
			arrivals := group.ArrivalsOf(group.Group{
				Key:    g,
				Name:   name,
				Scope:  resource.TypeSchematicSymbol,
				Parent: new(group.ResourceID(parent)),
			})
			Expect(arrivals).To(HaveLen(1))
			return arrivals[0]
		}
		isClash := func(name string, holder gorp.Target) types.GomegaMatcher {
			return MatchError(func(err error) bool {
				clash, ok := errors.AsType[gorp.UniqueError](err)
				if !ok {
					return false
				}
				place, ok := clash.Value.(group.Sibling)
				return ok && place.Name == name && clash.Holder == holder
			}, "a clash with the holder")
		}

		It("Should return the clash with the record that holds the place", func(
			ctx SpecContext,
		) {
			name, parent := unique(), folder(ctx, unique(), nil)
			holder := folder(ctx, name, &parent)
			Expect(svc.CheckArrivals(
				ctx,
				db,
				[]group.Arrival{arriving(uuid.New(), name, parent)},
				nil,
				nil,
			)).To(isClash(name, gorp.NewTarget("group", holder)))
		})

		It("Should return the clash of a record and a group at one place", func(
			ctx SpecContext,
		) {
			name, parent := unique(), folder(ctx, unique(), nil)
			first := arriving(uuid.New(), name, parent)
			second := group.Arrival{
				Record: gorp.Target{Table: "channel", Key: "1"},
				Scope:  first.Scope,
				Place:  first.Place,
			}
			Expect(svc.CheckArrivals(
				ctx, db, []group.Arrival{first, second}, nil, nil,
			)).To(isClash(name, first.Record))
		})

		It("Should pass over a holder that the change deletes", func(ctx SpecContext) {
			name, parent := unique(), folder(ctx, unique(), nil)
			holder := folder(ctx, name, &parent)
			Expect(svc.CheckArrivals(
				ctx,
				db,
				[]group.Arrival{arriving(uuid.New(), name, parent)},
				set.New(gorp.NewTarget("group", holder)),
				nil,
			)).To(Succeed())
		})
	})

	Describe("ArrivalsOf", func() {
		It("Should put a group with no parent at the top", func() {
			g := group.Group{
				Key: uuid.New(), Name: unique(), Scope: resource.TypeSchematicSymbol,
			}
			Expect(group.ArrivalsOf(g)).To(Equal([]group.Arrival{{
				Record: gorp.NewTarget("group", g.Key),
				Scope:  resource.TypeSchematicSymbol,
				Place:  group.Sibling{Name: g.Name},
			}}))
		})

		It("Should put a group whose parent is a project at the top of it", func() {
			project := uuid.New()
			g := group.Group{
				Key:   uuid.New(),
				Name:  unique(),
				Scope: resource.TypeSchematicSymbol,
				Parent: &resource.ID{
					Type: resource.TypeProject, Key: project.String(),
				},
			}
			Expect(group.ArrivalsOf(g)).To(Equal([]group.Arrival{{
				Record: gorp.NewTarget("group", g.Key),
				Scope:  resource.TypeSchematicSymbol,
				Place:  group.Sibling{Project: project, Name: g.Name},
			}}))
		})

		It("Should put a group whose parent is a rack at the top of it", func() {
			g := group.Group{
				Key:    uuid.New(),
				Name:   unique(),
				Scope:  resource.TypeDevice,
				Parent: &resource.ID{Type: resource.TypeRack, Key: "1"},
			}
			Expect(group.ArrivalsOf(g)).To(Equal([]group.Arrival{{
				Record: gorp.NewTarget("group", g.Key),
				Scope:  resource.TypeDevice,
				Place:  group.Sibling{Rack: "1", Name: g.Name},
			}}))
		})

		DescribeTable("Should leave out a group with no place among siblings",
			func(parent resource.ID) {
				Expect(group.ArrivalsOf(group.Group{
					Key:    uuid.New(),
					Name:   unique(),
					Scope:  resource.TypeSchematicSymbol,
					Parent: &parent,
				})).To(BeEmpty())
			},
			Entry("under a task", resource.ID{Type: resource.TypeTask, Key: "1"}),
			Entry(
				"under a group with a malformed key",
				resource.ID{Type: resource.TypeGroup, Key: "not-a-uuid"},
			),
			Entry(
				"under a project with a malformed key",
				resource.ID{Type: resource.TypeProject, Key: "not-a-uuid"},
			),
		)
	})
})
