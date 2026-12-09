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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("NI cut", func() {
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) {
		probe := testutil.NewNode(ctx)
		rackKey := MustOpenContext(svclayer.Open(ctx, probe)).Rack.EmbeddedKey
		node = testutil.NewNode(ctx)
		markApplied(
			ctx,
			node.DB,
			types.Name[device.Device](),
			lo.Map(
				deviceversions.NewMigrations(deviceversions.MigrationsConfig{}),
				func(m gorp.Migration, _ int) string { return m.Key() },
			)...,
		)
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			device.Device{
				Key:        "01BB4F2A",
				Rack:       rackKey,
				Location:   "Dev1",
				Make:       "NI",
				Model:      "NI 9205",
				Name:       "Module",
				Properties: msgpack.EncodedJSON{"resource_name": "Dev1"},
			},
		)).To(Succeed())
	})

	It("Should move a legacy NI device into the typed device table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))

		var d nidevice.Device
		Expect(layer.NI.Devices.NewRetrieve().
			Where(nidevice.MatchKeys(device.TypedKey("01BB4F2A"))).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(d.Name).To(Equal("Module"))
		Expect(d.ResourceName).To(Equal("Dev1"))
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("01BB4F2A")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point the policies on a legacy NI device at the moved device", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(ctx, node.DB, device.ResourceID("01BB4F2A"))
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			nidevice.ResourceID(device.TypedKey("01BB4F2A")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ConsistOf(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeNIChassis},
			resource.ID{Type: resource.TypeNIDevice},
			resource.ID{Type: resource.TypeEtherCATMaster},
			resource.ID{Type: resource.TypeEtherCATSlave},
			resource.ID{Type: resource.TypeOPCUAServer},
			resource.ID{Type: resource.TypeModbusServer},
			resource.ID{Type: resource.TypeCANBus},
			resource.ID{Type: resource.TypeLabjackDevice},
			resource.ID{Type: resource.TypeKafkaCluster},
			resource.ID{Type: resource.TypeHTTPServer},
			resource.ID{Type: resource.TypeMqttBroker},
			resource.ID{Type: resource.TypeSiftEnvironment},
			resource.ID{Type: resource.TypeSerialPort},
			resource.ID{Type: resource.TypeTCPServer},
			resource.ID{Type: resource.TypeUDPSocket},
		))
	})
})
