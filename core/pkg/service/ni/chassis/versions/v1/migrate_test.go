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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/telem"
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

var _ = Describe("NewNameMigration", func() {
	It("Should give the corrected name to the status of the NI chassis", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		named := v1.Chassis{Key: uuid.New(), Rack: 1, Name: "cDAQ-9189 "}
		blank := v1.Chassis{Key: uuid.New(), Rack: 1, Name: "  "}
		owner := resource.ID{Type: resource.TypeNIChassis, Key: named.Key.String()}
		Expect(gorp.NewCreate[v1.Key, *v1.Chassis]().
			Entries(new([]*v1.Chassis{&named, &blank})).
			Exec(ctx, db)).To(Succeed())
		// The owner table is not open, so the status skips reference checks.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
				Key:     "stored",
				Owner:   &owner,
				Name:    named.Name,
				Variant: status.VariantSuccess,
				Message: "Connected",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "ni_chassis",
			Migrations: []gorp.Migration{v1.NewNameMigration(statuses)},
		})).To(Succeed())
		var got []v1.Chassis
		Expect(gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Chassis](), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(lo.Map(got, func(e v1.Chassis, _ int) string { return e.Name })).
			To(ConsistOf("cDAQ-9189", "NI chassis "+blank.Key.String()[:8]))
		var s status.Status[any]
		Expect(statuses.NewRetrieve[any]().
			Where(status.MatchOwners[any](owner)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		Expect(s.Name).To(Equal("cDAQ-9189"))
		Expect(s.Message).To(Equal("Connected"))
	})
})

var _ = Describe("Stored layout", func() {
	It("Should decode the fields in their stored order", func() {
		c := v1.Chassis{
			Key:          uuid.New(),
			Handle:       "cdaq_9189",
			Rack:         0x0001_0002,
			Name:         "cDAQ-9189",
			Serial:       "01A",
			ResourceName: "{GUID}",
			Alias:        "cDAQ1",
			Model:        "NI cDAQ-9189",
			Group:        new(uuid.New()),
			Project:      new(uuid.New()),
		}
		w := orc.NewWriter(0)
		w.Write(c.Key[:])
		w.String(c.Handle)
		w.Uint32(uint32(c.Rack))
		w.String(c.Name)
		w.String(c.Serial)
		w.String(c.ResourceName)
		w.String(c.Alias)
		w.String(c.Model)
		w.Bool(true)
		w.Write(c.Group[:])
		w.Bool(true)
		w.Write(c.Project[:])
		r := orc.NewReader(nil)
		r.ResetBytes(w.Bytes())
		var decoded v1.Chassis
		Expect(decoded.DecodeOrc(r)).To(Succeed())
		Expect(decoded).To(Equal(c))
	})
})
