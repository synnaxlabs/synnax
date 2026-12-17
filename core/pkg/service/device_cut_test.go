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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HTTP cut", func() {
	var (
		node    testutil.Node
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		node, rackKey = newLegacyDeviceNode(ctx, device.Device{
			Key:        "weather-api",
			Location:   "api.example.com:8443",
			Make:       "http",
			Model:      "HTTP server",
			Name:       "Weather API",
			Properties: map[string]any{"version": 1, "secure": false},
		})
	})

	It("Should move a legacy HTTP device into the server table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svclayer.Open(ctx, node))

		var s server.Server
		Expect(layer.HTTP.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("weather-api"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Weather API"))
		Expect(s.Rack).To(Equal(rackKey))
		By("Deleting the legacy row")
		Expect(layer.Device.NewRetrieve().
			Where(gorp.MatchKeys[device.Key, *device.Device]("weather-api")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point policies on a legacy HTTP device at the moved server", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(
			ctx,
			node.DB,
			device.Device{Key: "weather-api"}.ResourceID(),
		)
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			server.ResourceID(device.TypedKey("weather-api")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElement(
			resource.ID{Type: resource.TypeHTTPServer},
		))
	})
})
