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
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Paths", Ordered, func() {
	var (
		db  *gorp.DB
		svc *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(
			group.OpenService(ctx, group.ServiceConfig{DB: db, NameRules: nameRules}),
		)
	})
	create := func(ctx SpecContext, g group.Group) group.Group {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	in := func(name string, parent *group.Group) group.Group {
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		return g
	}
	var names func(p group.Path) []string
	text := func(p group.Path) string { return strings.Join(names(p), ".") }
	names = func(p group.Path) []string {
		out := make([]string, len(p))
		for i, g := range p {
			out[i] = g.Name
		}
		return out
	}

	It("Should return the groups from the top down to each group", func(
		ctx SpecContext,
	) {
		stand := create(ctx, in("stand", nil))
		sensors := create(ctx, in("sensors", &stand))
		pressure := create(ctx, in("pressure", &sensors))
		other := create(ctx, in("other", &stand))
		paths := MustSucceed(group.Paths(ctx, db, pressure.Key, other.Key, stand.Key))
		Expect(paths).To(HaveLen(3))
		Expect(names(paths[pressure.Key])).To(Equal([]string{
			"stand", "sensors", "pressure",
		}))
		Expect(text(paths[pressure.Key])).To(Equal("stand.sensors.pressure"))
		Expect(text(paths[other.Key])).To(Equal("stand.other"))
		Expect(text(paths[stand.Key])).To(Equal("stand"))
	})

	It("Should stop a path at a group whose parent is not a group", func(
		ctx SpecContext,
	) {
		// No project table is open, so a raw write stores the groups.
		top := group.Group{
			Key:    uuid.New(),
			Name:   "views",
			Scope:  resource.TypeProject,
			Parent: &resource.ID{Type: resource.TypeProject, Key: "p1"},
		}
		below := group.Group{
			Key:    uuid.New(),
			Name:   "plots",
			Scope:  resource.TypeProject,
			Parent: new(top.ResourceID()),
		}
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &top, &below)).
			To(Succeed())
		paths := MustSucceed(group.Paths(ctx, db, below.Key))
		Expect(text(paths[below.Key])).To(Equal("views.plots"))
	})

	DescribeTable("Should return the project whose top holds a path",
		func(parent *resource.ID, project uuid.UUID) {
			top := group.Group{
				Name:   "stand",
				Scope:  resource.TypeChannel,
				Parent: parent,
			}
			Expect(group.Path{top, {Name: "sensors"}}.Project()).To(Equal(project))
		},
		Entry(
			"at the top of a project",
			&resource.ID{
				Type: resource.TypeProject,
				Key:  "5f0c3f5e-6a8b-4d5c-9a55-0c5c0d7f1e11",
			},
			uuid.MustParse("5f0c3f5e-6a8b-4d5c-9a55-0c5c0d7f1e11"),
		),
		Entry("at the top of the Core-wide part", nil, uuid.Nil()),
		Entry(
			"under a malformed project key",
			&resource.ID{Type: resource.TypeProject, Key: "p1"},
			uuid.Nil(),
		),
	)

	It("Should return no project for an empty path", func() {
		Expect(group.Path{}.Project()).To(Equal(uuid.Nil()))
	})

	It("Should see the groups that a transaction staged", func(ctx SpecContext) {
		tx := db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		top := in("staged", nil)
		Expect(svc.NewWriter(tx).Create(ctx, &top)).To(Succeed())
		below := in("below", &top)
		Expect(svc.NewWriter(tx).Create(ctx, &below)).To(Succeed())
		paths := MustSucceed(group.Paths(ctx, tx, below.Key))
		Expect(text(paths[below.Key])).To(Equal("staged.below"))
	})

	It("Should return no paths for no keys", func(ctx SpecContext) {
		Expect(group.Paths(ctx, db)).To(BeEmpty())
	})

	It("Should fail when a group does not exist", func(ctx SpecContext) {
		Expect(group.Paths(ctx, db, uuid.New())).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Within", Ordered, func() {
	var (
		db                                   *gorp.DB
		svc                                  *group.Service
		plant, rig, sensors, pressure, other group.Group
	)
	in := func(name string, parent *group.Group) group.Group {
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		return g
	}
	create := func(ctx SpecContext, name string, parent *group.Group) group.Group {
		GinkgoHelper()
		g := in(name, parent)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(
			group.OpenService(ctx, group.ServiceConfig{DB: db, NameRules: nameRules}),
		)
		plant = create(ctx, "plant", nil)
		rig = create(ctx, "rig", &plant)
		sensors = create(ctx, "sensors", &rig)
		pressure = create(ctx, "pressure", &sensors)
		other = create(ctx, "other", nil)
	})

	It("Should return a group and every group under it", func(ctx SpecContext) {
		Expect(svc.Within(ctx, db, nil, rig.Key)).
			To(ConsistOf(rig.Key, sensors.Key, pressure.Key))
	})

	It("Should return a group with nothing under it", func(ctx SpecContext) {
		Expect(svc.Within(ctx, db, nil, pressure.Key)).
			To(Equal([]group.Key{pressure.Key}))
	})

	It("Should leave out the groups beside and above a group", func(
		ctx SpecContext,
	) {
		Expect(svc.Within(ctx, db, nil, sensors.Key)).
			NotTo(ContainElements(rig.Key, plant.Key, other.Key))
	})

	It("Should walk from each of several groups", func(ctx SpecContext) {
		Expect(svc.Within(ctx, db, nil, sensors.Key, other.Key)).
			To(ConsistOf(sensors.Key, pressure.Key, other.Key))
	})

	It("Should return a group once when a group above it is also given", func(
		ctx SpecContext,
	) {
		Expect(svc.Within(ctx, db, nil, rig.Key, pressure.Key, rig.Key)).
			To(ConsistOf(rig.Key, sensors.Key, pressure.Key))
	})

	It("Should leave out a key with no group", func(ctx SpecContext) {
		Expect(svc.Within(ctx, db, nil, uuid.New(), sensors.Key)).
			To(ConsistOf(sensors.Key, pressure.Key))
		Expect(svc.Within(ctx, db, nil, uuid.New())).To(BeEmpty())
	})

	It("Should leave out a refused group and not walk below it", func(
		ctx SpecContext,
	) {
		allowed := func(id resource.ID) bool { return id != rig.ResourceID() }
		Expect(
			svc.Within(ctx, db, allowed, plant.Key),
		).To(Equal([]group.Key{plant.Key}))
		Expect(svc.Within(ctx, db, allowed, rig.Key)).To(BeEmpty())
		Expect(svc.Within(ctx, db, allowed, sensors.Key)).
			To(ConsistOf(sensors.Key, pressure.Key))
	})

	It("Should return nothing for no keys", func(ctx SpecContext) {
		Expect(svc.Within(ctx, db, nil)).To(BeEmpty())
	})

	It("Should see the groups that a transaction staged", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		staged := in("staged", &pressure)
		Expect(svc.NewWriter(tx).Create(ctx, &staged)).To(Succeed())
		Expect(svc.Within(ctx, tx, nil, sensors.Key)).
			To(ConsistOf(sensors.Key, pressure.Key, staged.Key))
		Expect(svc.Within(ctx, db, nil, sensors.Key)).
			To(ConsistOf(sensors.Key, pressure.Key))
	})
})

var _ = Describe("Within over a stored folder cycle", func() {
	It("Should end the walk at a group it passed", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		// The open runs the migrations, which would place the cycle.
		Expect(MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: nameRules,
			DB:        db,
		})).Close()).To(Succeed())
		first, second, below := uuid.New(), uuid.New(), uuid.New()
		Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(
			ctx,
			&group.Group{
				Key:    first,
				Name:   "plant",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(second)),
			},
			&group.Group{
				Key:    second,
				Name:   "rig",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(first)),
			},
			&group.Group{
				Key:    below,
				Name:   "sensors",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(second)),
			},
		)).To(Succeed())
		svc := MustOpen(
			group.OpenService(ctx, group.ServiceConfig{DB: db, NameRules: nameRules}),
		)
		done := make(chan []group.Key, 1)
		go func() {
			defer GinkgoRecover()
			done <- MustSucceed(svc.Within(ctx, db, nil, first))
		}()
		Eventually(done).WithTimeout(time.Second).
			Should(Receive(ConsistOf(first, second, below)))
	})
})
