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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("HTTP cut", func() {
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
				Key:        "weather-api",
				Rack:       rackKey,
				Location:   "api.example.com:8443",
				Make:       "http",
				Model:      "HTTP server",
				Name:       "Weather API",
				Properties: map[string]any{"version": 1, "secure": false},
			},
		)).To(Succeed())
	})

	It("Should move a legacy HTTP device into the server table", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var s server.Server
		Expect(layer.HTTP.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("weather-api"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Weather API"))
		Expect(s.Rack).To(Equal(rackKey))
		By("Deleting the legacy row")
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("weather-api")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point policies on a legacy HTTP device at the moved server", func(
		ctx SpecContext,
	) {
		chainKeys := func(chain []gorp.Migration) []string {
			return lo.Map(chain, func(m gorp.Migration, _ int) string {
				return m.Key()
			})
		}
		markApplied(
			ctx,
			node.DB,
			types.Name[role.Role](),
			chainKeys(roleversions.Migrations)...,
		)
		markApplied(
			ctx,
			node.DB,
			types.Name[policy.Policy](),
			chainKeys(policyversions.Migrations)...,
		)
		r := role.Role{Key: uuid.New(), Name: "Operator"}
		Expect(gorp.WrapWriter[role.Key, role.Role](node.DB).Set(ctx, r)).
			To(Succeed())
		one := policy.Policy{
			Key:     uuid.New(),
			Name:    "One device",
			Role:    r.Key,
			Objects: []resource.ID{device.ResourceID("weather-api")},
			Actions: []access.Action{access.ActionRetrieve},
		}
		every := policy.Policy{
			Key:     uuid.New(),
			Name:    "Every device",
			Role:    r.Key,
			Objects: []resource.ID{{Type: resource.TypeDevice}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[policy.Key, policy.Policy](node.DB).Set(
			ctx,
			one,
			every,
		)).To(Succeed())

		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		objects := func(key policy.Key) []resource.ID {
			GinkgoHelper()
			var p policy.Policy
			Expect(layer.RBAC.Policy.NewRetrieve().
				Where(policy.MatchKeys(key)).
				Entry(&p).
				Exec(ctx, node.DB)).To(Succeed())
			return p.Objects
		}
		Expect(objects(one.Key)).To(Equal([]resource.ID{
			server.ResourceID(device.TypedKey("weather-api")),
		}))
		Expect(objects(every.Key)).To(ContainElement(
			resource.ID{Type: resource.TypeHTTPServer},
		))
	})
})
