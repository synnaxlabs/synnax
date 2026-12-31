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
	"github.com/synnaxlabs/gorp"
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

	Describe("Before the config tables migrate", func() {
		BeforeEach(func() { released = false })

		It("Should migrate an old read config before it fills its channels", func(
			ctx SpecContext,
		) {
			text := svcchannel.Channel{
				Handle:     channeltestutil.UniqueChannelName(),
				DataType: telem.StringT,
			}
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &text)
			})).To(Succeed())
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
			open(ctx)
			c := &modbus.ReadConfig{}
			Expect(gorp.NewRetrieve[uuid.UUID, *modbus.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *modbus.ReadConfig](old.Key)).
				Entry(&c).
				Exec(ctx, cdb)).To(Succeed())
			Expect(c.Channels).To(HaveLen(1))
			ch := variant[modbus.HoldingRegisterStringReadChannel](
				c.Channels[0].Variant,
			)
			Expect(ch.Channel).To(Equal(text.Key()))
			Expect(ch.Length).To(BeEquivalentTo(8))
			Expect(ch.BytesSwapped).To(Equal(new(true)))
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
