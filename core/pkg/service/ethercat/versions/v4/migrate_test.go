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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	slave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v4"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	task "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var (
	in     = legacy.TypedKey("in")
	out    = legacy.TypedKey("out")
	slaves = map[slave.Key]v2.Slave{
		in: {Inputs: []v2.Entry{
			{Name: "Value", Index: 0x6000, SubIndex: 0x11, DataType: "int16"},
			{Name: "Padding", Index: 0x6010, SubIndex: 0x11},
		}},
		out: {Outputs: []v2.Entry{
			{Name: "Output", Index: 0x7000, SubIndex: 1, DataType: "uint8"},
			{Name: "Padding", Index: 0x7010, SubIndex: 1},
		}},
	}
	readBase  = v1.BaseReadChannel{Key: "a", Device: "in", Channel: 12}
	writeBase = v1.BaseWriteChannel{Key: "a", Device: "out", CmdChannel: 3}
	none      = task.Scale{Variant: task.NoneScale{}}
	// The bases that the cutover keys from readBase and writeBase.
	typedReadBase  = v4.BaseReadChannel{Key: "a", Device: &in, Channel: 12}
	typedWriteBase = v4.BaseWriteChannel{Key: "a", Device: &out, CmdChannel: 3}
)

func findSlaves(
	_ context.Context,
	_ gorp.Snapshot,
	keys []slave.Key,
) (map[slave.Key]v2.Slave, error) {
	return lo.PickByKeys(slaves, keys), nil
}

func failLookup(
	context.Context,
	gorp.Snapshot,
	[]slave.Key,
) (map[slave.Key]v2.Slave, error) {
	return nil, errors.New("lookup failed")
}

