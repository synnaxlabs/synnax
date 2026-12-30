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
	"fmt"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	devicev0 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v0"
	devicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secretversions "github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// The specs seed the device table with a device of every make that a typed table took
// over, and one of a make that none did.
var _ = Describe("Legacy device upgrade", func() {
	DescribeTable("Should move a device of every make and drop the rest", func(
		ctx SpecContext,
		store func(context.Context, *gorp.DB, rack.Key, []device.Device),
	) {
		node, rackKey, devices := newLegacyUpgrade(ctx)
		store(ctx, node.DB, rackKey, devices)

		layer := MustOpenContext(svclayer.Open(ctx, node))

		Expect(MustSucceed(layer.Device.NewRetrieve().Count(ctx, node.DB))).
			To(BeZero())
		for name, count := range typedCounts(ctx, layer, node.DB) {
			Expect(count).To(Equal(1), "%s", name)
		}
		var left []status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](lo.Map(
				devices,
				func(d device.Device, _ int) resource.ID { return d.ResourceID() },
			)...)).
			Entries(&left).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(left).To(BeEmpty())
		var servers []httpserver.Server
		Expect(layer.HTTP.Servers.NewRetrieve().Entries(&servers).Exec(ctx, node.DB)).
			To(Succeed())
		Expect(servers).To(HaveLen(1))
		var carried status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](httpserver.ResourceID(servers[0].Key))).
			Entry(&carried).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(carried.Variant).To(Equal(status.VariantDisabled))
	},
		Entry("from v0.62", storeReleasedDevices),
		Entry("from the first stored shape", storeFirstShapeDevices),
	)

	It("Should number the devices of every make that share one name, and say so", func(
		ctx SpecContext,
	) {
		node, rackKey, devices := newLegacyUpgrade(ctx)
		for i := range devices {
			devices[i].Name = "Fridge PLC"
		}
		storeReleasedDevices(ctx, node.DB, rackKey, devices)
		layer := MustOpenContext(svclayer.Open(ctx, node))

		moved := lo.Reject(devices, func(d device.Device, _ int) bool {
			return d.Make == "Acme"
		})
		want := make([]string, 1, len(moved))
		want[0] = "Fridge PLC"
		for i := range len(moved) - 1 {
			want = append(want, fmt.Sprintf("Fridge PLC (%d)", i+1))
		}
		records := MustSucceed(layer.Resource.Search(
			ctx, node.DB, resource.SearchQuery{Types: []resource.Type{
				resource.TypeCANBus,
				resource.TypeEtherCATSlave,
				resource.TypeHTTPServer,
				resource.TypeKafkaCluster,
				resource.TypeLabjackDevice,
				resource.TypeModbusServer,
				resource.TypeMqttBroker,
				resource.TypeNIDevice,
				resource.TypeOPCUAServer,
				resource.TypeSiftEnvironment,
			}},
		))
		Expect(lo.Map(records, func(r resource.Resource, _ int) string {
			return r.Name
		})).To(ConsistOf(want))

		var statuses []status.Status[any]
		Expect(layer.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, node.DB)).
			To(Succeed())
		var listed strings.Builder
		owned := make(map[resource.ID]string)
		for _, s := range statuses {
			if s.Message == "Renamed records with taken names" {
				listed.WriteString(s.Description)
			}
			if s.Owner != nil {
				owned[*s.Owner] = s.Name
			}
		}
		for _, r := range records {
			Expect(owned).To(HaveKeyWithValue(r.ID, r.Name))
			if r.Name != "Fridge PLC" {
				Expect(strings.Count(listed.String(), "is now `"+r.Name+"`")).
					To(Equal(1), r.Name)
			}
		}
	})
})

// newLegacyUpgrade returns a node that has not opened a layer, the key of its rack,
// which can hold a device of every make, and the devices of an upgrade spec.
func newLegacyUpgrade(ctx SpecContext) (testutil.Node, rack.Key, []device.Device) {
	GinkgoHelper()
	node, _ := newCoreRackNode(ctx, cluster.Integration)
	var coreRack rack.Rack
	Expect(gorp.BindValue(
		gorp.NewRetrieve[rack.Key, *rack.Rack]().
			Where(gorp.Match[rack.Key, *rack.Rack](
				func(_ gorp.Context, r *rack.Rack) (bool, error) {
					return r.Embedded, nil
				},
			)),
		&coreRack,
	).Exec(ctx, node.DB)).To(Succeed())
	coreRack.Integrations = []rack.Integration{
		cluster.Integration,
		broker.Integration,
		environment.Integration,
	}
	Expect(gorp.WrapWriter[rack.Key, *rack.Rack](node.DB).Set(ctx, &coreRack)).
		To(Succeed())
	markChainApplied(
		ctx,
		node.DB,
		types.Name[secret.Secret](),
		secretversions.NewMigrations(coreRack.Key),
	)
	apiKey := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Key: uuid.New(), Name: "Sift API key"},
	}}
	Expect(gorp.WrapWriter[secret.Key, *secret.Secret](node.DB).Set(ctx, &apiKey)).
		To(Succeed())
	devices := legacyDevicesOfEveryMake()
	for _, d := range devices {
		if d.Make == "sift" {
			d.Properties["api_key"] = apiKey.Base().Key.String()
		}
	}
	return node, coreRack.Key, devices
}

