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
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("OPC UA cut", func() {
	var (
		node    testutil.Node
		certPEM string
	)
	BeforeEach(func(ctx SpecContext) {
		certPEM, _ = certtestutil.NewPair()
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
				Key:      "pump-plc",
				Rack:     rackKey,
				Location: "opc.tcp://localhost:4840",
				Make:     "opc",
				Model:    "OPC UA",
				Name:     "Pump PLC",
				Properties: msgpack.EncodedJSON{"connection": map[string]any{
					"endpoint":           "opc.tcp://localhost:4840",
					"username":           "operator",
					"password":           "hunter2",
					"security_mode":      "Sign",
					"security_policy":    "Basic256Sha256",
					"server_certificate": certPEM,
				}},
			},
		)).To(Succeed())
	})

	It("Should move a legacy OPC UA device with its password and certificate", func(
		ctx SpecContext,
	) {
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))

		var s server.Server
		Expect(layer.OPCUA.Servers.NewRetrieve().
			Where(server.MatchKeys(device.TypedKey("pump-plc"))).
			Entry(&s).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(s.Name).To(Equal("Pump PLC"))
		auth, ok := s.Connection.Auth.Variant.(server.UsernameAuth)
		Expect(ok).To(BeTrue())
		Expect(auth.Username).To(Equal("operator"))
		Expect(auth.Password).ToNot(BeNil())
		Expect(layer.Secret.NewRetrieve().
			Where(secret.MatchKeys(*auth.Password)).
			Exists(ctx, node.DB)).To(BeTrue())
		sign, ok := s.Connection.Security.Variant.(server.SignSecurity)
		Expect(ok).To(BeTrue())
		pinned, ok := sign.ServerTrust.Variant.(server.PinnedServerTrust)
		Expect(ok).To(BeTrue())
		var c certificate.Certificate
		Expect(layer.Certificate.NewRetrieve().
			Where(certificate.MatchKeys(pinned.Certificate)).
			Entry(&c).
			Exec(ctx, node.DB)).To(Succeed())
		stored, ok := c.Variant.(certificate.StoredCertificate)
		Expect(ok).To(BeTrue())
		Expect(stored.Pem).To(Equal(certPEM))
		Expect(layer.Device.NewRetrieve().
			Where(device.MatchKeys("pump-plc")).
			Exists(ctx, node.DB)).To(BeFalse())
	})

	It("Should point a policy on a legacy OPC UA device at the moved server", func(
		ctx SpecContext,
	) {
		key := storeRetrievePolicy(ctx, node.DB, device.ResourceID("pump-plc"))
		layer := MustOpenContext(svctestutil.OpenLayer(ctx, node))
		Expect(policyObjects(ctx, layer, node.DB, key)).To(Equal([]resource.ID{
			server.ResourceID(device.TypedKey("pump-plc")),
		}))
	})
})
