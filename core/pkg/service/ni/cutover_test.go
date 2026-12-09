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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Cutover", func() {
	var (
		node     testutil.Node
		stat     *status.Service
		rackKey  rack.Key
		rackSvc  *rack.Service
		channels *channel.Service
		devices  *legacy.Service
		groups   *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		groups = MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: node.DB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: node.DB}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, node.DB, roleSvc),
			),
		}))
		rackKey = rackSvc.EmbeddedKey
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			Group:   groups,
		}))
		devices = MustOpen(legacy.OpenService(ctx, legacy.ServiceConfig{
			DB:     node.DB,
			Status: stat,
		}))
	})

	inTx := func(ctx context.Context, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, f)).To(Succeed())
	}

	createChannels := func(ctx context.Context, count int) channel.Keys {
		GinkgoHelper()
		chs := make([]channel.Channel, count)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).CreateMany(ctx, &chs)
		})
		return channel.KeysFromChannels(chs)
	}

	createLegacy := func(ctx context.Context, d legacy.Device) legacy.Device {
		GinkgoHelper()
		d.Rack = rackKey
		d.Location = "Dev1"
		if d.Model == "" {
			d.Model = "NI 9205"
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[legacy.Key, legacy.Device]().Entry(&d).Exec(ctx, tx)
		})
		return d
	}

	openNI := func(ctx context.Context) *ni.Service {
		GinkgoHelper()
		return MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Legacy: devices,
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

	expectQuarantined := func(ctx context.Context, svc *ni.Service, key legacy.Key) {
		GinkgoHelper()
		b, closer := MustSucceed2(node.DB.Get([]byte("sy_device_quarantine/" + key)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(key))
		Expect(svc.Devices.NewRetrieve().Count(ctx, node.DB)).To(BeZero())
		Expect(devices.NewRetrieve().
			Where(legacy.MatchKeys(key)).
			Exists(ctx, node.DB)).To(BeFalse())
	}

	It("Should move a chassis and its module with their channels", func(
		ctx SpecContext,
	) {
		keys := createChannels(ctx, 12)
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
				"analogInput": map[string]any{
					"index": keys[0],
					"channels": map[string]any{
						"3":               keys[1],
						"boardTempSensor": keys[2],
					},
				},
				"analogOutput": map[string]any{
					"stateIndex": keys[3],
					"channels": map[string]any{
						"1": map[string]any{"command": keys[4], "state": keys[5]},
					},
				},
				"counterInput": map[string]any{
					"index":    keys[6],
					"channels": map[string]any{"0": keys[7]},
				},
				"digitalInput": map[string]any{
					"index":    keys[8],
					"channels": map[string]any{"0l3": keys[9]},
				},
				"digitalOutput": map[string]any{
					"stateIndex": keys[10],
					"channels": map[string]any{
						"1l2": map[string]any{"command": keys[11], "state": keys[9]},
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
		Expect(d.AnalogInput.Index).To(HaveValue(Equal(keys[0])))
		Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{3: keys[1]}))
		Expect(d.AnalogInput.Temperature).To(HaveValue(Equal(keys[2])))
		Expect(d.AnalogOutput).To(Equal(map[uint16]device.AnalogOutputChannels{
			1: {StateIndex: &keys[3], Command: &keys[4], State: &keys[5]},
		}))
		Expect(d.CounterInput).To(Equal(map[uint16]device.CounterInputChannels{
			0: {Index: &keys[6], Channel: &keys[7]},
		}))
		Expect(d.DigitalInput).To(Equal(map[uint16]device.DigitalInputChannels{
			0: {Index: &keys[8], Lines: map[uint8]channel.Key{3: keys[9]}},
		}))
		Expect(d.DigitalOutput).To(Equal(map[uint16]device.DigitalOutputChannels{
			1: {
				StateIndex: &keys[10],
				Lines: map[uint8]channel.CommandStatePair{
					2: {Command: keys[11], State: &keys[9]},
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
		s := legacy.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Device present",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return stat.NewWriter(tx).Set(ctx, &s)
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

	It("Should warn when a device leaves its group", func(ctx SpecContext) {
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
			return gorp.NewCreate[legacy.Key, legacy.Device]().Entry(&d).Exec(ctx, tx)
		})
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:              node.DB,
			Status:          stat,
			Legacy:          devices,
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		}))
		Expect(logs.FilterMessageSnippet("left its group").
			FilterField(zap.String("key", d.Key)).
			Len()).To(Equal(1))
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
				"analogInput": map[string]any{
					"index":    keys[0],
					"channels": map[string]any{"0": 999999, "1": keys[0]},
				},
			},
		})
		d := retrieveDevice(ctx, openNI(ctx), "01BB4F2A")
		Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{1: keys[0]}))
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
			Where(legacy.MatchKeys("lj")).
			Exists(ctx, node.DB)).To(BeTrue())
	})

	DescribeTable(
		"Should quarantine a device that cannot move",
		func(ctx SpecContext, props msgpack.EncodedJSON) {
			createLegacy(ctx, legacy.Device{
				Key:        "01BB4F2A",
				Name:       "Module",
				Make:       "NI",
				Properties: props,
			})
			expectQuarantined(ctx, openNI(ctx), "01BB4F2A")
		},
		Entry("properties that do not decode", msgpack.EncodedJSON{
			"resource_name": "Dev1",
			"analogInput":   map[string]any{"channels": "none"},
		}),
		Entry("no resource name", msgpack.EncodedJSON{}),
		Entry("a port that is not a number", msgpack.EncodedJSON{
			"resource_name": "Dev1",
			"counterInput":  map[string]any{"channels": map[string]any{"ctr": 1}},
		}),
		Entry("a digital line that is not a number", msgpack.EncodedJSON{
			"resource_name": "Dev1",
			"digitalInput":  map[string]any{"channels": map[string]any{"0lx": 1}},
		}),
		Entry("a digital line with no port", msgpack.EncodedJSON{
			"resource_name": "Dev1",
			"digitalInput":  map[string]any{"channels": map[string]any{"3": 1}},
		}),
	)

	It("Should run once", func(ctx SpecContext) {
		createLegacy(ctx, legacy.Device{
			Key:        "01BB4F2A",
			Name:       "Module",
			Make:       "NI",
			Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
		})
		first := MustSucceed(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     node.DB,
			Status: stat,
			Legacy: devices,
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
			Where(legacy.MatchKeys("01BB4F2B")).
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
		s := legacy.Status{
			Owner:   new(d.ResourceID()),
			Name:    d.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantSuccess,
			Message: "Device present",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return stat.NewWriter(tx).Set(ctx, &s)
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

	It("Should move a module of a quarantined chassis as a standalone device", func(
		ctx SpecContext,
	) {
		createLegacy(ctx, legacy.Device{
			Key:        "01C0FFEE",
			Name:       "Chassis",
			Make:       "NI",
			Model:      "cDAQ-9178",
			Properties: msgpack.EncodedJSON{"is_chassis": true},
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
		b, closer := MustSucceed2(node.DB.Get([]byte("sy_device_quarantine/" + parent)))
		DeferClose(closer)
		Expect(string(b)).To(ContainSubstring(parent))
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
			v2.DigitalWriteConfig,
		]{DB: node.DB, Name: config.TableName("ni_digital_write")}))
		Expect(gorp.NewCreate[uuid.UUID, v2.DigitalWriteConfig]().
			Entries(&[]v2.DigitalWriteConfig{moved, gone}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(stored.Close()).To(Succeed())
		svc := openNI(ctx)
		channelOf := func(key uuid.UUID) map[string]any {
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
