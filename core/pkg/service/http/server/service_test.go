// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		stat    *status.Service
		rackSvc *rack.Service
		secrets *secret.Service
		certs   *certificate.Service
		svc     *server.Service
		tx      gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		stat = env.Status
		rackSvc = env.Rack
		secrets = secrettestutil.OpenService(
			ctx,
			db,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		certs = openCertificates(ctx, db, secrets, stat, rackSvc.EmbeddedKey)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          db,
			Status:      stat,
			Secret:      secrets,
			Certificate: certs,
		}))
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
	})

	newServer := func() server.Server {
		var s server.Server
		s.SetDefaults()
		s.Rack = rackSvc.EmbeddedKey
		s.Name = "Weather API"
		s.Address.Host = "weather.example.com"
		return s
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(secrets.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))).To(Succeed())
		return s.Base().Key
	}
	create := func(ctx context.Context) server.Server {
		GinkgoHelper()
		s := newServer()
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key server.Key) server.Status {
		GinkgoHelper()
		var s server.Status
		Expect(stat.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](server.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	svctestutil.DescribeHandles(func(
		_ SpecContext,
	) svctestutil.Handles[server.Key, *server.Server] {
		return svctestutil.Handles[server.Key, *server.Server]{
			Tx: tx,
			New: func(name string, h handle.Handle) *server.Server {
				r := newServer()
				r.Key, r.Name, r.Handle = uuid.New(), name, h
				return &r
			},
			Handle: func(r *server.Server) handle.Handle { return r.Handle },
			Create: func(ctx context.Context, r *server.Server, rename bool) error {
				return svc.NewWriter(tx).WithRenameIfTaken(rename).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *server.Server) error {
				return svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key server.Key,
				h handle.Handle,
			) error {
				return svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
					server.SetPayload{Path: []string{"handle"}, Value: h},
				))
			},
			Matched: func(
				ctx context.Context,
				where filter.String,
			) ([]*server.Server, error) {
				match, err := server.MatchWhere(server.Where{Handle: &where})
				if err != nil {
					return nil, err
				}
				var es []server.Server
				err = svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: svc.FillHandles,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*server.ServiceConfig)) {
				cfg := server.ServiceConfig{
					DB:          db,
					Status:      stat,
					Secret:      secrets,
					Certificate: certs,
				}
				unset(&cfg)
				Expect(server.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *server.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *server.ServiceConfig) { c.Status = nil }),
			Entry("secret", "secret", func(c *server.ServiceConfig) { c.Secret = nil }),
			Entry(
				"certificate",
				"certificate",
				func(c *server.ServiceConfig) { c.Certificate = nil },
			),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := server.ServiceConfig{DB: db}.Override(server.ServiceConfig{
				Status:      stat,
				Secret:      secrets,
				Certificate: certs,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[server.Key]{
				Keys: []server.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the server, and write a pending status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal(s.Name))
			Expect(st.Details.Server).To(Equal(s.Key))
			Expect(st.Details.Rack).To(Equal(s.Rack))
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			s := newServer()
			s.Key = uuid.New()
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Key).To(Equal(s.Key))
		})

		It("Should store a certificate authority and a client certificate", func(
			ctx SpecContext,
		) {
			s := newServer()
			keys := make([]certificate.Key, 2)
			for i := range keys {
				c := certificate.Certificate{Variant: certificate.FileCertificate{
					Name: uuid.New().String(),
					Path: "/certs/server.pem",
					Rack: rackSvc.EmbeddedKey,
				}}
				Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
				keys[i] = c.Base().Key
			}
			ca, cert := keys[0], keys[1]
			s.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
				},
				ClientCertificate: new(cert),
			}}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Transport).To(Equal(s.Transport))
		})

		It("Should store a plain text transport", func(ctx SpecContext) {
			s := newServer()
			s.Transport = tls.Transport{Variant: tls.PlaintextTransport{}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Transport).To(Equal(s.Transport))
		})

		It("Should refuse a server whose key exists", func(ctx SpecContext) {
			s := create(ctx)
			s.Name = "Replaced"
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).ToNot(Equal("Replaced"))
		})

		DescribeTable(
			"Should reject an invalid server",
			func(ctx SpecContext, change func(*server.Server)) {
				s := newServer()
				change(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).
					To(MatchError(validate.ErrValidation))
			},
			Entry("no name", func(s *server.Server) { s.Name = "" }),
			Entry("no host", func(s *server.Server) { s.Address.Host = "" }),
			Entry("a bearer token with no secret", func(s *server.Server) {
				s.Auth = auth.Auth{Variant: auth.BearerAuth{}}
			}),
			Entry("a missing secret", func(s *server.Server) {
				s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}}
			}),
			Entry("a missing rack", func(s *server.Server) { s.Rack = 999 }),
		)

		DescribeTable("Should reject a malformed header or query parameter",
			func(
				ctx SpecContext,
				change func(*server.Server, secret.Key),
				path string,
			) {
				s := newServer()
				change(&s, createSecret(ctx))
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
			},
			Entry("an API key header name with a space", func(
				s *server.Server,
				key secret.Key,
			) {
				s.Auth = auth.Auth{Variant: auth.APIKeyHeaderAuth{
					Key:    key,
					Header: "X Key",
				}}
			}, "header"),
			Entry("a health check header name with a colon", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.HealthCheck.Headers = []http.Header{{Name: "Accept:", Value: "json"}}
			}, "health_check.headers.0.name"),
			Entry("a health check header value with a line break", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.HealthCheck.Headers = []http.Header{{Name: "Accept", Value: "a\r\nb"}}
			}, "health_check.headers.0.value"),
			Entry("a health check query parameter with no name", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.HealthCheck.QueryParams = []http.QueryParam{{Value: "1"}}
			}, "health_check.query_params.0.parameter"),
		)

		It("Should accept an API key sent as a query parameter of any name", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Auth = auth.Auth{Variant: auth.APIKeyQueryParamAuth{
				Key:       createSecret(ctx),
				Parameter: "api[key]",
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		})
	})

	Describe("Apply", func() {
		set := func(value any, path ...string) server.Action {
			return server.NewSetAction(server.SetPayload{Path: path, Value: value})
		}

		It("Should rename the server and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set("Renamed", "name"))).
				To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(retrieveStatus(ctx, s.Key).Name).To(Equal("Renamed"))
		})

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			w := svc.NewWriter(tx)
			Expect(w.Apply(ctx, s.Key, set("other.example.com", "address", "host"))).
				To(Succeed())
			Expect(w.Apply(ctx, s.Key, set("/v2", "base_path"))).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Address.Host).To(Equal("other.example.com"))
			Expect(got.BasePath).To(Equal("/v2"))
			Expect(got.Name).To(Equal(s.Name))
			Expect(got.Auth).To(Equal(s.Auth))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set(other.Key, "rack"))).
				To(Succeed())
			Expect(retrieveStatus(ctx, s.Key).Details.Rack).To(Equal(other.Key))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(stat.NewWriter(tx).Delete(ctx, retrieveStatus(ctx, s.Key).Key)).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set("Renamed", "name"))).
				To(Succeed())
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal("Renamed"))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		DescribeTable(
			"Should apply none of the actions when the result is invalid",
			func(ctx SpecContext, acts func() []server.Action) {
				s := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, s.Key, acts()...)).
					To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, s.Key)).To(Equal(s))
			},
			Entry("no name", func() []server.Action {
				return []server.Action{set("Mixer", "name"), set("", "name")}
			}),
			Entry("no host", func() []server.Action {
				return []server.Action{set("", "address", "host")}
			}),
			Entry("a create", func() []server.Action {
				return []server.Action{server.NewCreateAction(server.CreatePayload{})}
			}),
		)

		It("Should return not found for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("Mixer", "name"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Certificates", func() {
		withCA := func(ca certificate.Key) server.Server {
			s := newServer()
			s.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{Certificate: ca},
				},
			}}}
			return s
		}

		It("Should reject a missing CA certificate", func(ctx SpecContext) {
			s := withCA(uuid.New())
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("transport.server_trust.certificate")),
			))
		})

		It("Should refuse to delete a certificate that a server uses", func(
			ctx SpecContext,
		) {
			c := certificate.Certificate{Variant: certificate.FileCertificate{
				Name: "Server CA",
				Path: "/certs/ca.pem",
				Rack: rackSvc.EmbeddedKey,
			}}
			Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
			s := withCA(c.Base().Key)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(certs.NewWriter(tx).Delete(ctx, c.Base().Key)).To(MatchError(
				ContainSubstring("because http_server %s references it", s.Key),
			))
		})
	})

	Describe("Hash", func() {
		set := func(path []string, value any) server.Action {
			return server.NewSetAction(server.SetPayload{Path: path, Value: value})
		}
		hash := func(ctx context.Context, key *server.Key) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key server.Key, a server.Action) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, a)).To(Succeed())
		}

		It("Should read the server tables", func() {
			Expect(
				server.HashedTables(),
			).To(ConsistOf("http_server", "certificate", "secret"))
		})

		DescribeTable(
			"Should change with an edit to the connection",
			func(ctx SpecContext, a server.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
			Entry("host", set([]string{"address", "host"}, "other.example.com")),
			Entry(
				"transport",
				set([]string{"transport"}, map[string]any{"type": "plaintext"}),
			),
			Entry("base path", set([]string{"base_path"}, "/v2")),
			Entry("timeout", set([]string{"timeout"}, telem.Second*7)),
			Entry("request limit", set([]string{"max_concurrent_requests"}, 3)),
		)

		DescribeTable(
			"Should not change with an edit that leaves the connection",
			func(ctx SpecContext, a server.Action) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				apply(ctx, s.Key, a)
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
			Entry("a rename", set([]string{"name"}, "Renamed")),
			Entry("a new handle", set([]string{"handle"}, "renamed")),
			Entry(
				"the health check",
				set([]string{"health_check", "path"}, "/healthz"),
			),
		)

		It("Should not change when the server moves to a group", func(ctx SpecContext) {
			s := create(ctx)
			before := hash(ctx, &s.Key)
			g := group.Group{
				Key:    uuid.New(),
				Name:   "Pumps",
				Parent: new(s.Rack.ResourceID()),
				Scope:  resource.TypeDevice,
			}
			Expect(gorp.NewCreate[group.Key, *group.Group]().
				Entry(&g).
				Exec(ctx, tx)).To(Succeed())
			apply(ctx, s.Key, set([]string{"group"}, g.Key))
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

		It(
			"Should not change when the server moves to a project",
			func(ctx SpecContext) {
				s := create(ctx)
				before := hash(ctx, &s.Key)
				p := project.Project{Key: uuid.New(), Name: "Plant"}
				Expect(gorp.NewCreate[project.Key, *project.Project]().
					Entry(&p).
					Exec(ctx, tx)).To(Succeed())
				apply(ctx, s.Key, set([]string{"project"}, p.Key))
				Expect(hash(ctx, &s.Key)).To(Equal(before))
			},
		)

		It("Should hash no server and a missing server alike", func(ctx SpecContext) {
			s := create(ctx)
			missing := hash(ctx, new(uuid.New()))
			Expect(missing).To(Equal(hash(ctx, nil)))
			Expect(missing).ToNot(Equal(hash(ctx, &s.Key)))
		})

		It(
			"Should change with a new value of the secret that it logs in with, and not "+
				"with a rename of the secret",
			func(ctx SpecContext) {
				s := newServer()
				key := createSecret(ctx)
				s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: key}}
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
				before := hash(ctx, &s.Key)
				Expect(secrets.NewWriter(tx).Rename(ctx, key, "Login")).To(Succeed())
				Expect(hash(ctx, &s.Key)).To(Equal(before))
				MustSucceed(
					secrets.NewWriter(tx).Apply(ctx, key, secret.NewReplaceValueAction(
						secret.ReplaceValuePayload{Value: "hunter3"},
					)),
				)
				Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
			},
		)

		It("Should change with a new chain of the certificate that it trusts", func(
			ctx SpecContext,
		) {
			pem, _ := certtestutil.NewPair()
			next, _ := certtestutil.NewPair()
			c := certificate.Certificate{Variant: certificate.StoredCertificate{
				Name: "Server CA",
				Pem:  pem,
			}}
			Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
			s := newServer()
			s.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{
					Variant: tls.CertificateAuthorityServerTrust{
						Certificate: c.Base().Key,
					},
				},
			}}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			before := hash(ctx, &s.Key)
			MustSucceed(certs.NewWriter(tx).Apply(
				ctx,
				c.Base().Key,
				certificate.NewReplacePemAction(
					certificate.ReplacePemPayload{Pem: next},
				),
			))
			Expect(hash(ctx, &s.Key)).ToNot(Equal(before))
		})
	})

	Describe("Delete", func() {
		It("Should remove the server and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(server.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st server.Status
			Expect(stat.NewRetrieve[server.StatusDetails]().
				Where(status.MatchOwners[server.StatusDetails](server.ResourceID(s.Key))).
				Entry(&st).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should store a server whose auth names a secret", func(ctx SpecContext) {
		s := newServer()
		s.Auth = auth.Auth{Variant: auth.BasicAuth{
			Username: "admin",
			Password: new(createSecret(ctx)),
		}}
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(retrieve(ctx, s.Key).Auth).To(Equal(s.Auth))
	})

	DescribeTable(
		"Should refuse to delete a secret that a server uses",
		func(ctx SpecContext, path string, login func(secret.Key) auth.AuthVariant) {
			key := createSecret(ctx)
			s := newServer()
			s.Auth = auth.Auth{Variant: login(key)}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(secrets.NewWriter(tx).Delete(ctx, key)).To(MatchError(
				ContainSubstring(
					"because http_server %s references it through %s",
					s.Key,
					path,
				),
			))
		},
		Entry("bearer", "auth.token", func(k secret.Key) auth.AuthVariant {
			return auth.BearerAuth{Token: k}
		}),
		Entry("basic", "auth.password", func(k secret.Key) auth.AuthVariant {
			return auth.BasicAuth{Username: "admin", Password: new(k)}
		}),
		Entry("digest", "auth.password", func(k secret.Key) auth.AuthVariant {
			return auth.DigestAuth{Username: "admin", Password: new(k)}
		}),
		Entry("API key header", "auth.key", func(k secret.Key) auth.AuthVariant {
			return auth.APIKeyHeaderAuth{Key: k, Header: "X-Key"}
		}),
		Entry(
			"API key query parameter",
			"auth.key",
			func(k secret.Key) auth.AuthVariant {
				return auth.APIKeyQueryParamAuth{Key: k, Parameter: "key"}
			},
		),
	)

	DescribeTable(
		"Should reject a secret file of another rack",
		func(ctx SpecContext, path string, login func(secret.Key) auth.AuthVariant) {
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			file := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: "Pump login"},
				Filename: "token",
				Rack:     other.Key,
			}}
			Expect(secrets.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
			s := newServer()
			s.Auth = auth.Auth{Variant: login(file.Base().Key)}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`%s: secret "Pump login" is a file of rack %d, not of rack %d`,
					path,
					other.Key,
					s.Rack,
				)),
			))
		},
		Entry("bearer", "auth.token", func(k secret.Key) auth.AuthVariant {
			return auth.BearerAuth{Token: k}
		}),
		Entry("basic", "auth.password", func(k secret.Key) auth.AuthVariant {
			return auth.BasicAuth{Username: "admin", Password: new(k)}
		}),
		Entry("digest", "auth.password", func(k secret.Key) auth.AuthVariant {
			return auth.DigestAuth{Username: "admin", Password: new(k)}
		}),
		Entry("API key header", "auth.key", func(k secret.Key) auth.AuthVariant {
			return auth.APIKeyHeaderAuth{Key: k, Header: "X-Key"}
		}),
		Entry(
			"API key query parameter",
			"auth.key",
			func(k secret.Key) auth.AuthVariant {
				return auth.APIKeyQueryParamAuth{Key: k, Parameter: "key"}
			},
		),
	)

	It("Should refuse to delete a rack that holds a server", func(ctx SpecContext) {
		other := rack.Rack{Name: "Other"}
		Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		s := newServer()
		s.Rack = other.Key
		Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, other.Key)).To(MatchError(
			ContainSubstring("because http_server %s references it", s.Key),
		))
		Expect(retrieve(ctx, s.Key).Rack).To(Equal(other.Key))
	})

	Describe("Resources", func() {
		It("Should name a server by its resource ID", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should find a server by its name", func(ctx SpecContext) {
			s := create(ctx)
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "weather", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(s.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeHTTPServer,
				Key:  "plc",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	racktestutil.DescribeGroups(
		"server",
		func() racktestutil.Groups[server.Key, server.Action] {
			return racktestutil.Groups[server.Key, server.Action]{
				Tx:    tx,
				Racks: rackSvc,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (server.Key, rack.Key, error) {
					e := newServer()
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return uuid.Nil(), 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: func(
					ctx context.Context,
					key server.Key,
					acts ...server.Action,
				) error {
					return svc.NewWriter(tx).Apply(ctx, key, acts...)
				},
				Set: func(path string, value any) server.Action {
					return server.NewSetAction(
						server.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key server.Key) *group.Key {
					return retrieve(ctx, key).Group
				},
			}
		},
	)
})
