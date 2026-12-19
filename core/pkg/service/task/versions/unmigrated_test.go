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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/task/versions"
	v2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Unmigrated", func() {
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
	})

	markApplied := func(ctx SpecContext, keys ...string) {
		GinkgoHelper()
		ms := make([]gorp.Migration, len(keys))
		for i, k := range keys {
			ms[i] = migrate.New(
				k,
				func(context.Context, gorp.Tx, alamos.Instrumentation) error {
					return nil
				},
			)
		}
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  types.Name[v2.Task](),
			Migrations: ms,
		})).To(Succeed())
	}

	config := msgpack.EncodedJSON{"device": "plc"}

	It("Should return the v2 rows before the range migration", func(ctx SpecContext) {
		t := v2.Task{
			Key:      uuid.New(),
			Name:     "Tank",
			Type:     "modbus_read",
			Config:   config,
			Snapshot: true,
		}
		Expect(gorp.NewCreate[v2.Key, *v2.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		Expect(versions.Unmigrated(ctx, db)).To(ConsistOf(t))
	})

	It("Should return the v3 rows and snapshot flags after the range migration",
		func(ctx SpecContext) {
			markApplied(ctx, v3.Migration.Key())
			t := v3.Task{
				Key:      uuid.New(),
				Name:     "Tank",
				Type:     "modbus_read",
				Config:   config,
				Snapshot: true,
			}
			Expect(gorp.NewCreate[v3.Key, *v3.Task]().Entry(&t).Exec(ctx, db)).
				To(Succeed())
			Expect(versions.Unmigrated(ctx, db)).To(ConsistOf(v2.Task{
				Key:      t.Key,
				Name:     "Tank",
				Type:     "modbus_read",
				Config:   config,
				Snapshot: true,
			}))
		},
	)

	It("Should return no rows once the snapshots are deleted", func(ctx SpecContext) {
		markApplied(ctx, v3.Migration.Key(), v4.SnapshotMigrationKey)
		t := v3.Task{Key: uuid.New(), Name: "Tank", Type: "modbus_read"}
		Expect(gorp.NewCreate[v3.Key, *v3.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		Expect(versions.Unmigrated(ctx, db)).To(BeEmpty())
	})
})
