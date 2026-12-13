// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

// The spec seeds the device table as a v0.62 Core stores it, with a device of every
// make that a typed table took over, and one of a make that none did.
var _ = Describe("Legacy device upgrade", func() {
	It("Should move a device of every make and drop the rest", func(ctx SpecContext) {
		node, _ := newCoreRackNode(ctx, cluster.Integration)
		var coreRack rack.Rack
		Expect(gorp.NewRetrieve[rack.Key, rack.Rack]().
			Where(gorp.Match[rack.Key, rack.Rack](
				func(_ gorp.Context, r *rack.Rack) (bool, error) {
					return r.Embedded, nil
				},
			)).
			Entry(&coreRack).
			Exec(ctx, node.DB)).To(Succeed())
		coreRack.Integrations = []string{
			cluster.Integration,
			broker.Integration,
			environment.Integration,
		}
		Expect(gorp.WrapWriter[rack.Key, rack.Rack](node.DB).Set(ctx, coreRack)).
			To(Succeed())
		storeLegacyDevices(ctx, node.DB, coreRack.Key, legacyDevicesOfEveryMake()...)

		layer := MustOpenContext(svclayer.Open(ctx, node))

		Expect(MustSucceed(layer.Device.NewRetrieve().Count(ctx, node.DB))).
			To(BeZero())
		for name, count := range typedCounts(ctx, layer, node.DB) {
			Expect(count).To(Equal(1), "%s", name)
		}
	})
})

// legacyDevicesOfEveryMake returns one legacy device of each make that a typed table
// took over, and one of a make that none did.
func legacyDevicesOfEveryMake() []device.Device {
	return []device.Device{
		{
			Key:        "weather-api",
			Location:   "api.example.com:8443",
			Make:       "http",
			Model:      "HTTP server",
			Name:       "Weather API",
			Properties: map[string]any{"version": 1, "secure": false},
		},
		{
			Key:        "plant-kafka",
			Location:   "Kafka",
			Make:       "kafka",
			Model:      "Kafka",
			Name:       "Plant Kafka",
			Properties: map[string]any{"brokers": []any{"a.local:9092"}},
		},
		{
			Key:        "plant-mqtt",
			Location:   "broker.local",
			Make:       "mqtt",
			Model:      "MQTT broker",
			Name:       "Plant MQTT",
			Properties: map[string]any{},
		},
		{
			Key:        "plant-sift",
			Location:   "Sift",
			Make:       "sift",
			Model:      "Sift",
			Name:       "Production",
			Properties: map[string]any{"uri": "https://api.siftstack.com"},
		},
		{
			Key:      "pump-opc",
			Location: "opc.tcp://localhost:4840",
			Make:     "opc",
			Model:    "OPC UA",
			Name:     "Pump OPC",
			Properties: map[string]any{"connection": map[string]any{
				"endpoint": "opc.tcp://localhost:4840",
			}},
		},
		{
			Key:      "pump-modbus",
			Location: "127.0.0.1:502",
			Make:     "modbus",
			Model:    "Modbus",
			Name:     "Pump Modbus",
			Properties: map[string]any{"connection": map[string]any{
				"host": "127.0.0.1",
				"port": 502,
			}},
		},
		{
			Key:      "ethercat_slave_1",
			Location: "eth0",
			Make:     "ethercat",
			Model:    "slave",
			Name:     "EL3104",
			Properties: map[string]any{
				"network":  "eth0",
				"position": 0,
				"serial":   1,
				"pdos": map[string]any{
					"inputs":  []any{},
					"outputs": []any{},
				},
			},
		},
		{
			Key:        "470010001",
			Location:   "LJM_ctUSB",
			Make:       "LabJack",
			Model:      "LJM_dtT7",
			Name:       "T7",
			Properties: map[string]any{"identifier": "t7"},
		},
		{
			Key:        "01BB4F2A",
			Location:   "Dev1",
			Make:       "NI",
			Model:      "NI 9205",
			Name:       "Module",
			Properties: map[string]any{"resource_name": "Dev1"},
		},
		{
			Key:        uuid.New().String(),
			Location:   "can0",
			Make:       "can",
			Model:      "can",
			Name:       "Engine bus",
			Properties: map[string]any{"port": "can0"},
		},
		{
			Key:        "acme-1",
			Location:   "bench",
			Make:       "Acme",
			Model:      "Widget",
			Name:       "Custom",
			Properties: map[string]any{"anything": 1.0},
		},
	}
}

// typedCounts returns the number of records in each typed table that a legacy device
// moves to.
func typedCounts(
	ctx context.Context,
	l *service.Layer,
	db *gorp.DB,
) map[string]int {
	GinkgoHelper()
	return map[string]int{
		"http":     MustSucceed(l.HTTP.Servers.NewRetrieve().Count(ctx, db)),
		"kafka":    MustSucceed(l.Kafka.Clusters.NewRetrieve().Count(ctx, db)),
		"mqtt":     MustSucceed(l.MQTT.Brokers.NewRetrieve().Count(ctx, db)),
		"sift":     MustSucceed(l.Sift.Environments.NewRetrieve().Count(ctx, db)),
		"opcua":    MustSucceed(l.OPCUA.Servers.NewRetrieve().Count(ctx, db)),
		"modbus":   MustSucceed(l.Modbus.Servers.NewRetrieve().Count(ctx, db)),
		"ethercat": MustSucceed(l.EtherCAT.Slaves.NewRetrieve().Count(ctx, db)),
		"labjack":  MustSucceed(l.LabJack.Devices.NewRetrieve().Count(ctx, db)),
		"ni":       MustSucceed(l.NI.Devices.NewRetrieve().Count(ctx, db)),
		"can":      MustSucceed(l.CAN.Buses.NewRetrieve().Count(ctx, db)),
	}
}
