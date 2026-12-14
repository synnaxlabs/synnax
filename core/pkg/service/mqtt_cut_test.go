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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MQTT cut", func() {
	var (
		node     testutil.Node
		coreRack rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		node, coreRack = newCoreRackNode(ctx, broker.Integration, device.Device{
			Key:        "plant-mqtt",
			Location:   "broker.local",
			Make:       "mqtt",
			Model:      "MQTT broker",
			Name:       "Plant",
			Properties: map[string]any{},
		})
	})

	It("Should move a legacy MQTT device on the Core rack into a broker", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))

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
		one := storeRetrievePolicy(
			ctx,
			node.DB,
			device.Device{Key: "plant-mqtt"}.ResourceID(),
		)
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			broker.ResourceID(device.TypedKey("plant-mqtt")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeMqttBroker},
		))
	})
})
