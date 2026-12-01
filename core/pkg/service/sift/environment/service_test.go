// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat    *status.Service
		rackSvc *rack.Service
		secrets *secret.Service
		certs   *certificate.Service
		svc     *environment.Service
		tx      gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		}))
		svc, secrets, certs = openService(ctx, db, stat, rackSvc, nil)
		tx = DeferClose(db.OpenTx())
		Expect(rackSvc.NewWriter(tx).Apply(
			ctx,
			rackSvc.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{environment.Integration},
			}),
		)).To(Succeed())
	})

	createRack := func(ctx context.Context, integrations ...string) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Other", Integrations: integrations}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(secrets.NewWriter(tx).Set(ctx, &s, []byte("key"))).To(Succeed())
		return s.Base().Key
	}
	createFileCertificate := func(
		ctx context.Context,
		r rack.Key,
		privateKey bool,
	) certificate.Key {
		GinkgoHelper()
		f := certificate.FileCertificate{
			Name:            "Sift CA",
			CertificatePath: "/certs/ca.pem",
			Rack:            r,
		}
		if privateKey {
			f.PrivateKeyFile = new("client.pem")
		}
		c := certificate.Certificate{Variant: f}
		Expect(certs.NewWriter(tx).Set(ctx, &c, nil)).To(Succeed())
		return c.Base().Key
	}
	tlsTransport := func(ca, client *certificate.Key) environment.Transport {
		t := tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: client,
		}
		if ca != nil {
			t.ServerTrust = tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: *ca},
			}
		}
		return environment.Transport{Variant: environment.TLSTransport{TLS: t}}
	}
	newEnvironment := func(ctx context.Context) environment.Environment {
		GinkgoHelper()
		return environment.Environment{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Sift Production",
			Address:   net.Address{Host: "api.siftstack.com"},
			Transport: tlsTransport(nil, nil),
			APIKey:    createSecret(ctx),
		}
	}
	create := func(ctx context.Context) environment.Environment {
		GinkgoHelper()
		e := newEnvironment(ctx)
		Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
		return e
	}
	retrieve := func(ctx context.Context, key environment.Key) environment.Environment {
		GinkgoHelper()
		var e environment.Environment
		Expect(svc.NewRetrieve().
			Where(environment.MatchKeys(key)).
			Entry(&e).
			Exec(ctx, tx)).To(Succeed())
		return e
	}
	retrieveStatus := func(
		ctx context.Context,
		key environment.Key,
	) (environment.Status, error) {
		var s environment.Status
		err := stat.NewRetrieve[environment.StatusDetails]().
			Where(status.MatchOwners[environment.StatusDetails](
				environment.ResourceID(key),
			)).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(
				ctx SpecContext,
				field string,
				unset func(*environment.ServiceConfig),
			) {
				cfg := environment.ServiceConfig{
					DB:          db,
					Status:      stat,
					Secret:      secrets,
					Certificate: certs,
					Rack:        rackSvc,
				}
				unset(&cfg)
				Expect(environment.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *environment.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *environment.ServiceConfig) {
				c.Status = nil
			}),
			Entry("secret", "secret", func(c *environment.ServiceConfig) {
				c.Secret = nil
			}),
			Entry("certificate", "certificate", func(c *environment.ServiceConfig) {
				c.Certificate = nil
			}),
			Entry("rack", "rack", func(c *environment.ServiceConfig) { c.Rack = nil }),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := environment.ServiceConfig{DB: db}.Override(environment.ServiceConfig{
				Status:      stat,
				Secret:      secrets,
				Certificate: certs,
				Rack:        rackSvc,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Rack).To(BeIdenticalTo(rackSvc))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Create", func() {
		It(
			"Should mint a key, store the environment, and write an unknown status",
			func(
				ctx SpecContext,
			) {
				e := create(ctx)
				Expect(e.Key).ToNot(Equal(uuid.Nil()))
				Expect(retrieve(ctx, e.Key)).To(Equal(e))
				st := MustSucceed(retrieveStatus(ctx, e.Key))
				Expect(st.Variant).To(Equal(status.VariantWarning))
				Expect(st.Message).To(Equal("Status unknown"))
				Expect(st.Name).To(Equal(e.Name))
				Expect(st.Details.Environment).To(Equal(e.Key))
				Expect(st.Details.Rack).To(Equal(e.Rack))
				Expect(st.Details.Connected).To(BeFalse())
			},
		)

		It("Should keep a caller-set key", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			Expect(retrieve(ctx, e.Key).Key).To(Equal(e.Key))
		})

		It(
			"Should refuse a key that a stored environment holds",
			func(ctx SpecContext) {
				e := create(ctx)
				again := newEnvironment(ctx)
				again.Key = e.Key
				again.Name = "Sift Staging"
				Expect(svc.NewWriter(tx).Create(ctx, &again)).
					To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, e.Key).Name).To(Equal(e.Name))
			},
		)

		It("Should reject an environment without a name", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Name = ""
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name")),
			))
		})

		It("Should reject a rack that does not run Sift", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Rack = createRack(ctx, "ni")
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not run the sift integration")),
			))
		})

		It("Should reject a missing rack", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Rack = 999
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("rack 999 does not exist")),
			))
		})

		It("Should store a plaintext environment", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Transport = environment.Transport{
				Variant: environment.PlaintextTransport{},
			}
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			Expect(retrieve(ctx, e.Key).Transport).To(Equal(e.Transport))
		})
	})

	Describe("Certificates", func() {
		It("Should store a CA and a client certificate of the rack", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, true)
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(&ca, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			Expect(retrieve(ctx, e.Key).Transport).To(Equal(e.Transport))
		})

		It("Should reject a file certificate of another rack", func(ctx SpecContext) {
			other := createRack(ctx, environment.Integration)
			ca := createFileCertificate(ctx, other, false)
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					e.Rack,
				)),
			))
		})

		It("Should reject a client certificate with no private key", func(
			ctx SpecContext,
		) {
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(nil, &client)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"transport.client_certificate: certificate has no private key",
				)),
			))
		})

		It("Should reject a missing client certificate", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(nil, new(uuid.New()))
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.client_certificate")),
			))
		})

		It("Should refuse to delete a certificate that an environment uses", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			Expect(certs.NewWriter(tx).Delete(ctx, ca)).To(MatchError(
				ContainSubstring("because sift_environment %s references it", e.Key),
			))
		})
	})

	Describe("Secrets", func() {
		It("Should refuse to delete an API key that an environment uses", func(
			ctx SpecContext,
		) {
			e := create(ctx)
			Expect(secrets.NewWriter(tx).Delete(ctx, e.APIKey)).To(MatchError(
				ContainSubstring(
					"because sift_environment %s references it through api_key",
					e.Key,
				),
			))
		})

		It("Should reject an API key file of another rack", func(ctx SpecContext) {
			other := createRack(ctx, environment.Integration)
			file := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: "Sift API key"},
				FileName: "sift",
				Rack:     other,
			}}
			Expect(secrets.NewWriter(tx).Set(ctx, &file, nil)).To(Succeed())
			e := newEnvironment(ctx)
			e.APIKey = file.Base().Key
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					e.Rack,
				)),
			))
		})

		It("Should reject a missing API key secret", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.APIKey = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &e)).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Delete", func() {
		It("Should remove the environment and its status", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, e.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(environment.MatchKeys(e.Key)).
				Exists(ctx, tx)).To(BeFalse())
			Expect(retrieveStatus(ctx, e.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should refuse to delete a rack that holds an environment", func(
		ctx SpecContext,
	) {
		e := newEnvironment(ctx)
		e.Rack = createRack(ctx, environment.Integration)
		e.Transport = environment.Transport{Variant: environment.PlaintextTransport{}}
		Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, e.Rack)).To(MatchError(
			ContainSubstring("because sift_environment %s references it", e.Key),
		))
		Expect(retrieve(ctx, e.Key).Rack).To(Equal(e.Rack))
	})

	Describe("Resources", func() {
		It("Should name an environment by its resource ID", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{e.ResourceID()})).
				To(Equal([]resource.Resource{{ID: e.ResourceID(), Name: e.Name}}))
		})

		It("Should find an environment by its name", func(ctx SpecContext) {
			e := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "production", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(e.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeSiftEnvironment,
				Key:  "plc",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})
})
