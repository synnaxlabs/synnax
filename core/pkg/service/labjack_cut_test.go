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
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("LabJack cut", func() {
	var node testutil.Node
	BeforeEach(func(ctx SpecContext) {
		probe := testutil.NewNode(ctx)
		rackKey := MustOpenContext(svctestutil.OpenLayer(ctx, probe)).Rack.EmbeddedKey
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
				Key:        "470010001",
				Rack:       rackKey,
				Location:   "LJM_ctUSB",
				Make:       "LabJack",
				Model:      "LJM_dtT7",
				Name:       "T7",
				Properties: msgpack.EncodedJSON{"identifier": "t7"},
			},
		)).To(Succeed())
	})

	It("Should move a legacy LabJack device into the typed device table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var d labjackdevice.Device
		Expect(layer.LabJack.Devices.NewRetrieve().
			Where(labjackdevice.MatchKeys(device.TypedKey("470010001"))).
			Entry(&d).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(d.Name).To(Equal("T7"))
		Expect(d.Serial).To(Equal(uint32(470010001)))
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("470010001")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point policies on a legacy LabJack device at the moved device", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(ctx, node.DB, device.ResourceID("470010001"))
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			labjackdevice.ResourceID(device.TypedKey("470010001")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeLabjackDevice},
		))
	})
})
