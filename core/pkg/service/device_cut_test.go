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
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("HTTP cut", func() {
	It("Should move a legacy HTTP device into the server table", func(
		ctx SpecContext,
	) {
		probe := testutil.NewNode(ctx)
		rackKey := MustOpenContext(svctestutil.OpenLayer(ctx, probe)).Rack.EmbeddedKey
		node := testutil.NewNode(ctx)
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
				Key:        "weather-api",
				Rack:       rackKey,
				Location:   "api.example.com:8443",
				Make:       "http",
				Model:      "HTTP server",
				Name:       "Weather API",
				Properties: map[string]any{"version": 1, "secure": false},
			},
		)).To(Succeed())

		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var s server.Server
		Expect(layer.HTTP.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("weather-api"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Weather API"))
		Expect(s.Rack).To(Equal(rackKey))
		By("Keeping the legacy row that HTTP task configs still reference")
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("weather-api")).
			Exists(ctx, node.DB)).To(BeTrue())
	})
})
