// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"context"
	"encoding/hex"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var rootID = resource.ID{Type: resource.TypeBuiltin, Key: "root"}

func parentOf(from, to resource.ID) ontology.Relationship {
	return ontology.Relationship{
		From: from,
		Type: ontology.RelationshipTypeParentOf,
		To:   to,
	}
}

var _ = Describe("Migration", func() {
	var (
		db   *gorp.DB
		gSvc *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		gSvc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: channeltestutil.NameRules(),
			DB:        db,
		}))
	})
	// createLegacyGroup creates a group and the parent edge a pre-v0.54 Core wrote for
	// it.
	createLegacyGroup := func(
		ctx context.Context,
		tx gorp.Tx,
		name string,
		parent resource.ID,
	) group.Group {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeBuiltin}
		Expect(gSvc.NewWriter(tx).Create(ctx, &g)).To(Succeed())
		Expect(gorp.WrapWriter[string, *ontology.Relationship](tx).Set(
			ctx, new(parentOf(parent, g.ResourceID())),
		)).To(Succeed())
		return g
	}
	runMigration := func(ctx context.Context) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "Range",
			Migrations: v0.NewMigrations(v0.MigrationConfig{
				Group: gSvc,
			}),
		})).To(Succeed())
	}
	It(
		"should migrate subgroups to parent ranges and delete groups",
		func(ctx SpecContext) {
			// Open a bare Range table with only the codec transition migration. This
			// simulates the state of the DB before the range_groups migration was
			// added.
			bareTable := MustSucceed(gorp.OpenTable(
				ctx, gorp.TableConfig[v0.Key, *v0.Range]{DB: db},
			))

			tx := db.OpenTx()

			// Create the "Ranges" group and a subgroup.
			tlg := createLegacyGroup(ctx, tx, "Ranges", rootID)
			subGroup := createLegacyGroup(ctx, tx, "Subgroup", tlg.ResourceID())

			// Create two ranges and their resources under the subgroup.
			r1 := v0.Range{
				Key:  uuid.New(),
				Name: "Range1",
				TimeRange: telem.TimeRange{
					Start: telem.TimeStamp(10 * telem.Second),
					End:   telem.TimeStamp(20 * telem.Second),
				},
			}
			r2 := v0.Range{
				Key:  uuid.New(),
				Name: "Range2",
				TimeRange: telem.TimeRange{
					Start: telem.TimeStamp(15 * telem.Second),
					End:   telem.TimeStamp(25 * telem.Second),
				},
			}
			Expect(bareTable.NewCreate().Entry(&r1).Exec(ctx, tx)).To(Succeed())
			Expect(bareTable.NewCreate().Entry(&r2).Exec(ctx, tx)).To(Succeed())

			Expect(ontology.DefineResources(
				ctx, tx, r1.ResourceID(), r2.ResourceID(),
			)).To(Succeed())
			Expect(gorp.WrapWriter[string, *ontology.Relationship](tx).Set(
				ctx,
				new(parentOf(subGroup.ResourceID(), r1.ResourceID())),
				new(parentOf(subGroup.ResourceID(), r2.ResourceID())),
			)).To(Succeed())

			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(tx.Close()).To(Succeed())
			Expect(bareTable.Close()).To(Succeed())

			runMigration(ctx)

			// The "Ranges" group and "Subgroup" should be deleted.
			var g group.Group
			Expect(
				gSvc.NewRetrieve().
					Where(group.MatchNames("Ranges")).
					Entry(&g).
					Exec(ctx, db),
			).
				To(MatchError(query.ErrNotFound))
			Expect(
				gSvc.NewRetrieve().
					Where(group.MatchNames("Subgroup")).
					Entry(&g).
					Exec(ctx, db),
			).
				To(MatchError(query.ErrNotFound))

			// There should be a new parent range named "Subgroup" whose time range
			// is the union of r1 and r2.
			var parentRange v0.Range
			Expect(gorp.BindValue(gorp.NewRetrieve[v0.Key, *v0.Range]().
				Where(gorp.Match(
					func(_ gorp.Context, r *v0.Range) (bool, error) {
						return r.Name == "Subgroup", nil
					},
				)), &parentRange).Exec(ctx, db)).To(Succeed())
			Expect(parentRange.TimeRange).To(Equal(telem.TimeRange{
				Start: telem.TimeStamp(10 * telem.Second),
				End:   telem.TimeStamp(25 * telem.Second),
			}))

			// The parent range should have r1 and r2 as children.
			Expect(ontology.RetrieveRelationships(
				ctx,
				db,
				func(r ontology.Relationship) bool {
					return r.From == parentRange.ResourceID()
				},
			)).To(ConsistOf(
				parentOf(parentRange.ResourceID(), r1.ResourceID()),
				parentOf(parentRange.ResourceID(), r2.ResourceID()),
			))
		},
	)
	It(
		"Should swap the ends of a range that starts after it ends",
		func(ctx SpecContext) {
			bareTable := MustSucceed(gorp.OpenTable(
				ctx, gorp.TableConfig[v0.Key, *v0.Range]{DB: db},
			))
			r := v0.Range{
				Key:       uuid.New(),
				Name:      "Inverted",
				TimeRange: telem.TimeRange{Start: 20, End: 10},
			}
			Expect(bareTable.NewCreate().Entry(&r).Exec(ctx, db)).To(Succeed())
			Expect(bareTable.Close()).To(Succeed())
			runMigration(ctx)
			var res v0.Range
			Expect(gorp.BindValue(gorp.NewRetrieve[v0.Key, *v0.Range]().
				Where(gorp.MatchKeys[v0.Key, *v0.Range](r.Key)),
				&res).Exec(ctx, db)).To(Succeed())
			Expect(res.TimeRange).To(Equal(telem.TimeRange{Start: 10, End: 20}))
		},
	)
	It(
		"Should keep a Ranges group on a store a v0.53 Core already migrated",
		func(ctx SpecContext) {
			Expect(db.Set(
				ctx, []byte("sy_ranger_migration_performed"), []byte{1},
			)).To(Succeed())
			tx := db.OpenTx()
			tlg := createLegacyGroup(ctx, tx, "Ranges", rootID)
			createLegacyGroup(ctx, tx, "Subgroup", tlg.ResourceID())
			Expect(tx.Commit(ctx)).To(Succeed())
			Expect(tx.Close()).To(Succeed())
			runMigration(ctx)
			var groups []group.Group
			Expect(gSvc.NewRetrieve().
				Where(group.MatchNames("Ranges", "Subgroup")).
				Entries(&groups).
				Exec(ctx, db)).To(Succeed())
			Expect(groups).To(HaveLen(2))
		},
	)
})

