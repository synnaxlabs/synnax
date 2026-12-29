// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	"context"
	"reflect"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacyversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// putConfig stores cfg in db as a v0.62.1 Core left it, once migration has run.
func putConfig[C any, E interface {
	*C
	gorp.Entry[uuid.UUID]
}](ctx context.Context, db *gorp.DB, cfg E, migration gorp.Migration) {
	GinkgoHelper()
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  types.Name[E](),
		Migrations: []gorp.Migration{migration},
	})).To(Succeed())
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.NewCreate[uuid.UUID, E]().Entry(cfg).Exec(ctx, tx)
	})).To(Succeed())
}

// getConfig returns the config that db holds under key.
func getConfig[C any, E interface {
	*C
	gorp.Entry[uuid.UUID]
}](ctx context.Context, db *gorp.DB, key uuid.UUID) C {
	GinkgoHelper()
	var got C
	Expect(gorp.BindValue(
		gorp.NewRetrieve[uuid.UUID, E]().Where(gorp.MatchKeys[uuid.UUID, E](key)), &got,
	).Exec(ctx, db)).To(Succeed())
	return got
}

var _ = Describe("Cutover", func() {
	var (
		node     testutil.Node
		stat     *status.Service
		rackKey  rack.Key
		rackSvc  *rack.Service
		channels *channel.Service
		devices  *legacy.Service
		groups   *group.Service
		scales   *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		groups = env.Group
		stat = env.Status
		rackSvc = env.Rack
		rackKey = rackSvc.EmbeddedKey
		channels = channeltestutil.OpenService(ctx, node, stat, groups)
		scales = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: node.DB}))
	})

	// Opening the legacy service runs the legacy device migrations, so a spec can store
	// a record as a v0.62.1 Core left it in a BeforeEach first.
	JustBeforeEach(func(ctx SpecContext) {
		devices = MustOpen(legacy.OpenService(ctx, legacy.ServiceConfig{
			DB:     node.DB,
			Status: stat,
		}))
	})

	inTx := func(ctx context.Context, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, f)).To(Succeed())
	}

	createTyped := func(
		ctx context.Context,
		dataType telem.DataType,
		count int,
	) channel.Keys {
		GinkgoHelper()
		chs := make([]channel.Channel, count)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: dataType,
				Virtual:  true,
			}
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).CreateMany(ctx, &chs)
		})
		return channel.KeysFromChannels(chs)
	}

	createChannels := func(ctx context.Context, count int) channel.Keys {
		GinkgoHelper()
		return createTyped(ctx, telem.Float64T, count)
	}

	createLegacy := func(ctx context.Context, d legacy.Device) legacy.Device {
		GinkgoHelper()
		d.Rack = rackKey
		if d.Location == "" {
			d.Location = "Dev1"
		}
		if d.Model == "" {
			d.Model = "NI 9205"
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[legacy.Key, *legacy.Device](tx).Set(ctx, &d)
		})
		return d
	}

	openNI := func(ctx context.Context) *ni.Service {
		GinkgoHelper()
		return MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:      node.DB,
			Status:  stat,
			Scale:   scales,
			Legacy:  devices,
			Channel: channels,
		}))
	}

	openObserved := func(
		ctx context.Context,
		ins alamos.Instrumentation,
	) *ni.Service {
		GinkgoHelper()
		return MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:              node.DB,
			Status:          stat,
			Scale:           scales,
			Legacy:          devices,
			Channel:         channels,
			Instrumentation: ins,
		}))
	}

	retrieveDevice := func(
		ctx context.Context,
		svc *ni.Service,
		key legacy.Key,
	) device.Device {
		GinkgoHelper()
		var d device.Device
		Expect(svc.Devices.NewRetrieve().
			Where(device.MatchKeys(legacy.TypedKey(key))).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		return d
	}

	expectDropped := func(ctx context.Context, svc *ni.Service, key legacy.Key) {
		GinkgoHelper()
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[legacy.Key, *legacy.Device](key)).
			Exists(ctx, node.DB)).To(BeFalse())
	}

	It("Should move a chassis and its module with their channels", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 13)
		createLegacy(ctx, legacy.Device{
			Key:   "01C0FFEE",
			Name:  "Chassis",
			Make:  "NI",
			Model: "cDAQ-9178",
			Properties: msgpack.EncodedJSON{
				"is_chassis":    true,
				"resource_name": "cDAQ1",
			},
		})
		parent := "01C0FFEE"
		createLegacy(ctx, legacy.Device{
			Key:    "01BB4F2A",
			Name:   "Module",
			Make:   "NI",
			Parent: &parent,
			Properties: msgpack.EncodedJSON{
				"resource_name": "cDAQ1Mod1",
				"identifier":    "mod1",
				"analog_input": map[string]any{
					"index": keys[0],
					"channels": map[string]any{
						"3":                 keys[1],
						"board_temp_sensor": keys[2],
					},
				},
				"analog_output": map[string]any{
					"state_index": keys[3],
					"channels": map[string]any{
						"1": map[string]any{"command": keys[4], "state": keys[5]},
					},
				},
				"counter_input": map[string]any{
					"index":    keys[6],
					"channels": map[string]any{"0": keys[7]},
				},
				"digital_input": map[string]any{
					"index":    keys[8],
					"channels": map[string]any{"0l3": keys[9]},
				},
				"digital_output": map[string]any{
					"state_index": keys[10],
					"channels": map[string]any{
						"1l2": map[string]any{"command": keys[11], "state": keys[12]},
						"1l4": map[string]any{"command": 0, "state": keys[9]},
					},
				},
			},
		})
		svc := openNI(ctx)
		var c chassis.Chassis
		Expect(svc.Chassis.NewRetrieve().
			Where(chassis.MatchKeys(legacy.TypedKey("01C0FFEE"))).
			Entry(&c).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(c.Name).To(Equal("Chassis"))
		Expect(c.Serial).To(Equal("01C0FFEE"))
		Expect(c.ResourceName).To(Equal("cDAQ1"))
		Expect(c.Model).To(Equal("cDAQ-9178"))
		Expect(c.Rack).To(Equal(rackKey))
		d := retrieveDevice(ctx, svc, "01BB4F2A")
		Expect(d.Chassis).To(HaveValue(Equal(c.Key)))
		Expect(d.Serial).To(HaveValue(Equal("01BB4F2A")))
		Expect(d.ResourceName).To(Equal("cDAQ1Mod1"))
		Expect(d.Identifier).To(HaveValue(Equal("mod1")))
		Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{3: keys[1]}))
		Expect(d.AnalogInput.Temperature).To(HaveValue(Equal(keys[2])))
		Expect(d.AnalogOutput).To(Equal(map[uint16]device.AnalogOutputChannels{
			1: {Command: &keys[4], State: &keys[5]},
		}))
		Expect(d.CounterInput).To(Equal(map[uint16]device.CounterInputChannels{
			0: {Channel: &keys[7]},
		}))
		Expect(d.DigitalInput).To(Equal(map[uint16]device.DigitalInputChannels{
			0: {Lines: map[uint8]channel.Key{3: keys[9]}},
		}))
		Expect(d.DigitalOutput).To(Equal(map[uint16]device.DigitalOutputChannels{
			1: {
				Lines: map[uint8]channel.CommandStatePair{
					2: {Command: keys[11], State: &keys[12]},
				},
			},
		}))
		Expect(devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
	})

	It("Should carry the status of a device", func(ctx SpecContext) {
		d := createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		s := legacydevicev2.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Device present",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return stat.NewMigrationWriter(tx).Set(ctx, new(s.ToAny()))
		})
		svc := openNI(ctx)
		typed := retrieveDevice(ctx, svc, d.Key)
		var got device.Status
		Expect(stat.NewRetrieve[device.StatusDetails]().
			Where(status.MatchOwners[device.StatusDetails](typed.ResourceID())).
			Entry(&got).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Variant).To(Equal(status.VariantSuccess))
		Expect(got.Message).To(Equal("Device present"))
		Expect(got.Details.Device).To(Equal(typed.Key))
	})

	It("Should keep the group of a device", func(ctx SpecContext) {
		d := createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		g := group.Group{Name: "Pumps", Parent: new(rackKey.ResourceID())}
		inTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})
		inTx(ctx, func(tx gorp.Tx) error {
			d.Group = &g.Key
			return gorp.WrapWriter[legacy.Key, *legacy.Device](tx).Set(ctx, &d)
		})
		Expect(retrieveDevice(ctx, openNI(ctx), d.Key).Group).To(Equal(&g.Key))
	})

	It("Should take the alias from the location", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2B",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "1F3E5A2B"},
		})
		Expect(retrieveDevice(ctx, openNI(ctx), "01BB4F2B").Alias).To(Equal("Dev1"))
	})

	It("Should carry the hardware that the Driver stored", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"hardware":      map[string]any{"ai_min_rate": 10},
			},
		})
		d := retrieveDevice(ctx, openNI(ctx), "01BB4F2A")
		Expect(d.Hardware).ToNot(BeNil())
		Expect(d.Hardware.AIMinRate).To(HaveValue(Equal(telem.Rate(10))))
	})

	It("Should read a stored minimum rate of 0 as no minimum", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"hardware":      map[string]any{"ai_min_rate": 0},
			},
		})
		d := retrieveDevice(ctx, openNI(ctx), "01BB4F2A")
		Expect(d.Hardware).ToNot(BeNil())
		Expect(d.Hardware.AIMinRate).To(BeNil())
	})

	It("Should drop hardware that is invalid", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"hardware": map[string]any{
					"digital_ports": []any{map[string]any{"port": 0, "lines": 99}},
				},
			},
		})
		Expect(retrieveDevice(ctx, openNI(ctx), "01BB4F2A").Hardware).To(BeNil())
	})

	Describe("A device that the Python client of v0.62.1 made", func() {
		// The Python class ni.Device stores the identifier and no other property.
		const key = "730b296f-6561-4ba3-a109-451490996fe6"
		create := func(ctx context.Context, key legacy.Key, name string) {
			GinkgoHelper()
			createLegacy(ctx, legacy.Device{
				Key:        key,
				Name:       name,
				Make:       "NI",
				Model:      "PXIe-6368",
				Location:   "PXI1Slot2",
				Properties: msgpack.EncodedJSON{"identifier": "Dev1"},
			})
		}

		It("Should move with its location as the alias that tasks open", func(
			ctx SpecContext,
		) {
			create(ctx, key, "NI card")
			d := retrieveDevice(ctx, openNI(ctx), key)
			Expect(d.Name).To(Equal("NI card"))
			Expect(d.Model).To(Equal("PXIe-6368"))
			Expect(d.Rack).To(Equal(rackKey))
			Expect(d.Alias).To(Equal("PXI1Slot2"))
			Expect(d.Identifier).To(HaveValue(Equal("Dev1")))
			Expect(d.Serial).To(HaveValue(Equal(key)))
			Expect(d.ResourceName).To(Equal(key))
		})

		It("Should keep each of two devices at one location", func(ctx SpecContext) {
			const second = "2f1f7a4e-6d3c-4f0b-9b43-3f1f1c1f8a10"
			create(ctx, key, "First")
			create(ctx, second, "Second")
			svc := openNI(ctx)
			Expect(retrieveDevice(ctx, svc, key).Name).To(Equal("First"))
			Expect(retrieveDevice(ctx, svc, second).Name).To(Equal("Second"))
		})
	})

	It("Should name simulated hardware with no resource name by its key", func(
		ctx SpecContext,
	) {
		createLegacy(ctx, legacy.Device{
			Key:        "SimDev1",
			Name:       "Simulated",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"is_simulated": true},
		})
		d := retrieveDevice(ctx, openNI(ctx), "SimDev1")
		Expect(d.Serial).To(BeNil())
		Expect(d.ResourceName).To(Equal("SimDev1"))
	})

	It("Should move a chassis with no resource name", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "01C0FFEE",
			Name:       "Chassis",
			Make:       "NI",
			Model:      "cDAQ-9178",
			Properties: msgpack.EncodedJSON{"is_chassis": true},
		})
		var c chassis.Chassis
		Expect(openNI(ctx).Chassis.NewRetrieve().
			Where(chassis.MatchKeys(legacy.TypedKey("01C0FFEE"))).
			Entry(&c).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(c.Serial).To(Equal("01C0FFEE"))
		Expect(c.ResourceName).To(Equal("01C0FFEE"))
	})

	DescribeTable(
		"Should report the second of two simulated records with one resource name",
		func(ctx SpecContext, isChassis bool) {
			for _, key := range []legacy.Key{"SimA", "SimB"} {
				createLegacy(ctx, legacy.Device{
					Key:  key,
					Name: key,
					Make: "NI",
					Properties: msgpack.EncodedJSON{
						"is_simulated":  true,
						"is_chassis":    isChassis,
						"resource_name": "Sim",
					},
				})
			}
			svc := openNI(ctx)
			if isChassis {
				var c chassis.Chassis
				Expect(svc.Chassis.NewRetrieve().Entry(&c).Exec(ctx, node.DB)).
					To(Succeed())
				Expect(c.Name).To(Equal("SimA"))
			} else {
				Expect(retrieveDevice(ctx, svc, "SimA").Name).To(Equal("SimA"))
				Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(Equal(1))
			}
			var all []status.Status[any]
			Expect(stat.NewRetrieve[any]().Entries(&all).Exec(ctx, node.DB)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", "SimB"),
				HaveField("Message", "Deleted device in the update"),
			)))
			Expect(all).ToNot(ContainElement(And(
				HaveField("Name", "SimA"),
				HaveField("Message", "Deleted device in the update"),
			)))
		},
		Entry("devices", false),
		Entry("chassis", true),
	)

	It("Should give a simulated device no serial", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "SimDev1",
			Name: "Simulated",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"is_simulated":  true,
				"resource_name": "SimDev1",
			},
		})
		d := retrieveDevice(ctx, openNI(ctx), "SimDev1")
		Expect(d.Serial).To(BeNil())
		Expect(d.ResourceName).To(Equal("SimDev1"))
	})

	It("Should drop channels that no longer exist", func(ctx SpecContext) {
		keys := createChannels(ctx, 1)
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"analog_input": map[string]any{
					"index":    keys[0],
					"channels": map[string]any{"0": 999999, "1": keys[0]},
				},
			},
		})
		d := retrieveDevice(ctx, openNI(ctx), "01BB4F2A")
		Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{1: keys[0]}))
	})

	Describe("A channel on several ports", func() {
		var (
			ins  alamos.Instrumentation
			logs *observer.ObservedLogs
		)
		BeforeEach(func() {
			ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		})

		droppedPorts := func() []any {
			entries := logs.
				FilterMessageSnippet("repeats the channel of another port").
				FilterField(zap.String("key", "01BB4F2A")).
				All()
			ports := make([]any, 0, len(entries))
			for _, e := range entries {
				ports = append(ports, e.ContextMap()["port"])
			}
			return ports
		}

		It("Should keep the first port in number order, and log the "+
			"others", func(ctx SpecContext) {
			index := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			inTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &index)
			})
			data := []channel.Channel{
				{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float32T,
				},
				{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float32T,
				},
			}
			inTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).CreateMany(ctx, &data)
			})
			a, b := data[0].Key(), data[1].Key()
			command := createChannels(ctx, 1)[0]
			createLegacy(ctx, legacy.Device{
				Key:  "01BB4F2A",
				Name: "Module",
				Make: "NI",
				Properties: msgpack.EncodedJSON{
					"resource_name": "Dev1",
					"identifier":    "dev1",
					"analog_input": map[string]any{
						"index":    index.Key(),
						"channels": map[string]any{"10": a, "2": a, "3": b},
					},
					"analog_output": map[string]any{
						"state_index": index.Key(),
						"channels": map[string]any{
							"0": map[string]any{"command": command, "state": b},
							"1": map[string]any{"command": command, "state": 0},
						},
					},
				},
			})
			svc := openObserved(ctx, ins)
			d := retrieveDevice(ctx, svc, "01BB4F2A")
			Expect(d.Identifier).To(HaveValue(Equal("dev1")))
			Expect(d.AnalogInput.Channels).
				To(Equal(map[uint16]channel.Key{2: a, 3: b}))
			Expect(d.AnalogOutput).To(Equal(map[uint16]device.AnalogOutputChannels{
				0: {Command: &command},
				1: {Command: &command},
			}))
			Expect(droppedPorts()).To(ConsistOf("ai10", "ao0"))
			var got []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(a, b)).
				Entries(&got).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(got).To(HaveLen(2))
			Expect(devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
		})

		It("Should keep the temperature channel over a repeat in a digital line", func(
			ctx SpecContext,
		) {
			keys := createChannels(ctx, 1)
			createLegacy(ctx, legacy.Device{
				Key:  "01BB4F2A",
				Name: "Module",
				Make: "NI",
				Properties: msgpack.EncodedJSON{
					"resource_name": "Dev1",
					"analog_input": map[string]any{
						"channels": map[string]any{"board_temp_sensor": keys[0]},
					},
					"digital_input": map[string]any{
						"channels": map[string]any{"0l1": keys[0]},
					},
				},
			})
			d := retrieveDevice(ctx, openObserved(ctx, ins), "01BB4F2A")
			Expect(d.AnalogInput.Temperature).To(HaveValue(Equal(keys[0])))
			Expect(d.DigitalInput).To(BeEmpty())
			Expect(droppedPorts()).To(ConsistOf("port0/line1"))
		})

		Describe("A device that a v0.62.1 Core stored", func() {
			var index, a, b channel.Key
			BeforeEach(func(ctx SpecContext) {
				var released []gorp.Migration
				for _, m := range legacyversions.NewMigrations(
					legacyversions.MigrationsConfig{},
				) {
					released = append(released, migrate.New(
						m.Key(),
						func(context.Context, gorp.Tx, alamos.Instrumentation) error {
							return nil
						},
					))
					if m.Key() == legacydevicev2.MakeModelMigration.Key() {
						break
					}
				}
				Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
					DB:         node.DB,
					Namespace:  "Device",
					Migrations: released,
				})).To(Succeed())
				idx := channel.Channel{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.TimestampT,
				}
				inTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Create(ctx, &idx)
				})
				data := []channel.Channel{
					{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: telem.Float32T,
					},
					{
						Name:     channeltestutil.UniqueChannelName(),
						DataType: telem.Float32T,
					},
				}
				inTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).CreateMany(ctx, &data)
				})
				index, a, b = idx.Key(), data[0].Key(), data[1].Key()
				stored := legacydevicev2.Device{
					Key:      "01BB4F2A",
					Rack:     rackKey,
					Location: "Dev1",
					Name:     "Module",
					Make:     "NI",
					Model:    "NI 9205",
					Properties: msgpack.EncodedJSON{
						"resource_name": "Dev1",
						"identifier":    "dev1",
						"hardware":      map[string]any{"ai_min_rate": 10},
						"analog_input": map[string]any{
							"index":    index,
							"channels": map[string]any{"10": a, "2": a, "3": b},
						},
					},
				}
				Expect(gorp.NewCreate[legacydevicev2.Key, *legacydevicev2.Device]().
					Entry(&stored).
					Exec(ctx, node.DB)).To(Succeed())
			})

			It("Should run the newer legacy migrations, then move it to a typed "+
				"device that keeps the first port and logs the repeat", func(
				ctx SpecContext,
			) {
				d := retrieveDevice(ctx, openObserved(ctx, ins), "01BB4F2A")
				Expect(d.Identifier).To(HaveValue(Equal("dev1")))
				Expect(d.Hardware).To(BeNil())
				Expect(d.AnalogInput.Channels).
					To(Equal(map[uint16]channel.Key{2: a, 3: b}))
				Expect(droppedPorts()).To(ConsistOf("ai10"))
				var got []channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(a, b)).
					Entries(&got).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(got).To(HaveLen(2))
				Expect(devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
			})
		})
	})

	Describe("A port that only the map of the device names a channel for", func() {
		const serial = "01BB4F2A"

		var (
			float, bit channel.Keys
			gone       channel.Key = 999999
		)
		JustBeforeEach(func(ctx SpecContext) {
			float = createTyped(ctx, telem.Float32T, 6)
			bit = createTyped(ctx, telem.Uint8T, 6)
			pair := func(cmd, state channel.Key) map[string]any {
				return map[string]any{"command": cmd, "state": state}
			}
			ports := func(channels map[string]any) map[string]any {
				return map[string]any{"channels": channels}
			}
			createLegacy(ctx, legacy.Device{
				Key:  serial,
				Name: "Module",
				Make: "NI",
				Properties: msgpack.EncodedJSON{
					"resource_name": "cDAQ1Mod1",
					"identifier":    "mod1",
					"analog_input": ports(map[string]any{
						"0": float[0], "1": gone, "2": bit[0],
						"board_temp_sensor": float[1],
					}),
					"analog_output": ports(map[string]any{
						"0": pair(float[2], float[3]), "1": pair(gone, float[4]),
					}),
					"counter_input": ports(map[string]any{"0": float[5]}),
					"digital_input": ports(map[string]any{"0l3": bit[1]}),
					"digital_output": ports(map[string]any{
						"1l2": pair(bit[2], bit[3]), "1l4": pair(bit[4], gone),
					}),
				},
			})
		})

		volts := func(port uint32, ch channel.Key, disabled bool) v3.AIChannel {
			return v3.AIChannel{Variant: v3.AIVoltageChannel{
				BaseAIChannel: v3.BaseAIChannel{
					Key: uuid.New().String(), Port: port, Channel: ch,
					Device: serial, Disabled: disabled,
				},
				MinMaxVal: v3.MinMaxVal{MaxVal: 5},
				CustomScale: v3.CustomScale{
					CustomScale: v3.Scale{Variant: v3.NoneScale{}},
				},
			}}
		}
		// read upgrades an analog read task with chs, and returns the channel of each
		// entry.
		read := func(ctx SpecContext, chs ...v3.AIChannel) []channel.Key {
			GinkgoHelper()
			cfg := v3.AnalogReadConfig{Key: uuid.New(), Channels: chs}
			putConfig(ctx, node.DB, &cfg, v3.AnalogReadMigration)
			openNI(ctx)
			got := getConfig[ni.AnalogReadConfig](ctx, node.DB, cfg.Key)
			return lo.Map(got.Channels, func(ch ni.AIChannel, _ int) channel.Key {
				key, ok := reflect.TypeAssert[channel.Key](
					reflect.ValueOf(ch.Variant).FieldByName("Channel"),
				)
				Expect(ok).To(BeTrue())
				return key
			})
		}

		It("Should give an analog input its channel", func(ctx SpecContext) {
			temperature := v3.AIChannel{Variant: v3.AITempBuiltinChannel{
				Key: "temp", Device: serial, Units: v3.TemperatureUnitsCelsius,
			}}
			Expect(read(ctx, volts(0, 0, false), temperature)).
				To(Equal([]channel.Key{float[0], float[1]}))
		})

		It("Should keep the channel that an entry holds", func(ctx SpecContext) {
			Expect(read(ctx, volts(0, float[4], false))).
				To(Equal([]channel.Key{float[4]}))
		})

		It("Should give no channel that does not exist or does not fit", func(
			ctx SpecContext,
		) {
			Expect(
				read(ctx, volts(1, 0, false), volts(2, 0, false), volts(7, 0, false)),
			).
				To(Equal([]channel.Key{0, 0, 0}))
		})

		It(
			"Should give one channel to one enabled entry and to each disabled one",
			func(
				ctx SpecContext,
			) {
				Expect(read(ctx,
					volts(0, 0, true), volts(0, 0, false), volts(0, 0, false),
				)).To(Equal([]channel.Key{float[0], float[0], 0}))
			},
		)

		It("Should not give a channel that an entry took along to another port", func(
			ctx SpecContext,
		) {
			Expect(read(ctx, volts(0, 0, false), volts(5, float[0], false))).
				To(Equal([]channel.Key{0, float[0]}))
		})

		It("Should give an input of another device nothing", func(ctx SpecContext) {
			other := volts(0, 0, false)
			variant, ok := other.Variant.(v3.AIVoltageChannel)
			Expect(ok).To(BeTrue())
			variant.Device = "01DEAD"
			other.Variant = variant
			Expect(read(ctx, other)).To(Equal([]channel.Key{0}))
		})

		It("Should give a counter its channel", func(ctx SpecContext) {
			cfg := v3.CounterReadConfig{Key: uuid.New(), Channels: []v3.CIChannel{
				{Variant: v3.CIFrequencyChannel{
					BaseCIChannel: v3.BaseCIChannel{Key: "pump", Device: serial},
					MinMaxVal:     v3.MinMaxVal{MinVal: 2, MaxVal: 100},
					Units:         v3.CIFreqUnitsHz,
					CustomScale: v3.CustomScale{
						CustomScale: v3.Scale{Variant: v3.NoneScale{}},
					},
				}},
			}}
			putConfig(ctx, node.DB, &cfg, v3.CounterReadMigration)
			openNI(ctx)
			got := getConfig[ni.CounterReadConfig](ctx, node.DB, cfg.Key)
			Expect(got.Channels[0].Base().Channel).To(Equal(float[5]))
		})

		It("Should give a digital input its channel", func(ctx SpecContext) {
			cfg := v3.DigitalReadConfig{
				Key: uuid.New(), Device: serial, Channels: []v3.DIChannel{
					{Key: "a", Port: 0, Line: 3}, {Key: "b", Port: 3, Line: 0},
				},
			}
			putConfig(ctx, node.DB, &cfg, v3.DigitalReadMigration)
			openNI(ctx)
			got := getConfig[ni.DigitalReadConfig](ctx, node.DB, cfg.Key)
			Expect(got.Channels[0].Channel).To(Equal(bit[1]))
			Expect(got.Channels[1].Channel).To(BeZero())
		})

		It("Should give an analog output its command and its state together", func(
			ctx SpecContext,
		) {
			out := func(port uint32) v3.AOChannel {
				return v3.AOChannel{Variant: v3.AOVoltageChannel{
					BaseAOChannel: v3.BaseAOChannel{
						Key:  uuid.New().String(),
						Port: port,
					},
					MinMaxVal: v3.MinMaxVal{MaxVal: 5},
					CustomScale: v3.CustomScale{
						CustomScale: v3.Scale{Variant: v3.NoneScale{}},
					},
				}}
			}
			cfg := v3.AnalogWriteConfig{Key: uuid.New(), Channels: []v3.AOChannel{
				out(0),
				out(1),
				{Variant: v3.AOFuncGenChannel{
					BaseAOChannel: v3.BaseAOChannel{Key: "wave"},
					WaveType:      v3.WaveTypeSine, Frequency: 10, Amplitude: 1,
				}},
			}}
			cfg.Device = serial
			putConfig(ctx, node.DB, &cfg, v3.AnalogWriteMigration)
			openNI(ctx)
			got := getConfig[ni.AnalogWriteConfig](ctx, node.DB, cfg.Key)
			Expect(got.Channels).To(HaveLen(3))
			Expect(got.Channels[0].Variant).To(SatisfyAll(
				HaveField("CmdChannel", float[2]), HaveField("StateChannel", float[3]),
			))
			// The command of port 1 is gone, so its state stays out too.
			Expect(got.Channels[1].Variant).To(SatisfyAll(
				HaveField("CmdChannel", BeZero()), HaveField("StateChannel", BeZero()),
			))
		})

		It("Should give a digital output its command, with no state that is gone", func(
			ctx SpecContext,
		) {
			cfg := v3.DigitalWriteConfig{Key: uuid.New(), Channels: []v3.DOChannel{
				{Key: "a", Port: 1, Line: 2}, {Key: "b", Port: 1, Line: 4},
			}}
			cfg.Device = serial
			putConfig(ctx, node.DB, &cfg, v3.DigitalWriteMigration)
			openNI(ctx)
			got := getConfig[ni.DigitalWriteConfig](ctx, node.DB, cfg.Key)
			Expect(got.Channels[0]).To(SatisfyAll(
				HaveField("CmdChannel", bit[2]), HaveField("StateChannel", bit[3]),
			))
			Expect(got.Channels[1]).To(SatisfyAll(
				HaveField("CmdChannel", bit[4]), HaveField("StateChannel", BeZero()),
			))
		})

		It("Should fill a config that a v0.60 Core stored", func(ctx SpecContext) {
			cfg := v2.AnalogReadConfig{Key: uuid.New(), Channels: []v2.AIChannel{
				{Variant: v2.AIVoltageChannel{
					BaseAIChannel: v2.BaseAIChannel{Key: "pt", Device: serial},
					MinMaxVal:     v2.MinMaxVal{MaxVal: 5},
					CustomScale: v2.CustomScale{
						CustomScale: v2.Scale{Variant: v2.NoneScale{}},
					},
				}},
			}}
			inTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[uuid.UUID, *v2.AnalogReadConfig]().
					Entry(&cfg).
					Exec(ctx, tx)
			})
			openNI(ctx)
			got := getConfig[ni.AnalogReadConfig](ctx, node.DB, cfg.Key)
			Expect(got.Channels).To(HaveLen(1))
			Expect(got.Channels[0].Variant).To(SatisfyAll(
				HaveField("Key", "pt"), HaveField("Channel", float[0]),
			))
		})
	})

	Describe("The scales of a stored config", func() {
		var (
			ins  alamos.Instrumentation
			logs *observer.ObservedLogs
		)
		BeforeEach(func() {
			ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		})
		// stored returns the scales that the database holds, by name.
		stored := func(ctx context.Context) map[string]scale.Scale {
			GinkgoHelper()
			var found []scale.Scale
			Expect(scales.NewRetrieve().Entries(&found).Exec(ctx, node.DB)).
				To(Succeed())
			return lo.KeyBy(found, func(s scale.Scale) string { return s.Name })
		}
		custom := func(old v3.ScaleVariant) v3.CustomScale {
			return v3.CustomScale{CustomScale: v3.Scale{Variant: old}}
		}
		named := func(ctx context.Context, key channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(key)).
				Entry(&ch).
				Exec(ctx, node.DB)).To(Succeed())
			return ch.Name
		}
		stand := func(
			_ context.Context, _ gorp.Tx, keys []uuid.UUID,
		) (map[uuid.UUID]string, error) {
			return lo.SliceToMap(keys, func(key uuid.UUID) (uuid.UUID, string) {
				return key, "Stand"
			}), nil
		}
		psi := v3.LinearScale{
			Slope: 50, PreScaledUnits: v3.UnitsVolts,
			ScaledUnits: "PoundsPerSquareInch",
		}

		It("Should become records that analog inputs use", func(ctx SpecContext) {
			ch := createChannels(ctx, 1)[0]
			cfg := v3.AnalogReadConfig{Key: uuid.New(), Channels: []v3.AIChannel{
				{Variant: v3.AIVoltageChannel{
					BaseAIChannel: v3.BaseAIChannel{Key: "pt", Channel: ch},
					MinMaxVal:     v3.MinMaxVal{MaxVal: 500},
					CustomScale:   custom(psi),
				}},
				{Variant: v3.AIVoltageChannel{
					BaseAIChannel: v3.BaseAIChannel{Key: "plain", Port: 1},
					MinMaxVal:     v3.MinMaxVal{MinVal: -5, MaxVal: 5},
					CustomScale:   custom(v3.NoneScale{}),
				}},
				{Variant: v3.AIVoltageChannel{
					BaseAIChannel: v3.BaseAIChannel{Key: "open", Port: 2},
					MinMaxVal:     v3.MinMaxVal{MaxVal: 5},
					CustomScale:   custom(v3.TableScale{}),
				}},
			}}
			putConfig(ctx, node.DB, &cfg, v3.AnalogReadMigration)
			svc := openObserved(ctx, ins)
			inTx(ctx, func(tx gorp.Tx) error {
				return svc.AnalogScaleMigration(stand).Run(ctx, tx, ins)
			})
			found := stored(ctx)
			Expect(found).To(HaveLen(1))
			record := found[named(ctx, ch)]
			Expect(record).To(Equal(scale.Scale{
				Key:        record.Key,
				Name:       record.Name,
				RawUnit:    "V",
				ScaledUnit: "psi",
				Curve:      curve.Curve{Variant: curve.LinearCurve{Slope: 50}},
			}))
			got := getConfig[ni.AnalogReadConfig](ctx, node.DB, cfg.Key)
			Expect(got.Inline).To(BeNil())
			Expect(got.Channels[0].Variant).To(SatisfyAll(
				HaveField("Scale", HaveValue(Equal(record.Key))),
				HaveField("Range", spatial.ClosedBounds{Lower: 0, Upper: 10}),
				HaveField("Disabled", BeFalse()),
			))
			Expect(got.Channels[1].Variant).To(SatisfyAll(
				HaveField("Scale", BeNil()),
				HaveField("Range", spatial.ClosedBounds{Lower: -5, Upper: 5}),
				HaveField("Disabled", BeFalse()),
			))
			Expect(got.Channels[2].Variant).To(SatisfyAll(
				HaveField("Scale", BeNil()),
				HaveField("Disabled", BeTrue()),
			))
			Expect(logs.FilterMessageSnippet("its scale was not finished").
				FilterField(zap.String("task", "Stand")).
				FilterField(zap.String("key", "open")).
				Len()).To(Equal(1))
		})

		It("Should become records that counter inputs use", func(ctx SpecContext) {
			ch := createChannels(ctx, 1)[0]
			rpm := v3.LinearScale{
				Slope: 60, PreScaledUnits: v3.UnitsHz, ScaledUnits: "RPM",
			}
			cfg := v3.CounterReadConfig{Key: uuid.New(), Channels: []v3.CIChannel{
				{Variant: v3.CIFrequencyChannel{
					BaseCIChannel: v3.BaseCIChannel{Key: "pump", Channel: ch},
					MinMaxVal:     v3.MinMaxVal{MinVal: 120, MaxVal: 6000},
					Units:         v3.CIFreqUnitsHz,
					CustomScale:   custom(rpm),
				}},
				{Variant: v3.CIPeriodChannel{
					BaseCIChannel: v3.BaseCIChannel{Key: "open", Port: 1},
					Units:         v3.CITimeUnitsSeconds,
					CustomScale:   custom(v3.PolynomialScale{}),
				}},
			}}
			putConfig(ctx, node.DB, &cfg, v3.CounterReadMigration)
			svc := openObserved(ctx, ins)
			inTx(ctx, func(tx gorp.Tx) error {
				return svc.CounterScaleMigration(stand).Run(ctx, tx, ins)
			})
			found := stored(ctx)
			Expect(found).To(HaveLen(1))
			record := found[named(ctx, ch)]
			Expect(record.RawUnit).To(Equal("Hz"))
			Expect(record.ScaledUnit).To(Equal("RPM"))
			got := getConfig[ni.CounterReadConfig](ctx, node.DB, cfg.Key)
			Expect(got.Inline).To(BeNil())
			Expect(got.Channels[0].Variant).To(SatisfyAll(
				HaveField("Scale", HaveValue(Equal(record.Key))),
				HaveField("Range", spatial.ClosedBounds{Lower: 2, Upper: 100}),
				HaveField("Disabled", BeFalse()),
			))
			Expect(got.Channels[1].Variant).To(SatisfyAll(
				HaveField("Scale", BeNil()),
				HaveField("Disabled", BeTrue()),
			))
		})

		It("Should become records that analog outputs use", func(ctx SpecContext) {
			ch := createChannels(ctx, 1)[0]
			cfg := v3.AnalogWriteConfig{Key: uuid.New(), Channels: []v3.AOChannel{
				{Variant: v3.AOVoltageChannel{
					BaseAOChannel:      v3.BaseAOChannel{Key: "regulator"},
					MinMaxVal:          v3.MinMaxVal{MaxVal: 500},
					CustomScale:        custom(psi),
					CommandedAOChannel: v3.CommandedAOChannel{CmdChannel: ch},
				}},
				{Variant: v3.AOCurrentChannel{
					BaseAOChannel: v3.BaseAOChannel{Key: "open", Port: 1},
					CustomScale: custom(
						v3.PolynomialScale{ForwardCoeffs: []float64{0, 1}},
					),
				}},
				{Variant: v3.AOFuncGenChannel{
					BaseAOChannel: v3.BaseAOChannel{Key: "wave", Port: 2},
					WaveType:      v3.WaveTypeSine,
					Frequency:     1,
				}},
			}}
			putConfig(ctx, node.DB, &cfg, v3.AnalogWriteMigration)
			svc := openObserved(ctx, ins)
			inTx(ctx, func(tx gorp.Tx) error {
				return svc.OutputScaleMigration(stand).Run(ctx, tx, ins)
			})
			found := stored(ctx)
			Expect(found).To(HaveLen(1))
			record := found[named(ctx, ch)]
			Expect(record.RawUnit).To(Equal("V"))
			Expect(record.ScaledUnit).To(Equal("psi"))
			Expect(record.Curve.Variant).To(Equal(curve.LinearCurve{Slope: 50}))
			got := getConfig[ni.AnalogWriteConfig](ctx, node.DB, cfg.Key)
			Expect(got.Inline).To(BeNil())
			Expect(got.Channels[0].Variant).To(SatisfyAll(
				HaveField("Scale", HaveValue(Equal(record.Key))),
				HaveField("CmdChannel", ch),
				HaveField("Range", spatial.ClosedBounds{Lower: 0, Upper: 10}),
				HaveField("Disabled", BeFalse()),
			))
			Expect(got.Channels[1].Variant).To(SatisfyAll(
				HaveField("Scale", BeNil()),
				HaveField("Disabled", BeTrue()),
			))
			Expect(got.Channels[2].Variant).To(HaveField("Disabled", BeFalse()))
		})
	})

	It("Should clear an identifier that a 0.62 Core refuses", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"identifier":    "1-bad",
			},
		})
		Expect(retrieveDevice(ctx, openNI(ctx), "01BB4F2A").Identifier).To(BeNil())
	})

	It("Should configure a typed device that already holds the serial", func(
		ctx SpecContext,
	) {
		pre := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := device.Device{
			Rack:         rackKey,
			Name:         "NI 9205",
			Serial:       new("01BB4F2A"),
			ResourceName: "Dev1",
			Alias:        "cDAQ1Mod3",
			Model:        "NI 9205",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Devices.NewWriter(tx).Create(ctx, &existing)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Thermocouples",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"identifier":    "tc",
			},
		})
		svc := openNI(ctx)
		d := retrieveDevice(ctx, svc, "01BB4F2A")
		Expect(d.Key).To(Equal(legacy.TypedKey("01BB4F2A")))
		Expect(d.Name).To(Equal("Thermocouples"))
		Expect(d.Identifier).To(HaveValue(Equal("tc")))
		Expect(d.Alias).To(Equal("cDAQ1Mod3"))
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(Equal(1))
	})

	It("Should leave devices of other makes in place", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:   "lj",
			Name:  "T7",
			Make:  "LabJack",
			Model: "LJM_dtT7",
		})
		openNI(ctx)
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[legacy.Key, *legacy.Device]("lj")).
			Exists(ctx, node.DB)).To(BeTrue())
	})

	It("Should drop a device whose properties do not decode", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:  "01BB4F2A",
			Name: "Module",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"analog_input":  map[string]any{"channels": "none"},
			},
		})
		expectDropped(ctx, openNI(ctx), "01BB4F2A")
	})

	DescribeTable("Should leave out and report a key that names no port",
		func(ctx SpecContext, kind, port string, value any) {
			keys := createChannels(ctx, 1)
			props := msgpack.EncodedJSON{
				"resource_name": "Dev1",
				"analog_input": map[string]any{
					"channels": map[string]any{"0": keys[0]},
				},
			}
			if kind == "analog_input" {
				props[kind] = map[string]any{
					"channels": map[string]any{"0": keys[0], port: value},
				}
			} else {
				props[kind] = map[string]any{"channels": map[string]any{port: value}}
			}
			createLegacy(ctx, legacy.Device{
				Key: "01BB4F2A", Name: "Module", Make: "NI", Properties: props,
			})
			d := retrieveDevice(ctx, openNI(ctx), "01BB4F2A")
			Expect(d.AnalogInput.Channels).
				To(Equal(map[uint16]channel.Key{0: keys[0]}))
			var all []status.Status[any]
			Expect(stat.NewRetrieve[any]().Entries(&all).Exec(ctx, node.DB)).
				To(Succeed())
			Expect(all).To(ContainElement(And(
				HaveField("Name", "Module"),
				HaveField("Message", "Removed ports in the update"),
				HaveField("Description", ContainSubstring("`"+port+"`")),
			)))
		},
		Entry("an analog input", "analog_input", "ai0", 1),
		Entry("a port above the range", "analog_input", "70000", 1),
		Entry("an analog output", "analog_output", "ao0", map[string]any{"command": 1}),
		Entry("a counter input", "counter_input", "ctr", 1),
		Entry("a digital line that is not a number", "digital_input", "0lx", 1),
		Entry("a digital line with no port", "digital_input", "3", 1),
		Entry(
			"a digital output line",
			"digital_output",
			"xl0",
			map[string]any{"command": 1},
		),
	)

	It("Should name the report of a renamed device as the device", func(
		ctx SpecContext,
	) {
		for i, key := range []legacy.Key{"01BB4F2A", "01BB4F2B"} {
			createLegacy(ctx, legacy.Device{
				Key:  key,
				Name: "NI 9205",
				Make: "NI",
				Properties: msgpack.EncodedJSON{
					"resource_name": "Dev" + strconv.Itoa(i),
					"analog_input": map[string]any{
						"channels": map[string]any{"ai0": 1},
					},
				},
			})
		}
		openNI(ctx)
		var all []status.Status[any]
		Expect(stat.NewRetrieve[any]().Entries(&all).Exec(ctx, node.DB)).
			To(Succeed())
		for _, name := range []string{"NI 9205", "NI 9205 (1)"} {
			Expect(all).To(ContainElement(And(
				HaveField("Name", name),
				HaveField("Message", "Removed ports in the update"),
			)))
		}
	})

	It("Should run once", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		first := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:      node.DB,
			Status:  stat,
			Scale:   scales,
			Legacy:  devices,
			Channel: channels,
		}))
		Expect(first.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2B",
			Name:       "Later",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev2"},
		})
		openNI(ctx)
		Expect(devices.NewRetrieve().
			Where(gorp.MatchKeys[legacy.Key, *legacy.Device]("01BB4F2B")).
			Exists(ctx, node.DB)).To(BeTrue())
	})
	It("Should match the make without regard to case", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "ni",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		Expect(retrieveDevice(ctx, openNI(ctx), "01BB4F2A").ResourceName).
			To(Equal("Dev1"))
	})

	It("Should carry the status of a chassis", func(ctx SpecContext) {
		d := createLegacy(ctx, legacy.Device{
			Key:   "01C0FFEE",
			Name:  "Chassis",
			Make:  "NI",
			Model: "cDAQ-9178",
			Properties: msgpack.EncodedJSON{
				"is_chassis":    true,
				"resource_name": "cDAQ1",
			},
		})
		s := legacydevicev2.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Device present",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return stat.NewMigrationWriter(tx).Set(ctx, new(s.ToAny()))
		})
		openNI(ctx)
		var got chassis.Status
		Expect(stat.NewRetrieve[chassis.StatusDetails]().
			Where(status.MatchOwners[chassis.StatusDetails](
				chassis.ResourceID(legacy.TypedKey(d.Key)),
			)).
			Entry(&got).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(got.Time).To(Equal(telem.TimeStamp(42)))
		Expect(got.Message).To(Equal("Device present"))
	})

	It("Should rename a typed chassis that already holds the serial", func(
		ctx SpecContext,
	) {
		pre := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := chassis.Chassis{
			Rack:         rackKey,
			Name:         "NI cDAQ-9178",
			Serial:       "01C0FFEE",
			ResourceName: "cDAQ1",
			Model:        "cDAQ-9178",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Chassis.NewWriter(tx).Create(ctx, &existing)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:   "01C0FFEE",
			Name:  "Bench chassis",
			Make:  "NI",
			Model: "cDAQ-9178",
			Properties: msgpack.EncodedJSON{
				"is_chassis":    true,
				"resource_name": "cDAQ1",
			},
		})
		svc := openNI(ctx)
		var got []chassis.Chassis
		Expect(svc.Chassis.NewRetrieve().Entries(&got).Exec(ctx, node.DB)).
			To(Succeed())
		Expect(got).To(HaveLen(1))
		Expect(got[0].Key).To(Equal(legacy.TypedKey("01C0FFEE")))
		Expect(got[0].Name).To(Equal("Bench chassis"))
	})

	It("Should keep the typed modules of a typed chassis that it replaces", func(
		ctx SpecContext,
	) {
		pre := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := chassis.Chassis{
			Rack:         rackKey,
			Name:         "NI cDAQ-9178",
			Serial:       "01C0FFEE",
			ResourceName: "cDAQ1",
			Model:        "cDAQ-9178",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Chassis.NewWriter(tx).Create(ctx, &existing)
		})
		moved := device.Device{
			Rack:         rackKey,
			Chassis:      &existing.Key,
			Name:         "NI 9205",
			Serial:       new("01BB4F2A"),
			ResourceName: "cDAQ1Mod1",
			Model:        "NI 9205",
			Hardware:     &device.Hardware{AIMinRate: new(telem.Rate(10))},
		}
		unmoved := device.Device{
			Rack:         rackKey,
			Chassis:      &existing.Key,
			Name:         "NI 9263",
			Serial:       new("01BB4F2B"),
			ResourceName: "cDAQ1Mod2",
			Model:        "NI 9263",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			dw := pre.Devices.NewWriter(tx)
			if err := dw.Create(ctx, &moved); err != nil {
				return err
			}
			return dw.Create(ctx, &unmoved)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:   "01C0FFEE",
			Name:  "Bench chassis",
			Make:  "NI",
			Model: "cDAQ-9178",
			Properties: msgpack.EncodedJSON{
				"is_chassis":    true,
				"resource_name": "cDAQ1",
			},
		})
		parent := "01C0FFEE"
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Parent:     &parent,
			Properties: msgpack.EncodedJSON{"resource_name": "cDAQ1Mod1"},
		})
		svc := openNI(ctx)
		chassisKey := legacy.TypedKey("01C0FFEE")
		d := retrieveDevice(ctx, svc, "01BB4F2A")
		Expect(d.Chassis).To(Equal(&chassisKey))
		Expect(d.Hardware).To(Equal(&device.Hardware{AIMinRate: new(telem.Rate(10))}))
		var other device.Device
		Expect(svc.Devices.NewRetrieve().
			Where(device.MatchKeys(unmoved.Key)).
			Entry(&other).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(other.Chassis).To(Equal(&chassisKey))
	})

	It("Should not match simulated hardware on another rack", func(ctx SpecContext) {
		other := rack.Rack{Name: "Other"}
		inTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &other)
		})
		pre := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Scale:  scales,
		}))
		existing := device.Device{
			Rack:         other.Key,
			Name:         "Other Dev1",
			ResourceName: "Dev1",
			Model:        "NI 9205",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return pre.Devices.NewWriter(tx).Create(ctx, &existing)
		})
		Expect(pre.Close()).To(Succeed())
		createLegacy(ctx, legacy.Device{
			Key:  "Dev1",
			Name: "Simulated",
			Make: "NI",
			Properties: msgpack.EncodedJSON{
				"is_simulated":  true,
				"resource_name": "Dev1",
			},
		})
		svc := openNI(ctx)
		d := retrieveDevice(ctx, svc, "Dev1")
		Expect(d.Key).ToNot(Equal(existing.Key))
		Expect(d.Rack).To(Equal(rackKey))
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(Equal(2))
	})

	It("Should move a module of a dropped chassis as a standalone device", func(
		ctx SpecContext,
	) {
		createLegacy(ctx, legacy.Device{
			Key:   "01C0FFEE",
			Name:  "Chassis",
			Make:  "NI",
			Model: "cDAQ-9178",
			Properties: msgpack.EncodedJSON{
				"is_chassis":   true,
				"analog_input": "none",
			},
		})
		parent := "01C0FFEE"
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Parent:     &parent,
			Properties: msgpack.EncodedJSON{"resource_name": "cDAQ1Mod1"},
		})
		svc := openNI(ctx)
		Expect(svc.Chassis.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
		Expect(retrieveDevice(ctx, svc, "01BB4F2A").Chassis).To(BeNil())
	})

	It("Should clear the device of a stored config whose device did not move", func(
		ctx SpecContext,
	) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		channels := []v2.DOChannel{{Key: "do"}}
		moved := v2.DigitalWriteConfig{
			Key:      uuid.New(),
			Device:   "01BB4F2A",
			Channels: channels,
		}
		gone := v2.DigitalWriteConfig{
			Key:      uuid.New(),
			Device:   "MISSING1",
			Channels: channels,
		}
		stored := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[
			uuid.UUID,
			*v2.DigitalWriteConfig,
		]{DB: node.DB, Name: config.TableName("ni_digital_write")}))
		Expect(gorp.NewCreate[uuid.UUID, *v2.DigitalWriteConfig]().
			Entries(&[]*v2.DigitalWriteConfig{&moved, &gone}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(stored.Close()).To(Succeed())
		svc := openNI(ctx)
		channelOf := func(key uuid.UUID) map[string]any {
			GinkgoHelper()
			cfg := MustSucceed(svc.DigitalWrite.Read(ctx, node.DB, key))
			chs, ok := cfg["channels"].([]any)
			Expect(ok).To(BeTrue())
			ch, ok := chs[0].(map[string]any)
			Expect(ok).To(BeTrue())
			return ch
		}
		Expect(channelOf(moved.Key)["device"]).
			To(Equal(legacy.TypedKey("01BB4F2A").String()))
		Expect(channelOf(gone.Key)["device"]).To(BeNil())
	})

	It("Should refuse to delete a moved device that a task config uses", func(
		ctx SpecContext,
	) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		svc := openNI(ctx)
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     node.DB,
			Status: stat,
			Rack:   rackSvc,
			Device: devices,
			Stores: svc.Stores(),
		}))
		key := legacy.TypedKey("01BB4F2A")
		MustSucceed(tasks.Create(ctx, svc.AnalogRead, msgpack.EncodedJSON{
			"channels": []any{map[string]any{
				"type":   "ai_voltage",
				"device": key.String(),
			}},
		}))
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Delete(ctx, key)
		})).To(MatchError(validate.ErrValidation))
		Expect(svc.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Exists(ctx, node.DB)).To(BeTrue())
	})
})
