// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	rack "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v5"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	var db *gorp.DB
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v4.Key, *v4.Task]{
			DB:   db,
			Name: string(resource.TypeTask),
		}))
	})

	migrate := func(ctx SpecContext, old v4.Task) v5.Task {
		GinkgoHelper()
		Expect(gorp.NewCreate[v4.Key, *v4.Task]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  string(resource.TypeTask),
			Migrations: []gorp.Migration{v5.Migration},
		})).To(Succeed())
		var got v5.Task
		Expect(gorp.BindValue(gorp.NewRetrieve[v5.Key, *v5.Task]().
			Where(gorp.MatchKeys[v5.Key, *v5.Task](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		return got
	}

	It("Should keep the rack of a task on a rack", func(ctx SpecContext) {
		old := v4.Task{
			Key:        uuid.New(),
			Rack:       65538,
			Name:       "Pump",
			Type:       "rack_status",
			Config:     msgpack.EncodedJSON{"auto_start": true},
			ConfigHash: "hash",
			Internal:   true,
		}
		Expect(migrate(ctx, old)).To(Equal(v5.Task{
			Key:        old.Key,
			Rack:       new(rack.Key(65538)),
			Name:       "Pump",
			Type:       "rack_status",
			Config:     msgpack.EncodedJSON{"auto_start": true},
			ConfigHash: "hash",
			Internal:   true,
		}))
	})

	It("Should store a draft with rack 0 with no rack", func(ctx SpecContext) {
		old := v4.Task{Key: uuid.New(), Name: "Draft", Type: "modbus_read"}
		got := migrate(ctx, old)
		Expect(got.Rack).To(BeNil())
		Expect(got.Name).To(Equal("Draft"))
	})
})

var _ = Describe("NewNameMigration", func() {
	var (
		db       *gorp.DB
		statuses *status.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	})
	owner := func(key v5.Key) resource.ID {
		return resource.ID{Type: resource.TypeTask, Key: key.String()}
	}
	// run stores t, runs the migration, and returns the stored task.
	run := func(ctx SpecContext, t v5.Task) v5.Task {
		GinkgoHelper()
		Expect(gorp.NewCreate[v5.Key, *v5.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  string(resource.TypeTask),
			Migrations: []gorp.Migration{v5.NewNameMigration(statuses)},
		})).To(Succeed())
		var got v5.Task
		Expect(gorp.BindValue(gorp.NewRetrieve[v5.Key, *v5.Task]().
			Where(gorp.MatchKeys[v5.Key, *v5.Task](t.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		return got
	}

	It("Should give the corrected name to the status of the task", func(
		ctx SpecContext,
	) {
		t := v5.Task{Key: uuid.New(), Name: " Weather ", Type: "http_read"}
		// The owner table is not open, so the status skips reference checks.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
				Key:     "stored",
				Owner:   new(owner(t.Key)),
				Name:    t.Name,
				Variant: status.VariantDisabled,
				Message: "Task not deployed",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		Expect(run(ctx, t).Name).To(Equal("Weather"))
		var got status.Status[any]
		Expect(statuses.NewRetrieve[any]().
			Where(status.MatchOwners[any](owner(t.Key))).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Name).To(Equal("Weather"))
		Expect(got.Message).To(Equal("Task not deployed"))
	})

	It("Should correct the name of a task with no status", func(ctx SpecContext) {
		t := v5.Task{Key: uuid.New(), Name: "Weather ", Type: "http_read"}
		Expect(run(ctx, t).Name).To(Equal("Weather"))
	})
})
