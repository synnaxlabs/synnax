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
	"encoding/json"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v3"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const legacyKey = "a3c1f9d0-6b55-4c8e-9e43-0c3f6a1d2b77"

func writeConfig(device string) v2.WriteConfig {
	var cfg v2.WriteConfig
	cfg.Key = uuid.New()
	cfg.Device = device
	cfg.AutoStart = true
	cfg.DataSavingDisabled = true
	cfg.Channels = []v2.WriteChannel{{CmdChannel: 7}}
	return cfg
}

var _ = Describe("Server keys", func() {
	typed := legacy.TypedKey(legacyKey)

	It("Should key a read task by its legacy device", func(ctx SpecContext) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Device: legacyKey,
		}))
		Expect(cfg.Device).To(HaveValue(Equal(typed)))
	})

	It("Should key a write task by its legacy device and keep its fields", func(
		ctx SpecContext,
	) {
		old := writeConfig(legacyKey)
		cfg := MustSucceed(v3.MigrateWriteConfig(ctx, old))
		Expect(cfg.Device).To(HaveValue(Equal(typed)))
		Expect(cfg.Key).To(Equal(old.Key))
		Expect(cfg.AutoStart).To(BeTrue())
		Expect(cfg.Channels).To(Equal([]v3.WriteChannel{{CmdChannel: 7}}))
	})

	It("Should drop the data saving setting of a write task", func(ctx SpecContext) {
		cfg := MustSucceed(v3.MigrateWriteConfig(ctx, writeConfig(legacyKey)))
		Expect(string(MustSucceed(json.Marshal(cfg)))).
			ToNot(ContainSubstring("data_saving_disabled"))
	})

	It("Should leave a blank legacy device key absent", func(ctx SpecContext) {
		read := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{}))
		Expect(read.Device).To(BeNil())
		write := MustSucceed(v3.MigrateWriteConfig(ctx, writeConfig("")))
		Expect(write.Device).To(BeNil())
	})

	It("Should key stored configs by their legacy device", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		var read v2.ReadConfig
		read.Key = uuid.New()
		read.Device = legacyKey
		read.Sampling = v2.Sampling{Variant: v2.UnarySampling{}}
		write := writeConfig(legacyKey)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[uuid.UUID, *v2.ReadConfig]().
				Entry(&read).
				Exec(ctx, tx); err != nil {
				return err
			}
			return gorp.NewCreate[uuid.UUID, *v2.WriteConfig]().
				Entry(&write).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "opc_read_config",
			Migrations: []gorp.Migration{v3.ReadMigration},
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "opc_write_config",
			Migrations: []gorp.Migration{v3.WriteMigration},
		})).To(Succeed())
		var gotRead v3.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v3.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v3.ReadConfig](read.Key)),
			&gotRead).Exec(ctx, db)).To(Succeed())
		Expect(gotRead.Device).To(HaveValue(Equal(typed)))
		var gotWrite v3.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v3.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v3.WriteConfig](write.Key)),
			&gotWrite).Exec(ctx, db)).To(Succeed())
		Expect(gotWrite.Device).To(HaveValue(Equal(typed)))
	})
})

