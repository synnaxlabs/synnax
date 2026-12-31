// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tls_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Certificates", func() {
	It("Should return no certificates for the system roots", func() {
		Expect(tls.Certificates(tls.TLS{})).To(BeEmpty())
	})

	It("Should return the authority and the client certificate", func() {
		ca, client := uuid.New(), uuid.New()
		t := tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.CertificateAuthorityServerTrust{
				Certificate: ca,
			}},
			ClientCertificate: &client,
		}
		Expect(tls.Certificates(t)).To(Equal([]certificate.Key{ca, client}))
	})
})

var _ = Describe("Validate", func() {
	var (
		tx    gorp.Tx
		certs *certificate.Service
	)
	BeforeEach(func(ctx SpecContext) {
		var db *gorp.DB
		db, _, certs, _ = openCertificates(ctx)
		tx = DeferClose(db.OpenTx())
	})

	createCertificate := func(ctx context.Context, privateKey bool) certificate.Key {
		GinkgoHelper()
		certPEM, keyPEM := certtestutil.NewPair()
		var key []byte
		if privateKey {
			key = []byte(keyPEM)
		}
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: "Broker"},
			Pem:  certPEM,
		}}
		Expect(certs.NewWriter(tx).Create(ctx, &c, key)).To(Succeed())
		return c.Base().Key
	}

	It("Should accept no client certificate", func(ctx SpecContext) {
		Expect(tls.Validate(ctx, tx, certs, tls.TLS{})).To(Succeed())
	})

	It("Should accept a client certificate with a private key", func(ctx SpecContext) {
		key := createCertificate(ctx, true)
		Expect(tls.Validate(ctx, tx, certs, tls.TLS{ClientCertificate: &key})).
			To(Succeed())
	})

	It("Should refuse a client certificate with no private key", func(ctx SpecContext) {
		key := createCertificate(ctx, false)
		Expect(tls.Validate(ctx, tx, certs, tls.TLS{ClientCertificate: &key})).
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("client_certificate")),
				MatchError(ContainSubstring("certificate has no private key")),
			))
	})
})

var _ = Describe("CheckGranted", func() {
	var (
		db       *gorp.DB
		secrets  *secret.Service
		certs    *certificate.Service
		coreRack rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		db, secrets, certs, coreRack = openCertificates(ctx)
	})

	createClient := func(
		ctx context.Context,
		c certificate.Certificate,
		privateKey []byte,
	) certificate.Certificate {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return certs.NewWriter(tx).Create(ctx, &c, privateKey)
		})).To(Succeed())
		return c
	}
	storedPair := func(ctx context.Context, withKey bool) certificate.Certificate {
		GinkgoHelper()
		certPEM, keyPEM := certtestutil.NewPair()
		var privateKey []byte
		if withKey {
			privateKey = []byte(keyPEM)
		}
		return createClient(ctx, certificate.Certificate{
			Variant: certificate.StoredCertificate{
				Base: certificate.Base{Name: "Client"}, Pem: certPEM,
			},
		}, privateKey)
	}
	// grantOf returns what a command reads whose grant is g.
	grantOf := func(ctx context.Context, g grant.Grant) secret.Granted {
		GinkgoHelper()
		cmd := task.Command{Task: uuid.New(), Type: "test_connection", Key: "cmd"}
		g.Subject, g.Command = coreRack.ResourceID(), cmd
		var key grant.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			key, err = secrets.Grant(ctx, tx, g)
			return err
		})).To(Succeed())
		cmd.Args = msgpack.EncodedJSON{"grant": key.String()}
		var args struct{}
		return MustSucceed(secrets.UnmarshalArgs(ctx, g.Subject, cmd, &args))
	}
	check := func(
		ctx context.Context,
		client *certificate.Key,
		granted secret.Granted,
	) error {
		return tls.CheckGranted(
			ctx, db, certs, tls.TLS{ClientCertificate: client}, granted,
		)
	}

	It("Should accept settings with no client certificate", func(ctx SpecContext) {
		Expect(check(ctx, nil, secret.Granted{})).To(Succeed())
	})

	It("Should accept a stored certificate with no private key", func(
		ctx SpecContext,
	) {
		client := storedPair(ctx, false).Base().Key
		Expect(check(ctx, &client, secret.Granted{})).To(Succeed())
	})

	It("Should deny a stored certificate whose private key is not granted", func(
		ctx SpecContext,
	) {
		client := storedPair(ctx, true).Base().Key
		Expect(check(ctx, &client, secret.Granted{})).To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"grant does not hold client certificate "+client.String(),
			)),
		))
	})

	It("Should accept a stored certificate whose private key is granted", func(
		ctx SpecContext,
	) {
		client := storedPair(ctx, true)
		stored, ok := client.Variant.(certificate.StoredCertificate)
		Expect(ok).To(BeTrue())
		Expect(stored.PrivateKey).ToNot(BeNil())
		key := client.Base().Key
		granted := grantOf(ctx, grant.Grant{
			Secrets: []secret.Key{*stored.PrivateKey},
		})
		Expect(check(ctx, &key, granted)).To(Succeed())
	})

	It("Should accept a file certificate only when it is granted", func(
		ctx SpecContext,
	) {
		client := createClient(ctx, certificate.Certificate{
			Variant: certificate.FileCertificate{
				Base:           certificate.Base{Name: "Client"},
				Path:           "/certs/client.pem",
				PrivateKeyFile: new("client-key.pem"),
				Rack:           coreRack,
			},
		}, nil).Base().Key
		Expect(check(ctx, &client, secret.Granted{})).
			To(MatchError(access.ErrDenied))
		granted := grantOf(ctx, grant.Grant{Certificates: []certificate.Key{client}})
		Expect(check(ctx, &client, granted)).To(Succeed())
	})

	It("Should return not found for a missing certificate", func(ctx SpecContext) {
		client := uuid.New()
		Expect(check(ctx, &client, secret.Granted{})).
			To(MatchError(query.ErrNotFound))
	})
})

// openCertificates opens a secret service, a certificate service, and the services they
// need on a new in-memory DB, and returns the rack of the Core. Each of secretCfgs
// overrides the
// config of the secret service.
func openCertificates(
	ctx SpecContext,
	secretCfgs ...secret.ServiceConfig,
) (*gorp.DB, *secret.Service, *certificate.Service, rack.Key) {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	channeltestutil.OpenGroups(ctx, db)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:      db,
		HostKey: 1,
		Status:  statuses,
		DriverRole: MustSucceed(
			racktestutil.CreateDriverRole(ctx, db, roles),
		),
		HealthCheckInterval: telem.Hour,
	}))
	secrets := secrettestutil.OpenService(ctx, db, append(
		[]secret.ServiceConfig{{EncryptionKey: secret.NewEncryptionKey()}},
		secretCfgs...,
	)...)
	certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secrets,
		Status:  statuses,
		Rack:    racks.EmbeddedKey,
		HostKey: 1,
	}))
	return db, secrets, certs, racks.EmbeddedKey
}
