// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	v2 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("A node that only the map of the device names a channel for", func() {
	var (
		e     *env
		float channel.Keys
		text  channel.Key
		small channel.Key
		index channel.Key
	)
	const gone channel.Key = 999999
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		create := func(tx gorp.Tx, ch channel.Channel) (channel.Key, error) {
			ch.Name = channeltestutil.UniqueChannelName()
			err := e.channels.NewWriter(tx).Create(ctx, &ch)
			return ch.Key(), err
		}
		float = make(channel.Keys, 3)
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			for i := range float {
				if float[i], err = create(tx, channel.Channel{
					DataType: telem.Float32T, Virtual: true,
				}); err != nil {
					return err
				}
			}
			if small, err = create(tx, channel.Channel{
				DataType: telem.Uint8T, Virtual: true,
			}); err != nil {
				return err
			}
			if text, err = create(tx, channel.Channel{
				DataType: telem.StringT, Virtual: true,
			}); err != nil {
				return err
			}
			index, err = create(tx, channel.Channel{DataType: telem.TimestampT})
			channeltestutil.StageIndexFacts(ctx, tx, index)
			return err
		})).To(Succeed())
	})

	// store stores a device with the node maps read and write, and returns its key.
	store := func(ctx SpecContext, read, write map[string]any) device.Key {
		GinkgoHelper()
		dev := device.Device{
			Key:      uuid.New().String(),
			Rack:     e.racks.EmbeddedKey,
			Location: "opc.tcp://localhost:4840",
			Make:     opcMake,
			Model:    "OPC UA",
			Name:     "Pump PLC",
			Properties: msgpack.EncodedJSON{
				"connection": map[string]any{"endpoint": "opc.tcp://localhost:4840"},
				"read":       read,
				"write":      write,
			},
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev.Key
	}

	entry := func(node string, ch channel.Key) v2.ReadChannel {
		return v2.ReadChannel{
			Key:      uuid.New().String(),
			NodeID:   node,
			DataType: telem.Float32T,
			Channel:  ch,
		}
	}
	// putRead stores a read task on dev as a v0.62.1 Core left it, and returns its key.
	putRead := func(
		ctx SpecContext,
		dev device.Key,
		channels ...v2.ReadChannel,
	) uuid.UUID {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         e.db,
			Namespace:  types.Name[*v2.ReadConfig](),
			Migrations: []gorp.Migration{v2.ReadMigration},
		})).To(Succeed())
		var c v2.ReadConfig
		c.Key, c.Device, c.Channels = uuid.New(), dev, channels
		c.SampleRate, c.StreamRate = 50, 25
		c.Sampling.Variant = v2.UnarySampling{}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *v2.ReadConfig]().
				Entry(&c).
				Exec(ctx, tx)
		})).To(Succeed())
		return c.Key
	}
	open := func(ctx SpecContext) {
		GinkgoHelper()
		MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
			DB:          e.db,
			Status:      e.statuses,
			Secret:      e.secrets,
			Certificate: e.certs,
			Legacy:      e.devices,
			Channel:     e.channels,
			Scale:       e.scales,
		}))
	}
	readConfig := func(ctx SpecContext, key uuid.UUID) opcua.ReadConfig {
		GinkgoHelper()
		var c opcua.ReadConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *opcua.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *opcua.ReadConfig](key)),
			&c,
		).Exec(ctx, e.db)).To(Succeed())
		return c
	}
	// read upgrades a read task, and returns the channel of each entry.
	read := func(
		ctx SpecContext,
		dev device.Key,
		channels ...v2.ReadChannel,
	) []channel.Key {
		GinkgoHelper()
		key := putRead(ctx, dev, channels...)
		open(ctx)
		return lo.Map(readConfig(ctx, key).Channels, func(
			ch opcua.ReadChannel, _ int,
		) channel.Key {
			return ch.Channel
		})
	}
	nodes := func(channels map[string]any) map[string]any {
		return map[string]any{"channels": channels}
	}

	It("Should give an input its channel under the node ID and its snake case", func(
		ctx SpecContext,
	) {
		dev := store(ctx, nodes(map[string]any{
			"NS=2;S=PumpTemp":   float[0],
			"NS=2;S=Pump1_flow": float[1],
			"NS=2;S=tank_p_v":   float[2],
		}), nil)
		Expect(read(
			ctx,
			dev,
			entry("NS=2;S=PumpTemp", 0),
			entry("NS=2;S=Pump1Flow", 0),
			entry("NS=2;S=tankPV", 0),
		)).To(Equal([]channel.Key{float[0], float[1], float[2]}))
	})

	It("Should give neither of two nodes the channel of the snake case that they share",
		func(ctx SpecContext) {
			dev := store(ctx, nodes(map[string]any{"NS=2;S=tank_level": float[0]}), nil)
			other := putRead(ctx, dev, entry("NS=2;S=tank_level", 0))
			Expect(read(ctx, dev, entry("NS=2;S=tankLevel", 0))).
				To(Equal([]channel.Key{0}))
			Expect(readConfig(ctx, other).Channels[0].Channel).To(BeZero())
		})

	It("Should give a field of a structure its channel", func(ctx SpecContext) {
		field := func(node, name string, ch channel.Key) map[string]any {
			return map[string]any{"node_id": node, "field": name, "channel": ch}
		}
		dev := store(ctx, map[string]any{"fields": []any{
			field("NS=2;S=Pump", "Temp", float[0]),
			field("NS=2;S=Pump", "Flow", float[1]),
			field("NS=2;S=Fan", "Temp", float[2]),
		}}, nil)
		temp, flow := entry("NS=2;S=Pump", 0), entry("NS=2;S=Pump", 0)
		temp.Field, flow.Field = "Temp", "Flow"
		Expect(read(ctx, dev, temp, flow, entry("NS=2;S=Pump", 0))).
			To(Equal([]channel.Key{float[0], float[1], 0}))
	})

	It("Should keep the channel that an entry holds", func(ctx SpecContext) {
		dev := store(ctx, nodes(map[string]any{"NS=2;S=a": float[0]}), nil)
		Expect(read(ctx, dev, entry("NS=2;S=a", float[1]))).
			To(Equal([]channel.Key{float[1]}))
	})

	It("Should give no channel that is gone, does not fit, or is an index", func(
		ctx SpecContext,
	) {
		dev := store(ctx, nodes(map[string]any{
			"NS=2;S=a": gone, "NS=2;S=b": text, "NS=2;S=c": index,
		}), nil)
		clock := entry("NS=2;S=c", 0)
		clock.DataType = telem.TimestampT
		Expect(read(ctx, dev, entry("NS=2;S=a", 0), entry("NS=2;S=b", 0), clock)).
			To(Equal([]channel.Key{0, 0, 0}))
	})

	It("Should give one channel to one enabled entry only", func(ctx SpecContext) {
		dev := store(ctx, nodes(map[string]any{"NS=2;S=a": float[0]}), nil)
		off := entry("NS=2;S=a", 0)
		off.Disabled = true
		Expect(read(ctx, dev, off, entry("NS=2;S=a", 0), entry("NS=2;S=a", 0))).
			To(Equal([]channel.Key{float[0], float[0], 0}))
	})

	// write upgrades a write task on dev, and returns its entries.
	write := func(
		ctx SpecContext,
		dev device.Key,
		channels ...v2.WriteChannel,
	) []opcua.WriteChannel {
		GinkgoHelper()
		var c v2.WriteConfig
		c.Key, c.Device, c.Channels = uuid.New(), dev, channels
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[uuid.UUID, *v2.WriteConfig]().
				Entry(&c).
				Exec(ctx, tx)
		})).To(Succeed())
		open(ctx)
		var got opcua.WriteConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *opcua.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *opcua.WriteConfig](c.Key)),
			&got,
		).Exec(ctx, e.db)).To(Succeed())
		return got.Channels
	}
	out := func(node string, command channel.Key) v2.WriteChannel {
		return v2.WriteChannel{
			Key:        uuid.New().String(),
			NodeID:     node,
			DataType:   telem.Uint8T,
			CmdChannel: command,
		}
	}

	It("Should give an output its command", func(ctx SpecContext) {
		dev := store(ctx, nodes(map[string]any{"NS=2;S=fan": float[2]}), nodes(
			map[string]any{"NS=2;S=Valve_open": float[0], "NS=2;S=heat": float[1]},
		))
		got := write(
			ctx, dev,
			out("NS=2;S=ValveOpen", 0), out("NS=2;S=heat", 0), out("NS=2;S=fan", 0),
		)
		Expect(lo.Map(got, func(ch opcua.WriteChannel, _ int) channel.Key {
			return ch.CmdChannel
		})).To(Equal([]channel.Key{float[0], float[1], 0}))
	})

	It("Should leave on only the last output of a command", func(ctx SpecContext) {
		off := out("NS=2;S=d", float[0])
		off.Disabled = true
		got := write(
			ctx, store(ctx, nil, nil),
			out("NS=2;S=a", float[0]), out("NS=2;S=b", float[1]),
			out("NS=2;S=c", float[0]), off,
		)
		Expect(lo.Map(got, func(ch opcua.WriteChannel, _ int) bool {
			return ch.Disabled
		})).To(Equal([]bool{true, false, false, true}))
		Expect(got[0].CmdChannel).To(Equal(float[0]))
	})

	DescribeTable("Should take the type off an input whose channel it refuses",
		func(
			ctx SpecContext,
			name string,
			stored telem.DataType,
			expected *telem.DataType,
		) {
			node := v2.BaseChannel{
				Key:      uuid.New().String(),
				NodeID:   "NS=2;S=" + name,
				NodeName: name,
				DataType: stored,
			}
			key := putRead(ctx, store(ctx, nil, nil), v2.ReadChannel{
				BaseChannel: node, Channel: text,
			})
			open(ctx)
			channels := readConfig(ctx, key).Channels
			Expect(channels).To(HaveLen(1))
			Expect(channels[0].DataType).To(Equal(expected))
			Expect(channels[0].Channel).To(Equal(text))
		},
		Entry("a number", "Speed", telem.Int16T, nil),
		Entry("a float", "Speed", telem.Float32T, nil),
		Entry("a text", "Label", telem.StringT, new(telem.StringT)),
		Entry("a UUID, which a text holds", "ID", telem.UUIDT, new(telem.UUIDT)),
	)

	It("Should keep the type of an output whose command is of another kind", func(
		ctx SpecContext,
	) {
		got := write(ctx, store(ctx, nil, nil), v2.WriteChannel{
			BaseChannel: v2.BaseChannel{
				Key: "a", NodeID: "NS=2;I=8", NodeName: "Speed", DataType: telem.Int16T,
			},
			CmdChannel: text,
		})
		Expect(got[0].DataType).To(HaveValue(Equal(telem.Int16T)))
		Expect(got[0].CmdChannel).To(Equal(text))
	})

	It("Should keep the type of an entry whose channel is another number", func(
		ctx SpecContext,
	) {
		key := putRead(ctx, store(ctx, nil, nil), v2.ReadChannel{
			BaseChannel: v2.BaseChannel{
				Key: "a", NodeID: "NS=2;I=8", NodeName: "Speed", DataType: telem.Int16T,
			},
			Channel: small,
		})
		open(ctx)
		Expect(readConfig(ctx, key).Channels[0].DataType).
			To(HaveValue(Equal(telem.Int16T)))
	})
})