// storeFirstShapeDevices stores devices on rackKey in the first stored shape, with no
// device migration applied, so that the whole device chain runs.
func storeFirstShapeDevices(
	ctx context.Context,
	db *gorp.DB,
	rackKey rack.Key,
	devices []device.Device,
) {
	GinkgoHelper()
	for _, d := range devices {
		Expect(gorp.NewCreate[devicev0.Key, *devicev0.Device]().
			Entry(&devicev0.Device{
				Key:        d.Key,
				Rack:       rackKey,
				Location:   d.Location,
				Make:       d.Make,
				Model:      d.Model,
				Name:       d.Name,
				Properties: d.Properties,
			}).
			Exec(ctx, db)).To(Succeed())
	}
}

// storeReleasedDevices stores devices on rackKey as a v0.62 Core leaves them: the
// device chain applied up to the make and model migration, and each device with the
// default status that the Core gave it.
func storeReleasedDevices(
	ctx context.Context,
	db *gorp.DB,
	rackKey rack.Key,
	devices []device.Device,
) {
	GinkgoHelper()
	chain := lo.Map(
		deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
		func(m gorp.Migration, _ int) string { return m.Key() },
	)
	shipped := slices.Index(chain, devicev2.MakeModelMigration.Key())
	Expect(shipped).To(BeNumerically(">", 0))
	markApplied(ctx, db, types.Name[device.Device](), chain[:shipped+1]...)
	markChainApplied(
		ctx,
		db,
		types.Name[status.Status[any]](),
		statusversions.Migrations,
	)
	for _, d := range devices {
		d.Rack = rackKey
		Expect(gorp.WrapWriter[device.Key, *device.Device](db).Set(ctx, &d)).
			To(Succeed())
		Expect(gorp.WrapWriter[status.Key, *status.Status[any]](db).Set(
			ctx,
			&status.Status[any]{
				Key:     uuid.New().String(),
				Owner:   new(d.ResourceID()),
				Name:    d.Name,
				Variant: status.VariantWarning,
				Message: d.Name + " state unknown",
				Time:    telem.Now(),
				Details: map[string]any{"rack": rackKey, "device": d.Key},
			},
		)).To(Succeed())
	}
}

// legacyRow is one legacy device, as a v0.62 Core stores it.
type legacyRow struct {
	key, location, make, model, name string
	properties                       map[string]any
}

func (r legacyRow) device() device.Device {
	return device.Device{
		Key:        r.key,
		Location:   r.location,
		Make:       r.make,
		Model:      r.model,
		Name:       r.name,
		Properties: r.properties,
	}
}

// legacyDevicesOfEveryMake returns one legacy device of each make that a typed table
// took over, and one of a make that none did.
func legacyDevicesOfEveryMake() []device.Device {
	type props = map[string]any
	canKey := uuid.New().String()
	rows := []legacyRow{
		{
			"weather-api", "api.example.com:8443", "http", "HTTP server", "Weather API",
			props{"version": 1, "secure": false},
		},
		{
			"plant-kafka", "Kafka", "kafka", "Kafka", "Plant Kafka",
			props{"brokers": []any{"a.local:9092"}},
		},
		{"plant-mqtt", "broker.local", "mqtt", "MQTT broker", "Plant MQTT", props{}},
		{
			"plant-sift", "Sift", "sift", "Sift", "Production",
			props{"uri": "https://api.siftstack.com"},
		},
		{
			"pump-opc", "opc.tcp://localhost:4840", "opc", "OPC UA", "Pump OPC",
			props{"connection": props{"endpoint": "opc.tcp://localhost:4840"}},
		},
		{
			"pump-modbus", "127.0.0.1:502", "modbus", "Modbus", "Pump Modbus",
			props{"connection": props{"host": "127.0.0.1", "port": 502}},
		},
		{"ethercat_slave_1", "eth0", "ethercat", "slave", "EL3104", props{
			"network":  "eth0",
			"position": 0,
			"serial":   1,
			"pdos":     props{"inputs": []any{}, "outputs": []any{}},
		}},
		{
			"470010001", "LJM_ctUSB", "LabJack", "LJM_dtT7", "T7",
			props{"identifier": "t7"},
		},
		{"01BB4F2A", "Dev1", "NI", "NI 9205", "Module", props{"resource_name": "Dev1"}},
		{canKey, "can0", "can", "can", "Engine bus", props{"port": "can0"}},
		{"acme-1", "bench", "Acme", "Widget", "Custom", props{"anything": 1.0}},
	}
	return lo.Map(rows, func(r legacyRow, _ int) device.Device { return r.device() })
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
