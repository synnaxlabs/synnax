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
	rack "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v5"
	"github.com/synnaxlabs/x/encoding/msgpack"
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
