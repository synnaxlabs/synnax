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
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap/zapcore"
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
		channels *channel.Service
		groups   *group.Service
		scales   *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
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
		channels = openChannels(ctx, cdb, statuses, groups)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: cdb}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     cdb,
			Status: statuses,
		}))
	})

	open := func(ctx SpecContext) *ethercat.Service {
		GinkgoHelper()
		return MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:      cdb,
			Status:  statuses,
			Legacy:  devices,
			Channel: channels,
			Scale:   scales,
		}))
	}

	create := func(ctx SpecContext, mk string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "eth0",
			Make:       mk,
			Model:      "slave",
			Name:       "EL3104",
			Properties: props,
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	slaveOf := func(ctx SpecContext, svc *ethercat.Service, d device.Device) slave.Slave {
		GinkgoHelper()
		var s slave.Slave
		Expect(svc.Slaves.NewRetrieve().
			Where(slave.MatchKeys(device.TypedKey(d.Key))).
			Entry(&s).
			Exec(ctx, cdb)).To(Succeed())
		return s
	}

	// entryReports returns the text of each report of PDO entries that a move left out.
	entryReports := func(ctx SpecContext) []string {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, cdb)).To(Succeed())
		return lo.FilterMap(all, func(s status.Status[any], _ int) (string, bool) {
			return s.Description, s.Message == "Removed PDO entries in the update"
		})
	}

	masters := func(ctx SpecContext, svc *ethercat.Service) []master.Master {
		GinkgoHelper()
		var ms []master.Master
		Expect(svc.Masters.NewRetrieve().Entries(&ms).Exec(ctx, cdb)).To(Succeed())
		return ms
	}

	dropped := func(ctx SpecContext, d device.Device) {
		GinkgoHelper()
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](d.Key)).
			Exists(ctx, cdb)).To(BeFalse())
	}

	It("Should move the slaves of a network under one master in bus order", func(
		ctx SpecContext,
	) {
		second := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"position": 1,
		})
		first := create(ctx, "EtherCAT", map[string]any{
			"network":      "eth0",
			"position":     0,
			"network_name": "Ethernet 2",
			"serial":       7,
			"vendor_id":    2,
			"product_code": 3,
			"revision":     4,
		})
		svc := open(ctx)
		ms := masters(ctx, svc)
		Expect(ms).To(HaveLen(1))
		Expect(ms[0].Interface).To(Equal("eth0"))
		Expect(ms[0].Name).To(Equal("Ethernet 2"))
		Expect(ms[0].NetworkName).To(Equal("Ethernet 2"))
		Expect(ms[0].Rack).To(Equal(racks.EmbeddedKey))
		Expect(ms[0].Slaves).To(Equal([]uuid.UUID{
			device.TypedKey(first.Key),
			device.TypedKey(second.Key),
		}))
		s := slaveOf(ctx, svc, first)
		Expect(s.Master).To(Equal(ms[0].Key))
		Expect(s.Name).To(Equal("EL3104"))
		Expect(s.Serial).To(Equal(uint64(7)))
		Expect(s.VendorID).To(Equal(uint32(2)))
		Expect(s.ProductCode).To(Equal(uint32(3)))
		Expect(s.Revision).To(Equal(uint32(4)))
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	})

	DescribeTable(
		"Should name a master after a network name that breaks the rule of names",
		func(ctx SpecContext, networkName, name, kept string) {
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0", "network_name": networkName,
			})
			svc := open(ctx)
			ms := masters(ctx, svc)
			Expect(ms).To(HaveLen(1))
			Expect(ms[0].Name).To(Equal(name))
			Expect(ms[0].NetworkName).To(Equal(kept))
			Expect(slaveOf(ctx, svc, d).Master).To(Equal(ms[0].Key))
		},
		Entry("spaces at the ends", " Ethernet 2 ", "Ethernet 2", " Ethernet 2 "),
		Entry("only spaces", "  ", "eth0", ""),
	)

	setGroups := func(ctx SpecContext, devs ...device.Device) []group.Key {
		GinkgoHelper()
		keys := make([]group.Key, len(devs))
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			for i, d := range devs {
				g := group.Group{
					Name:   "Pumps " + strconv.Itoa(i),
					Parent: new(racks.EmbeddedKey.ResourceID()),
				}
				if err := groups.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				keys[i] = g.Key
				d.Group = &g.Key
				if err := gorp.WrapWriter[device.Key, *device.Device](tx).
					Set(ctx, &d); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		return keys
	}

	It("Should put a master in the group that all of its slaves share", func(
		ctx SpecContext,
	) {
		first := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		second := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"position": 1,
		})
		g := setGroups(ctx, first)[0]
		second.Group = &g
		Expect(gorp.WrapWriter[device.Key, *device.Device](cdb).Set(ctx, &second)).
			To(Succeed())
		svc := open(ctx)
		Expect(masters(ctx, svc)).To(ConsistOf(HaveField("Group", Equal(&g))))
	})

	It(
		"Should leave a master out of a group when its slaves sit in different ones",
		func(
			ctx SpecContext,
		) {
			first := create(ctx, "ethercat", map[string]any{"network": "eth0"})
			second := create(ctx, "ethercat", map[string]any{
				"network":  "eth0",
				"position": 1,
			})
			setGroups(ctx, first, second)
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				Instrumentation: ins,
				DB:              cdb,
				Status:          statuses,
				Legacy:          devices,
				Channel:         channels,
				Scale:           scales,
			}))
			Expect(masters(ctx, svc)).To(ConsistOf(HaveField("Group", BeNil())))
			left := logs.FilterMessage("an EtherCAT slave left its group because the " +
				"slaves of its network sit in different groups").All()
			Expect(left).To(HaveLen(2))
		},
	)

	It("Should name a master by its interface without a network name", func(
		ctx SpecContext,
	) {
		create(ctx, "ethercat", map[string]any{"network": "eth0"})
		create(ctx, "ethercat", map[string]any{"network": "igh:0"})
		ms := masters(ctx, open(ctx))
		Expect(ms).To(ConsistOf(
			HaveField("Name", "eth0"),
			HaveField("Name", "igh:0"),
		))
	})

	It("Should number the masters of two racks that have one interface", func(
		ctx SpecContext,
	) {
		other := rack.Rack{Name: "Other"}
		create(ctx, "ethercat", map[string]any{"network": "eth0"})
		d := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			if err := racks.NewWriter(tx).Create(ctx, &other); err != nil {
				return err
			}
			d.Rack = other.Key
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &d)
		})).To(Succeed())
		Expect(masters(ctx, open(ctx))).To(ConsistOf(
			SatisfyAll(
				HaveField("Rack", racks.EmbeddedKey),
				HaveField("Name", "eth0"),
			),
			SatisfyAll(HaveField("Rack", other.Key), HaveField("Name", "eth0 (1)")),
		))
	})

	It("Should move the flags of a slave", func(ctx SpecContext) {
		off := create(ctx, "ethercat", map[string]any{
			"network":     "eth0",
			"enabled":     false,
			"switched_at": 42,
			"identifier":  "x",
		})
		on := create(ctx, "ethercat", map[string]any{
			"network":    "eth0",
			"position":   1,
			"identifier": "pump_1",
		})
		svc := open(ctx)
		s := slaveOf(ctx, svc, off)
		Expect(s.Disabled).To(BeTrue())
		Expect(s.SwitchedAt).To(Equal(new(telem.TimeStamp(42))))
		Expect(s.Identifier).To(BeEmpty())
		s = slaveOf(ctx, svc, on)
		Expect(s.Disabled).To(BeFalse())
		Expect(s.SwitchedAt).To(BeNil())
		Expect(s.Identifier).To(Equal("pump_1"))
	})

	It("Should move the catalog settings of a slave", func(ctx SpecContext) {
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"settings": map[string]any{
				"device": []any{},
				"channels": []any{map[string]any{
					"entries": []any{map[string]any{
						"index":     0x6000,
						"sub_index": 2,
						"calibration": map[string]any{
							"data_type":        "int32",
							"index":            0x8040,
							"gain_sub_index":   0x15,
							"offset_sub_index": 0x14,
							"divisor":          1,
						},
					}},
					"settings": []any{},
					"requires": []any{},
				}},
				"mode": map[string]any{
					"index":     0x8000,
					"sub_index": 7,
					"value":     1,
					"shared":    true,
					"bus":       2,
					"switch": []any{map[string]any{
						"index":     0x8000,
						"sub_index": 7,
						"data_type": "uint16",
						"value":     0,
					}},
				},
			},
		})
		s := slaveOf(ctx, open(ctx), d)
		Expect(s.Settings).ToNot(BeNil())
		Expect(s.Settings.Channels).To(HaveLen(1))
		entry := s.Settings.Channels[0].Entries[0]
		Expect(entry.Index).To(Equal(uint16(0x6000)))
		Expect(entry.Calibration).ToNot(BeNil())
		Expect(entry.Calibration.GainSubIndex).To(Equal(uint8(0x15)))
		Expect(s.Settings.Mode).ToNot(BeNil())
		Expect(s.Settings.Mode.Shared).To(BeTrue())
		Expect(s.Settings.Mode.Bus).To(Equal(new(uint8(2))))
		Expect(s.Settings.Mode.Switch).To(HaveLen(1))
	})

	It("Should move catalog settings whose op mode holds zero cycles", func(
		ctx SpecContext,
	) {
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"settings": map[string]any{
				"device":   []any{},
				"channels": []any{},
				"mode": map[string]any{
					"index":     0x8000,
					"sub_index": 7,
					"value":     1,
					"switch":    []any{},
					"op_mode": map[string]any{
						"index":           1,
						"assign_activate": 0x300,
						"sync0_cycle":     0,
						"sync1_cycle":     0,
					},
				},
			},
		})
		s := slaveOf(ctx, open(ctx), d)
		Expect(s.Settings).ToNot(BeNil())
		Expect(s.Settings.Mode.OpMode).ToNot(BeNil())
		Expect(s.Settings.Mode.OpMode.AssignActivate).To(Equal(uint16(0x300)))
		Expect(s.Settings.Mode.OpMode.Sync0Cycle).To(BeNil())
		Expect(s.Settings.Mode.OpMode.Sync1Cycle).To(BeNil())
	})

	It("Should drop catalog settings that are invalid", func(ctx SpecContext) {
		bad := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"settings": map[string]any{"mode": map[string]any{"bus": 3}},
		})
		garbled := create(ctx, "ethercat", map[string]any{
			"network":  "eth0",
			"position": 1,
			"settings": "not settings",
		})
		svc := open(ctx)
		Expect(slaveOf(ctx, svc, bad).Settings).To(BeNil())
		Expect(slaveOf(ctx, svc, garbled).Settings).To(BeNil())
	})

	It("Should drop each entry outside the PDO range of its direction", func(
		ctx SpecContext,
	) {
		entry := func(pdo int, pdoName string) map[string]any {
			return map[string]any{
				"name":       "Value",
				"pdo_name":   pdoName,
				"pdo_index":  pdo,
				"index":      0x6000,
				"sub_index":  1,
				"bit_length": 16,
				"data_type":  "int16",
			}
		}
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"pdos": map[string]any{
				"inputs":  []any{entry(0x1A00, "Channel 1"), entry(0x1600, "")},
				"outputs": []any{entry(0x1600, ""), entry(0, "")},
			},
		})
		s := slaveOf(ctx, open(ctx), d)
		Expect(s.PDOs.Inputs).To(HaveLen(1))
		Expect(s.PDOs.Inputs[0].PDOName).To(Equal(new("Channel 1")))
		Expect(s.PDOs.Outputs).To(HaveLen(1))
		Expect(s.PDOs.Outputs[0].PDOName).To(BeNil())
		Expect(entryReports(ctx)).To(HaveExactElements(
			HaveSuffix("left them out: `Value 0x6000:01`, `Value 0x6000:01`."),
		))
	})

	It("Should keep a serial number wider than 32 bits", func(ctx SpecContext) {
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"serial":  1 << 40,
		})
		Expect(slaveOf(ctx, open(ctx), d).Serial).To(Equal(uint64(1 << 40)))
	})

	It("Should clear a serial number that the slave table cannot hold", func(
		ctx SpecContext,
	) {
		negative := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"serial":  -1,
		})
		wide := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"serial":  1 << 53,
		})
		svc := open(ctx)
		Expect(slaveOf(ctx, svc, negative).Serial).To(BeZero())
		Expect(slaveOf(ctx, svc, wide).Serial).To(BeZero())
	})

	It("Should order slaves with one position by key", func(ctx SpecContext) {
		a := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		b := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		keys := []uuid.UUID{device.TypedKey(a.Key), device.TypedKey(b.Key)}
		if b.Key < a.Key {
			keys[0], keys[1] = keys[1], keys[0]
		}
		Expect(masters(ctx, open(ctx))[0].Slaves).To(Equal(keys))
	})

	It("Should carry the status of a slave", func(ctx SpecContext) {
		d := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		prev := legacydevicev2.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Connected",
		}
		Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
		})).To(Succeed())
		open(ctx)
		var got slave.Status
		Expect(statuses.NewRetrieve[slave.StatusDetails]().
			Where(status.MatchOwners[slave.StatusDetails](
				slave.ResourceID(device.TypedKey(d.Key)),
			)).
			Entry(&got).
			Exec(ctx, cdb)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Connected"))
	})

	It("Should drop a slave whose properties do not decode", func(
		ctx SpecContext,
	) {
		d := create(ctx, "ethercat", map[string]any{"serial": "7"})
		svc := open(ctx)
		dropped(ctx, d)
		Expect(svc.Slaves.NewRetrieve().Count(ctx, cdb)).To(BeZero())
		Expect(devices.NewRetrieve().Count(ctx, cdb)).To(BeZero())
	})

	DescribeTable(
		"Should keep a slave with no usable network under a master with no network",
		func(ctx SpecContext, network string, serial int, next string) {
			d := create(ctx, "ethercat", map[string]any{
				"network":      network,
				"position":     1,
				"serial":       serial,
				"vendor_id":    2,
				"product_code": 3,
			})
			onNetwork := create(ctx, "ethercat", map[string]any{
				"network": "eth0", "position": 1,
			})
			svc := open(ctx)
			s := slaveOf(ctx, svc, d)
			Expect(s.Name).To(Equal(d.Name + " (1)"))
			Expect(slaveOf(ctx, svc, onNetwork)).To(SatisfyAll(
				HaveField("Name", onNetwork.Name),
				HaveField("Master", Not(Equal(s.Master))),
			))
			var mst master.Master
			Expect(svc.Masters.NewRetrieve().
				Where(master.MatchKeys(s.Master)).
				Entry(&mst).
				Exec(ctx, cdb)).To(Succeed())
			Expect(mst.Name).To(Equal("No network"))
			Expect(mst.Interface).To(Equal("none"))
			Expect(mst.Slaves).To(Equal([]uuid.UUID{s.Key}))
			var all []status.Status[any]
			Expect(statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, cdb)).
				To(Succeed())
			Expect(lo.Filter(all, func(s status.Status[any], _ int) bool {
				return s.Message == "No network interface"
			})).To(HaveExactElements(And(
				HaveField("Name", s.Name),
				HaveField("Owner", BeNil()),
				HaveField("Description", ContainSubstring(next)),
			)))
		},
		Entry("with a serial number", "", 77, "moves to its network by itself"),
		Entry("with no serial number", "", 0, "select the found device in each task"),
		Entry("with a name that is no interface", "not an interface", 77, "by itself"),
	)

	It("Should keep a slave without its entries of no bits", func(ctx SpecContext) {
		entry := func(pdo, index, bits int) map[string]any {
			return map[string]any{
				"name": "Value", "pdo_index": pdo, "index": index, "bit_length": bits,
			}
		}
		d := create(ctx, "ethercat", map[string]any{
			"network": "eth0",
			"pdos": map[string]any{
				"inputs":  []any{entry(0x1A00, 0x6000, 0), entry(0x1A00, 0x6001, 16)},
				"outputs": []any{entry(0x1600, 0x7000, 0), entry(0x1600, 0x7001, 16)},
			},
		})
		s := slaveOf(ctx, open(ctx), d)
		Expect(s.PDOs.Inputs).To(HaveExactElements(HaveField("Index", uint16(0x6001))))
		Expect(s.PDOs.Outputs).To(HaveExactElements(HaveField("Index", uint16(0x7001))))
		Expect(entryReports(ctx)).To(HaveExactElements(
			HaveSuffix("left them out: `Value 0x6000:00`, `Value 0x7000:00`."),
		))
	})

	It("Should drop an invalid slave and leave it out of its master", func(
		ctx SpecContext,
	) {
		good := create(ctx, "ethercat", map[string]any{"network": "eth0"})
		bad := create(ctx, "ethercat", map[string]any{"network": "eth0", "position": 1})
		bad.Name = ""
		Expect(gorp.WrapWriter[device.Key, *device.Device](cdb).Set(ctx, &bad)).
			To(Succeed())
		svc := open(ctx)
		dropped(ctx, bad)
		ms := masters(ctx, svc)
		Expect(ms).To(HaveLen(1))
		Expect(ms[0].Slaves).To(Equal([]uuid.UUID{device.TypedKey(good.Key)}))
	})

	It("Should leave devices of other makes", func(ctx SpecContext) {
		other := create(ctx, "NI", map[string]any{})
		open(ctx)
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device](other.Key)).
			Exists(ctx, cdb)).To(BeTrue())
	})

	Describe("The scales of a stored read config", func() {
		entry := func(
			key string,
			ch channel.Key,
			old taskv2.ScaleVariant,
		) v3.ReadChannel {
			return v3.ReadChannel{Variant: v3.EntryReadChannel{
				BaseReadChannel: v1.BaseReadChannel{Key: key, Channel: ch},
				Index:           0x6000,
				DataType:        "int16",
				Scale:           taskv2.Scale{Variant: old},
			}}
		}
		// move stores a read config with chs as a 0.62 Core did, opens the service,
		// moves the scales of the config as the Core does once the tasks open, and
		// returns the channels of the config by key.
		move := func(
			ctx context.Context,
			chs ...v3.ReadChannel,
		) map[string]ethercat.EntryReadChannel {
			GinkgoHelper()
			cfg := v3.ReadConfig{Key: uuid.New(), Channels: chs}
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        cdb,
				Namespace: types.Name[*v3.ReadConfig](),
				Migrations: []gorp.Migration{
					v2.NewReadMigration(func(
						context.Context, gorp.Snapshot, []string,
					) (map[string]v2.Slave, error) {
						return nil, nil
					}),
					v3.ReadMigration,
				},
			})).To(Succeed())
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[uuid.UUID, *v3.ReadConfig]().Entry(&cfg).
					Exec(ctx, tx)
			})).To(Succeed())
			svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
				DB:      cdb,
				Status:  statuses,
				Legacy:  devices,
				Channel: channels,
				Scale:   scales,
			}))
			Expect(cdb.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ScaleMigration(func(
					_ context.Context, _ gorp.Tx, keys []uuid.UUID,
				) (map[uuid.UUID]string, error) {
					Expect(keys).To(Equal([]uuid.UUID{cfg.Key}))
					return map[uuid.UUID]string{cfg.Key: "Stand"}, nil
				}).Run(ctx, tx, alamos.Instrumentation{})
			})).To(Succeed())
			var got ethercat.ReadConfig
			Expect(gorp.BindValue(
				gorp.NewRetrieve[uuid.UUID, *ethercat.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *ethercat.ReadConfig](cfg.Key)),
				&got,
			).Exec(ctx, cdb)).To(Succeed())
			Expect(got.Inline).To(BeNil())
			byKey := make(map[string]ethercat.EntryReadChannel, len(got.Channels))
			for _, ch := range got.Channels {
				v := variant[ethercat.EntryReadChannel](ch.Variant)
				byKey[v.Key] = v
			}
			return byKey
		}
		stored := func(ctx context.Context) []scale.Scale {
			GinkgoHelper()
			var found []scale.Scale
			Expect(scales.NewRetrieve().Entries(&found).Exec(ctx, cdb)).To(Succeed())
			return found
		}

		DescribeTable("Should become a record named after the channel",
			func(
				ctx SpecContext,
				old taskv2.ScaleVariant,
				expected curve.CurveVariant,
			) {
				key := MustSucceed(
					channeltestutil.CreateVirtual(ctx, cdb, channels, 1),
				)[0]
				var named channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(key)).
					Entry(&named).
					Exec(ctx, cdb)).To(Succeed())
				got := move(ctx, entry("a", key, old))
				found := stored(ctx)
				Expect(found).To(HaveLen(1))
				Expect(found[0]).To(Equal(scale.Scale{
					Key:   found[0].Key,
					Name:  named.Name,
					Curve: curve.Curve{Variant: expected},
				}))
				Expect(got["a"].Scale).To(HaveValue(Equal(found[0].Key)))
				Expect(got["a"].Disabled).To(BeFalse())
			},
			Entry("a line",
				taskv2.LinearScale{Slope: 2.25, Offset: -1},
				curve.LinearCurve{Slope: 2.25, Offset: -1},
			),
			Entry("a map whose readings fall",
				taskv2.MapScale{PreScaledMin: 20, PreScaledMax: 4, ScaledMax: 500},
				curve.MapCurve{
					Raw:    spatial.ClosedBounds{Lower: 4, Upper: 20},
					Scaled: spatial.Endpoints{Lower: 500, Upper: 0},
				},
			),
			Entry("a table out of order",
				taskv2.TableScale{
					PreScaledVals: []float64{1, 0}, ScaledVals: []float64{10, 0},
				},
				curve.TableCurve{Breakpoints: []curve.Breakpoint{
					{Raw: 0, Scaled: 0}, {Raw: 1, Scaled: 10},
				}},
			),
			Entry("a polynomial",
				taskv2.PolynomialScale{Coeffs: []float64{1, 2}},
				curve.PolynomialCurve{Coeffs: []curve.Coefficient{1, 2}},
			),
		)

		It("Should disable a channel whose scale was not finished, and keep the rest",
			func(ctx SpecContext) {
				got := move(
					ctx,
					entry("open", 0, taskv2.PolynomialScale{}),
					entry("plain", 0, taskv2.NoneScale{}),
					entry("done", 0, taskv2.LinearScale{Slope: 2}),
				)
				Expect(got["open"].Disabled).To(BeTrue())
				Expect(got["open"].Scale).To(BeNil())
				Expect(got["plain"].Disabled).To(BeFalse())
				Expect(got["plain"].Scale).To(BeNil())
				Expect(got["done"].Disabled).To(BeFalse())
				Expect(stored(ctx)).To(HaveExactElements(SatisfyAll(
					HaveField("Key", HaveValue(Equal(*got["done"].Scale))),
					HaveField("Name", "Stand"),
				)))
			},
		)
	})

	Describe("Configuration", func() {
		entry := func(pdo, index int) map[string]any {
			return map[string]any{
				"name":       "Value",
				"pdo_index":  pdo,
				"index":      index,
				"sub_index":  1,
				"bit_length": 16,
				"data_type":  "int16",
			}
		}
		pdos := map[string]any{
			"inputs":  []any{entry(0x1A00, 0x6000)},
			"outputs": []any{entry(0x1600, 0x7000)},
		}

		It("Should move the op modes and the op mode choice", func(ctx SpecContext) {
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"op_modes": []any{
					map[string]any{"assign_activate": 0x300, "sync0_cycle": 1000000},
					map[string]any{"name": "FreeRun"},
				},
				"op_mode": map[string]any{
					"index":           0,
					"assign_activate": 0x300,
					"sync0_cycle":     500000,
				},
			})
			s := slaveOf(ctx, open(ctx), d)
			Expect(s.OpModes).To(HaveLen(2))
			Expect(s.OpModes[0].Name).To(BeNil())
			Expect(s.OpModes[0].Sync0Cycle).To(Equal(new(telem.Millisecond)))
			Expect(s.OpModes[1].Name).To(Equal(new("FreeRun")))
			Expect(s.OpModes[1].Sync0Cycle).To(BeNil())
			Expect(s.OpMode).To(Equal(&slave.OpModeChoice{
				AssignActivate: 0x300,
				Sync0Cycle:     new(500 * telem.Microsecond),
			}))
		})

		It(
			"Should drop an op mode choice with a negative cycle",
			func(ctx SpecContext) {
				d := create(ctx, "ethercat", map[string]any{
					"network": "eth0",
					"op_mode": map[string]any{"index": 0, "sync1_cycle": -1},
				})
				Expect(slaveOf(ctx, open(ctx), d).OpMode).To(BeNil())
			},
		)

		It("Should drop a startup parameter out of the range of its type", func(
			ctx SpecContext,
		) {
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"startup_parameters": []any{
					map[string]any{
						"index":     0x8000,
						"sub_index": 1,
						"data_type": "uint8",
						"value":     7,
					},
					map[string]any{
						"index":     0x8000,
						"sub_index": 2,
						"data_type": "uint8",
						"value":     300,
					},
				},
			})
			s := slaveOf(ctx, open(ctx), d)
			Expect(s.StartupParameters).To(HaveLen(1))
			p := variant[slave.Uint8StartupParameter](s.StartupParameters[0].Variant)
			Expect(p.Value).To(Equal(uint8(7)))
		})

		It("Should move the bindings and leave the indexes out", func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, cdb, channels, 4))
			d := create(ctx, "ethercat", map[string]any{
				"network":           "eth0",
				"pdos":              pdos,
				"read_index":        keys[0],
				"write_state_index": keys[0],
				"read": map[string]any{"channels": map[string]any{
					"scaled_24576_1": keys[1],
					"28672_1":        keys[2],
					"bad":            keys[2],
				}},
				"write": map[string]any{"channels": []any{
					map[string]any{
						"index":     0x7000,
						"sub_index": 1,
						"command":   keys[2],
						"state":     keys[3],
					},
				}},
			})
			s := slaveOf(ctx, open(ctx), d)
			Expect(s.ReadBindings).To(Equal([]slave.ReadBinding{{
				Index:    0x6000,
				SubIndex: 1,
				Samples:  slave.SamplesScaled,
				Channel:  keys[1],
			}}))
			Expect(s.WriteBindings).To(Equal([]slave.WriteBinding{{
				Index:    0x7000,
				SubIndex: 1,
				Command:  keys[2],
				State:    new(keys[3]),
			}}))
		})

		It(
			"Should keep the command of a binding whose state channel a read holds",
			func(ctx SpecContext) {
				keys := MustSucceed(
					channeltestutil.CreateVirtual(ctx, cdb, channels, 2),
				)
				d := create(ctx, "ethercat", map[string]any{
					"network": "eth0",
					"pdos":    pdos,
					"read": map[string]any{"channels": map[string]any{
						"scaled_24576_1": keys[0],
					}},
					"write": map[string]any{"channels": []any{
						map[string]any{
							"index":     0x7000,
							"sub_index": 1,
							"command":   keys[1],
							"state":     keys[0],
						},
					}},
				})
				ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
				svc := MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
					Instrumentation: ins,
					DB:              cdb,
					Status:          statuses,
					Legacy:          devices,
					Channel:         channels,
					Scale:           scales,
				}))
				s := slaveOf(ctx, svc, d)
				Expect(s.ReadBindings).To(HaveLen(1))
				Expect(s.WriteBindings).To(Equal([]slave.WriteBinding{
					{Index: 0x7000, SubIndex: 1, Command: keys[1]},
				}))
				warned := logs.FilterMessage(
					"dropped write_bindings of an EtherCAT slave",
				).All()
				Expect(warned).To(HaveLen(1))
				Expect(warned[0].ContextMap()["error"]).To(ContainSubstring(
					"write_bindings.0: entry 0x7000:01 holds the channel of " +
						"read_bindings.0 (entry 0x6000:01)",
				))
			},
		)

		It("Should drop a binding to a missing channel", func(ctx SpecContext) {
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"pdos":    pdos,
				"read": map[string]any{"channels": []any{map[string]any{
					"index": 0x6000, "sub_index": 1, "channel": 999999,
				}}},
			})
			Expect(slaveOf(ctx, open(ctx), d).ReadBindings).To(BeEmpty())
		})

		It("Should convert each startup parameter by its data type", func(
			ctx SpecContext,
		) {
			param := func(dataType string, value float64) map[string]any {
				return map[string]any{
					"index":     0x8000,
					"sub_index": 1,
					"data_type": dataType,
					"value":     value,
					"name":      "Gain",
				}
			}
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"startup_parameters": []any{
					param("int16", -300),
					param("float32", 1.5),
					param("int8", 1.5),
					param("uint64", 1<<64),
					param("string", 1),
				},
			})
			s := slaveOf(ctx, open(ctx), d)
			Expect(s.StartupParameters).To(HaveLen(2))
			i := variant[slave.Int16StartupParameter](s.StartupParameters[0].Variant)
			Expect(i.Value).To(Equal(int16(-300)))
			Expect(i.Name).To(Equal("Gain"))
			f := variant[slave.Float32StartupParameter](s.StartupParameters[1].Variant)
			Expect(f.Value).To(Equal(float32(1.5)))
		})

		It(
			"Should drop an op mode choice with a cycle above 32 bits",
			func(ctx SpecContext) {
				d := create(ctx, "ethercat", map[string]any{
					"network": "eth0",
					"op_mode": map[string]any{"index": 0, "sync0_cycle": 1 << 32},
				})
				Expect(slaveOf(ctx, open(ctx), d).OpMode).To(BeNil())
			},
		)

		It("Should convert calibrated reads to samples", func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, cdb, channels, 2))
			inputs := []any{entry(0x1A00, 0x6000), entry(0x1A00, 0x6001)}
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"pdos":    map[string]any{"inputs": inputs},
				"read": map[string]any{"channels": []any{
					map[string]any{
						"index": 0x6000, "sub_index": 1, "calibrated": true,
						"channel": keys[0],
					},
					map[string]any{
						"index": 0x6001, "sub_index": 1, "calibrated": true,
						"scaled": true, "channel": keys[1],
					},
				}},
			})
			s := slaveOf(ctx, open(ctx), d)
			Expect(s.ReadBindings).To(HaveLen(2))
			Expect(s.ReadBindings[0].Samples).To(Equal(slave.SamplesCalibrated))
			Expect(s.ReadBindings[1].Samples).To(Equal(slave.SamplesCalibratedScaled))
		})

		It("Should merge the map form of write bindings", func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, cdb, channels, 3))
			outputs := []any{entry(0x1600, 0x7000), entry(0x1600, 0x7001)}
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"pdos":    map[string]any{"outputs": outputs},
				"write": map[string]any{"channels": map[string]any{
					"28672_1":       keys[0],
					"state_28672_1": keys[1],
					"state_28673_1": keys[2],
					"28674_1":       keys[2],
				}},
			})
			Expect(slaveOf(ctx, open(ctx), d).WriteBindings).To(Equal(
				[]slave.WriteBinding{{
					Index:    0x7000,
					SubIndex: 1,
					Command:  keys[0],
					State:    new(keys[1]),
				}},
			))
		})

		It("Should drop a binding to a repeated entry", func(ctx SpecContext) {
			keys := MustSucceed(channeltestutil.CreateVirtual(ctx, cdb, channels, 2))
			d := create(ctx, "ethercat", map[string]any{
				"network": "eth0",
				"pdos":    pdos,
				"read": map[string]any{"channels": []any{
					map[string]any{"index": 0x6000, "sub_index": 1, "channel": keys[0]},
					map[string]any{"index": 0x6000, "sub_index": 1, "channel": keys[1]},
				}},
			})
			Expect(slaveOf(ctx, open(ctx), d).ReadBindings).To(Equal(
				[]slave.ReadBinding{{
					Index:    0x6000,
					SubIndex: 1,
					Samples:  slave.SamplesRaw,
					Channel:  keys[0],
				}},
			))
		})

		It(
			"Should keep the write bindings when the read list does not decode",
			func(ctx SpecContext) {
				keys := MustSucceed(
					channeltestutil.CreateVirtual(ctx, cdb, channels, 1),
				)
				d := create(ctx, "ethercat", map[string]any{
					"network": "eth0",
					"pdos":    pdos,
					"read": map[string]any{"channels": []any{
						map[string]any{"index": 70000, "sub_index": 1, "channel": 1},
					}},
					"write": map[string]any{"channels": []any{map[string]any{
						"index": 0x7000, "sub_index": 1, "command": keys[0],
					}}},
				})
				s := slaveOf(ctx, open(ctx), d)
				Expect(s.ReadBindings).To(BeEmpty())
				Expect(s.WriteBindings).To(HaveLen(1))
			},
		)

		It(
			"Should keep the command of a binding to a deleted state channel",
			func(ctx SpecContext) {
				keys := MustSucceed(
					channeltestutil.CreateVirtual(ctx, cdb, channels, 1),
				)
				d := create(ctx, "ethercat", map[string]any{
					"network": "eth0",
					"pdos":    pdos,
					"write": map[string]any{"channels": []any{map[string]any{
						"index":     0x7000,
						"sub_index": 1,
						"command":   keys[0],
						"state":     999999,
					}}},
				})
				Expect(slaveOf(ctx, open(ctx), d).WriteBindings).To(Equal(
					[]slave.WriteBinding{
						{Index: 0x7000, SubIndex: 1, Command: keys[0]},
					},
				))
			},
		)
	})
})
