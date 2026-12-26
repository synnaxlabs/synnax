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
	"encoding/json/v2"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	devicev2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcuaserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// encodes checks that JSON can hold every record of type E, as each client reads them
// through it.
func encodes[K gorp.Key, T any, E interface {
	*T
	gorp.Entry[K]
}](ctx context.Context, db *gorp.DB) {
	GinkgoHelper()
	var all []T
	Expect(gorp.BindValues(gorp.NewRetrieve[K, E](), &all).Exec(ctx, db)).To(Succeed())
	Expect(json.Marshal(all)).Error().ToNot(HaveOccurred())
}

var _ = Describe("Legacy device values", func() {
	// legacyDevices returns one device of each make on rack r, as a v0.62.1 Core stores
	// it.
	legacyDevices := func(r rack.Key) []device.Device {
		base := func(
			key, brand, model, location string,
			p msgpack.EncodedJSON,
		) device.Device {
			return device.Device{
				Key: key, Rack: r, Make: brand, Model: model, Location: location,
				Name: brand, Properties: p,
			}
		}
		id := func() string { return uuid.New().String() }
		return []device.Device{
			base("01BB4F2A", "NI", "NI 9205", "Dev1", msgpack.EncodedJSON{
				"resource_name": "Dev1",
			}),
			base("01BB4F2B", "NI", "cDAQ-9178", "cDAQ1", msgpack.EncodedJSON{
				"is_chassis": true, "resource_name": "cDAQ1",
			}),
			base(id(), "ethercat", "EL1008", "eth0", msgpack.EncodedJSON{
				"network": "eth0", "position": 1, "name": "Slave", "serial": 12,
			}),
			base(id(), "can", "SocketCAN", "can0", msgpack.EncodedJSON{"port": "can0"}),
			base(id(), "opc", "OPC UA", "opc.tcp://h:4840", msgpack.EncodedJSON{
				"connection": map[string]any{
					"endpoint": "opc.tcp://h:4840", "username": "me", "password": "pw",
					"client_timeout_ms": 5000,
				},
			}),
			base(id(), "opc", "OPC UA", "opc.tcp://s:4840", msgpack.EncodedJSON{
				"connection": map[string]any{
					"endpoint": "opc.tcp://s:4840", "username": "me", "password": "pw",
					"security_mode": "Sign", "security_policy": "Basic256Sha256",
					"client_certificate": "/c.der", "client_private_key": "/k.pem",
				},
			}),
			base(id(), "modbus", "Modbus", "h:502", msgpack.EncodedJSON{
				"connection": map[string]any{
					"host":       "h",
					"port":       502,
					"timeout_ms": 10,
				},
			}),
			base(id(), "mqtt", "MQTT", "h", msgpack.EncodedJSON{
				"username": "me", "password": "pw", "client_id": "c", "port": 1883,
				"secure": true, "ca_file": "/ca.pem",
				"sparkplug": map[string]any{"host_id": "s", "groups": []any{"g"}},
			}),
			base(id(), "kafka", "Kafka", "h:9092", msgpack.EncodedJSON{
				"brokers": []any{"h:9092"},
				"sasl": map[string]any{
					"mechanism": "plain", "username": "me", "password": "pw",
				},
			}),
			base(id(), "sift", "Sift", "", msgpack.EncodedJSON{
				"uri": "h:443", "api_key": id(),
			}),
			base("470010001", "LabJack", "LJM_dtT7", "ETHERNET", msgpack.EncodedJSON{
				"identifier": "Dev1",
			}),
			base(
				id(),
				"http",
				"HTTP server",
				"me:pw@h:80/a?b=c&d=e",
				msgpack.EncodedJSON{
					"version": 1, "timeout_ms": 100,
					"health_check": map[string]any{"method": "GET", "path": "/h?a=b"},
				},
			),
			base(id(), "Acme", "Widget", "bench", msgpack.EncodedJSON{"a": "b"}),
		}
	}

	// replaceValues returns v with every text and number in it replaced by next.
	var replaceValues func(v, next any) any
	replaceValues = func(v, next any) any {
		switch v := v.(type) {
		case msgpack.EncodedJSON:
			return msgpack.EncodedJSON(lo.MapValues(v, func(c any, _ string) any {
				return replaceValues(c, next)
			}))
		case map[string]any:
			return lo.MapValues(v, func(c any, _ string) any {
				return replaceValues(c, next)
			})
		case []any:
			return lo.Map(v, func(c any, _ int) any { return replaceValues(c, next) })
		case string:
			if s, ok := next.(string); ok {
				return s
			}
		case int:
			if _, ok := next.(string); !ok {
				return next
			}
		}
		return v
	}
	values := func(next any) func(*device.Device) {
		return func(d *device.Device) {
			p, ok := replaceValues(d.Properties, next).(msgpack.EncodedJSON)
			Expect(ok).To(BeTrue())
			d.Properties = p
		}
	}
	text := func(s string) func(*device.Device) {
		return func(d *device.Device) {
			d.Name, d.Location, d.Model = s, s, s
			values(s)(d)
		}
	}

	DescribeTable(
		"Should start on any value that a v0.62 store holds",
		func(ctx SpecContext, mutate func(*device.Device), deleted ...string) {
			// Only a rack that runs their integration takes brokers, clusters, and
			// environments.
			node, r := newCoreRackNode(ctx, broker.Integration)
			r.Embedded = true
			r.Integrations = []rack.Integration{
				broker.Integration, cluster.Integration, environment.Integration,
			}
			Expect(gorp.WrapWriter[rack.Key, *rack.Rack](node.DB).Set(ctx, &r)).
				To(Succeed())
			chain := lo.Map(
				deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
				func(m gorp.Migration, _ int) string { return m.Key() },
			)
			shipped := slices.Index(chain, devicev2.MakeModelMigration.Key())
			markApplied(ctx, node.DB, types.Name[device.Device](), chain[:shipped+1]...)
			markChainApplied(
				ctx,
				node.DB,
				types.Name[status.Status[any]](),
				statusversions.Migrations,
			)
			for _, d := range legacyDevices(r.Key) {
				mutate(&d)
				Expect(
					gorp.WrapWriter[device.Key, *device.Device](node.DB).Set(ctx, &d),
				).
					To(Succeed())
				Expect(gorp.WrapWriter[status.Key, *status.Status[any]](node.DB).Set(
					ctx,
					&status.Status[any]{
						Key: uuid.New().String(), Name: d.Name,
						Variant: status.VariantSuccess, Message: "Connected",
						Time: telem.Now(), Owner: new(d.ResourceID()),
					},
				)).To(Succeed())
			}
			layer := MustSucceed(svclayer.Open(ctx, node))
			encodes[uuid.UUID, nidevice.Device](ctx, node.DB)
			encodes[uuid.UUID, chassis.Chassis](ctx, node.DB)
			encodes[uuid.UUID, master.Master](ctx, node.DB)
			encodes[uuid.UUID, slave.Slave](ctx, node.DB)
			encodes[uuid.UUID, canbus.Bus](ctx, node.DB)
			encodes[uuid.UUID, opcuaserver.Server](ctx, node.DB)
			encodes[uuid.UUID, modbusserver.Server](ctx, node.DB)
			encodes[uuid.UUID, broker.Broker](ctx, node.DB)
			encodes[uuid.UUID, cluster.Cluster](ctx, node.DB)
			encodes[uuid.UUID, environment.Environment](ctx, node.DB)
			encodes[uuid.UUID, labjackdevice.Device](ctx, node.DB)
			encodes[uuid.UUID, httpserver.Server](ctx, node.DB)
			encodes[status.Key, status.Status[any]](ctx, node.DB)
			if len(deleted) > 0 {
				var all []status.Status[any]
				Expect(gorp.BindValues(
					gorp.NewRetrieve[status.Key, *status.Status[any]](), &all,
				).Exec(ctx, node.DB)).To(Succeed())
				Expect(
					lo.FilterMap(all, func(s status.Status[any], _ int) (string, bool) {
						return s.Name, s.Message == "Deleted device in the update"
					}),
				).To(ConsistOf(deleted))
			}
			Expect(gorp.NewRetrieve[device.Key, *device.Device]().Count(ctx, node.DB)).
				To(BeZero())
			Expect(layer.Close(ctx)).To(Succeed())
		},
		Entry("as the Console stores them", func(*device.Device) {}, "Acme"),
		Entry("texts that are not UTF-8", func(d *device.Device) {
			d.Name, d.Location, d.Model = "\xff", "h\xff", "\xff"
		}),
		Entry("a key that is not UTF-8", func(d *device.Device) { d.Key += "\xff" }),
		Entry("a key that is not UTF-8 and no name", func(d *device.Device) {
			d.Key, d.Name = d.Key+"\xff", ""
			d.Properties = nil
		}),
		Entry("escapes that are not UTF-8", text("%FF:%FF@h/%FF?%FF=%FF&a=%FF")),
		Entry("empty texts", text("")),
		Entry("long texts", text(strings.Repeat("a", 1<<20))),
		Entry("percent signs", text("%")),
		Entry("carets", text("^")),
		Entry("control characters", text("\x00\n\x7f")),
		Entry("a space", text(" ")),
		Entry("zeros", values(0)),
		Entry("negative numbers", values(-1)),
		Entry("huge numbers", values(1e300)),
		Entry("fractions", values(0.5)),
		Entry("the largest integer", values(int64(1<<63-1))),
		Entry("no properties", func(d *device.Device) { d.Properties = nil }),
		Entry("a rack that is gone", func(d *device.Device) { d.Rack = 1 << 30 }),
		Entry("no rack", func(d *device.Device) { d.Rack = 0 }),
		Entry(
			"a group that is gone",
			func(d *device.Device) { d.Group = new(uuid.New()) },
		),
		Entry(
			"a parent that is gone",
			func(d *device.Device) { d.Parent = new("gone") },
		),
	)
})
