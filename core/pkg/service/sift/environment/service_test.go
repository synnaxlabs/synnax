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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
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
		env := racktestutil.OpenServicesOn(ctx, db, 1)
		stat = env.Status
		rackSvc = env.Rack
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

	createRack := func(ctx context.Context, integrations ...rack.Integration) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: "Other", Integrations: integrations}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &r)).To(Succeed())
		return r.Key
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, []byte("key"))).To(Succeed())
		return s.Base().Key
	}
	createFileCertificate := func(
		ctx context.Context,
		r rack.Key,
		privateKey bool,
	) certificate.Key {
		GinkgoHelper()
		f := certificate.FileCertificate{
			Name: uuid.New().String(),
			Path: "/certs/ca.pem",
			Rack: r,
		}
		if privateKey {
			f.PrivateKeyFile = new("client.pem")
		}
		c := certificate.Certificate{Variant: f}
		Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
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
			Name:      "Sift Production " + uuid.New().String(),
			Address:   net.Address{Host: "api.siftstack.com"},
			Transport: tlsTransport(nil, nil),
			APIKey:    new(createSecret(ctx)),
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

	svctestutil.DescribeHandles(func(
		ctx SpecContext,
	) svctestutil.Handles[environment.Key, *environment.Environment] {
		// The specs call New after ctx ends, so New makes no secret.
		base := newEnvironment(ctx)
		return svctestutil.Handles[environment.Key, *environment.Environment]{
			Tx: tx,
			New: func(name string, h handle.Handle) *environment.Environment {
				r := base
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *environment.Environment) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *environment.Environment, rename bool) error {
				return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *environment.Environment) error {
				return svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			Set: func(
				ctx context.Context,
				key environment.Key,
				field string,
				value any,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, environment.NewSetAction(
					environment.SetPayload{Path: []string{field}, Value: value},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*environment.Environment, error) {
				match, err := environment.MatchWhere(environment.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []environment.Environment
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[environment.Key]{
				Keys: []environment.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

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
			"Should mint a key, store the environment, and write a pending status",
			func(
				ctx SpecContext,
			) {
				e := create(ctx)
				Expect(e.Key).ToNot(Equal(uuid.Nil()))
				Expect(retrieve(ctx, e.Key)).To(Equal(e))
				st := MustSucceed(retrieveStatus(ctx, e.Key))
				Expect(st.Variant).To(Equal(status.VariantInfo))
				Expect(st.Message).To(Equal("Waiting for the Driver"))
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
			Expect(secrets.NewWriter(tx).Delete(ctx, *e.APIKey)).To(MatchError(
				ContainSubstring(
					"because sift_environment %s references it through api_key",
					e.Key,
				),
			))
		})

		It("Should reject an API key file of another rack", func(ctx SpecContext) {
			other := createRack(ctx, environment.Integration)
			file := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: uuid.New().String()},
				Filename: "sift",
				Rack:     other,
			}}
			Expect(secrets.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
			e := newEnvironment(ctx)
			e.APIKey = new(file.Base().Key)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other,
					e.Rack,
				)),
			))
		})

		It("Should store an environment with no API key and an error status", func(
			ctx SpecContext,
		) {
			e := newEnvironment(ctx)
			e.APIKey = nil
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			Expect(retrieve(ctx, e.Key).APIKey).To(BeNil())
			st := MustSucceed(retrieveStatus(ctx, e.Key))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Name).To(Equal(e.Name))
			Expect(st.Message).To(Equal("API key not set"))
			Expect(st.Description).
				To(Equal("Set an API key on this environment to connect to Sift."))
		})

		It("Should set a pending status when an API key is set", func(
			ctx SpecContext,
		) {
			e := newEnvironment(ctx)
			e.APIKey = nil
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			key := createSecret(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				environment.NewSetAction(environment.SetPayload{
					Path:  []string{"api_key"},
					Value: key,
				}),
			)).To(Succeed())
			Expect(retrieve(ctx, e.Key).APIKey).To(HaveValue(Equal(key)))
			st := MustSucceed(retrieveStatus(ctx, e.Key))
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should set an error status when the API key is removed", func(
			ctx SpecContext,
		) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				environment.NewSetAction(environment.SetPayload{
					Path: []string{"api_key"},
				}),
			)).To(Succeed())
			Expect(retrieve(ctx, e.Key).APIKey).To(BeNil())
			st := MustSucceed(retrieveStatus(ctx, e.Key))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("API key not set"))
			Expect(secrets.NewWriter(tx).Delete(ctx, *e.APIKey)).To(Succeed())
		})

		It("Should reject a missing API key secret", func(ctx SpecContext) {
			e := newEnvironment(ctx)
			e.APIKey = new(uuid.New())
			Expect(svc.NewWriter(tx).Create(ctx, &e)).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Observe", func() {
		It("Should report a committed environment", func(ctx SpecContext) {
			changed := make(chan environment.Environment, 1)
			DeferCleanup(svc.Observe().OnChange(func(
				_ context.Context,
				r gorp.TxReader[environment.Key, *environment.Environment],
			) {
				for ch := range r {
					changed <- *ch.Value
				}
			}))
			e := create(ctx)
			Consistently(changed).ShouldNot(Receive())
			Expect(tx.Commit(ctx)).To(Succeed())
			Eventually(changed).Should(Receive(Equal(e)))
		})
	})

	Describe("Apply", func() {
		setPath := func(path []string, value any) environment.Action {
			return environment.NewSetAction(environment.SetPayload{
				Path:  path,
				Value: value,
			})
		}
		set := func(path string, value any) environment.Action {
			return setPath([]string{path}, value)
		}
		createFileSecret := func(ctx context.Context, r rack.Key) secret.Key {
			GinkgoHelper()
			file := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: uuid.New().String()},
				Filename: "sift",
				Rack:     r,
			}}
			Expect(secrets.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
			return file.Base().Key
		}

		It("Should write one path and keep the others", func(ctx SpecContext) {
			e := create(ctx)
			addr := net.Address{
				Host: "api.staging.siftstack.com",
				Port: new(uint16(50051)),
			}
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("address", addr))).
				To(Succeed())
			got := retrieve(ctx, e.Key)
			Expect(got.Address).To(Equal(addr))
			Expect(got.Name).To(Equal(e.Name))
			Expect(got.Transport).To(Equal(e.Transport))
			Expect(got.APIKey).To(Equal(e.APIKey))
		})

		It("Should write a nested path of the address", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				setPath([]string{"address", "port"}, uint16(50051)),
			)).To(Succeed())
			got := retrieve(ctx, e.Key)
			Expect(got.Address.Host).To(Equal(e.Address.Host))
			Expect(got.Address.Port).To(Equal(new(uint16(50051))))
		})

		It("Should switch the server trust of the transport", func(ctx SpecContext) {
			e := create(ctx)
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				setPath(
					[]string{"transport", "server_trust"},
					tls.ServerTrust{
						Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
					},
				),
			)).To(Succeed())
			Expect(retrieve(ctx, e.Key).Transport).To(Equal(tlsTransport(&ca, nil)))
		})

		It("Should switch the transport to plaintext", func(ctx SpecContext) {
			e := create(ctx)
			plaintext := environment.Transport{
				Variant: environment.PlaintextTransport{},
			}
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("transport", plaintext))).
				To(Succeed())
			Expect(retrieve(ctx, e.Key).Transport).To(Equal(plaintext))
		})

		It("Should reject an API key file of another rack", func(ctx SpecContext) {
			e := create(ctx)
			other := createRack(ctx, environment.Integration)
			file := createFileSecret(ctx, other)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("api_key", file))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"is a file of rack %d, not of rack %d",
						other,
						e.Rack,
					)),
				))
			Expect(retrieve(ctx, e.Key).APIKey).To(Equal(e.APIKey))
		})

		It("Should reject a missing API key secret", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("api_key", uuid.New()))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, e.Key).APIKey).To(Equal(e.APIKey))
		})

		It("Should reject a move that leaves the API key file on the old rack", func(
			ctx SpecContext,
		) {
			e := newEnvironment(ctx)
			e.APIKey = new(createFileSecret(ctx, e.Rack))
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			other := createRack(ctx, environment.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("rack", other))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, e.Key).Rack).To(Equal(e.Rack))
		})

		It("Should reject a move that leaves a file certificate on the old rack", func(
			ctx SpecContext,
		) {
			ca := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			e := newEnvironment(ctx)
			e.Transport = tlsTransport(&ca, nil)
			Expect(svc.NewWriter(tx).Create(ctx, &e)).To(Succeed())
			other := createRack(ctx, environment.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("rack", other))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, e.Key).Rack).To(Equal(e.Rack))
		})

		It("Should rename the status with the environment", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("name", "Sift Staging"))).
				To(Succeed())
			st := MustSucceed(retrieveStatus(ctx, e.Key))
			Expect(st.Name).To(Equal("Sift Staging"))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			e := create(ctx)
			other := createRack(ctx, environment.Integration)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("rack", other))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, e.Key)).Details.Rack).
				To(Equal(other))
		})

		It("Should reject a move to a rack that does not run Sift", func(
			ctx SpecContext,
		) {
			e := create(ctx)
			other := createRack(ctx, "ni")
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("rack", other))).
				To(MatchError(ContainSubstring("does not run the sift integration")))
			Expect(retrieve(ctx, e.Key).Rack).To(Equal(e.Rack))
		})

		It("Should reject a client certificate with no private key", func(
			ctx SpecContext,
		) {
			e := create(ctx)
			client := createFileCertificate(ctx, rackSvc.EmbeddedKey, false)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				set("transport", tlsTransport(nil, &client)),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should reject an empty name", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, e.Key, set("name", ""))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, e.Key).Name).To(Equal(e.Name))
		})

		It("Should reject a create action", func(ctx SpecContext) {
			e := create(ctx)
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				e.Key,
				environment.NewCreateAction(environment.CreatePayload{Environment: e}),
			)).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing environment", func(
			ctx SpecContext,
		) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("name", "Other"))).
				To(MatchError(query.ErrNotFound))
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

	racktestutil.DescribeGroups(
		"environment",
		func() racktestutil.Groups[environment.Key, environment.Action] {
			return racktestutil.Groups[environment.Key, environment.Action]{
				Tx:           tx,
				Racks:        rackSvc,
				Integrations: []rack.Integration{environment.Integration},
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (environment.Key, rack.Key, error) {
					e := newEnvironment(ctx)
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) environment.Action {
					return environment.NewSetAction(
						environment.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key environment.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})
