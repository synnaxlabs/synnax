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
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Modbus cut", func() {
	var (
		node    testutil.Node
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		probe := testutil.NewNode(ctx)
		rackKey = MustOpenContext(svctestutil.OpenLayer(ctx, probe)).Rack.EmbeddedKey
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
				Key:      "pump-plc",
				Rack:     rackKey,
				Location: "127.0.0.1:502",
				Make:     "modbus",
				Model:    "Modbus",
				Name:     "Pump PLC",
				Properties: map[string]any{"connection": map[string]any{
					"host": "127.0.0.1",
					"port": 502,
				}},
			},
		)).To(Succeed())
	})

	It("Should move a legacy Modbus device into the server table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var s server.Server
		Expect(layer.Modbus.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("pump-plc"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Pump PLC"))
		Expect(s.Rack).To(Equal(rackKey))
		tcp, ok := s.Connection.Variant.(server.TCPConnection)
		Expect(ok).To(BeTrue())
		Expect(tcp.Address.Host).To(Equal("127.0.0.1"))
		By("Deleting the legacy row")
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("pump-plc")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point a policy on a legacy Modbus device at the moved server", func(
		ctx SpecContext,
	) {
		key := storeRetrievePolicy(ctx, node.DB, device.ResourceID("pump-plc"))
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, key)).To(Equal([]resource.ID{
			server.ResourceID(device.TypedKey("pump-plc")),
		}))
	})
})
