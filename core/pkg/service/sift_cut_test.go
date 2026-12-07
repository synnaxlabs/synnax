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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secretversions "github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Sift cut", func() {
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
			Integrations: []string{environment.Integration},
		})).To(Succeed())
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			device.Device{
				Key:        "plant-sift",
				Rack:       coreRack.Key,
				Location:   "Sift",
				Make:       "sift",
				Model:      "Sift",
				Name:       "Production",
				Properties: map[string]any{"uri": "https://api.siftstack.com"},
			},
		)).To(Succeed())
	})

	It("Should quarantine a legacy Sift device with no API key on open", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		Expect(layer.Sift.Environments.NewRetrieve().
			Where(environment.MatchKeys(device.TypedKey("plant-sift"))).
			Exists(ctx, node.DB)).To(BeFalse())
		_, closer := MustSucceed2(
			node.DB.Get([]byte("sy_device_quarantine/plant-sift")),
		)
		Expect(closer.Close()).To(Succeed())
	})

	It("Should point the policies on a legacy Sift device at its environment", func(
		ctx SpecContext,
	) {
		markApplied(ctx, node.DB, types.Name[secret.Secret](), lo.Map(
			secretversions.NewMigrations(coreRack.Key),
			func(m gorp.Migration, _ int) string { return m.Key() },
		)...)
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Key: uuid.New(), Name: "Sift API key"},
		}}
		Expect(gorp.WrapWriter[secret.Key, secret.Secret](node.DB).Set(ctx, apiKey)).
			To(Succeed())
		Expect(gorp.WrapWriter[device.Key, device.Device](node.DB).Set(
			ctx,
			device.Device{
				Key:      "staging-sift",
				Rack:     coreRack.Key,
				Location: "Sift",
				Make:     "sift",
				Model:    "Sift",
				Name:     "Staging",
				Properties: map[string]any{
					"uri":     "https://api.siftstack.com",
					"api_key": apiKey.Base().Key.String(),
				},
			},
		)).To(Succeed())
		one := storeRetrievePolicy(ctx, node.DB, device.ResourceID("staging-sift"))
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			environment.ResourceID(device.TypedKey("staging-sift")),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeSiftEnvironment},
		))
	})

	It("Should keep the policies on a quarantined Sift device", func(
		ctx SpecContext,
	) {
		one := storeRetrievePolicy(ctx, node.DB, device.ResourceID("plant-sift"))
		every := storeRetrievePolicy(
			ctx,
			node.DB,
			resource.ID{Type: resource.TypeDevice},
		)
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, one)).To(Equal([]resource.ID{
			device.ResourceID("plant-sift"),
		}))
		Expect(policyObjects(ctx, layer, node.DB, every)).To(ContainElements(
			resource.ID{Type: resource.TypeDevice},
			resource.ID{Type: resource.TypeSiftEnvironment},
		))
	})
})
