// Copyright 2026 Synnax Labs, Inc.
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
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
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
		stat       *status.Service
		rackSvc    *rack.Service
		secrets    *secret.Service
		certs      *certificate.Service
		channelSvc *channel.Service
		svc        *server.Service
		tx         gorp.Tx
		channels   channel.Keys
	)
	createChannels := func(ctx context.Context, count int) channel.Keys {
		GinkgoHelper()
		chs := make([]channel.Channel, count)
		for i := range chs {
			chs[i] = channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
		}
		Expect(channelSvc.NewWriter(tx).CreateMany(ctx, &chs)).To(Succeed())
		return channel.KeysFromChannels(chs)
	}
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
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
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		tx = DeferClose(db.OpenTx())
		channels = createChannels(ctx, 10)
	})

	key := func(n int) channel.Key { return channels[n] }
	newServer := func() server.Server {
		var s server.Server
		s.SetDefaults()
		s.Rack = rackSvc.EmbeddedKey
		s.Name = "Weather API"
		s.Address.Host = "weather.example.com"
		return s
	}
	read := func(path, pointer string, query ...http.QueryParam) server.Read {
		if query == nil {
			query = []http.QueryParam{}
		}
		return server.Read{
			Key: path + pointer,
			Request: server.ReadRequest{
				Method: http.MethodGet,
				Path:   path,
				Query:  query,
			},
			Pointer: pointer,
			Channel: key(2),
		}
	}
	write := func(path string, ch channel.Key, query ...http.QueryParam) server.Write {
		if query == nil {
			query = []http.QueryParam{}
		}
		return server.Write{
			Key:     path,
			Request: server.Request{Method: http.MethodPost, Path: path, Query: query},
			Channel: ch,
		}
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
			Create: func(ctx context.Context, r *server.Server) error {
				return svc.NewWriter(tx).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *server.Server) error {
				return svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key server.Key,
				h handle.Handle,
			) error {
				_, err := svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
					server.SetPayload{Path: []string{"handle"}, Value: h},
				))
				return err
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

	Describe("Channels", func() {
		It("Should reject a binding to a missing channel", func(ctx SpecContext) {
			s := newServer()
			s.Writes = []server.Write{write("/valve", 99999)}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).
				To(MatchError(ContainSubstring("channel 99999 does not exist")))
		})

		DescribeTable("Should drop the binding of a deleted channel",
			func(ctx SpecContext, bound func(s *server.Server) channel.Key) {
				s := newServer()
				ch := bound(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
				Expect(channelSvc.NewWriter(tx).Delete(ctx, ch, false)).To(Succeed())
				got := retrieve(ctx, s.Key)
				Expect(got.Reads).To(BeEmpty())
				Expect(got.Writes).To(BeEmpty())
			},
			Entry("a read channel", func(s *server.Server) channel.Key {
				s.Reads = []server.Read{read("/now", "/t")}
				return key(2)
			}),
			Entry("a write channel", func(s *server.Server) channel.Key {
				s.Writes = []server.Write{write("/valve", key(3))}
				return key(3)
			}),
		)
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
			Entry("a duplicate write with a reordered query", func(s *server.Server) {
				a := http.QueryParam{Parameter: "a", Value: "1"}
				b := http.QueryParam{Parameter: "b", Value: "2"}
				reordered := write("/valve", key(4), b, a)
				reordered.Key = "reordered"
				s.Writes = []server.Write{write("/valve", key(3), a, b), reordered}
			}),
			Entry("a duplicate write", func(s *server.Server) {
				s.Writes = []server.Write{
					write("/valve", key(3)),
					write("valve", key(4)),
				}
			}),
			Entry("two reads with one key", func(s *server.Server) {
				second := read("/b", "/t")
				second.Key = "/a/t"
				second.Channel = key(6)
				s.Reads = []server.Read{read("/a", "/t"), second}
			}),
			Entry("two writes with one key", func(s *server.Server) {
				second := write("/b", key(4))
				second.Key = "/a"
				s.Writes = []server.Write{write("/a", key(3)), second}
			}),
			Entry(
				"a duplicate write with a doubled leading slash",
				func(s *server.Server) {
					s.Writes = []server.Write{
						write("/valve", key(3)),
						write("//valve", key(4)),
					}
				},
			),
		)

		It("Should accept writes of two fields of one request", func(ctx SpecContext) {
			s := newServer()
			a, b := write("/valve", key(3)), write("/valve", key(4))
			b.Key = "b"
			a.Field, b.Field = new(uuid.New()), new(uuid.New())
			s.Writes = []server.Write{a, b}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		})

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
			Entry("a read query parameter with no name", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.Reads = []server.Read{read("/now", "/t", http.QueryParam{Value: "1"})}
			}, "reads.0.request.query.0.parameter"),
			Entry("a write query parameter with no name", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.Writes = []server.Write{
					write("/valve", key(3), http.QueryParam{Value: "1"}),
				}
			}, "writes.0.request.query.0.parameter"),
			Entry("a read query parameter with no name after a named one", func(
				s *server.Server,
				_ secret.Key,
			) {
				s.Reads = []server.Read{read(
					"/now",
					"/t",
					http.QueryParam{Parameter: "a", Value: "1"},
					http.QueryParam{Value: "1"},
				)}
			}, "reads.0.request.query.1.parameter"),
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

		It("Should normalize the paths and queries of bindings", func(ctx SpecContext) {
			s := newServer()
			s.Reads = []server.Read{read(
				"weather/now/",
				"/temp",
				http.QueryParam{Parameter: "units", Value: "si"},
				http.QueryParam{Parameter: "city", Value: "Austin"},
			)}
			s.Writes = []server.Write{write("//", key(3)), write("/valve/", key(4))}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Reads[0].Request.Path).To(Equal("/weather/now/"))
			Expect(got.Reads[0].Request.Query).To(Equal([]http.QueryParam{
				{Parameter: "city", Value: "Austin"},
				{Parameter: "units", Value: "si"},
			}))
			Expect(got.Writes[0].Request.Path).To(Equal("/"))
			Expect(got.Writes[1].Request.Path).To(Equal("/valve/"))
		})

		It("Should accept bindings that differ only in method, query, or channel", func(
			ctx SpecContext,
		) {
			s := newServer()
			bound := func(r server.Read, ch int) server.Read {
				r.Key += strconv.Itoa(ch)
				r.Channel = key(ch)
				return r
			}
			post := read("/now", "/t")
			post.Request.Method = http.MethodPost
			rebound := read("/now", "/t")
			s.Reads = []server.Read{
				read("/now", "/t"),
				bound(post, 6),
				bound(
					read("/now", "/t", http.QueryParam{Parameter: "a", Value: "1"}),
					7,
				),
				bound(rebound, 8),
			}
			put := write("/valve", key(9))
			put.Key = "put"
			put.Request.Method = http.MethodPut
			id := http.QueryParam{Parameter: "id", Value: "1"}
			queried := write("/valve", key(4), id)
			queried.Key = "queried"
			s.Writes = []server.Write{write("/valve", key(3)), put, queried}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		})
	})

	Describe("Apply", func() {
		set := func(value any, path ...string) server.Action {
			return server.NewSetAction(server.SetPayload{Path: path, Value: value})
		}

		It("Should rename the server and its status", func(ctx SpecContext) {
			s := newServer()
			s.Reads = []server.Read{read("/weather", "/temp")}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set("Renamed", "name"))).
				To(BeEmpty())
			got := retrieve(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Reads).To(Equal(s.Reads))
			Expect(retrieveStatus(ctx, s.Key).Name).To(Equal("Renamed"))
		})

		It("Should keep edits to different fields from separate dispatches", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			w := svc.NewWriter(tx)
			Expect(w.Apply(ctx, s.Key, set("other.example.com", "address", "host"))).
				To(BeEmpty())
			writes := []server.Write{write("/valve", key(3))}
			Expect(w.Apply(ctx, s.Key, set(writes, "writes"))).To(BeEmpty())
			got := retrieve(ctx, s.Key)
			Expect(got.Address.Host).To(Equal("other.example.com"))
			Expect(got.Writes).To(Equal(writes))
			Expect(got.Name).To(Equal(s.Name))
			Expect(got.Auth).To(Equal(s.Auth))
		})

		It("Should return a set of each write request that it normalizes", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			writes := []server.Write{
				write("valve", key(3), http.QueryParam{Parameter: "b"}, http.QueryParam{
					Parameter: "a",
				}),
				write("/pump", key(4)),
			}
			added := MustSucceed(
				svc.NewWriter(tx).Apply(ctx, s.Key, set(writes, "writes")),
			)
			stored := retrieve(ctx, s.Key).Writes[0].Request
			Expect(stored.Path).To(Equal("/valve"))
			Expect(added).To(Equal([]server.Action{
				set(stored, "writes", writes[0].Key, "request"),
			}))
		})

		It("Should return a set of each read request that it normalizes", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			reads := []server.Read{
				read(
					"weather",
					"/temp",
					http.QueryParam{Parameter: "b"},
					http.QueryParam{
						Parameter: "a",
					},
				),
			}
			added := MustSucceed(
				svc.NewWriter(tx).Apply(ctx, s.Key, set(reads, "reads")),
			)
			stored := retrieve(ctx, s.Key).Reads[0].Request
			Expect(stored.Path).To(Equal("/weather"))
			Expect(stored.Query).To(Equal([]http.QueryParam{
				{Parameter: "a"},
				{Parameter: "b"},
			}))
			Expect(added).To(Equal([]server.Action{
				set(stored, "reads", reads[0].Key, "request"),
			}))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set(other.Key, "rack"))).
				To(BeEmpty())
			Expect(retrieveStatus(ctx, s.Key).Details.Rack).To(Equal(other.Key))
		})

		It("Should write a pending status when the status is missing", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(stat.NewWriter(tx).Delete(ctx, retrieveStatus(ctx, s.Key).Key)).
				To(Succeed())
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, set("Renamed", "name"))).
				To(BeEmpty())
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Name).To(Equal("Renamed"))
		})

		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(BeEmpty())
		})

		DescribeTable(
			"Should apply none of the actions when the result is invalid",
			func(ctx SpecContext, acts func() []server.Action) {
				s := create(ctx)
				Expect(svc.NewWriter(tx).Apply(ctx, s.Key, acts()...)).Error().
					To(MatchError(validate.ErrValidation))
				Expect(retrieve(ctx, s.Key)).To(Equal(s))
			},
			Entry("no name", func() []server.Action {
				return []server.Action{set("Mixer", "name"), set("", "name")}
			}),
			Entry("no host", func() []server.Action {
				return []server.Action{set("", "address", "host")}
			}),
			Entry("a duplicate write", func() []server.Action {
				return []server.Action{set([]server.Write{
					write("/valve", key(3)),
					write("valve", key(4)),
				}, "writes")}
			}),
			Entry("a create", func() []server.Action {
				return []server.Action{server.NewCreateAction(server.CreatePayload{})}
			}),
		)

		It("Should return not found for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New(), set("Mixer", "name"))).
				Error().To(MatchError(query.ErrNotFound))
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
			MustSucceed(svc.NewWriter(tx).Apply(ctx, key, a))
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
			Entry(
				"the health check",
				set([]string{"health_check", "path"}, "/healthz"),
			),
		)

		It("Should not change with the channels of reads and writes", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			before := hash(ctx, &s.Key)
			apply(ctx, s.Key, set(
				[]string{"reads"},
				[]server.Read{read("/sensors", "/temperature")},
			))
			apply(ctx, s.Key, set(
				[]string{"writes"},
				[]server.Write{write("/valves", key(2))},
			))
			Expect(hash(ctx, &s.Key)).To(Equal(before))
		})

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
					_, err := svc.NewWriter(tx).Apply(ctx, key, acts...)
					return err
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
