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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CAN cut", func() {
	var (
		node testutil.Node
		key  uuid.UUID
	)
	BeforeEach(func(ctx SpecContext) {
		key = uuid.New()
		node, _ = newLegacyDeviceNode(ctx, device.Device{
			Key:        key.String(),
			Location:   "can0",
			Make:       "can",
			Model:      "can",
			Name:       "Engine bus",
			Properties: map[string]any{"port": "can0"},
		})
	})

	It("Should point a policy on a legacy CAN device at the moved bus", func(
		ctx SpecContext,
	) {
		policyKey := storeRetrievePolicy(
			ctx,
			node.DB,
			device.Device{Key: key.String()}.ResourceID(),
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, policyKey)).To(Equal([]resource.ID{
			canbus.ResourceID(key),
		}))
	})

	It("Should give a policy on every device the CAN bus type", func(ctx SpecContext) {
		all := resource.ID{Type: resource.TypeDevice}
		policyKey := storeRetrievePolicy(ctx, node.DB, all)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, policyKey)).
			To(ContainElement(resource.ID{Type: resource.TypeCANBus}))
	})
})
