// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("An entry that only its slave binds a channel for", func() {
	var (
		cdb      *gorp.DB
		statuses *status.Service
		devices  *device.Service
		channels *channel.Service
		scales   *scale.Service
		ints     channel.Keys
		floats   channel.Keys
		booleans channel.Keys
	)
	const gone channel.Key = 999999
	BeforeEach(func(ctx SpecContext) {
		cdb = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(cdb.Run)
		env := racktestutil.OpenServicesOn(ctx, cdb, 1)
		statuses = env.Status
		channels = openChannels(ctx, cdb, statuses, env.Group)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     cdb,
			Status: statuses,
		}))
		create := func(dt telem.DataType, n int) channel.Keys {
			GinkgoHelper()
			keys := make(channel.Keys, n)
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				for i := range keys {
					ch := channel.Channel{
						Handle:     channeltestutil.UniqueChannelName(),
						DataType: dt,
						Virtual:  true,
					}
					if err := channels.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					keys[i] = ch.Key()
				}
				return nil
			})).To(Succeed())
			return keys
		}
		ints, floats = create(telem.Int16T, 2), create(telem.Float64T, 4)
		booleans = create(telem.BooleanT, 2)
	})

	// store stores a slave with the bindings read and write, and returns its key.
	store := func(ctx SpecContext, read, write any) device.Key {
		GinkgoHelper()
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     1,
			Location: "eth0",
			Make:     "ethercat",
			Model:    "slave",
			Name:     "EL3104",
			Properties: msgpack.EncodedJSON{
				"network": "eth0",
				"pdos": map[string]any{
					"inputs":  []any{input("Value", 0x6000)},
					"outputs": []any{output("Output", 0x7000)},
				},
				"read":  map[string]any{"channels": read},
				"write": map[string]any{"channels": write},
			},
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev.Key
	}
	open := func(ctx SpecContext) {
		GinkgoHelper()
		MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:      cdb,
			Status:  statuses,
			Legacy:  devices,
			Channel: channels,
			Scale:   scales,
		}))
	}
	// applied marks the migrations before v3 as applied to the stored configs, as a
	// v0.62.1 Core does.
	applied := func(ctx SpecContext) {
		GinkgoHelper()
		noSlaves := func(
			context.Context, gorp.Snapshot, []string,
		) (map[string]v2.Slave, error) {
			return nil, nil
		}
		for ns, migrations := range map[string][]gorp.Migration{
			types.Name[v3.ReadConfig]():  {v2.NewReadMigration(noSlaves), v3.ReadMigration},
			types.Name[v3.WriteConfig](): {v2.NewWriteMigration(noSlaves), v3.WriteMigration},
		} {
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB: cdb, Namespace: ns, Migrations: migrations,
			})).To(Succeed())
		}
	}
	keysOf := func(ctx SpecContext, key uuid.UUID) []channel.Key {
		GinkgoHelper()
		var c ethercat.ReadConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *ethercat.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *ethercat.ReadConfig](key)),
			&c,
		).Exec(ctx, cdb)).To(Succeed())
		return lo.Map(c.Channels, func(ch ethercat.ReadChannel, _ int) channel.Key {
			return ch.Base().Channel
		})
	}
	// read upgrades a read task of a v0.62.1 Core, and returns the channel of each
	// entry.
	read := func(ctx SpecContext, entries ...v3.EntryReadChannel) []channel.Key {
		GinkgoHelper()
		applied(ctx)
		c := v3.ReadConfig{Key: uuid.New()}
		for _, e := range entries {
			e.Key = uuid.New().String()
			c.Channels = append(c.Channels, v3.ReadChannel{Variant: e})
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().Entry(&c).Exec(ctx, tx)
		})).To(Succeed())
		open(ctx)
		return keysOf(ctx, c.Key)
	}
	at := func(dev device.Key, index uint16, held channel.Key) v3.EntryReadChannel {
		return v3.EntryReadChannel{
			Device:   dev,
			Channel:  held,
			Index:    index,
			SubIndex: 1,
			DataType: telem.Int16T,
			Scale:    taskv2.Scale{Variant: taskv2.NoneScale{}},
		}
	}
	bound := func(index int, ch channel.Key, scaled, calibrated bool) map[string]any {
		return map[string]any{
			"index": index, "sub_index": 1, "channel": ch,
			"scaled": scaled, "calibrated": calibrated,
		}
	}

	It("Should give an input the channel of its address, samples, and data type", func(
		ctx SpecContext,
	) {
		dev := store(ctx, []any{
			bound(0x6000, floats[0], false, false),
			bound(0x6000, ints[0], false, false),
			bound(0x6000, floats[1], true, false),
			bound(0x6000, floats[2], false, true),
			bound(0x6000, floats[3], true, true),
			bound(0x6010, ints[1], false, false),
		}, nil)
		raw := at(dev, 0x6000, 0)
		scaled, calibrated, both := raw, raw, raw
		linear := taskv2.Scale{Variant: taskv2.LinearScale{Slope: 2}}
		scaled.Scale, both.Scale = linear, linear
		calibrated.Calibrated, both.Calibrated = true, true
		Expect(read(ctx, raw, scaled, calibrated, both)).To(Equal(
			[]channel.Key{ints[0], floats[1], floats[2], floats[3]},
		))
	})

	It("Should read the older map of a slave", func(ctx SpecContext) {
		dev := store(ctx, map[string]any{
			"24576_1": ints[0], "scaled_24576_1": floats[0],
		}, nil)
		scaled := at(dev, 0x6000, 0)
		scaled.Scale = taskv2.Scale{Variant: taskv2.LinearScale{Slope: 2}}
		Expect(read(ctx, at(dev, 0x6000, 0), scaled)).
			To(Equal([]channel.Key{ints[0], floats[0]}))
	})

	It("Should keep a held channel and give none that is gone or in use", func(
		ctx SpecContext,
	) {
		dev := store(ctx, []any{
			bound(0x6000, ints[0], false, false), bound(0x6010, gone, false, false),
		}, nil)
		off := at(dev, 0x6000, 0)
		off.Disabled = true
		Expect(read(
			ctx,
			at(dev, 0x6000, ints[1]), at(dev, 0x6010, 0),
			off, at(dev, 0x6000, 0), at(dev, 0x6000, 0),
		)).To(Equal([]channel.Key{ints[1], 0, ints[0], ints[0], 0}))
	})

	It("Should resolve the entry of a v0.59 task, then give it its channel", func(
		ctx SpecContext,
	) {
		dev := store(ctx, map[string]any{"24576_1": ints[0]}, nil)
		c := v1.ReadConfig{Key: uuid.New(), Channels: []v1.ReadChannel{{
			Variant: v1.AutomaticReadChannel{
				BaseReadChannel: v1.BaseReadChannel{Key: "a", Device: dev},
				PDO:             "Value",
			},
		}}}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *v1.ReadConfig]().Entry(&c).Exec(ctx, tx)
		})).To(Succeed())
		open(ctx)
		Expect(keysOf(ctx, c.Key)).To(Equal([]channel.Key{ints[0]}))
	})

	It("Should give an output of a few bits a boolean command and state", func(
		ctx SpecContext,
	) {
		applied(ctx)
		dev := store(ctx, nil, []any{map[string]any{
			"index": 0x7000, "sub_index": 1,
			"command": booleans[0], "state": booleans[1],
		}})
		c := v3.WriteConfig{Key: uuid.New(), Channels: []v3.WriteChannel{{
			Variant: v3.EntryWriteChannel{
				BaseWriteChannel: v3.BaseWriteChannel{Key: "a", Device: dev},
				Index:            0x7000, SubIndex: 1, DataType: telem.Uint8T,
			},
		}}}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().Entry(&c).Exec(ctx, tx)
		})).To(Succeed())
		open(ctx)
		var got ethercat.WriteConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *ethercat.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *ethercat.WriteConfig](c.Key)),
			&got,
		).Exec(ctx, cdb)).To(Succeed())
		base := got.Channels[0].Base()
		Expect([]channel.Key{base.CmdChannel, base.StateChannel}).
			To(Equal([]channel.Key(booleans)))
	})

	DescribeTable("Should give an output its command and its state",
		func(ctx SpecContext, reads any, binding func() any) {
			applied(ctx)
			dev := store(ctx, reads, binding())
			out := func(key string, index uint16, cmd channel.Key) v3.WriteChannel {
				return v3.WriteChannel{Variant: v3.EntryWriteChannel{
					BaseWriteChannel: v3.BaseWriteChannel{
						Key: key, Device: dev, CmdChannel: cmd,
					},
					Index: index, SubIndex: 1, DataType: telem.Int16T,
				}}
			}
			c := v3.WriteConfig{Key: uuid.New(), Channels: []v3.WriteChannel{
				out("a", 0x7000, 0), out("b", 0x7000, floats[0]), out("c", 0x7010, 0),
			}}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().
					Entry(&c).
					Exec(ctx, tx)
			})).To(Succeed())
			open(ctx)
			var got ethercat.WriteConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *ethercat.WriteConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *ethercat.WriteConfig](c.Key)),
				&got,
			).Exec(ctx, cdb)).To(Succeed())
			Expect(lo.Map(got.Channels, func(
				ch ethercat.WriteChannel, _ int,
			) [2]channel.Key {
				return [2]channel.Key{ch.Base().CmdChannel, ch.Base().StateChannel}
			})).To(Equal([][2]channel.Key{{ints[0], ints[1]}, {floats[0], 0}, {0, 0}}))
		},
		Entry("in the list", nil, func() any {
			return []any{map[string]any{
				"index": 0x7000, "sub_index": 1, "command": ints[0], "state": ints[1],
			}}
		}),
		Entry("beside a list of inputs that does not decode", []any{5}, func() any {
			return []any{map[string]any{
				"index": 0x7000, "sub_index": 1, "command": ints[0], "state": ints[1],
			}}
		}),
		Entry("in the older map", nil, func() any {
			return map[string]any{
				"28672_1": ints[0], "state_28672_1": ints[1],
				// A state with no command and a key that names no output give nothing.
				"state_28688_1": floats[1], "bad": floats[2],
			}
		}),
	)
})
