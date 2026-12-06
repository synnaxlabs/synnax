// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Certificate", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })
	create := func(ctx SpecContext, c *certificate.Certificate) {
		GinkgoHelper()
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.certs.NewWriter(tx).Create(ctx, c, nil)
		})).To(Succeed())
	}
	// devicesUsing returns the devices that use the certificate with key.
	devicesUsing := func(ctx SpecContext, key certificate.Key) []resource.ID {
		GinkgoHelper()
		uses := MustSucceed(e.certs.Uses(ctx, e.db, key))
		return lo.Filter(uses, func(id resource.ID, _ int) bool {
			return id.Type == resource.TypeDevice
		})
	}

	Describe("CertificateReference", func() {
		It("Should list an OPC UA device as a use of its certificates", func(
			ctx SpecContext,
		) {
			pem, _ := certtestutil.NewPair()
			server := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: "Server"},
				Pem:  pem,
			}}
			create(ctx, &server)
			client := certificate.Certificate{Variant: certificate.FileCertificate{
				Base:            certificate.Base{Name: "Client"},
				CertificatePath: "/pki/client.der",
				Rack:            e.racks.EmbeddedKey,
			}}
			create(ctx, &client)
			dev := e.create(ctx, opcMake, map[string]any{
				"server_certificate": server.Base().Key.String(),
				"client_certificate": client.Base().Key.String(),
			})
			for _, c := range []certificate.Certificate{server, client} {
				Expect(devicesUsing(ctx, c.Base().Key)).
					To(HaveExactElements(dev.ResourceID()))
			}
		})

		It("Should refuse a file certificate of another rack", func(ctx SpecContext) {
			other := rack.Rack{Name: "Other"}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.racks.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			client := certificate.Certificate{Variant: certificate.FileCertificate{
				Base:            certificate.Base{Name: "Client"},
				CertificatePath: "/pki/client.der",
				Rack:            other.Key,
			}}
			create(ctx, &client)
			dev := device.Device{
				Key:      uuid.New().String(),
				Rack:     e.racks.EmbeddedKey,
				Location: "opc.tcp://localhost:4840",
				Make:     opcMake,
				Model:    "OPC UA",
				Name:     "Pump PLC",
				Properties: msgpack.EncodedJSON{"connection": map[string]any{
					"client_certificate": client.Base().Key.String(),
				}},
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.devices.NewWriter(tx).Create(ctx, &dev)
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(fmt.Sprintf(
					"certificate \"Client\" is a file of rack %d, not of rack %d",
					other.Key,
					e.racks.EmbeddedKey,
				))),
			))
		})

		It("Should ignore a device of another make", func(ctx SpecContext) {
			client := certificate.Certificate{Variant: certificate.FileCertificate{
				Base:            certificate.Base{Name: "Client"},
				CertificatePath: "/pki/client.der",
				Rack:            e.racks.EmbeddedKey,
			}}
			create(ctx, &client)
			e.create(ctx, "modbus", map[string]any{
				"client_certificate": client.Base().Key.String(),
			})
			Expect(devicesUsing(ctx, client.Base().Key)).To(BeEmpty())
		})
	})
})
