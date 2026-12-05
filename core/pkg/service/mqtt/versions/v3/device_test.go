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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Device keys", func() {
	It("Should point a read config at the broker of its legacy device", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{Device: "plant"}))
		Expect(cfg.Device).To(HaveValue(Equal(device.TypedKey("plant"))))
	})

	It("Should point a write config at the broker of its legacy device", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateWriteConfig(ctx, v2.WriteConfig{Device: "plant"}))
		Expect(cfg.Device).To(HaveValue(Equal(device.TypedKey("plant"))))
	})

	It("Should point an edge config at the broker of its legacy device", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateEdgeConfig(ctx, v2.EdgeConfig{Device: "plant"}))
		Expect(cfg.Device).To(HaveValue(Equal(device.TypedKey("plant"))))
	})

	It("Should give a config with no legacy device no broker", func(ctx SpecContext) {
		Expect(
			MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{})).Device,
		).To(BeNil())
		Expect(MustSucceed(v3.MigrateWriteConfig(ctx, v2.WriteConfig{})).Device).
			To(BeNil())
		Expect(
			MustSucceed(v3.MigrateEdgeConfig(ctx, v2.EdgeConfig{})).Device,
		).To(BeNil())
	})

	It("Should lift each stored edge config", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, v2.EdgeConfig]{DB: db}),
		)
		old := v2.EdgeConfig{
			StartConfig: task.StartConfig{
				KeyedConfig: task.KeyedConfig{Key: uuid.New()},
			},
			Device: "plant",
			Group:  "g",
		}
		Expect(gorp.NewCreate[uuid.UUID, v2.EdgeConfig]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, v3.EdgeConfig]{
			DB: db, Migrations: []gorp.Migration{v3.EdgeMigration},
		}))
		var got v3.EdgeConfig
		Expect(gorp.NewRetrieve[uuid.UUID, v3.EdgeConfig]().
			Where(gorp.MatchKeys[uuid.UUID, v3.EdgeConfig](old.Key)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Device).To(HaveValue(Equal(device.TypedKey("plant"))))
		Expect(got.Group).To(Equal("g"))
	})
})
