// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	log "github.com/synnaxlabs/synnax/pkg/service/log/versions/v3"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func parentOf(from, to resource.ID) ontology.Relationship {
	return ontology.Relationship{
		From: from,
		Type: ontology.RelationshipTypeParentOf,
		To:   to,
	}
}

func createEdges(ctx context.Context, db *gorp.DB, edges ...ontology.Relationship) {
	GinkgoHelper()
	Expect(gorp.NewCreate[string, *ontology.Relationship]().
		Entries(new(lo.ToSlicePtr(edges))).
		Exec(ctx, db)).To(Succeed())
}

func edges(ctx context.Context, db *gorp.DB) []ontology.Relationship {
	GinkgoHelper()
	var out []ontology.Relationship
	Expect(gorp.BindValues(gorp.NewRetrieve[string, *ontology.Relationship](), &out).
		Exec(ctx, db)).To(Succeed())
	return out
}

func groupID(k uuid.UUID) resource.ID {
	return resource.ID{Type: resource.TypeGroup, Key: k.String()}
}

var _ = Describe("MembersMigration", func() {
	var (
		db       *gorp.DB
		root     = v2.Group{Key: uuid.New(), Name: "Logs", Scope: resource.TypeBuiltin}
		top      = v2.Group{Key: uuid.New(), Name: "Top", Scope: resource.TypeProject}
		project  = resource.ID{Type: resource.TypeProject, Key: uuid.New().String()}
		projTop  = v2.Group{Key: uuid.New(), Name: "P", Scope: resource.TypeProject}
		projLeaf = v2.Group{Key: uuid.New(), Name: "Leaf", Scope: resource.TypeProject}
		chans    = v2.Group{Key: uuid.New(), Name: "Chans", Scope: resource.TypeChannel}
		logs     = []log.Log{
			{Key: uuid.New(), Name: "In root"},
			{Key: uuid.New(), Name: "In top"},
			{Key: uuid.New(), Name: "In project"},
			{Key: uuid.New(), Name: "Owned"},
			{Key: uuid.New(), Name: "In channel group"},
		}
		logID = func(i int) resource.ID {
			return resource.ID{Type: resource.TypeLog, Key: logs[i].Key.String()}
		}
		migrate = func(ctx context.Context, projectOwned bool) []log.Log {
			GinkgoHelper()
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "log",
				Migrations: []gorp.Migration{
					v2.NewMembersMigration(v2.MembersConfig[log.Key, *log.Log]{
						Name:         "members",
						Type:         resource.TypeLog,
						SetGroup:     func(l *log.Log, g v2.Key) { l.Group = &g },
						ProjectOwned: projectOwned,
					}),
				},
			})).To(Succeed())
			out := make([]log.Log, len(logs))
			for i, l := range logs {
				Expect(gorp.BindValue(gorp.NewRetrieve[log.Key, *log.Log]().
					Where(gorp.MatchKeys[log.Key, *log.Log](l.Key)), &out[i]).
					Exec(ctx, db)).To(Succeed())
			}
			return out
		}
	)

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projTop.Parent = &project
		projLeaf.Parent = new(groupID(projTop.Key))
		groups := []v2.Group{root, top, projTop, projLeaf, chans}
		Expect(
			gorp.NewCreate[v2.Key, *v2.Group]().Entries(new(lo.ToSlicePtr(groups))).
				Exec(ctx, db),
		).
			To(Succeed())
		created := append([]log.Log(nil), logs...)
		Expect(
			gorp.NewCreate[log.Key, *log.Log]().Entries(new(lo.ToSlicePtr(created))).
				Exec(ctx, db),
		).
			To(Succeed())
		createEdges(ctx, db,
			parentOf(groupID(root.Key), logID(0)),
			parentOf(groupID(top.Key), logID(1)),
			parentOf(groupID(projLeaf.Key), logID(2)),
			parentOf(project, logID(3)),
			parentOf(groupID(chans.Key), logID(4)),
		)
	})

	It("Should set the group of a member under a scoped group", func(ctx SpecContext) {
		out := migrate(ctx, false)
		Expect(out[1].Group).To(Equal(&top.Key))
		Expect(out[2].Group).To(Equal(&projLeaf.Key))
	})

	It(
		"Should leave a member under a built-in root with no group",
		func(ctx SpecContext) {
			out := migrate(ctx, false)
			Expect(out[0].Group).To(BeNil())
			Expect(out[3].Group).To(BeNil())
		},
	)

	It(
		"Should leave a member under a group of another scope with no group",
		func(ctx SpecContext) {
			Expect(migrate(ctx, false)[4].Group).To(BeNil())
		},
	)

	It(
		"Should move a rack from a group under a rack to its other group",
		func(ctx SpecContext) {
			rack := resource.ID{Type: resource.TypeRack, Key: "65537"}
			bench := v2.Group{
				Key:    uuid.New(),
				Name:   "Bench",
				Scope:  resource.TypeDevice,
				Parent: &rack,
			}
			loose := v2.Group{
				Key:   uuid.New(),
				Name:  "Loose",
				Scope: resource.TypeDevice,
			}
			Expect(gorp.NewCreate[v2.Key, *v2.Group]().
				Entries(&[]*v2.Group{&bench, &loose}).
				Exec(ctx, db)).To(Succeed())
			member := resource.ID{Type: resource.TypeRack, Key: logs[0].Key.String()}
			createEdges(ctx, db,
				parentOf(groupID(bench.Key), member),
				parentOf(groupID(loose.Key), member),
			)
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "rack",
				Migrations: []gorp.Migration{
					v2.NewMembersMigration(v2.MembersConfig[log.Key, *log.Log]{
						Name:     "members",
						Type:     resource.TypeRack,
						SetGroup: func(l *log.Log, g v2.Key) { l.Group = &g },
					}),
				},
			})).To(Succeed())
			var l log.Log
			Expect(gorp.BindValue(gorp.NewRetrieve[log.Key, *log.Log]().
				Where(gorp.MatchKeys[log.Key, *log.Log](logs[0].Key)), &l).
				Exec(ctx, db)).To(Succeed())
			Expect(l.Group).To(HaveValue(Equal(loose.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(v1.RetrieveRemovals(ctx, tx)).To(ConsistOf(v1.Removal{
					Group:     bench.Key,
					GroupName: "Bench",
					Member:    member,
					Reason:    v1.RemovedPinned,
				}))
				return nil
			})).To(Succeed())
		},
	)

	It("Should delete every edge from a group to a member", func(ctx SpecContext) {
		migrate(ctx, false)
		Expect(edges(ctx, db)).To(ConsistOf(parentOf(project, logID(3))))
	})

	It(
		"Should add an edge from the project that owns a grouped member",
		func(ctx SpecContext) {
			migrate(ctx, true)
			Expect(edges(ctx, db)).To(ConsistOf(
				parentOf(project, logID(3)),
				parentOf(project, logID(2)),
			))
		},
	)
})