var _ = Describe("Time node", func() {
	read := func(
		node string,
		ch uint32,
		isIndex, disabled bool,
	) v2.ReadChannel {
		var c v2.ReadChannel
		c.Key = node
		c.NodeID = node
		c.NodeName = node + " name"
		c.Disabled = disabled
		c.Channel = channel.Key(ch)
		c.IsIndex = isIndex
		return c
	}
	nodes := func(cfg v3.ReadConfig) []string {
		out := make([]string, len(cfg.Channels))
		for i, c := range cfg.Channels {
			out[i] = c.NodeID
		}
		return out
	}

	It("Should make the first enabled index entry the time node", func(
		ctx SpecContext,
	) {
		in := read("ns=2;s=Clock", 1, true, false)
		in.Field = "Time"
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Channels: []v2.ReadChannel{read("ns=2;s=Temp", 2, false, false), in},
		}))
		Expect(cfg.Time).To(HaveValue(Equal(v3.TimeNode{
			NodeID:   "ns=2;s=Clock",
			NodeName: "ns=2;s=Clock name",
			Field:    "Time",
		})))
		Expect(nodes(cfg)).To(Equal([]string{"ns=2;s=Temp"}))
		Expect(cfg.Channels[0].Channel).To(Equal(channel.Key(2)))
	})

	It("Should keep a second enabled index entry with its channel", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Channels: []v2.ReadChannel{
				read("ns=2;s=A", 1, true, false),
				read("ns=2;s=B", 2, true, false),
			},
		}))
		Expect(cfg.Time).To(HaveValue(HaveField("NodeID", "ns=2;s=A")))
		Expect(nodes(cfg)).To(Equal([]string{"ns=2;s=B"}))
		Expect(cfg.Channels[0].Channel).To(Equal(channel.Key(2)))
	})

	It("Should keep a disabled index entry, disabled, with no channel", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Channels: []v2.ReadChannel{
				read("ns=2;s=Clock", 1, true, true),
				read("ns=2;s=Temp", 2, false, false),
			},
		}))
		Expect(cfg.Time).To(BeNil())
		Expect(nodes(cfg)).To(Equal([]string{"ns=2;s=Clock", "ns=2;s=Temp"}))
		Expect(cfg.Channels[0].Disabled).To(BeTrue())
		Expect(cfg.Channels[0].Channel).To(BeZero())
		Expect(cfg.Channels[1].Channel).To(Equal(channel.Key(2)))
	})

	DescribeTable("Should keep the index of a task that reads only its index", func(
		ctx SpecContext,
		channels []v2.ReadChannel,
	) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{Channels: channels}))
		Expect(cfg.Time).To(BeNil())
		Expect(nodes(cfg)).To(ContainElement("ns=2;s=Clock"))
		Expect(cfg.Channels[0].Channel).To(Equal(channel.Key(1)))
	},
		Entry("alone", []v2.ReadChannel{read("ns=2;s=Clock", 1, true, false)}),
		Entry("beside a disabled channel", []v2.ReadChannel{
			read("ns=2;s=Clock", 1, true, false),
			read("ns=2;s=Temp", 2, false, true),
		}),
	)

	It("Should give a config with no index entry no time node", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
			Channels: []v2.ReadChannel{read("ns=2;s=Temp", 2, false, false)},
		}))
		Expect(cfg.Time).To(BeNil())
		Expect(nodes(cfg)).To(Equal([]string{"ns=2;s=Temp"}))
	})
})

var _ = Describe("Data type of an entry", func() {
	DescribeTable("Should take float32 off an entry of a script only",
		func(
			ctx SpecContext,
			nodeName string,
			stored telem.DataType,
			expected *telem.DataType,
		) {
			base := v2.BaseChannel{
				Key: "a", NodeID: "ns=2;i=8", NodeName: nodeName, DataType: stored,
			}
			read := MustSucceed(v3.MigrateReadConfig(ctx, v2.ReadConfig{
				Channels: []v2.ReadChannel{{BaseChannel: base, Channel: 7}},
			}))
			Expect(read.Channels).To(HaveLen(1))
			Expect(read.Channels[0].DataType).To(Equal(expected))
			Expect(read.Channels[0].NodeID).To(Equal("ns=2;i=8"))
			write := MustSucceed(v3.MigrateWriteConfig(ctx, v2.WriteConfig{
				Channels: []v2.WriteChannel{{BaseChannel: base, CmdChannel: 7}},
			}))
			Expect(write.Channels).To(HaveLen(1))
			Expect(write.Channels[0].DataType).To(Equal(expected))
			Expect(write.Channels[0].CmdChannel).To(Equal(channel.Key(7)))
		},
		Entry("a script that names no type", "", telem.Float32T, nil),
		Entry("a script that names a type", "", telem.Int16T, new(telem.Int16T)),
		Entry("the Console", "Speed", telem.Float32T, new(telem.Float32T)),
		Entry("no type", "Speed", telem.DataType(""), nil),
	)
})
