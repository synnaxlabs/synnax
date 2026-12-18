// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	ranger "github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
	rangerv2 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	colorv0 "github.com/synnaxlabs/x/color/versions/v0"
	color "github.com/synnaxlabs/x/color/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("RangeMigration", func() {
	var (
		db       *gorp.DB
		rng      = uuid.New()
		current  = uuid.New()
		inCur    = uuid.New()
		gone     = uuid.New()
		inRange  = uuid.New()
		inGone   = uuid.New()
		liveIn   = uuid.New()
		inArc    = uuid.New()
		onRack   = uuid.New()
		rackID   = resource.ID{Type: resource.TypeRack, Key: "65537"}
		toRack   ontology.Relationship
		tasks    map[v3.Key]v3.Task
		retained []ontology.Relationship
	)
	parentOf := func(from resource.ID, to uuid.UUID) ontology.Relationship {
		return ontology.Relationship{
			From: from,
			Type: ontology.RelationshipTypeParentOf,
			To:   resource.ID{Type: resource.TypeTask, Key: to.String()},
		}
	}
	rangeID := func(k uuid.UUID) resource.ID {
		return resource.ID{Type: resource.TypeRange, Key: k.String()}
	}

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stored := []v2.Task{
			{Key: inRange, Name: "In Range", Snapshot: true},
			{Key: inCur, Name: "In Current Range", Snapshot: true},
			{Key: inGone, Name: "In Deleted Range", Snapshot: true},
			{Key: liveIn, Name: "Live In Range"},
			{Key: inArc, Name: "Arc Task"},
			{Key: onRack, Name: "Rack Task"},
		}
		Expect(
			gorp.NewCreate[v2.Key, *v2.Task]().Entries(new(lo.ToSlicePtr(stored))).
				Exec(ctx, db),
		).
			To(Succeed())
		storedV2 := rangerv2.Range{
			Key:   rng,
			Name:  "Range",
			Color: &colorv0.Color{R: 1, A: 0.5},
		}
		Expect(gorp.NewCreate[rangerv2.Key, *rangerv2.Range]().
			Entry(&storedV2).
			Exec(ctx, db)).To(Succeed())
		storedCur := ranger.Range{
			Key:  current,
			Name: "Current Range",
			Color: &servicecolor.Ref{
				Variant: servicecolor.FixedRef{Value: color.Color{R: 1, A: 128}},
			},
		}
		Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
			Entry(&storedCur).
			Exec(ctx, db)).To(Succeed())
		toRack = parentOf(rackID, onRack)
		edges := []ontology.Relationship{
			parentOf(rangeID(rng), inRange),
			parentOf(rangeID(current), inCur),
			parentOf(rangeID(gone), inGone),
			parentOf(rangeID(rng), liveIn),
			parentOf(
				resource.ID{Type: resource.TypeArc, Key: uuid.New().String()},
				inArc,
			),
			toRack,
		}
		Expect(gorp.NewCreate[string, *ontology.Relationship]().
			Entries(new(lo.ToSlicePtr(edges))).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Task",
			Migrations: []gorp.Migration{v3.Migration, v3.RangeMigration},
		})).To(Succeed())
		var out []v3.Task
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v3.Key, *v3.Task](), &out).Exec(ctx, db),
		).
			To(Succeed())
		tasks = make(map[v3.Key]v3.Task, len(out))
		for _, t := range out {
			tasks[t.Key] = t
		}
		retained = nil
		Expect(
			gorp.BindValues(gorp.NewRetrieve[string, *ontology.Relationship](), &retained).
				Exec(ctx, db),
		).To(Succeed())
	})

	It("Should keep every task", func() {
		Expect(tasks).To(HaveLen(6))
		Expect(tasks[inRange].Name).To(Equal("In Range"))
	})

	It("Should set the range of a task in a range stored in the v2 shape", func() {
		Expect(tasks[inRange].Range).To(HaveValue(Equal(rng)))
	})

	It("Should set the range of a task in a range stored in the current shape", func() {
		Expect(tasks[inCur].Range).To(HaveValue(Equal(current)))
	})

	DescribeTable("Should leave no range on a task",
		func(key func() uuid.UUID) { Expect(tasks[key()].Range).To(BeNil()) },
		Entry("in a deleted range", func() uuid.UUID { return inGone }),
		Entry("live in a stored range", func() uuid.UUID { return liveIn }),
		Entry("under an Arc", func() uuid.UUID { return inArc }),
		Entry("on a rack", func() uuid.UUID { return onRack }),
	)

	It("Should delete every edge from a range or an Arc to a task", func() {
		Expect(retained).To(ConsistOf(toRack))
	})
})

var _ = Describe("RangeMigration with a corrupt range key", func() {
	It("Should fail on a range key that does not parse", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		t := v2.Task{Key: uuid.New(), Name: "Snapshot", Snapshot: true}
		Expect(gorp.NewCreate[v2.Key, *v2.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		edge := ontology.Relationship{
			From: resource.ID{Type: resource.TypeRange, Key: "not-a-range"},
			Type: ontology.RelationshipTypeParentOf,
			To:   resource.ID{Type: resource.TypeTask, Key: t.Key.String()},
		}
		Expect(gorp.NewCreate[string, *ontology.Relationship]().
			Entry(&edge).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Task",
			Migrations: []gorp.Migration{v3.Migration, v3.RangeMigration},
		})).To(MatchError(ContainSubstring(
			"migration v61_task_range failed: range of task " + t.Key.String(),
		)))
	})
})
