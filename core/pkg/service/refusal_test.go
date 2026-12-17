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
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Refusals", func() {
	// kinds returns the kind and name of each refusal of l.
	kinds := func(
		ctx SpecContext,
		l *service.Layer,
		db *gorp.DB,
		fips bool,
	) []string {
		GinkgoHelper()
		refusals := MustSucceed(l.Refusals(ctx, db, fips))
		return lo.Map(refusals, func(r service.Refusal, _ int) string {
			return r.Kind + ": " + r.Name
		})
	}

	It("Should return nothing for a new Core", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l := MustOpenContext(svclayer.Open(ctx, n))
		Expect(l.Refusals(ctx, n.DB, true)).To(BeEmpty())
		Expect(l.Refusals(ctx, n.DB, false)).To(BeEmpty())
	})

	Describe("Stored records", func() {
		var (
			n testutil.Node
			l *service.Layer
		)
		BeforeEach(func(ctx SpecContext) {
			n = testutil.NewNode(ctx)
			l = MustOpenContext(svclayer.Open(ctx, n))
			aead := MustSucceed(secret.OpenCipher(
				ctx,
				n.DB,
				secret.EncryptionKey{1},
				"sy_password_data_key",
			))
			key := uuid.New()
			Expect(gorp.WrapWriter[password.Key, *password.Password](n.DB).Set(
				ctx,
				&password.Password{
					Key:      key,
					Subject:  user.User{Key: uuid.New()}.ResourceID(),
					Username: "hari",
					Hash: aead.Seal(
						nil,
						nil,
						[]byte("$argon2id$v=19$m=8,t=1,p=1$c2FsdA$a2V5"),
						key[:],
					),
				},
			)).To(Succeed())

			rsaKey := MustSucceed(rsa.GenerateKey(rand.Reader, 1024))
			tmpl := &x509.Certificate{
				SerialNumber: big.NewInt(1),
				Subject:      pkix.Name{CommonName: "plc"},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
			}
			der := MustSucceed(
				x509.CreateCertificate(
					rand.Reader,
					tmpl,
					tmpl,
					&rsaKey.PublicKey,
					rsaKey,
				),
			)
			c := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: "PLC"},
				Pem: string(
					pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
				),
			}}

			var conn server.Connection
			conn.SetDefaults()
			conn.Endpoint = "opc.tcp://pump:4840"
			secured := server.SecuredChannel{Policy: server.SecurityPolicyBasic256}
			secured.SetDefaults()
			conn.Security.Variant = server.SignAndEncryptSecurity{
				SecuredChannel: secured,
			}
			s := server.Server{
				Key:        uuid.New(),
				Rack:       l.Rack.EmbeddedKey,
				Name:       "Pump PLC",
				Connection: conn,
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.Certificate.NewWriter(tx).Create(ctx, &c, nil); err != nil {
					return err
				}
				return gorp.NewCreate[server.Key, *server.Server]().
					Entry(&s).
					Exec(ctx, tx)
			})).To(Succeed())
		})

		It("Should return each kind that FIPS mode refuses", func(ctx SpecContext) {
			Expect(kinds(ctx, l, n.DB, true)).To(ConsistOf(
				"certificate: stored certificate PLC",
				"user: hari",
				"OPC UA server: Pump PLC",
			))
		})

		It("Should return what it found when a check fails", func(ctx SpecContext) {
			Expect(gorp.WrapWriter[password.Key, *password.Password](n.DB).Set(
				ctx,
				&password.Password{
					Key:      uuid.New(),
					Subject:  user.User{Key: uuid.New()}.ResourceID(),
					Username: "unreadable",
					Hash:     []byte("not sealed"),
				},
			)).To(Succeed())
			refusals, err := l.Refusals(ctx, n.DB, true)
			Expect(err).To(MatchError(ContainSubstring("decrypt the stored hash")))
			Expect(lo.Map(refusals, func(r service.Refusal, _ int) string {
				return r.Kind + ": " + r.Name
			})).To(ConsistOf(
				"certificate: stored certificate PLC",
				"user: hari",
				"OPC UA server: Pump PLC",
			))
		})

		It("Should return only a short RSA key without FIPS mode", func(
			ctx SpecContext,
		) {
			Expect(kinds(ctx, l, n.DB, false)).
				To(ConsistOf("certificate: stored certificate PLC"))
		})
	})

	It("Should return a license key bound with Argon2id", func(ctx SpecContext) {
		probe := MustOpenContext(svclayer.Open(ctx, testutil.NewNode(ctx)))
		argon := lo.Filter(
			probe.License.Retrieve().Fingerprint,
			func(f string, _ int) bool { return !strings.Contains(f, ":") },
		)
		if len(argon) == 0 {
			Skip("this computer has no hardware address to bind a license to")
		}
		signer := svctestutil.NewSigner()
		lic := svctestutil.NewLicense()
		lic.Fingerprints = argon
		n := testutil.NewNode(ctx)
		l := MustOpenContext(svclayer.Open(ctx, n, service.LayerConfig{
			License: license.ServiceConfig{
				Key:     signer.Sign(lic),
				Anchors: signer.Anchors,
			},
		}))
		Expect(kinds(ctx, l, n.DB, true)).
			To(ConsistOf("license key: " + lic.Jti.String()))
		Expect(l.Refusals(ctx, n.DB, false)).To(BeEmpty())
	})
})
