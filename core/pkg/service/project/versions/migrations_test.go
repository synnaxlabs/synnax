// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"context"
	"encoding/json/v2"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project/versions"
	v0 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v1"
	v3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Pre-v0.54 workspace key normalization", func() {
	It(
		"Should lift a workspace stored under the legacy msgpack key prefix",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := DeferClose(gorp.Wrap(kvDB))
			StartRun(db.Run)
			wsKey := uuid.New()
			layout := msgpack.EncodedJSON{"mosaic": "tree"}
			legacyRow := gorptestutil.SetPreV54Row(
				ctx,
				kvDB,
				"Workspace",
				wsKey,
				v0.Workspace{
					Key:    wsKey,
					Name:   "Ops",
					Layout: layout,
				},
			)

			table := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[versions.Key, *versions.Project]{
					DB:         db,
					Migrations: versions.Migrations,
				},
			))

			By("Lifting the workspace into a project without its layout")
			var p versions.Project
			Expect(gorp.BindValue(table.NewRetrieve().
				Where(gorp.MatchKeys[versions.Key, *versions.Project](wsKey)), &p).
				Exec(ctx, db)).To(Succeed())
			Expect(p).To(Equal(versions.Project{Key: wsKey, Name: "Ops"}))

			By("Staging the layout blob for the panel composition migration")
			blob, closer := MustSucceed2(
				db.Get([]byte(v1.LegacyLayoutKVPrefix + wsKey.String())),
			)
			var got msgpack.EncodedJSON
			Expect(json.Unmarshal(blob, &got)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(got).To(Equal(layout))

			By("Deleting the legacy-prefix row")
			Expect(db.Get(legacyRow)).Error().To(MatchError(query.ErrNotFound))
		},
	)

	It(
		"Should be a no-op on a store with no legacy-prefix rows",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			table := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[versions.Key, *versions.Project]{
					DB:         db,
					Migrations: versions.Migrations,
				},
			))
			Expect(table.NewRetrieve().
				Where(gorp.MatchKeys[versions.Key, *versions.Project](uuid.New())).
				Exists(ctx, db)).To(BeFalse())
		},
	)
})

var _ = Describe("v0.62 projects", func() {
	It("Should drop the group of each project and keep its key and name",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			noop := func(context.Context, gorp.Tx, alamos.Instrumentation) error {
				return nil
			}
			last := slices.IndexFunc(versions.Migrations, func(m gorp.Migration) bool {
				return m.Key() == v3.NameMigration.Key()
			})
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "Project",
				Migrations: lo.Map(
					versions.Migrations[:last+1],
					func(m gorp.Migration, _ int) gorp.Migration {
						return migrate.New(m.Key(), noop)
					},
				),
			})).To(Succeed())
			folder := uuid.New()
			stored := []v3.Project{
				{Key: uuid.New(), Name: "In a folder", Group: &folder},
				{Key: uuid.New(), Name: "At the top"},
			}
			Expect(gorp.WrapWriter[v3.Key, *v3.Project](db).
				Set(ctx, lo.ToSlicePtr(stored)...)).To(Succeed())
			table := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[versions.Key, *versions.Project]{
					DB:         db,
					Migrations: versions.Migrations,
				},
			))
			var got []versions.Project
			Expect(gorp.BindValues(table.NewRetrieve(), &got).Exec(ctx, db)).
				To(Succeed())
			Expect(got).To(ConsistOf(
				versions.Project{Key: stored[0].Key, Name: "In a folder"},
				versions.Project{Key: stored[1].Key, Name: "At the top"},
			))
		},
	)
})
