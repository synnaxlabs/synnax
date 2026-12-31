// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"encoding/json"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const legacyKey = "5d0e7b3c-91a4-4f62-8c1d-2e6f9a0b4c38"

func readConfig(device string) v3.ReadConfig {
	var cfg v3.ReadConfig
	cfg.Key = uuid.New()
	cfg.Device = device
	cfg.SampleRate = 25
	cfg.Channels = []v3.ReadChannel{{Variant: v3.CoilReadChannel{
		BaseReadChannel: v3.BaseReadChannel{Key: "a", Address: 4, Channel: 9},
	}}}
	return cfg
}

func writeConfig(device string) v3.WriteConfig {
	var cfg v3.WriteConfig
	cfg.Key = uuid.New()
	cfg.Device = device
	cfg.AutoStart = true
	cfg.DataSavingDisabled = true
	cfg.Channels = []v3.WriteChannel{{Variant: v3.CoilWriteChannel{
		BaseWriteChannel: v3.BaseWriteChannel{Key: "a", Address: 2, Channel: 7},
	}}}
	return cfg
}

var _ = Describe("Server keys", func() {
	typed := legacy.TypedKey(legacyKey)

	It("Should key a read task by its legacy device and keep its fields", func(
		ctx SpecContext,
	) {
		old := readConfig(legacyKey)
		cfg := MustSucceed(v4.MigrateReadConfig(ctx, old))
		Expect(cfg.Device).To(HaveValue(Equal(typed)))
		Expect(cfg.Key).To(Equal(old.Key))
		Expect(cfg.SampleRate).To(Equal(old.SampleRate))
		Expect(cfg.Channels).To(Equal([]v4.ReadChannel{{
			Variant: v4.CoilReadChannel{
				BaseReadChannel: v4.BaseReadChannel{Key: "a", Address: 4, Channel: 9},
			},
		}}))
	})

	It("Should key a write task by its legacy device and keep its fields", func(
		ctx SpecContext,
	) {
		old := writeConfig(legacyKey)
		cfg := MustSucceed(v4.MigrateWriteConfig(ctx, old))
		Expect(cfg.Device).To(HaveValue(Equal(typed)))
		Expect(cfg.Key).To(Equal(old.Key))
		Expect(cfg.AutoStart).To(BeTrue())
		Expect(cfg.Channels).To(Equal(old.Channels))
	})

	It("Should drop the data saving setting of a write task", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateWriteConfig(ctx, writeConfig(legacyKey)))
		Expect(string(MustSucceed(json.Marshal(cfg)))).
			ToNot(ContainSubstring("data_saving_disabled"))
	})

	It("Should leave a blank legacy device key absent", func(ctx SpecContext) {
		read := MustSucceed(v4.MigrateReadConfig(ctx, readConfig("")))
		Expect(read.Device).To(BeNil())
		write := MustSucceed(v4.MigrateWriteConfig(ctx, writeConfig("")))
		Expect(write.Device).To(BeNil())
	})

	It("Should key stored configs by their legacy device", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		read, write := readConfig(legacyKey), writeConfig(legacyKey)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().
				Entry(&read).
				Exec(ctx, tx); err != nil {
				return err
			}
			return gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().
				Entry(&write).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "modbus_read_config",
			Migrations: []gorp.Migration{v4.ReadMigration},
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "modbus_write_config",
			Migrations: []gorp.Migration{v4.WriteMigration},
		})).To(Succeed())
		var gotRead v4.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v4.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v4.ReadConfig](read.Key)),
			&gotRead).Exec(ctx, db)).To(Succeed())
		Expect(gotRead.Device).To(HaveValue(Equal(typed)))
		var gotWrite v4.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v4.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v4.WriteConfig](write.Key)),
			&gotWrite).Exec(ctx, db)).To(Succeed())
		Expect(gotWrite.Device).To(HaveValue(Equal(typed)))
	})
})
