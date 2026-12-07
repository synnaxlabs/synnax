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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("MQTT cut", func() {
	var (
		node     testutil.Node
		coreRack rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		probe := testutil.NewNode(ctx)
		probeLayer := MustOpenContext(svctestutil.OpenLayer(ctx, probe))
		coreName := fmt.Sprintf("Node %d", probe.Identity.HostKey)
		Expect(probeLayer.Rack.NewRetrieve().
			Where(rack.MatchNames(coreName)).
			Entry(&coreRack).
			Exec(ctx, probe.DB)).To(Succeed())

		node = testutil.NewNode(ctx)
		markApplied(ctx, node.DB, types.Name[rack.Rack](), lo.Map(
			rackversions.NewMigrations(rackversions.MigrationsConfig{}),
			func(m gorp.Migration, _ int) string { return m.Key() },
		)...)
		markApplied(ctx, node.DB, types.Name[device.Device](), lo.Map(
			deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
			func(m gorp.Migration, _ int) string { return m.Key() },
		)...)
		By("Storing the Core rack with the integrations its last boot wrote")
		Expect(gorp.WrapWriter[rack.Key, rack.Rack](node.DB).Set(ctx, rack.Rack{
			Key:          coreRack.Key,
			Name:         coreName,
			Embedded:     true,
			Integrations: []string{broker.Integration},
		})).To(Succeed())
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			device.Device{
				Key:        "plant-mqtt",
				Rack:       coreRack.Key,
				Location:   "broker.local",
				Make:       "mqtt",
				Model:      "MQTT broker",
				Name:       "Plant",
				Properties: map[string]any{},
			},
		)).To(Succeed())
	})

	It("Should move a legacy MQTT device on the Core rack into a broker", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var b broker.Broker
		Expect(layer.MQTT.Brokers.NewRetrieve().
			Where(broker.MatchKeys(device.TypedKey("plant-mqtt"))).
			Entry(&b).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(b.Name).To(Equal("Plant"))
		Expect(b.Rack).To(Equal(coreRack.Key))
		Expect(b.Address).To(Equal(net.Address{Host: "broker.local"}))
		Expect(b.Transport.Variant).To(Equal(tls.PlaintextTransport{}))
	})

	It("Should point the policies on a legacy MQTT device at its broker", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(ctx, node.DB, device.ResourceID("plant-mqtt"))
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			broker.ResourceID(device.TypedKey("plant-mqtt")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeMqttBroker},
		))
	})
})
