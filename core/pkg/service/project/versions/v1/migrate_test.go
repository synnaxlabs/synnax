// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	v0 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// runMigrations runs the full project migration chain against db.
func runMigrations(ctx context.Context, db *gorp.DB) {
	GinkgoHelper()
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  "Project",
		Migrations: append([]gorp.Migration{v0.Migration}, v1.Migrations...),
	})).To(Succeed())
}

var _ = Describe("Workspace to project migration", func() {
	openProjectTable := func(ctx context.Context, db *gorp.DB) *gorp.Table[v1.Key, *v1.Project] {
		GinkgoHelper()
		return MustOpen(gorp.OpenTable(
			ctx, gorp.TableConfig[v1.Key, *v1.Project]{DB: db},
		))
	}
	rel := func(from, to resource.ID) ontology.Relationship {
		return ontology.Relationship{
			From: from,
			Type: ontology.RelationshipTypeParentOf,
			To:   to,
		}
	}
	hasRel := func(ctx context.Context, db *gorp.DB, r ontology.Relationship) error {
		GinkgoHelper()
		return gorp.BindValue(MustOpen(gorp.OpenTable(
			ctx, gorp.TableConfig[string, *ontology.Relationship]{DB: db},
		)).NewRetrieve().Where(gorp.MatchKeys[string, *ontology.Relationship](r.GorpKey())), &ontology.Relationship{}).Exec(ctx, db)
	}

	It(
		"Should lift workspaces, repoint the ontology, and rename the group",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)

			// Seed two legacy workspace records under the "Workspace" Gorp prefix.
			wsA, wsB := uuid.New(), uuid.New()
			wsTable := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[v0.Key, *v0.Workspace]{DB: db},
			))
			seedA := v0.Workspace{
				Key:    wsA,
				Name:   "Ops",
				Layout: msgpack.EncodedJSON{"mosaic": "tree"},
			}
			Expect(wsTable.NewCreate().Entry(&seedA).Exec(ctx, db)).To(Succeed())
			seedB := v0.Workspace{Key: wsB, Name: "Analysis"}
			Expect(wsTable.NewCreate().Entry(&seedB).Exec(ctx, db)).To(Succeed())

			// Seed the root "Workspaces" group and the ontology nodes.
			groupKey := uuid.New()
			groupTable := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[group.Key, *group.Group]{DB: db},
			))
			Expect(
				groupTable.NewCreate().
					Entry(&group.Group{Key: groupKey, Name: "Workspaces"}).
					Exec(ctx, db),
			).To(Succeed())
			groupID := group.ResourceID(groupKey)
			wsAID := resource.ID{
				Type: resource.Type("workspace"),
				Key:  wsA.String(),
			}
			wsBID := resource.ID{
				Type: resource.Type("workspace"),
				Key:  wsB.String(),
			}
			lpID := resource.ID{
				Type: resource.TypeLineplot,
				Key:  uuid.New().String(),
			}
			resTable := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[string, *ontology.Resource]{DB: db},
			))
			for _, id := range []resource.ID{wsAID, wsBID, lpID} {
				Expect(
					resTable.NewCreate().
						Entry(&ontology.Resource{ID: id}).
						Exec(ctx, db),
				).To(Succeed())
			}

			// Seed relationships: group -> each workspace, workspace -> line plot, and
			// an unrelated group -> line plot that must be left untouched.
			relTable := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[string, *ontology.Relationship]{DB: db},
			))
			groupToWSA := rel(groupID, wsAID)
			groupToWSB := rel(groupID, wsBID)
			wsAToLP := rel(wsAID, lpID)
			groupToLP := rel(groupID, lpID)
			for _, r := range []ontology.Relationship{groupToWSA, groupToWSB, wsAToLP, groupToLP} {
				Expect(relTable.NewCreate().Entry(&r).Exec(ctx, db)).To(Succeed())
			}

			runMigrations(ctx, db)
			projectTable := openProjectTable(ctx, db)

			By("Lifting every workspace into a project with identical fields")
			var pA v1.Project
			Expect(
				gorp.BindValue(projectTable.NewRetrieve().
					Where(gorp.MatchKeys[v1.Key, *v1.Project](wsA)), &pA).
					Exec(ctx, db),
			).To(Succeed())
			Expect(pA).To(Equal(v1.Project{
				Key:    wsA,
				Name:   "Ops",
				Layout: msgpack.EncodedJSON{"mosaic": "tree"},
			}))
			Expect(
				projectTable.NewRetrieve().
					Where(gorp.MatchKeys[v1.Key, *v1.Project](wsB)).
					Exists(ctx, db),
			).To(BeTrue())

			By("Removing the legacy workspace records")
			Expect(
				gorp.BindValues(wsTable.NewRetrieve().
					Where(gorp.MatchKeys[v0.Key, *v0.Workspace](wsA, wsB)),
					&[]v0.Workspace{}).
					Exec(ctx, db),
			).To(MatchError(query.ErrNotFound))

			By("Re-keying the workspace resource nodes to project")
			projectAID := resource.ID{
				Type: resource.TypeProject,
				Key:  wsA.String(),
			}
			Expect(
				resTable.NewRetrieve().
					Where(gorp.MatchKeys[string, *ontology.Resource](projectAID.String())).
					Exists(ctx, db),
			).To(BeTrue())
			Expect(
				resTable.NewRetrieve().
					Where(gorp.MatchKeys[string, *ontology.Resource](wsAID.String())).
					Exists(ctx, db),
			).To(BeFalse())

			By("Repointing workspace relationships and leaving unrelated ones intact")
			projectBID := resource.ID{
				Type: resource.TypeProject,
				Key:  wsB.String(),
			}
			Expect(hasRel(ctx, db, rel(groupID, projectAID))).To(Succeed())
			Expect(hasRel(ctx, db, rel(groupID, projectBID))).To(Succeed())
			Expect(hasRel(ctx, db, rel(projectAID, lpID))).To(Succeed())
			Expect(hasRel(ctx, db, groupToWSA)).To(MatchError(query.ErrNotFound))
			Expect(hasRel(ctx, db, wsAToLP)).To(MatchError(query.ErrNotFound))
			Expect(hasRel(ctx, db, groupToLP)).To(Succeed())

			By("Renaming the Workspaces group to Projects")
			var g group.Group
			Expect(
				gorp.BindValue(groupTable.NewRetrieve().
					Where(gorp.MatchKeys[group.Key, *group.Group](groupKey)), &g).
					Exec(ctx, db),
			).To(Succeed())
			Expect(g.Name).To(Equal("Projects"))
		},
	)

	It(
		"Should be a no-op on a cluster that never created a workspace",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			runMigrations(ctx, db)
			Expect(openProjectTable(ctx, db).NewRetrieve().
				Where(gorp.MatchKeys[v1.Key, *v1.Project](uuid.New())).
				Exists(ctx, db)).To(BeFalse())
		},
	)
})

