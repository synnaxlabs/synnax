// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Checks", func() {
	var (
		tx    gorp.Tx
		racks *rack.Service
		certs *certificate.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		channeltestutil.OpenGroups(ctx, db)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      db,
			HostKey: 1,
			Status:  statuses,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, db, roles),
			),
			HealthCheckInterval: telem.Hour,
		}))
		certs = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB: db,
			Secret: secrettestutil.OpenService(ctx, db, secret.ServiceConfig{
				EncryptionKey: secret.NewEncryptionKey(),
			}),
			Status:  statuses,
			Rack:    racks.EmbeddedKey,
			HostKey: 1,
		}))
		tx = DeferClose(db.OpenTx())
	})

	Describe("CheckRack", func() {
		var key rack.Key
		BeforeEach(func(ctx SpecContext) {
			r := rack.Rack{
				Name:         "Stand",
				Integrations: []rack.Integration{rack.IntegrationRTSP},
			}
			Expect(racks.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			key = r.Key
		})

		It("Should accept a rack that runs the integration", func(ctx SpecContext) {
			Expect(hardware.CheckRack(ctx, tx, racks, key, rack.IntegrationRTSP)).
				To(Succeed())
		})

		It("Should refuse a rack that does not run the integration", func(
			ctx SpecContext,
		) {
			Expect(hardware.CheckRack(ctx, tx, racks, key, rack.IntegrationKafka)).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"rack: Stand does not run the kafka integration",
					)),
				))
		})

		It("Should refuse a rack that does not exist", func(ctx SpecContext) {
			Expect(hardware.CheckRack(ctx, tx, racks, 999, rack.IntegrationRTSP)).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("rack: rack 999 does not exist")),
				))
		})
	})

	Describe("CheckClientCertificate", func() {
		createCertificate := func(
			ctx context.Context,
			privateKey *string,
		) certificate.Key {
			GinkgoHelper()
			c := certificate.Certificate{Variant: certificate.FileCertificate{
				Name:           "Client",
				Path:           "/certs/client.pem",
				Rack:           racks.EmbeddedKey,
				PrivateKeyFile: privateKey,
			}}
			Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
			return c.Base().Key
		}

		It("Should accept no client certificate", func(ctx SpecContext) {
			Expect(hardware.CheckClientCertificate(ctx, tx, certs, tls.TLS{})).
				To(Succeed())
		})

		It("Should accept a client certificate with a private key", func(
			ctx SpecContext,
		) {
			key := createCertificate(ctx, new("client.key"))
			Expect(hardware.CheckClientCertificate(
				ctx, tx, certs, tls.TLS{ClientCertificate: &key},
			)).To(Succeed())
		})

		It("Should refuse a client certificate with no private key", func(
			ctx SpecContext,
		) {
			key := createCertificate(ctx, nil)
			Expect(hardware.CheckClientCertificate(
				ctx, tx, certs, tls.TLS{ClientCertificate: &key},
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"transport.client_certificate: certificate has no private key",
				)),
			))
		})

		It("Should refuse a client certificate that does not exist", func(
			ctx SpecContext,
		) {
			key := uuid.New()
			Expect(hardware.CheckClientCertificate(
				ctx, tx, certs, tls.TLS{ClientCertificate: &key},
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"transport.client_certificate: certificate %s does not exist",
					key,
				)),
			))
		})
	})
})
