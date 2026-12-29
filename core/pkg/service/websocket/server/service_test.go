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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		env     *racktestutil.Services
		secrets *secret.Service
		certs   *certificate.Service
		svc     *server.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		secrets, certs = openSecrets(ctx, env.DB, env.Status, rackKey)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          env.DB,
			Status:      env.Status,
			Secret:      secrets,
			Certificate: certs,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})

	newServer := func() server.Server {
		var s server.Server
		s.SetDefaults()
		s.Rack = rackKey
		s.Name = "Feed"
		s.Address = net.Address{Host: "feed.example.com"}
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
	retrieveStatus := func(ctx context.Context, key server.Key) (server.Status, error) {
		var s server.Status
		err := env.Status.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](server.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)
		return s, err
	}
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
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
			st := MustSucceed(retrieveStatus(ctx, s.Key))
			Expect(st.Name).To(Equal("Feed"))
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Details).
				To(Equal(server.StatusDetails{Rack: rackKey, Server: s.Key}))
		})

		It("Should apply the defaults of an omitted field", func(ctx SpecContext) {
			s := create(ctx)
			got := retrieve(ctx, s.Key)
			Expect(got.Transport.Variant).To(BeAssignableToTypeOf(tls.TLSTransport{}))
			Expect(got.Auth).To(Equal(auth.Auth{Variant: auth.NoneAuth{}}))
			Expect(got.MaxMessageSize).To(BeEquivalentTo(16777216))
			Expect(got.Path).To(BeEmpty())
		})

		It("Should store the connection fields", func(ctx SpecContext) {
			s := newServer()
			s.Transport = tls.Transport{Variant: tls.PlaintextTransport{}}
			s.Address.Port = new(uint16(8080))
			s.Path = "/stream"
			s.Query = []http.QueryParam{{Parameter: "topic", Value: "temps"}}
			s.Headers = []http.Header{
				{Name: "Sec-WebSocket-Protocol", Value: "graphql-transport-ws"},
			}
			s.MaxMessageSize = 1024
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key)).To(Equal(s))
		})

		DescribeTable("Should refuse an invalid server",
			func(ctx SpecContext, change func(*server.Server), path string) {
				s := newServer()
				change(&s)
				Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(path)),
				))
			},
			Entry("no name", func(s *server.Server) { s.Name = "" }, "name"),
			Entry("no host", func(s *server.Server) { s.Address.Host = "" }, "host"),
			Entry(
				"port zero",
				func(s *server.Server) { s.Address.Port = new(uint16(0)) },
				"address.port",
			),
			Entry(
				"a path with a query",
				func(s *server.Server) { s.Path = "/stream?topic=a" },
				"path",
			),
			Entry(
				"a message size of zero",
				func(s *server.Server) { s.MaxMessageSize = 0 },
				"max_message_size",
			),
			Entry(
				"a message size over 256 MiB",
				func(s *server.Server) { s.MaxMessageSize = 268435457 },
				"max_message_size",
			),
			Entry(
				"a login with no secret",
				func(s *server.Server) {
					s.Auth = auth.Auth{Variant: auth.BearerAuth{}}
				},
				"auth.token",
			),
			Entry(
				"no transport",
				func(s *server.Server) { s.Transport = tls.Transport{} },
				"transport",
			),
		)

		It("Should refuse a server on a rack that does not exist", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Rack = rack.NewKey(1, 999)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("does not exist")),
			))
		})

		It("Should refuse a key that another server holds", func(ctx SpecContext) {
			s := create(ctx)
			again := newServer()
			again.Key = s.Key
			again.Name = "Other"
			Expect(svc.NewWriter(tx).Create(ctx, &again)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("already exists")),
			))
			Expect(retrieve(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Apply", func() {
		It("Should do nothing for an empty action list", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Apply(ctx, uuid.New())).To(Succeed())
		})

		It("Should set the port and keep the host", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"address", "port"}, 8443))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).Address).To(Equal(net.Address{
				Host: "feed.example.com",
				Port: new(uint16(8443)),
			}))
		})

		It("Should set the largest message size", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"max_message_size"}, 4096))).
				To(Succeed())
			Expect(retrieve(ctx, s.Key).MaxMessageSize).To(BeEquivalentTo(4096))
		})

		It("Should rename the status with the server", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"name"}, "Pump PLC"))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Name).To(Equal("Pump PLC"))
		})

		It("Should move the status with the server to another rack", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"rack"}, other.Key))).
				To(Succeed())
			Expect(MustSucceed(retrieveStatus(ctx, s.Key)).Details.Rack).
				To(Equal(other.Key))
		})

		It("Should refuse a message size of zero", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).
				Apply(ctx, s.Key, set([]string{"max_message_size"}, 0))).
				To(MatchError(validate.ErrValidation))
			Expect(retrieve(ctx, s.Key).MaxMessageSize).To(BeEquivalentTo(16777216))
		})

		It("Should refuse a create action", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.NewWriter(tx).Apply(ctx, s.Key, server.NewCreateAction(
				server.CreatePayload{Server: s},
			))).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).
				Apply(ctx, uuid.New(), set([]string{"name"}, "Feed"))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Hash", func() {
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
			).To(ConsistOf("websocket_server", "certificate", "secret"))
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
			Entry("path", set([]string{"path"}, "/v2")),
			Entry(
				"query",
				set(
					[]string{"query"},
					[]http.QueryParam{{Parameter: "unit", Value: "psi"}},
				),
			),
			Entry(
				"headers",
				set([]string{"headers"}, []http.Header{{Name: "X-Line", Value: "2"}}),
			),
			Entry("message size limit", set([]string{"max_message_size"}, 1024)),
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
				"the channels of reads",
				set(
					[]string{"reads"},
					map[string]server.ReadChannels{"entry#message": {}},
				),
			),
			Entry(
				"the channels of writes",
				set(
					[]string{"writes"},
					map[string]server.WriteChannel{"target#cmd": {}},
				),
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
			Expect(retrieveStatus(ctx, s.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should keep a rack that holds a server from deletion", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newServer()
			s.Rack = other.Key
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)).
				To(MatchError(ContainSubstring("websocket_server")))
		})

		It("Should succeed for a missing server", func(ctx SpecContext) {
			Expect(svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	Describe("Secrets", func() {
		It("Should store a login that names a secret", func(ctx SpecContext) {
			s := newServer()
			s.Auth = auth.Auth{Variant: auth.BasicAuth{
				Username: "admin",
				Password: new(createSecret(ctx)),
			}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Auth).To(Equal(s.Auth))
		})

		It("Should refuse a login that names a missing secret", func(ctx SpecContext) {
			s := newServer()
			s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("auth.token")),
			))
		})

		It("Should refuse a file secret of another rack", func(ctx SpecContext) {
			other := rack.Rack{Name: "Other"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			file := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: "Feed token"},
				Filename: "token",
				Rack:     other.Key,
			}}
			Expect(secrets.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
			s := newServer()
			s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: file.Base().Key}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`auth.token: secret "Feed token" is a file of rack %d, not of rack %d`,
					other.Key,
					s.Rack,
				)),
			))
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
						"because websocket_server %s references it through %s",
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

		It("Should free a secret when the server stops naming it", func(
			ctx SpecContext,
		) {
			key := createSecret(ctx)
			s := newServer()
			s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: key}}
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(svc.NewWriter(tx).Apply(
				ctx,
				s.Key,
				set([]string{"auth"}, auth.Auth{Variant: auth.NoneAuth{}}),
			)).To(Succeed())
			Expect(secrets.NewWriter(tx).Delete(ctx, key)).To(Succeed())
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

		It("Should refuse a missing CA certificate", func(ctx SpecContext) {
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
				Rack: rackKey,
			}}
			Expect(certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
			s := withCA(c.Base().Key)
			Expect(svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(certs.NewWriter(tx).Delete(ctx, c.Base().Key)).To(MatchError(
				ContainSubstring("because websocket_server %s references it", s.Key),
			))
		})
	})

	Describe("Resources", func() {
		It("Should name each server by its name", func(ctx SpecContext) {
			s := create(ctx)
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeWebsocketServer,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("OrderBy", func() {
		var breaker server.Server
		BeforeEach(func(ctx SpecContext) {
			// A sorted walk reads committed entries, so the servers commit. The spec's
			// transaction holds the write lock, so it closes first.
			Expect(tx.Close()).To(Succeed())
			Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
				for _, name := range []string{"Valve", "amber", "Breaker"} {
					s := newServer()
					s.Name = name
					if err := svc.NewWriter(tx).Create(ctx, &s); err != nil {
						return err
					}
					breaker = s
				}
				return nil
			})).To(Succeed())
		})
		names := func(ctx SpecContext, o server.Order) []string {
			GinkgoHelper()
			var res []server.Server
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, env.DB)).
				To(Succeed())
			return lo.Map(res, func(s server.Server, _ int) string { return s.Name })
		}
		svctestutil.DescribeNameOrder(
			"servers",
			server.OrderByName,
			func(dir gorp.Direction) server.Order {
				return server.OrderByNameAfter(dir, breaker.Name, breaker.Key)
			},
			names,
		)
	})

	racktestutil.DescribeGroups(
		"server",
		func() racktestutil.Groups[server.Key, server.Action] {
			return racktestutil.Groups[server.Key, server.Action]{
				Tx:    tx,
				Racks: env.Rack,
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
				Apply: svc.NewWriter(tx).Apply,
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

var _ = Describe("Channels", func() {
	var (
		channelSvc *channel.Service
		ch         channel.Keys
		svc        *server.Service
		rackKey    rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		groups := env.Group
		stat := env.Status
		rackSvc := env.Rack
		rackKey = rackSvc.EmbeddedKey
		secrets, certs := openSecrets(ctx, db, stat, rackKey)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:          db,
			Status:      stat,
			Secret:      secrets,
			Certificate: certs,
		}))
		channelSvc = channeltestutil.OpenService(ctx, node, stat, groups)
		ch = MustSucceed(channeltestutil.CreateVirtual(ctx, db, channelSvc, 4))
	})

	createWithChannels := func(ctx context.Context) server.Server {
		GinkgoHelper()
		var s server.Server
		s.SetDefaults()
		s.Rack = rackKey
		s.Name = "Feed " + uuid.New().String()
		s.Address = net.Address{Host: "feed.example.com"}
		s.Reads = map[string]server.ReadChannels{
			"entry#message": {
				Channels: map[string]channel.Key{"/lat": ch[1], "/lon": ch[2]},
			},
		}
		s.Writes = map[string]server.WriteChannel{"target#cmd": {Channel: ch[3]}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	deleteChannel := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channeltestutil.Delete(ctx, channelSvc, tx, key)
		})).To(Succeed())
	}
	apply := func(ctx context.Context, key server.Key, path string, value any) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
				server.SetPayload{Path: []string{path}, Value: value},
			))
		})).To(Succeed())
	}

	It("Should keep the channels that deploys made", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		got := retrieve(ctx, s.Key)
		Expect(got.Reads).To(Equal(s.Reads))
		Expect(got.Writes).To(Equal(s.Writes))
	})

	It("Should make the server a use that writes its read channels and reads its "+
		"command channels", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		holder := HaveField("Holder.Key", gorp.FormatKey(s.Key))
		Expect(channelSvc.Uses(ctx, db, []channel.Key{ch[1], ch[3]})).
			To(HaveExactElements(
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionWrite),
				)),
				HaveExactElements(SatisfyAll(
					holder,
					HaveField("Direction", channel.DirectionRead),
				)),
			))
	})

	It("Should drop a deleted field channel from its message", func(
		ctx SpecContext,
	) {
		s := createWithChannels(ctx)
		deleteChannel(ctx, ch[1])
		Expect(retrieve(ctx, s.Key).Reads["entry#message"].Channels).
			To(Equal(map[string]channel.Key{"/lon": ch[2]}))
	})

	It("Should clear a deleted command channel", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		deleteChannel(ctx, ch[3])
		Expect(retrieve(ctx, s.Key).Writes["target#cmd"].Channel).To(BeZero())
	})

	It("Should replace the reads as one set", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		reads := map[string]server.ReadChannels{
			"entry#other": {
				Channels: map[string]channel.Key{"/alt": ch[2]},
			},
		}
		apply(ctx, s.Key, "reads", reads)
		Expect(retrieve(ctx, s.Key).Reads).To(Equal(reads))
	})

	It("Should replace the writes as one set", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		writes := map[string]server.WriteChannel{"target#other": {Channel: ch[2]}}
		apply(ctx, s.Key, "writes", writes)
		Expect(retrieve(ctx, s.Key).Writes).To(Equal(writes))
	})

	It("Should set one entry of the reads and keep the others", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		read := server.ReadChannels{
			Channels: map[string]channel.Key{"/alt": ch[2]},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, s.Key, server.NewSetAction(
				server.SetPayload{Path: []string{"reads", "entry#other"}, Value: read},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Reads).To(Equal(map[string]server.ReadChannels{
			"entry#message": s.Reads["entry#message"],
			"entry#other":   read,
		}))
	})

	It("Should remove one entry of the writes and keep the others", func(
		ctx SpecContext,
	) {
		s := createWithChannels(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.NewWriter(tx).Apply(ctx, s.Key, server.NewSetAction(
				server.SetPayload{
					Path:  []string{"writes", "target#valve"},
					Value: server.WriteChannel{Channel: ch[2]},
				},
			)); err != nil {
				return err
			}
			return svc.NewWriter(tx).Apply(ctx, s.Key, server.NewRemoveAction(
				server.RemovePayload{Path: []string{"writes"}, Key: "target#cmd"},
			))
		})).To(Succeed())
		Expect(retrieve(ctx, s.Key).Writes).To(Equal(map[string]server.WriteChannel{
			"target#valve": {Channel: ch[2]},
		}))
	})

	It("Should detach a channel that a whole-map patch adds", func(ctx SpecContext) {
		s := createWithChannels(ctx)
		apply(ctx, s.Key, "writes", map[string]server.WriteChannel{
			"target#other": {Channel: ch[2]},
		})
		deleteChannel(ctx, ch[2])
		Expect(retrieve(ctx, s.Key).Writes["target#other"].Channel).To(BeZero())
	})
})