var _ = Describe("Remove author relationships migration", func() {
	parentOf := func(from, to resource.ID) ontology.Relationship {
		return ontology.Relationship{
			From: from,
			Type: ontology.RelationshipTypeParentOf,
			To:   to,
		}
	}
	hasRel := func(ctx context.Context, db *gorp.DB, r ontology.Relationship) error {
		GinkgoHelper()
		return gorp.BindValue(MustOpen(gorp.OpenTable(
			ctx, gorp.TableConfig[string, *ontology.Relationship]{DB: db},
		)).NewRetrieve().Where(gorp.MatchKeys[string, *ontology.Relationship](r.GorpKey())), &ontology.Relationship{}).Exec(ctx, db)
	}

	It(
		"Should delete user-to-project parent relationships and leave others intact",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			relTable := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[string, *ontology.Relationship]{DB: db},
			))
			projectID := resource.ID{
				Type: resource.TypeProject,
				Key:  uuid.New().String(),
			}
			userID := resource.ID{
				Type: resource.TypeUser,
				Key:  uuid.New().String(),
			}
			groupID := group.ResourceID(uuid.New())
			lpID := resource.ID{
				Type: resource.TypeLineplot,
				Key:  uuid.New().String(),
			}

			authorToProject := parentOf(userID, projectID)
			groupToProject := parentOf(groupID, projectID)
			projectToLP := parentOf(projectID, lpID)
			for _, r := range []ontology.Relationship{authorToProject, groupToProject, projectToLP} {
				Expect(relTable.NewCreate().Entry(&r).Exec(ctx, db)).To(Succeed())
			}

			runMigrations(ctx, db)

			By("Deleting the author user-to-project relationship")
			Expect(hasRel(ctx, db, authorToProject)).To(MatchError(query.ErrNotFound))

			By("Leaving the group parent and project children untouched")
			Expect(hasRel(ctx, db, groupToProject)).To(Succeed())
			Expect(hasRel(ctx, db, projectToLP)).To(Succeed())
		},
	)

	It("Should be a no-op when no author relationships exist", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		runMigrations(ctx, db)
	})
})

var _ = Describe("Project layout staging migration", func() {
	It(
		"Should stage each non-empty layout under its key and skip empty ones",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			table := MustOpen(gorp.OpenTable(
				ctx, gorp.TableConfig[v1.Key, *v1.Project]{DB: db},
			))
			withLayout := uuid.New()
			layout := msgpack.EncodedJSON{"active": "plot-1", "pinned": true}
			Expect(table.NewCreate().Entry(&v1.Project{
				Key: withLayout, Name: "Ops", Layout: layout,
			}).Exec(ctx, db)).To(Succeed())
			empty := uuid.New()
			Expect(table.NewCreate().Entry(&v1.Project{
				Key: empty, Name: "Empty",
			}).Exec(ctx, db)).To(Succeed())

			runMigrations(ctx, db)

			By("Writing the layout blob under the project's staging key")
			blob, closer := MustSucceed2(
				db.Get([]byte(v1.LegacyLayoutKVPrefix + withLayout.String())),
			)
			var got msgpack.EncodedJSON
			Expect(json.Unmarshal(blob, &got)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(got).To(Equal(layout))

			By("Leaving no staging entry for a project without a layout")
			Expect(db.Get([]byte(v1.LegacyLayoutKVPrefix + empty.String()))).Error().
				To(MatchError(query.ErrNotFound))
		},
	)
})
