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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	svcchannel "github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/modbus"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	v1 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	taskv3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// variant returns v as a T, and fails the spec when v is not one.
func variant[T any](v any) T {
	GinkgoHelper()
	t, ok := v.(T)
	Expect(ok).To(BeTrue())
	return t
}

var _ = Describe("Cutover", func() {
	var (
		cdb      *gorp.DB
		racks    *rack.Service
		statuses *status.Service
		devices  *device.Service
		channels *svcchannel.Service
		groups   *group.Service
		// released is true when the config tables migrate before the cut, as on a
		// released Core.
		released bool
	)
	BeforeEach(func(ctx SpecContext) {
		released = true
		cdb = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(cdb.Run)
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: cdb}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: cdb}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         cdb,
			HostKey:    1,
			Status:     statuses,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, cdb, roles)),
			// No Driver reports for the rack, so a check would overwrite statuses.
			HealthCheckInterval: telem.Hour,
		}))
		groups = channeltestutil.OpenGroups(ctx, cdb)
		channels = MustOpen(svcchannel.OpenService(ctx, svcchannel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			DB:      cdb,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
			Framer:  node.Framer,
		}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     cdb,
			Status: statuses,
		}))
	})
	JustBeforeEach(func(ctx SpecContext) {
		if !released {
			return
		}
		for ns, migrations := range map[string][]gorp.Migration{
			types.Name[v3.ReadConfig]():  {v2.ReadMigration, v3.ReadMigration},
			types.Name[v3.WriteConfig](): {v2.WriteMigration, v3.WriteMigration},
		} {
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         cdb,
				Namespace:  ns,
				Migrations: migrations,
			})).To(Succeed())
		}
	})

	open := func(ctx SpecContext) *modbus.Service {
		GinkgoHelper()
		return MustOpen(modbus.OpenService(ctx, modbus.ServiceConfig{
			DB:      cdb,
			Status:  statuses,
			Legacy:  devices,
			Channel: channels,
			Scale:   MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb})),
		}))
	}

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "10.0.0.5:502",
			Make:       mk,
			Model:      "Modbus",
			Name:       "Pump PLC",
			Properties: props,
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	retrieve := func(
		ctx SpecContext,
		svc *modbus.Service,
		dev device.Device,
	) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey(dev.Key))).
			Entry(&s).
			Exec(ctx, cdb)).To(Succeed())
		return s
	}

	move := func(ctx SpecContext, props map[string]any) server.Server {
		GinkgoHelper()
		dev := create(ctx, "Modbus", props)
		s := retrieve(ctx, open(ctx), dev)
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
		return s
	}

	dropped := func(ctx SpecContext, props map[string]any) {
		GinkgoHelper()
		create(ctx, "Modbus", props)
		svc := open(ctx)
		Expect(svc.Servers.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	}

	Describe("Connection", func() {
		It("Should move a device with no transport as TCP", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"host":       "10.0.0.5",
					"port":       502,
					"swap_bytes": true,
					"timeout_ms": 250,
				},
			})
			Expect(s.Name).To(Equal("Pump PLC"))
			Expect(s.Rack).To(Equal(racks.EmbeddedKey))
			tcp := variant[server.TCPConnection](s.Connection.Variant)
			Expect(tcp.Address).To(Equal(net.Address{Host: "10.0.0.5"}))
			Expect(tcp.UnitID).To(Equal(uint8(255)))
			Expect(tcp.BytesSwapped).To(BeTrue())
			Expect(tcp.WordsSwapped).To(BeFalse())
			Expect(tcp.Timeout).To(Equal(250 * telem.Millisecond))
			Expect(tcp.Retries).To(Equal(uint8(1)))
		})

		It("Should keep the group of a device", func(ctx SpecContext) {
			dev := create(ctx, "Modbus", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
			})
			g := group.Group{Name: "Pumps", Parent: new(racks.EmbeddedKey.ResourceID())}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				dev.Group = &g.Key
				return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
			})).To(Succeed())
			Expect(retrieve(ctx, open(ctx), dev).Group).To(Equal(&g.Key))
		})

		It("Should keep a port other than 502", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"transport": "tcp",
					"host":      "plc.local",
					"port":      5020,
				},
			})
			tcp := variant[server.TCPConnection](s.Connection.Variant)
			Expect(tcp.Address.Port).To(Equal(new(uint16(5020))))
		})

		DescribeTable("Should move a host that v0.62.1 opened",
			func(ctx SpecContext, host, moved string) {
				s := move(ctx, map[string]any{
					"connection": map[string]any{"host": host, "port": 502},
				})
				tcp := variant[server.TCPConnection](s.Connection.Variant)
				Expect(tcp.Address.Host).To(BeEquivalentTo(moved))
			},
			Entry("with leading zeros", "192.168.001.005", "192.168.1.5"),
			Entry("with an underscore", "pump_plc", "pump_plc"),
			Entry("with a final dot", "plc.local.", "plc.local."),
			Entry("with an IPv6 zone", "fe80::1%eth0", "fe80::1%eth0"),
		)

		It("Should drop a host that can mean two addresses", func(ctx SpecContext) {
			dropped(ctx, map[string]any{
				"connection": map[string]any{"host": "192.168.1.010", "port": 502},
			})
		})

		It("Should move a serial connection", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"transport":   "rtu",
					"serial_port": "/dev/ttyUSB0",
					"baud_rate":   9600,
					"parity":      "none",
					"stop_bits":   2,
					"swap_words":  true,
				},
			})
			rtu := variant[server.RtuConnection](s.Connection.Variant)
			Expect(rtu.SerialPort).To(Equal("/dev/ttyUSB0"))
			Expect(rtu.BaudRate).To(Equal(server.BaudRateB9600))
			Expect(rtu.Parity).To(Equal(server.ParityNone))
			Expect(rtu.StopBits).To(Equal(server.StopBitsTwo))
			Expect(rtu.UnitID).To(Equal(uint8(1)))
			Expect(rtu.WordsSwapped).To(BeTrue())
		})

		It("Should move the requests into a request policy", func(ctx SpecContext) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
				"requests": map[string]any{
					"max_registers":        60,
					"max_gap":              500,
					"write_codes":          "single",
					"mask_write_supported": true,
					"delay_ms":             20,
				},
			})
			p := s.RequestPolicy
			Expect(p.MaxReadRegisters).To(Equal(uint16(60)))
			Expect(p.MaxWriteRegisters).To(Equal(uint16(123)))
			Expect(p.MaxGap).To(Equal(uint16(125)))
			Expect(p.WriteFunction).To(Equal(server.WriteFunctionSingle))
			Expect(p.MaskWriteSupported).To(BeTrue())
			Expect(p.Delay).To(Equal(20 * telem.Millisecond))
		})

		It("Should carry the status of a device", func(ctx SpecContext) {
			dev := create(ctx, "modbus", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
			})
			prev := legacydevicev2.Status{
				Owner:   new(dev.ResourceID()),
				Name:    dev.Name,
				Time:    telem.TimeStamp(42),
				Variant: status.VariantSuccess,
				Message: "Connected",
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return statuses.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
			})).To(Succeed())
			s := retrieve(ctx, open(ctx), dev)
			var got server.Status
			Expect(statuses.NewRetrieve[server.StatusDetails]().
				Where(status.MatchOwners[server.StatusDetails](server.ResourceID(s.Key))).
				Entry(&got).
				Exec(ctx, cdb)).To(Succeed())
			Expect(got.Time).To(Equal(telem.TimeStamp(42)))
			Expect(got.Message).To(Equal("Connected"))
		})

		It("Should give a limit out of its range the nearest value", func(
			ctx SpecContext,
		) {
			s := move(ctx, map[string]any{
				"connection": map[string]any{
					"host":       "10.0.0.5",
					"port":       502,
					"timeout_ms": 90_000,
					"retries":    300,
				},
				"requests": map[string]any{
					"max_registers": 0,
					"max_gap":       70_000,
					"delay_ms":      -1,
				},
			})
			tcp := variant[server.TCPConnection](s.Connection.Variant)
			Expect(tcp.Timeout).To(Equal(60 * telem.Second))
			Expect(tcp.Retries).To(Equal(uint8(10)))
			Expect(s.RequestPolicy.MaxReadRegisters).To(BeEquivalentTo(1))
			Expect(s.RequestPolicy.MaxGap).To(BeEquivalentTo(125))
			Expect(s.RequestPolicy.Delay).To(BeZero())
			var all []status.Status[any]
			Expect(statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, cdb)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Message", "Changed limits in the update"),
				HaveField("Description", And(
					ContainSubstring("`timeout_ms` 90000 is now 60000"),
					ContainSubstring("`retries` 300 is now 10"),
					ContainSubstring("`max_registers` 0 is now 1"),
					ContainSubstring("`max_gap` 70000 is now 125"),
					ContainSubstring("`delay_ms` -1 is now 0"),
				)),
			)))
		})

		DescribeTable("Should drop a device", func(
			ctx SpecContext,
			props map[string]any,
		) {
			dropped(ctx, props)
		},
			Entry("with an empty host", map[string]any{
				"connection": map[string]any{"host": "", "port": 502},
			}),
			Entry("with port 0", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 0},
			}),
			Entry("whose properties do not decode", map[string]any{"connection": 5}),
			Entry("with an unknown transport", map[string]any{
				"connection": map[string]any{
					"transport": "udp",
					"host":      "plc",
					"port":      502,
				},
			}),
			Entry("with a bad baud rate", map[string]any{
				"connection": map[string]any{
					"transport":   "rtu",
					"serial_port": "COM3",
					"baud_rate":   1234,
				},
			}),
		)
	})

	Describe("Bindings", func() {
		var index, temp, flag, valve, text svcchannel.Channel
		BeforeEach(func(ctx SpecContext) {
			index = svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			temp = svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
			}
			flag = svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint8T,
			}
			valve = svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint16T,
				Virtual:  true,
			}
			text = svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.StringT,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				w := channels.NewWriter(tx)
				for _, ch := range []*svcchannel.Channel{
					&temp, &flag, &valve, &text,
				} {
					if err := w.Create(ctx, ch); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
		})

		bind := func(
			ctx SpecContext,
			read, write map[string]any,
			cfgs ...any,
		) server.Server {
			GinkgoHelper()
			dev := create(ctx, "Modbus", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
				"read":       map[string]any{"index": index.Key(), "channels": read},
				"write":      map[string]any{"channels": write},
			})
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				for _, c := range cfgs {
					var err error
					switch c := c.(type) {
					case v3.ReadConfig:
						var old v3.ReadConfig
						old.Key, old.Device = uuid.New(), dev.Key
						old.Channels = c.Channels
						err = gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().
							Entry(&old).Exec(ctx, tx)
					case modbus.WriteConfig:
						var old v3.WriteConfig
						old.Key, old.Device = c.Key, dev.Key
						old.Channels = c.Channels
						if old.Key == (uuid.UUID{}) {
							old.Key = uuid.New()
						}
						err = gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().
							Entry(&old).Exec(ctx, tx)
					case taskv2.Task:
						if c.Key == (uuid.UUID{}) {
							c.Key = uuid.New()
						}
						if c.Config != nil {
							c.Config["device"] = dev.Key
						}
						err = gorp.NewCreate[taskv2.Key, *taskv2.Task]().
							Entry(&c).Exec(ctx, tx)
					case taskv3.Task:
						err = gorp.NewCreate[taskv3.Key, *taskv3.Task]().
							Entry(&c).Exec(ctx, tx)
					}
					if err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			return retrieve(ctx, open(ctx), dev)
		}

		readCfg := func(chs ...v3.ReadChannelVariant) v3.ReadConfig {
			c := v3.ReadConfig{}
			for _, ch := range chs {
				c.Channels = append(c.Channels, v3.ReadChannel{Variant: ch})
			}
			return c
		}

		base := func(address uint16) v3.BaseReadChannel {
			return v3.BaseReadChannel{Key: uuid.New().String(), Address: address}
		}

		It("Should move each kind of read and write", func(ctx SpecContext) {
			s := bind(ctx,
				map[string]any{
					"coil-input-1":                     flag.Key(),
					"holding-register-input-4-float32": temp.Key(),
				},
				map[string]any{"holding-register-bit-output-9-3": valve.Key()},
			)
			Expect(s.Reads).To(ConsistOf(
				server.Read{
					Key: flag.Key().String(),
					Location: server.Location{Variant: server.CoilLocation{
						BaseLocation: server.BaseLocation{Address: 1},
					}},
					Channel: flag.Key(),
				},
				server.Read{
					Key: temp.Key().String(),
					Location: server.Location{Variant: server.HoldingRegisterLocation{
						BaseLocation: server.BaseLocation{Address: 4},
						Value: server.Value{Variant: server.WholeValue{
							Number: server.Number{
								DataType: telem.NumericDataTypeFloat32,
							},
						}},
					}},
					Channel: temp.Key(),
				},
			))
			Expect(s.Writes).To(ConsistOf(server.Write{
				Key: valve.Key().String(),
				Location: server.WriteLocation{
					Variant: server.HoldingRegisterWriteLocation{
						BaseLocation: server.BaseLocation{Address: 9},
						Value: server.WriteValue{Variant: server.BitWriteValue{
							RegisterBit: server.RegisterBit{Bit: 3},
						}},
					},
				},
				Channel: valve.Key(),
			}))
		})

		It("Should drop the index that the device properties name", func(
			ctx SpecContext,
		) {
			other := svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			moved := svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &moved)
			})).To(Succeed())
			s := bind(ctx, map[string]any{
				"coil-input-1":                     flag.Key(),
				"holding-register-input-4-float32": moved.Key(),
			}, nil)
			Expect(s.Reads).To(ConsistOf(
				HaveField("Channel", flag.Key()),
				HaveField("Channel", moved.Key()),
			))
		})

		It("Should give a key with no data type the data type of its channel", func(
			ctx SpecContext,
		) {
			s := bind(
				ctx,
				nil,
				map[string]any{"holding-register_output-2": valve.Key()},
			)
			w := variant[server.HoldingRegisterWriteLocation](
				s.Writes[0].Location.Variant,
			)
			v := variant[server.WholeWriteValue](w.Value.Variant)
			Expect(v.DataType).To(Equal(telem.NumericDataTypeUint16))
		})

		It("Should give an untyped write key the data type of its task channel",
			func(ctx SpecContext) {
				write := modbus.WriteConfig{Channels: []modbus.WriteChannel{{
					Variant: modbus.HoldingRegisterWriteChannel{
						BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 2},
						RegisterValue: modbus.RegisterValue{
							DataType:     telem.Float32T,
							BytesSwapped: new(true),
						},
					},
				}}}
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2": valve.Key()},
					write,
				)
				w := variant[server.HoldingRegisterWriteLocation](
					s.Writes[0].Location.Variant,
				)
				v := variant[server.WholeWriteValue](w.Value.Variant)
				Expect(v.DataType).To(Equal(telem.NumericDataTypeFloat32))
				Expect(v.BytesSwapped).To(Equal(new(true)))
			},
		)

		It("Should give an untyped read key the data type of its task channel",
			func(ctx SpecContext) {
				s := bind(ctx,
					map[string]any{"register-input-4": temp.Key()},
					nil,
					readCfg(v3.InputRegisterReadChannel{
						BaseReadChannel: base(4),
						DataType:        telem.Uint16T,
					}),
				)
				r := variant[server.InputRegisterLocation](s.Reads[0].Location.Variant)
				v := variant[server.WholeValue](r.Value.Variant)
				Expect(v.DataType).To(Equal(telem.NumericDataTypeUint16))
			},
		)

		It("Should prefer the key with a data type for one location", func(
			ctx SpecContext,
		) {
			other := svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint16T,
				Virtual:  true,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			s := bind(ctx, nil, map[string]any{
				"holding-register-output-2":        valve.Key(),
				"holding-register-output-2-uint16": other.Key(),
			})
			Expect(s.Writes).To(HaveLen(1))
			Expect(s.Writes[0].Channel).To(Equal(other.Key()))
		})

		It("Should keep the write key whose data type its task channel names", func(
			ctx SpecContext,
		) {
			other := svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			write := modbus.WriteConfig{Channels: []modbus.WriteChannel{{
				Variant: modbus.HoldingRegisterWriteChannel{
					BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 2},
					RegisterValue:    modbus.RegisterValue{DataType: telem.Float32T},
				},
			}}}
			s := bind(ctx, nil, map[string]any{
				"holding-register-output-2":         valve.Key(),
				"holding-register-output-2-float32": other.Key(),
			}, write)
			Expect(s.Writes).To(HaveLen(1))
			Expect(s.Writes[0].Channel).To(Equal(other.Key()))
		})

		It("Should keep the write key of an enabled task channel over a disabled one",
			func(ctx SpecContext) {
				other := svcchannel.Channel{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				wc := func(dt telem.DataType, disabled bool) modbus.WriteChannel {
					return modbus.WriteChannel{
						Variant: modbus.HoldingRegisterWriteChannel{
							BaseWriteChannel: modbus.BaseWriteChannel{
								Key:      "a",
								Address:  2,
								Disabled: disabled,
							},
							RegisterValue: modbus.RegisterValue{DataType: dt},
						},
					}
				}
				write := modbus.WriteConfig{Channels: []modbus.WriteChannel{
					wc(telem.Uint16T, false),
					wc(telem.Float32T, true),
				}}
				s := bind(ctx, nil, map[string]any{
					"holding-register-output-2-float32": other.Key(),
					"holding-register-output-2-uint16":  valve.Key(),
				}, write)
				Expect(s.Writes).To(HaveLen(1))
				Expect(s.Writes[0].Channel).To(Equal(valve.Key()))
			},
		)

		It("Should keep the bit write key of an enabled task channel over a whole one "+
			"of a disabled task channel", func(ctx SpecContext) {
			write := modbus.WriteConfig{Channels: []modbus.WriteChannel{
				{Variant: modbus.HoldingRegisterBitWriteChannel{
					BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 2},
					RegisterBit:      modbus.RegisterBit{Bit: 3},
				}},
				{Variant: modbus.HoldingRegisterWriteChannel{
					BaseWriteChannel: modbus.BaseWriteChannel{
						Key:      "b",
						Address:  2,
						Disabled: true,
					},
					RegisterValue: modbus.RegisterValue{DataType: telem.Uint16T},
				}},
			}}
			s := bind(ctx, nil, map[string]any{
				"holding-register-bit-output-2-3":  flag.Key(),
				"holding-register-output-2-uint16": valve.Key(),
			}, write)
			Expect(s.Writes).To(HaveLen(1))
			Expect(s.Writes[0].Channel).To(Equal(flag.Key()))
		})

		It("Should apply the write key of a task channel before one it overlaps", func(
			ctx SpecContext,
		) {
			other := svcchannel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			write := modbus.WriteConfig{Channels: []modbus.WriteChannel{{
				Variant: modbus.HoldingRegisterWriteChannel{
					BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 3},
					RegisterValue:    modbus.RegisterValue{DataType: telem.Float32T},
				},
			}}}
			s := bind(ctx, nil, map[string]any{
				"holding-register-output-2-float32": valve.Key(),
				"holding-register-output-3-float32": other.Key(),
			}, write)
			Expect(s.Writes).To(HaveLen(1))
			Expect(s.Writes[0].Channel).To(Equal(other.Key()))
		})

		Describe("Inline task configs", func() {
			migrateTasks := func(ctx SpecContext, more ...gorp.Migration) {
				GinkgoHelper()
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:        cdb,
					Namespace: "Task",
					Migrations: append(taskversions.NewInlineMigrations(
						taskversions.MigrationsConfig{Status: statuses},
					), more...),
				})).To(Succeed())
			}

			inline := func(typ string, ch map[string]any) taskv2.Task {
				ch["key"], ch["enabled"] = "a", true
				return taskv2.Task{
					Name:   "Pump",
					Type:   typ,
					Config: msgpack.EncodedJSON{"channels": []any{ch}},
				}
			}

			valveWrite := func() taskv2.Task {
				return inline("modbus_write", map[string]any{
					"type":      "holding_register_output",
					"address":   2,
					"dataType":  "uint16",
					"swapBytes": true,
					"channel":   valve.Key(),
				})
			}

			bytesSwapped := func(s server.Server) *bool {
				GinkgoHelper()
				w := variant[server.HoldingRegisterWriteLocation](
					s.Writes[0].Location.Variant,
				)
				return variant[server.WholeWriteValue](w.Value.Variant).BytesSwapped
			}

			It("Should take the swaps of a read config that a task holds", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx)
				s := bind(ctx,
					map[string]any{"register-input-4-float32": temp.Key()},
					nil,
					inline("modbus_read", map[string]any{
						"type":      "register_input",
						"address":   4,
						"dataType":  "float32",
						"swapWords": true,
						"channel":   temp.Key(),
					}),
				)
				r := variant[server.InputRegisterLocation](s.Reads[0].Location.Variant)
				v := variant[server.WholeValue](r.Value.Variant)
				Expect(v.WordsSwapped).To(Equal(new(true)))
			})

			It("Should take the swaps of a write config that a task holds", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx)
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2-uint16": valve.Key()},
					valveWrite(),
				)
				Expect(bytesSwapped(s)).To(Equal(new(true)))
			})

			It("Should read no task once the snapshots are deleted", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx, migrate.New(
					taskv4.SnapshotMigrationKey,
					func(context.Context, gorp.Tx, alamos.Instrumentation) error {
						return nil
					},
				))
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2-uint16": valve.Key()},
					valveWrite(),
				)
				Expect(bytesSwapped(s)).To(BeNil())
			})

			It("Should skip the inline config of a snapshot", func(ctx SpecContext) {
				migrateTasks(ctx)
				snap := valveWrite()
				snap.Snapshot = true
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2-uint16": valve.Key()},
					snap,
				)
				Expect(bytesSwapped(s)).To(BeNil())
			})

			swappedWrite := func(key uuid.UUID) modbus.WriteConfig {
				return modbus.WriteConfig{Channels: []modbus.WriteChannel{{
					Variant: modbus.HoldingRegisterWriteChannel{
						BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 2},
						RegisterValue: modbus.RegisterValue{
							DataType:     telem.Uint16T,
							BytesSwapped: new(true),
						},
					},
				}}, Key: key}
			}

			It("Should skip the config record of a snapshot", func(ctx SpecContext) {
				migrateTasks(ctx)
				key := uuid.New()
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2-uint16": valve.Key()},
					swappedWrite(key),
					taskv2.Task{
						Key:      key,
						Name:     "Valve",
						Type:     "modbus_write",
						Snapshot: true,
					},
				)
				Expect(bytesSwapped(s)).To(BeNil())
			})

			It("Should skip the config record of a snapshot with a range", func(
				ctx SpecContext,
			) {
				migrateTasks(ctx, migrate.New(
					taskv3.Migration.Key(),
					func(context.Context, gorp.Tx, alamos.Instrumentation) error {
						return nil
					},
				))
				key := uuid.New()
				s := bind(ctx,
					nil,
					map[string]any{"holding-register-output-2-uint16": valve.Key()},
					swappedWrite(key),
					taskv3.Task{
						Key:      key,
						Name:     "Valve",
						Type:     "modbus_write",
						Snapshot: true,
					},
				)
				Expect(bytesSwapped(s)).To(BeNil())
			})
		})

		It("Should require a channel service when it moves legacy devices", func(
			ctx SpecContext,
		) {
			Expect(modbus.OpenService(ctx, modbus.ServiceConfig{
				DB:     cdb,
				Status: statuses,
				Legacy: devices,
				Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb})),
			})).Error().To(MatchError(ContainSubstring("channel")))
		})

		It("Should take the swaps of its task channel", func(ctx SpecContext) {
			s := bind(ctx,
				map[string]any{"register-input-4-float32": temp.Key()},
				nil,
				readCfg(v3.InputRegisterReadChannel{
					BaseReadChannel: base(4),
					DataType:        telem.Float32T,
					WordsSwapped:    new(true),
				}),
			)
			r := variant[server.InputRegisterLocation](s.Reads[0].Location.Variant)
			v := variant[server.WholeValue](r.Value.Variant)
			Expect(v.WordsSwapped).To(Equal(new(true)))
			Expect(v.BytesSwapped).To(BeNil())
		})

		It("Should take the swaps of a write task channel", func(ctx SpecContext) {
			write := modbus.WriteConfig{Channels: []modbus.WriteChannel{{
				Variant: modbus.HoldingRegisterWriteChannel{
					BaseWriteChannel: modbus.BaseWriteChannel{Key: "a", Address: 2},
					RegisterValue: modbus.RegisterValue{
						DataType:     telem.Uint16T,
						BytesSwapped: new(true),
					},
				},
			}}}
			s := bind(ctx,
				nil,
				map[string]any{"holding-register-output-2-uint16": valve.Key()},
				write,
			)
			w := variant[server.HoldingRegisterWriteLocation](
				s.Writes[0].Location.Variant,
			)
			v := variant[server.WholeWriteValue](w.Value.Variant)
			Expect(v.BytesSwapped).To(Equal(new(true)))
			Expect(v.WordsSwapped).To(BeNil())
		})

		DescribeTable("Should take the length of a string from its task channel", func(
			ctx SpecContext,
			disabled bool,
		) {
			ch := v3.HoldingRegisterStringReadChannel{
				BaseReadChannel: base(6),
				Length:          8,
			}
			ch.Disabled = disabled
			s := bind(ctx,
				map[string]any{"holding-register-input-6-string": text.Key()},
				nil,
				readCfg(ch),
			)
			r := variant[server.HoldingRegisterLocation](s.Reads[0].Location.Variant)
			Expect(r.Value.Variant).To(Equal(server.StringValue{Length: 8}))
		},
			Entry("that is enabled", false),
			Entry("that is disabled", true),
		)

		It("Should keep a read of a virtual channel", func(ctx SpecContext) {
			s := bind(ctx, map[string]any{"coil-input-1": valve.Key()}, nil)
			Expect(s.Reads).To(ConsistOf(server.Read{
				Key: valve.Key().String(),
				Location: server.Location{Variant: server.CoilLocation{
					BaseLocation: server.BaseLocation{Address: 1},
				}},
				Channel: valve.Key(),
			}))
		})

		DescribeTable(
			"Should drop a binding",
			func(
				ctx SpecContext,
				read func() map[string]any,
				cfgs ...any,
			) {
				s := bind(ctx, read(), nil, cfgs...)
				Expect(s.Reads).To(BeEmpty())
			},
			Entry("whose key does not parse", func() map[string]any {
				return map[string]any{"coil-input-x": flag.Key()}
			}),
			Entry("to a missing channel", func() map[string]any {
				return map[string]any{"coil-input-1": 999999}
			}),
			Entry("for a string with no task channel", func() map[string]any {
				return map[string]any{"holding-register-input-1-string": flag.Key()}
			}),
			Entry(
				"with no data type to a channel that does not hold numbers",
				func() map[string]any {
					return map[string]any{"holding-register-input-6": text.Key()}
				},
			),
		)

		It("Should drop a value whose task channels disagree", func(ctx SpecContext) {
			value := func(swapped bool) v3.HoldingRegisterReadChannel {
				return v3.HoldingRegisterReadChannel{
					BaseReadChannel: base(4),
					DataType:        telem.Float32T,
					BytesSwapped:    new(swapped),
				}
			}
			s := bind(ctx,
				map[string]any{"holding-register-input-4-float32": temp.Key()},
				nil,
				readCfg(value(true)),
				readCfg(value(false)),
			)
			Expect(s.Reads).To(BeEmpty())
		})

		It("Should prefer an enabled task channel over a disabled one", func(
			ctx SpecContext,
		) {
			stale := v3.HoldingRegisterReadChannel{
				BaseReadChannel: base(4),
				DataType:        telem.Float32T,
				BytesSwapped:    new(false),
			}
			stale.Disabled = true
			live := stale
			live.Disabled = false
			live.BytesSwapped = new(true)
			s := bind(ctx,
				map[string]any{"holding-register-input-4-float32": temp.Key()},
				nil,
				readCfg(stale),
				readCfg(live),
			)
			r := variant[server.HoldingRegisterLocation](s.Reads[0].Location.Variant)
			v := variant[server.WholeValue](r.Value.Variant)
			Expect(v.BytesSwapped).To(Equal(new(true)))
		})

		It("Should take the swaps of a disabled task channel", func(ctx SpecContext) {
			ch := v3.InputRegisterReadChannel{
				BaseReadChannel: base(4),
				DataType:        telem.Float32T,
				WordsSwapped:    new(true),
			}
			ch.Disabled = true
			s := bind(ctx,
				map[string]any{"register-input-4-float32": temp.Key()},
				nil,
				readCfg(ch),
			)
			r := variant[server.InputRegisterLocation](s.Reads[0].Location.Variant)
			v := variant[server.WholeValue](r.Value.Variant)
			Expect(v.WordsSwapped).To(Equal(new(true)))
		})

		Describe("Before the config tables migrate", func() {
			BeforeEach(func() { released = false })

			It("Should migrate an old read config before it moves", func(
				ctx SpecContext,
			) {
				dev := create(ctx, "Modbus", map[string]any{
					"connection": map[string]any{"host": "10.0.0.5", "port": 502},
					"read": map[string]any{"channels": map[string]any{
						"holding-register-input-6-string": text.Key(),
					}},
				})
				old := v1.ReadConfig{
					Device: dev.Key,
					Channels: []v1.ReadChannel{{Variant: v1.HoldingRegisterReadChannel{
						BaseReadChannel: v1.BaseReadChannel{Key: "a", Address: 6},
						RegisterValue: v1.RegisterValue{
							DataType:     "string",
							BytesSwapped: true,
						},
						StringLength: 8,
					}}},

					Key: uuid.New(),
				}
				Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.NewCreate[uuid.UUID, *v1.ReadConfig]().
						Entry(&old).Exec(ctx, tx)
				})).To(Succeed())
				s := retrieve(ctx, open(ctx), dev)
				r := variant[server.HoldingRegisterLocation](
					s.Reads[0].Location.Variant,
				)
				Expect(r.Value.Variant).To(Equal(server.StringValue{
					Length:       8,
					BytesSwapped: new(true),
				}))
			})
		})

		It("Should drop a second binding to one channel", func(ctx SpecContext) {
			s := bind(ctx, map[string]any{
				"coil-input-1": flag.Key(),
				"coil-input-2": flag.Key(),
			}, nil)
			Expect(s.Reads).To(HaveLen(1))
		})
	})

	Describe("Task configs", func() {
		storeWrite := func(ctx SpecContext, dev device.Key) uuid.UUID {
			GinkgoHelper()
			var old v3.WriteConfig
			old.Key, old.Device = uuid.New(), dev
			Expect(gorp.NewCreate[uuid.UUID, *v3.WriteConfig]().
				Entry(&old).
				Exec(ctx, cdb)).To(Succeed())
			return old.Key
		}

		It("Should key a stored config by the server that its device moves to", func(
			ctx SpecContext,
		) {
			dev := create(ctx, "Modbus", map[string]any{
				"connection": map[string]any{"host": "10.0.0.5", "port": 502},
			})
			key := storeWrite(ctx, dev.Key)
			svc := open(ctx)
			Expect(MustSucceed(svc.Write.Read(ctx, cdb, key))["device"]).
				To(Equal(device.TypedKey(dev.Key).String()))
		})

		It("Should clear the server of a stored config whose device did not move", func(
			ctx SpecContext,
		) {
			bad := create(ctx, "Modbus", map[string]any{
				"connection": map[string]any{"host": "", "port": 502},
			})
			droppedKey := storeWrite(ctx, bad.Key)
			missingKey := storeWrite(ctx, "missing")
			svc := open(ctx)
			Expect(MustSucceed(svc.Write.Read(ctx, cdb, droppedKey))["device"]).
				To(BeNil())
			Expect(MustSucceed(svc.Write.Read(ctx, cdb, missingKey))["device"]).
				To(BeNil())
		})

		DescribeTable("Should refuse to delete a moved server that a task config uses",
			func(ctx SpecContext, store func(*modbus.Service) config.Store) {
				dev := create(ctx, "Modbus", map[string]any{
					"connection": map[string]any{"host": "10.0.0.5", "port": 502},
				})
				svc := open(ctx)
				key := device.TypedKey(dev.Key)
				tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
					DB:     cdb,
					Status: statuses,
					Rack:   racks,
					Device: devices,
					Stores: svc.Stores(),
				}))
				MustSucceed(tasks.Create(ctx, store(svc), msgpack.EncodedJSON{
					"device": key.String(),
				}))
				Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Servers.NewWriter(tx).Delete(ctx, key)
				})).To(MatchError(validate.ErrValidation))
				Expect(svc.Servers.NewRetrieve().
					Where(server.MatchKeys(key)).
					Exists(ctx, cdb)).To(BeTrue())
			},
			Entry("read", func(s *modbus.Service) config.Store { return s.Read }),
			Entry("write", func(s *modbus.Service) config.Store { return s.Write }),
		)
	})

	It("Should skip devices of other makes", func(ctx SpecContext) {
		other := create(ctx, "NI", map[string]any{})
		open(ctx)
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](other.Key)).
			Exists(ctx, cdb)).To(BeTrue())
	})
})