var _ = Describe("Migrate", func() {
	DescribeTable("MigrateReadChannel",
		func(ctx SpecContext, old v3.ReadChannel, expected v4.ReadChannel) {
			Expect(v4.MigrateReadChannel(ctx, old)).To(Equal(expected))
		},
		Entry("an empty data type as absent",
			v3.ReadChannel{Variant: v3.EntryReadChannel{
				BaseReadChannel: readBase, Index: 0x6000, Scale: none,
			}},
			v4.ReadChannel{Variant: v4.EntryReadChannel{
				BaseReadChannel: typedReadBase, Index: 0x6000, Scale: none,
			}},
		),
		Entry("a data type as itself",
			v3.ReadChannel{Variant: v3.EntryReadChannel{
				BaseReadChannel: readBase, DataType: "int16", Scale: none,
			}},
			v4.ReadChannel{Variant: v4.EntryReadChannel{
				BaseReadChannel: typedReadBase,
				DataType:        new(telem.Int16T),
				Scale:           none,
			}},
		),
		Entry("an unresolved channel unchanged",
			v3.ReadChannel{Variant: v3.UnresolvedReadChannel{
				BaseReadChannel: readBase, PDO: "Value",
			}},
			v4.ReadChannel{Variant: v4.UnresolvedReadChannel{
				BaseReadChannel: typedReadBase, PDO: "Value",
			}},
		),
	)

	DescribeTable("MigrateWriteChannel",
		func(ctx SpecContext, old v3.WriteChannel, expected v4.WriteChannel) {
			Expect(v4.MigrateWriteChannel(ctx, old)).To(Equal(expected))
		},
		Entry("an empty data type as absent",
			v3.WriteChannel{Variant: v3.EntryWriteChannel{
				BaseWriteChannel: writeBase, Index: 0x7000, StopValue: 1,
			}},
			v4.WriteChannel{Variant: v4.EntryWriteChannel{
				BaseWriteChannel: typedWriteBase, Index: 0x7000, StopValue: 1,
			}},
		),
		Entry("a data type as itself",
			v3.WriteChannel{Variant: v3.EntryWriteChannel{
				BaseWriteChannel: writeBase, DataType: "uint8",
			}},
			v4.WriteChannel{Variant: v4.EntryWriteChannel{
				BaseWriteChannel: typedWriteBase, DataType: new(telem.Uint8T),
			}},
		),
		Entry("an unresolved channel unchanged",
			v3.WriteChannel{Variant: v3.UnresolvedWriteChannel{
				BaseWriteChannel: writeBase, PDO: "Output",
			}},
			v4.WriteChannel{Variant: v4.UnresolvedWriteChannel{
				BaseWriteChannel: typedWriteBase, PDO: "Output",
			}},
		),
	)

	It("Should lift a stored read config with an empty data type", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		key := uuid.New()
		old := v3.ReadConfig{
			Key: key,
			Channels: []v3.ReadChannel{{Variant: v3.EntryReadChannel{
				BaseReadChannel: readBase, Index: 0x6000, Scale: none,
			}}},
		}
		MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v3.ReadConfig]{DB: db}),
		)
		Expect(gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v4.ReadConfig]{
			DB: db, Migrations: []gorp.Migration{v4.ReadMigration},
		}))
		var got v4.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v4.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v4.ReadConfig](key)),
			&got).Exec(ctx, db)).To(Succeed())
		entry, ok := got.Channels[0].Variant.(v4.EntryReadChannel)
		Expect(ok).To(BeTrue())
		Expect(entry.DataType).To(BeNil())
	})

	It("Should lift a stored write config with an empty data type", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		key := uuid.New()
		old := v3.WriteConfig{
			Key: key,
			Channels: []v3.WriteChannel{{Variant: v3.EntryWriteChannel{
				BaseWriteChannel: writeBase, Index: 0x7000, StopValue: 1,
			}}},
		}
		MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v3.WriteConfig]{DB: db}),
		)
		Expect(gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *v4.WriteConfig]{
			DB: db, Migrations: []gorp.Migration{v4.WriteMigration},
		}))
		var got v4.WriteConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *v4.WriteConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v4.WriteConfig](key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got.Channels).To(Equal([]v4.WriteChannel{{
			Variant: v4.EntryWriteChannel{
				BaseWriteChannel: typedWriteBase, Index: 0x7000, StopValue: 1,
			},
		}}))
	})

	It("Should keep every channel of a v3 read config", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateReadConfig(ctx, v3.ReadConfig{
			Channels: []v3.ReadChannel{
				{Variant: v3.EntryReadChannel{
					BaseReadChannel: readBase, DataType: "int16", Scale: none,
				}},
				{Variant: v3.UnresolvedReadChannel{
					BaseReadChannel: readBase, PDO: "Value",
				}},
			},
		}))
		Expect(cfg.Channels).To(Equal([]v4.ReadChannel{
			{Variant: v4.EntryReadChannel{
				BaseReadChannel: typedReadBase,
				DataType:        new(telem.Int16T),
				Scale:           none,
			}},
			{Variant: v4.UnresolvedReadChannel{
				BaseReadChannel: typedReadBase, PDO: "Value",
			}},
		}))
	})

	It("Should give the startup parameters of each slave a key", func(
		ctx SpecContext,
	) {
		values := []v3.StartupParameter{
			{Index: 0x8040, SubIndex: 1, DataType: telem.Uint16T, Value: 6},
		}
		cfg := MustSucceed(v4.MigrateReadConfig(ctx, v3.ReadConfig{
			StartupParameters: []v3.SlaveStartupParameters{
				{Device: "in", Parameters: values}, {Device: "out"},
			},
		}))
		Expect(cfg.StartupParameters).To(HaveLen(2))
		first, second := cfg.StartupParameters[0], cfg.StartupParameters[1]
		Expect(uuid.Parse(first.Key)).Error().ToNot(HaveOccurred())
		Expect(uuid.Parse(second.Key)).Error().ToNot(HaveOccurred())
		Expect(first.Key).ToNot(Equal(second.Key))
		Expect(first.Device).To(HaveValue(Equal(in)))
		Expect(first.Parameters).To(Equal(values))
		Expect(second.Device).To(HaveValue(Equal(out)))
	})

	It("Should keep every channel of a v3 write config", func(ctx SpecContext) {
		cfg := MustSucceed(v4.MigrateWriteConfig(ctx, v3.WriteConfig{
			Channels: []v3.WriteChannel{{Variant: v3.EntryWriteChannel{
				BaseWriteChannel: writeBase, DataType: "uint8", StopValue: 2,
			}}},
		}))
		Expect(cfg.Channels).To(Equal([]v4.WriteChannel{{
			Variant: v4.EntryWriteChannel{
				BaseWriteChannel: typedWriteBase,
				DataType:         new(telem.Uint8T),
				StopValue:        2,
			},
		}}))
	})

	DescribeTable("ResolveReadConfig",
		func(ctx SpecContext, pdo string, expected *telem.DataType) {
			cfg := v4.ReadConfig{Channels: []v4.ReadChannel{
				{
					Variant: v4.UnresolvedReadChannel{
						BaseReadChannel: typedReadBase,
						PDO:             pdo,
					},
				},
			}}
			Expect(v4.ResolveReadConfig(ctx, nil, findSlaves, &cfg)).To(Succeed())
			entry, ok := cfg.Channels[0].Variant.(v4.EntryReadChannel)
			Expect(ok).To(BeTrue())
			Expect(entry.DataType).To(Equal(expected))
		},
		Entry("an entry with a data type", "Value", new(telem.Int16T)),
		Entry("an entry with no data type as absent", "Padding", nil),
	)

	DescribeTable("ResolveWriteConfig",
		func(ctx SpecContext, pdo string, expected *telem.DataType) {
			cfg := v4.WriteConfig{Channels: []v4.WriteChannel{
				{
					Variant: v4.UnresolvedWriteChannel{
						BaseWriteChannel: typedWriteBase,
						PDO:              pdo,
					},
				},
			}}
			Expect(v4.ResolveWriteConfig(ctx, nil, findSlaves, &cfg)).To(Succeed())
			entry, ok := cfg.Channels[0].Variant.(v4.EntryWriteChannel)
			Expect(ok).To(BeTrue())
			Expect(entry.DataType).To(Equal(expected))
		},
		Entry("an entry with a data type", "Output", new(telem.Uint8T)),
		Entry("an entry with no data type as absent", "Padding", nil),
	)

	It("Should leave the slave of a blank legacy device key absent", func(
		ctx SpecContext,
	) {
		base := readBase
		base.Device = ""
		cfg := MustSucceed(v4.MigrateReadConfig(ctx, v3.ReadConfig{
			Channels: []v3.ReadChannel{{Variant: v3.UnresolvedReadChannel{
				BaseReadChannel: base, PDO: "Value",
			}}},
			StartupParameters: []v3.SlaveStartupParameters{{}},
		}))
		unresolved, ok := cfg.Channels[0].Variant.(v4.UnresolvedReadChannel)
		Expect(ok).To(BeTrue())
		Expect(unresolved.Device).To(BeNil())
		Expect(cfg.StartupParameters[0].Device).To(BeNil())
	})

	It("Should key startup parameters by the slave of their legacy device", func(
		ctx SpecContext,
	) {
		cfg := MustSucceed(v4.MigrateReadConfig(ctx, v3.ReadConfig{
			StartupParameters: []v3.SlaveStartupParameters{{Device: "in"}},
		}))
		Expect(cfg.StartupParameters[0].Device).To(HaveValue(Equal(in)))
	})

	It("Should leave an unresolved channel with no slave unresolved", func(
		ctx SpecContext,
	) {
		unresolved := v4.UnresolvedReadChannel{
			Key: "a",
			PDO: "Value",
		}
		cfg := v4.ReadConfig{Channels: []v4.ReadChannel{{Variant: unresolved}}}
		Expect(v4.ResolveReadConfig(ctx, nil, failLookup, &cfg)).To(Succeed())
		Expect(cfg.Channels[0].Variant).To(Equal(unresolved))
	})

	Describe("Failed resolution", func() {
		unresolvedRead := func() v4.ReadConfig {
			return v4.ReadConfig{Channels: []v4.ReadChannel{{
				Variant: v4.UnresolvedReadChannel{
					BaseReadChannel: typedReadBase,
					PDO:             "Missing",
				},
			}}}
		}
		unresolvedWrite := func() v4.WriteConfig {
			return v4.WriteConfig{Channels: []v4.WriteChannel{{
				Variant: v4.UnresolvedWriteChannel{
					BaseWriteChannel: typedWriteBase,
					PDO:              "Missing",
				},
			}}}
		}
		It("Should leave a read channel that names no entry unresolved", func(
			ctx SpecContext,
		) {
			cfg := unresolvedRead()
			Expect(v4.ResolveReadConfig(ctx, nil, findSlaves, &cfg)).To(Succeed())
			Expect(cfg).To(Equal(unresolvedRead()))
		})
		It("Should leave a write channel that names no entry unresolved", func(
			ctx SpecContext,
		) {
			cfg := unresolvedWrite()
			Expect(v4.ResolveWriteConfig(ctx, nil, findSlaves, &cfg)).To(Succeed())
			Expect(cfg).To(Equal(unresolvedWrite()))
		})
		It("Should return the error of the device lookup for a read config", func(
			ctx SpecContext,
		) {
			cfg := unresolvedRead()
			Expect(v4.ResolveReadConfig(ctx, nil, failLookup, &cfg)).
				To(MatchError("lookup failed"))
		})
		It("Should return the error of the device lookup for a write config", func(
			ctx SpecContext,
		) {
			cfg := unresolvedWrite()
			Expect(v4.ResolveWriteConfig(ctx, nil, failLookup, &cfg)).
				To(MatchError("lookup failed"))
		})
	})
})
