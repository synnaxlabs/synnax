// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	v2 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe(
	"A location that only the map of the device names a channel for",
	func() {
		var (
			cdb      *gorp.DB
			statuses *status.Service
			devices  *device.Service
			channels *svcchannel.Service
			numbers  svcchannel.Keys
			text     svcchannel.Key
			boolean  svcchannel.Key
		)
		const gone svcchannel.Key = 999999
		BeforeEach(func(ctx SpecContext) {
			cdb = DeferClose(gorp.Wrap(memkv.New()))
			StartRun(cdb.Run)
			env := racktestutil.OpenServicesOn(ctx, cdb, node.Identity.HostKey)
			statuses = env.Status
			channels = MustOpen(svcchannel.OpenService(ctx, svcchannel.ServiceConfig{
				Channel: node.Channel,
				TS:      node.Storage.TS,
				DB:      cdb,
				HostKey: node.Identity.HostKey,
				Status:  statuses,
				Group:   env.Group,
				Framer:  node.Framer,
			}))
			devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
				DB:     cdb,
				Status: statuses,
			}))
			numbers = make(svcchannel.Keys, 6)
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				create := func(dt telem.DataType) (svcchannel.Key, error) {
					ch := svcchannel.Channel{
						Handle:     channeltestutil.UniqueChannelName(),
						DataType: dt,
						Virtual:  true,
					}
					err := channels.NewWriter(tx).Create(ctx, &ch)
					return ch.Key(), err
				}
				var err error
				for i := range numbers {
					if numbers[i], err = create(telem.Uint16T); err != nil {
						return err
					}
				}
				if text, err = create(telem.StringT); err != nil {
					return err
				}
				boolean, err = create(telem.BooleanT)
				return err
			})).To(Succeed())
			for ns, migrations := range map[string][]gorp.Migration{
				types.Name[v3.ReadConfig]():  {v2.ReadMigration, v3.ReadMigration},
				types.Name[v3.WriteConfig](): {v2.WriteMigration, v3.WriteMigration},
			} {
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB: cdb, Namespace: ns, Migrations: migrations,
				})).To(Succeed())
			}
		})

		// store stores a device with the channel maps read and write, and returns its
		// key.
		store := func(ctx SpecContext, read, write map[string]any) device.Key {
			GinkgoHelper()
			dev := device.Device{
				Key:      uuid.New().String(),
				Rack:     1,
				Location: "10.0.0.5:502",
				Make:     "Modbus",
				Model:    "Modbus",
				Name:     "Pump PLC",
				Properties: msgpack.EncodedJSON{
					"connection": map[string]any{"host": "10.0.0.5", "port": 502},
					"read":       map[string]any{"channels": read},
					"write":      map[string]any{"channels": write},
				},
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
			})).To(Succeed())
			return dev.Key
		}
		open := func(ctx SpecContext) {
			GinkgoHelper()
			MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
				DB:      cdb,
				Status:  statuses,
				Legacy:  devices,
				Channel: channels,
				Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb})),
			}))
		}
		// read upgrades a read task, and returns the channel of each entry.
		read := func(
			ctx SpecContext,
			dev device.Key,
			entries ...v3.ReadChannelVariant,
		) []svcchannel.Key {
			GinkgoHelper()
			var c v3.ReadConfig
			c.Key, c.Device = uuid.New(), dev
			c.SampleRate, c.StreamRate = 50, 25
			for _, e := range entries {
				c.Channels = append(c.Channels, v3.ReadChannel{Variant: e})
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().Entry(&c).
					Exec(ctx, tx)
			})).To(Succeed())
			open(ctx)
			var got modbus.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *modbus.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *modbus.ReadConfig](c.Key)),
				&got,
			).Exec(ctx, cdb)).To(Succeed())
			return lo.Map(got.Channels, func(
				ch modbus.ReadChannel, _ int,
			) svcchannel.Key {
				return ch.Base().Channel
			})
		}
		base := func(address uint16, held svcchannel.Key) v3.BaseReadChannel {
			return v3.BaseReadChannel{
				Key: uuid.New().String(), Address: address, Channel: held,
			}
		}
		value := v3.RegisterValue{DataType: telem.Uint16T}

		It("Should give each kind of input its channel", func(ctx SpecContext) {
			dev := store(ctx, map[string]any{
				"coil-input-1":                      numbers[0],
				"discrete-input-1":                  numbers[1],
				"holding-register-input-1-uint16":   numbers[2],
				"register-input-1-uint16":           numbers[3],
				"holding-register-bit-input-1-5":    numbers[4],
				"register-bit-input-1-5":            numbers[5],
				"holding-register-input-1-string":   text,
				"holding-register-input-1-float32":  gone,
				"holding-register-bit-input-1-6":    gone,
				"a key that names no location at 1": gone,
			}, nil)
			Expect(read(
				ctx,
				dev,
				v3.CoilReadChannel{BaseReadChannel: base(1, 0)},
				v3.DiscreteInputReadChannel{BaseReadChannel: base(1, 0)},
				v3.HoldingRegisterReadChannel{
					BaseReadChannel: base(1, 0),
					RegisterValue:   value,
				},
				v3.InputRegisterReadChannel{
					BaseReadChannel: base(1, 0),
					RegisterValue:   value,
				},
				v3.HoldingRegisterBitReadChannel{
					BaseReadChannel: base(1, 0), Bit: 5,
				},
				v3.InputRegisterBitReadChannel{
					BaseReadChannel: base(1, 0), Bit: 5,
				},
				v3.HoldingRegisterStringReadChannel{
					BaseReadChannel: base(1, 0), Length: 4,
				},
			)).To(Equal(append([]svcchannel.Key(numbers), text)))
		})

		It("Should give an input the channel of the newer of two keys", func(
			ctx SpecContext,
		) {
			dev := store(ctx, map[string]any{
				"coil-input-1": numbers[0], "coil_input_1": numbers[1],
			}, nil)
			Expect(read(ctx, dev, v3.CoilReadChannel{BaseReadChannel: base(1, 0)})).
				To(Equal([]svcchannel.Key{numbers[0]}))
		})

		It("Should give an input the channel of an older key with no data type", func(
			ctx SpecContext,
		) {
			dev := store(ctx, map[string]any{
				"holding-register-input-2": numbers[0],
				"register-input-2":         numbers[1],
			}, nil)
			Expect(read(
				ctx,
				dev,
				v3.HoldingRegisterReadChannel{
					BaseReadChannel: base(2, 0),
					RegisterValue:   value,
				},
				v3.InputRegisterReadChannel{
					BaseReadChannel: base(2, 0),
					RegisterValue:   value,
				},
			)).To(Equal([]svcchannel.Key{numbers[0], numbers[1]}))
		})

		It(
			"Should keep a held channel and give none that is gone, does not fit, or is in use",
			func(ctx SpecContext) {
				dev := store(ctx, map[string]any{
					"coil-input-1": numbers[0],
					"coil-input-2": gone,
					"coil-input-3": text,
				}, nil)
				coil := func(address uint16, held svcchannel.Key) v3.CoilReadChannel {
					return v3.CoilReadChannel{BaseReadChannel: base(address, held)}
				}
				off := coil(1, 0)
				off.Disabled = true
				Expect(read(
					ctx,
					dev,
					coil(
						1,
						numbers[1],
					),
					coil(2, 0),
					coil(3, 0),
					off,
					coil(1, 0),
					coil(1, 0),
				)).To(Equal(
					[]svcchannel.Key{numbers[1], 0, 0, numbers[0], numbers[0], 0},
				))
			},
		)

		It(
			"Should give each kind of output its channel, under the older keys too",
			func(
				ctx SpecContext,
			) {
				dev := store(ctx, nil, map[string]any{
					"coil-output-1":                    boolean,
					"holding-register-output-1-uint16": numbers[1],
					"holding-register-output-1":        gone,
					"holding-register-output-2":        numbers[2],
					"holding-register_output-3":        numbers[3],
					"holding-register-bit-output-1-5":  numbers[4],
				})
				out := func(address uint16) v3.BaseWriteChannel {
					return v3.BaseWriteChannel{
						Key:     uuid.New().String(),
						Address: address,
					}
				}
				register := func(address uint16) v3.WriteChannel {
					return v3.WriteChannel{Variant: v3.HoldingRegisterWriteChannel{
						BaseWriteChannel: out(address), RegisterValue: value,
					}}
				}
				var c v3.WriteConfig
				c.Key, c.Device = uuid.New(), dev
				c.Channels = []v3.WriteChannel{
					{Variant: v3.CoilWriteChannel{BaseWriteChannel: out(1)}},
					register(1), register(2), register(3),
					{Variant: v3.HoldingRegisterBitWriteChannel{
						BaseWriteChannel: out(1), RegisterBit: v3.RegisterBit{Bit: 5},
					}},
					register(4),
				}
				Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().Entry(&c).
						Exec(ctx, tx)
				})).To(Succeed())
				open(ctx)
				var got modbus.WriteConfig
				Expect(gorp.BindValue(
					gorp.NewRetrieve[uuid.UUID, *modbus.WriteConfig]().
						Where(gorp.MatchKeys[uuid.UUID, *modbus.WriteConfig](c.Key)),
					&got,
				).Exec(ctx, cdb)).To(Succeed())
				Expect(lo.Map(got.Channels, func(
					ch modbus.WriteChannel, _ int,
				) svcchannel.Key {
					return ch.Base().Channel
				})).To(Equal(append(
					append([]svcchannel.Key{boolean}, numbers[1:5]...), 0,
				)))
			},
		)
	},
)