var _ = Describe("NormalizeKeys", func() {
	It(
		"Should lift a Range row stored under the pre-v0.54 key format",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := DeferClose(gorp.Wrap(kvDB, gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			e := v0.Range{Key: uuid.New(), Name: "burst"}
			legacy := gorptestutil.SetPreV54Row(
				ctx,
				kvDB,
				"Range",
				e.GorpKey(),
				e,
			)
			table := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Range]{
				DB:         db,
				Migrations: []gorp.Migration{v0.NormalizeKeys},
			}))
			var res v0.Range
			Expect(gorp.BindValue(table.NewRetrieve().
				Where(gorp.MatchKeys[v0.Key, *v0.Range](e.GorpKey())),
				&res).Exec(ctx, db)).To(Succeed())
			Expect(res).To(Equal(e))
			Expect(db.Get(legacy)).Error().To(MatchError(query.ErrNotFound))
		},
	)

	It("Should decode a v0.51 range whose color is not hex as having no color", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		// Ranges a v0.51.3 Python client created with the colors "red" and "#f00".
		rows := map[string]string{
			"a552616e6765c4107906433e134f4567b139a9fcfc171f3e": "84a46e616d65a772616e" +
				"67655f31a5636f6c6f72a3726564aa74696d655f72616e676582a57374617274d3" +
				"18da7a41f8adb900a3656e64d318da7a4234488300a36b6579c4107906433e134f" +
				"4567b139a9fcfc171f3e",
			"a552616e6765c410edba8bbad2cf4e3bb0157606dc9deebb": "84a46e616d65a772616e" +
				"67655f30a5636f6c6f72a423663030aa74696d655f72616e676582a57374617274" +
				"d318da7a41f8adb900a3656e64d318da7a4234488300a36b6579c410edba8bbad2" +
				"cf4e3bb0157606dc9deebb",
		}
		for k, v := range rows {
			Expect(db.Set(
				ctx, MustSucceed(hex.DecodeString(k)), MustSucceed(hex.DecodeString(v)),
			)).To(Succeed())
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Range",
			Migrations: []gorp.Migration{v0.NormalizeKeys},
		})).To(Succeed())
		var ranges []v0.Range
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v0.Key, *v0.Range](), &ranges).
				Exec(ctx, db),
		).
			To(Succeed())
		Expect(ranges).To(ConsistOf(
			HaveField("Name", "range_0"),
			HaveField("Name", "range_1"),
		))
		Expect(ranges).To(HaveEach(HaveField("Color", BeZero())))
	})
})
