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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should lift a v0 chassis into no group", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Chassis]{DB: db}))
		old := v0.Chassis{
			Key:          uuid.New(),
			Rack:         1,
			Name:         "cDAQ-9189",
			Serial:       "01A",
			ResourceName: "{GUID}",
			Model:        "cDAQ-9189",
		}
		Expect(gorp.NewCreate[v0.Key, *v0.Chassis]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "ni_chassis",
			Migrations: []gorp.Migration{v1.Migration},
		})).To(Succeed())
		var got v1.Chassis
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Chassis]().
			Where(gorp.MatchKeys[v1.Key, *v1.Chassis](old.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v1.Chassis{
			Key:          old.Key,
			Rack:         old.Rack,
			Name:         old.Name,
			Serial:       old.Serial,
			ResourceName: old.ResourceName,
			Model:        old.Model,
		}))
	})
})
