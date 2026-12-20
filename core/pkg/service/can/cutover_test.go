// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package can_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/can"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	legacydevicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Cutover", func() {
	var (
		n        testutil.Node
		services bustestutil.Services
		racks    *rack.Service
		devices  *device.Service
	)
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		services = bustestutil.OpenServices(ctx, n)
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: n.DB}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         n.DB,
			HostKey:    1,
			Status:     services.Status,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, n.DB, roles)),
			// No Driver reports for the rack, so a check would overwrite statuses.
			HealthCheckInterval: telem.Hour,
		}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     n.DB,
			Status: services.Status,
		}))
	})

	open := func(ctx SpecContext) *can.Service {
		GinkgoHelper()
		return MustOpen(can.OpenService(ctx, can.ServiceConfig{
			DB:      n.DB,
			Channel: services.Channel,
			ICD:     services.ICD,
			Status:  services.Status,
			Legacy:  devices,
		}))
	}

	create := func(ctx SpecContext, key string, props map[string]any) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Key:        key,
			Rack:       racks.EmbeddedKey,
			Location:   "can1",
			Make:       "can",
			Model:      "can",
			Name:       "Engine bus",
			Properties: props,
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		return dev
	}

	retrieve := func(ctx SpecContext, svc *can.Service, key canbus.Key) canbus.Bus {
		GinkgoHelper()
		var b canbus.Bus
		Expect(svc.Buses.NewRetrieve().
			Where(canbus.MatchKeys(key)).
			Entry(&b).
			Exec(ctx, n.DB)).To(Succeed())
		return b
	}

	It("Should move a CAN device into a bus under its key", func(ctx SpecContext) {
		key := uuid.New()
		chs := lo.Times(3, func(int) channel.Key {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint8T,
				Virtual:  true,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return services.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		})
		create(ctx, key.String(), map[string]any{
			"backend":     "socketcan",
			"port":        "can1",
			"bitrate":     250000,
			"fd":          map[string]any{"data_bitrate": 4000000},
			"listen_only": true,
			"read": map[string]any{
				"entry#message": map[string]any{
					"index":    chs[0],
					"channels": map[string]any{"/rpm": chs[1]},
				},
			},
			"write": map[string]any{"target#field": chs[2]},
		})
		svc := open(ctx)
		Expect(retrieve(ctx, svc, key)).To(Equal(canbus.Bus{
			Key:  key,
			Rack: racks.EmbeddedKey,
			Name: "Engine bus",
			Adapter: canbus.Adapter{
				Variant: canbus.SocketcanAdapter{Interface: "can1"},
			},
			Bitrate:    250000,
			Fd:         &canbus.FD{DataBitrate: 4000000},
			ListenOnly: true,
			Reads: map[string]canbus.ReadChannels{
				"entry#message": {
					Index:    chs[0],
					Channels: map[string]channel.Key{"/rpm": chs[1]},
				},
			},
			Writes: map[string]canbus.WriteChannel{"target#field": {Channel: chs[2]}},
		}))
		Expect(devices.NewRetrieve().Count(ctx, n.DB)).To(BeZero())
	})

	It("Should drop the channels that no longer exist and still move the device", func(
		ctx SpecContext,
	) {
		chs := lo.Times(2, func(int) channel.Key {
			ch := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Uint8T,
				Virtual:  true,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return services.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		})
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return services.Channel.NewWriter(tx).Delete(ctx, chs[1], false)
		})).To(Succeed())
		key := uuid.New()
		create(ctx, key.String(), map[string]any{
			"port":  "can0",
			"write": map[string]any{"kept#field": chs[0], "gone#field": chs[1]},
		})
		b := retrieve(ctx, open(ctx), key)
		Expect(b.Writes).To(Equal(map[string]canbus.WriteChannel{
			"kept#field": {Channel: chs[0]},
			"gone#field": {},
		}))
		Expect(devices.NewRetrieve().Count(ctx, n.DB)).To(BeZero())
	})

	It("Should fill the defaults of a CAN device", func(ctx SpecContext) {
		key := uuid.New()
		create(ctx, key.String(), map[string]any{
			"port": "can0",
			"fd":   map[string]any{},
		})
		b := retrieve(ctx, open(ctx), key)
		Expect(b.Adapter).
			To(Equal(canbus.Adapter{Variant: canbus.SocketcanAdapter{Interface: "can0"}}))
		Expect(b.Bitrate).To(BeEquivalentTo(500000))
		Expect(b.Fd).To(Equal(&canbus.FD{DataBitrate: 2000000}))
	})

	It("Should keep the status of a moved device", func(ctx SpecContext) {
		key := uuid.New()
		dev := create(ctx, key.String(), map[string]any{"port": "can0"})
		prev := legacydevicev2.Status{
			Owner:   new(dev.ResourceID()),
			Name:    dev.Name,
			Time:    telem.TimeStamp(42),
			Variant: status.VariantWarning,
			Message: "Failed to reach device",
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return services.Status.NewMigrationWriter(tx).Set(ctx, new(prev.ToAny()))
		})).To(Succeed())
		svc := open(ctx)
		var st canbus.Status
		Expect(services.Status.NewRetrieve[canbus.StatusDetails]().
			Where(status.MatchOwners[canbus.StatusDetails](canbus.ResourceID(key))).
			Entry(&st).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(st.Message).To(Equal("Failed to reach device"))
		Expect(st.Time).To(Equal(telem.TimeStamp(42)))
		Expect(st.Details.State).To(Equal(canbus.StateClosed))
		Expect(svc.Buses.NewRetrieve().Count(ctx, n.DB)).To(Equal(1))
	})

	DescribeTable("Should drop a CAN device that cannot move", func(
		ctx SpecContext,
		key string,
		props map[string]any,
	) {
		create(ctx, key, props)
		svc := open(ctx)
		Expect(svc.Buses.NewRetrieve().Count(ctx, n.DB)).To(BeZero())
		Expect(devices.NewRetrieve().Count(ctx, n.DB)).To(BeZero())
	},
		Entry("whose key is not a UUID", "engine", map[string]any{"port": "can0"}),
		Entry("whose properties do not decode", uuid.New().String(), map[string]any{
			"port": 5,
		}),
		Entry("with no interface", uuid.New().String(), map[string]any{"port": ""}),
		Entry("with an unknown backend", uuid.New().String(), map[string]any{
			"backend": "pcan",
			"port":    "can0",
		}),
	)

	It("Should warn that a device in a group leaves it", func(ctx SpecContext) {
		key := uuid.New()
		dev := create(ctx, key.String(), map[string]any{"port": "can0"})
		g := group.Group{Name: "Buses", Parent: new(racks.EmbeddedKey.ResourceID())}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return services.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		dev.Group = &g.Key
		Expect(gorp.WrapWriter[device.Key, *device.Device](n.DB).Set(ctx, &dev)).
			To(Succeed())
		core, logs := observer.New(zapcore.WarnLevel)
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		svc := MustOpen(can.OpenService(ctx, can.ServiceConfig{
			DB:              n.DB,
			Channel:         services.Channel,
			ICD:             services.ICD,
			Status:          services.Status,
			Legacy:          devices,
			Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
		}))
		Expect(retrieve(ctx, svc, key).Name).To(Equal("Engine bus"))
		Expect(logs.FilterMessageSnippet("left its group").
			FilterField(zap.String("key", dev.Key)).
			Len()).To(Equal(1))
	})

	It("Should leave the devices of other makes", func(ctx SpecContext) {
		dev := device.Device{
			Key:        uuid.New().String(),
			Rack:       racks.EmbeddedKey,
			Location:   "/dev/ttyUSB0",
			Make:       "serial",
			Model:      "serial",
			Name:       "GPS",
			Properties: map[string]any{"port": "/dev/ttyUSB0"},
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
		})).To(Succeed())
		svc := open(ctx)
		Expect(devices.NewRetrieve().Count(ctx, n.DB)).To(Equal(1))
		Expect(svc.Buses.NewRetrieve().Count(ctx, n.DB)).To(BeZero())
	})
})
