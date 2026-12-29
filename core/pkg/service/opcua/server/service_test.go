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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		e  env
		tx gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx, db)
		tx = DeferClose(db.OpenTx())
	})

	newServer := func() server.Server {
		return server.Server{
			Rack:       e.racks.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
	}
	create := func(ctx context.Context) server.Server {
		GinkgoHelper()
		s := newServer()
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		return s
	}
	retrieve := func(ctx context.Context, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(e.svc.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	retrieveStatus := func(ctx context.Context, key server.Key) server.Status {
		GinkgoHelper()
		var s server.Status
		Expect(e.status.NewRetrieve[server.StatusDetails]().
			Where(status.MatchOwners[server.StatusDetails](server.ResourceID(key))).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s
	}
	createCertificate := func(ctx context.Context, privateKey bool) certificate.Key {
		GinkgoHelper()
		certPEM, keyPEM := certtestutil.NewPair()
		var key []byte
		if privateKey {
			key = []byte(keyPEM)
		}
		c := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()},
			Pem:  certPEM,
		}}
		Expect(e.certs.NewWriter(tx).Create(ctx, &c, key)).To(Succeed())
		return c.Base().Key
	}
	createFileCertificate := func(
		ctx context.Context,
		rackKey rack.Key,
		privateKey bool,
	) certificate.Key {
		GinkgoHelper()
		var keyFile *string
		if privateKey {
			keyFile = new("plc.key")
		}
		c := certificate.Certificate{Variant: certificate.FileCertificate{
			Base:           certificate.Base{Name: uuid.New().String()},
			Path:           "/etc/plc.pem",
			PrivateKeyFile: keyFile,
			Rack:           rackKey,
		}}
		Expect(e.certs.NewWriter(tx).Create(ctx, &c, nil)).To(Succeed())
		return c.Base().Key
	}
	createSecret := func(ctx context.Context) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(e.secret.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))).To(Succeed())
		return s.Base().Key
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
				return e.svc.NewWriter(tx).Create(ctx, r)
			},
			CreateLater: func(ctx context.Context, r *server.Server) error {
				return e.svc.NewWriter(tx).WithHandlesLater().Create(ctx, r)
			},
			SetHandle: func(
				ctx context.Context,
				key server.Key,
				h handle.Handle,
			) error {
				_, err := e.svc.NewWriter(tx).Apply(ctx, key, server.NewSetAction(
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
				err = e.svc.NewRetrieve().Where(match).Entries(&es).Exec(ctx, tx)
				return lo.ToSlicePtr(es), err
			},
			FillHandles: e.svc.FillHandles,
		}
	})

	Describe("OpenService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(ctx SpecContext, field string, unset func(*server.ServiceConfig)) {
				cfg := server.ServiceConfig{
					DB:          db,
					Status:      e.status,
					Certificate: e.certs,
				}
				unset(&cfg)
				Expect(server.OpenService(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *server.ServiceConfig) { c.DB = nil }),
			Entry("status", "status", func(c *server.ServiceConfig) { c.Status = nil }),
			Entry("certificate", "certificate", func(c *server.ServiceConfig) {
				c.Certificate = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			cfg := server.ServiceConfig{DB: db}.Override(server.ServiceConfig{
				Status:      e.status,
				Certificate: e.certs,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(e.status))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[server.Key]{
				Keys: []server.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(e.svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(e.svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("Create", func() {
		It("Should mint a key, store the server, and write a pending status", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			Expect(s.Key).ToNot(Equal(uuid.Nil()))
			Expect(retrieve(ctx, s.Key).Name).To(Equal("Boiler PLC"))
			st := retrieveStatus(ctx, s.Key)
			Expect(st.Variant).To(Equal(status.VariantInfo))
			Expect(st.Message).To(Equal("Waiting for the Driver"))
			Expect(st.Details.Server).To(Equal(s.Key))
			Expect(st.Details.Rack).To(Equal(s.Rack))
		})

		It("Should keep a caller-set key", func(ctx SpecContext) {
			s := newServer()
			s.Key = uuid.New()
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Key).To(Equal(s.Key))
		})

		It("Should refuse a server whose key exists", func(ctx SpecContext) {
			s := create(ctx)
			s.Name = "Replaced"
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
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
				Expect(e.svc.NewWriter(tx).Create(ctx, &s)).
					To(MatchError(validate.ErrValidation))
			},
			Entry("no name", func(s *server.Server) { s.Name = "" }),
			Entry("no endpoint", func(s *server.Server) { s.Connection.Endpoint = "" }),
			Entry("a read node timeout of zero", func(s *server.Server) {
				s.Connection.ReadNodeTimeout = new(telem.TimeSpan(0))
			}),
			Entry("a missing rack", func(s *server.Server) { s.Rack = 999 }),
			Entry("a missing password", func(s *server.Server) {
				s.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
					Username: "op",
					Password: new(uuid.New()),
				}}
			}),
			Entry("a missing pinned certificate", func(s *server.Server) {
				s.Connection.Security = signed(pinned(uuid.New()))
			}),
			Entry("a node named by its namespace index", func(s *server.Server) {
				s.Reads = []server.Read{
					{Key: "2", Node: "ns=2;s=Temp", Channel: 2},
				}
			}),
			Entry("a malformed node", func(s *server.Server) {
				s.Writes = []server.Write{
					{Key: "2", Node: "nsu=urn:plc;x=Valve", Channel: 2},
				}
			}),
			Entry("a namespace URI that is not UTF-8", func(s *server.Server) {
				s.Writes = []server.Write{
					{Key: "2", Node: "nsu=urn:%FF;s=Valve", Channel: 2},
				}
			}),
			Entry(
				"a byte string node that is not canonical base64",
				func(s *server.Server) {
					s.Writes = []server.Write{
						{Key: "2", Node: "nsu=urn:plc;b=AQI", Channel: 2},
					}
				},
			),
			Entry("two reads of one node, field, and index", func(s *server.Server) {
				s.Reads = []server.Read{
					{Key: "2", Node: "nsu=urn:plc;s=Temp", Channel: 2},
					{Key: "3", Node: "NSU=urn:plc;S=Temp", Channel: 3},
				}
			}),
			Entry("an IPv6 host that is not an address", func(s *server.Server) {
				s.Connection.Endpoint = "opc.tcp://[:::]:4840"
			}),
			Entry("an IPv4 address in brackets", func(s *server.Server) {
				s.Connection.Endpoint = "opc.tcp://[10.0.0.1]:4840"
			}),
			Entry("a field path with an empty name", func(s *server.Server) {
				s.Reads = []server.Read{
					{
						Key:     "2",
						Node:    "nsu=urn:plc;s=Temp",
						Field:   "a..b",
						Channel: 2,
					},
				}
			}),
			Entry("a field path that ends in an escape", func(s *server.Server) {
				s.Reads = []server.Read{
					{
						Key:     "2",
						Node:    "nsu=urn:plc;s=Temp",
						Field:   "a&",
						Channel: 2,
					},
				}
			}),
			Entry("two reads into one channel", func(s *server.Server) {
				s.Reads = []server.Read{
					{Key: "2", Node: "nsu=urn:plc;s=Temp", Channel: 2},
					{Key: "2", Node: "nsu=urn:plc;s=Flow", Channel: 2},
				}
			}),
			Entry("two writes from one channel", func(s *server.Server) {
				s.Writes = []server.Write{
					{Key: "2", Node: "nsu=urn:plc;s=Valve", Channel: 2},
					{Key: "2", Node: "nsu=urn:plc;s=Pump", Channel: 2},
				}
			}),
			Entry("a node ID over 4096 bytes", func(s *server.Server) {
				s.Writes = []server.Write{
					{
						Key:     "2",
						Node:    "nsu=urn:plc;s=" + strings.Repeat("a", 4083),
						Channel: 2,
					},
				}
			}),
			Entry("a read whose key is not its channel", func(s *server.Server) {
				s.Reads = []server.Read{
					{Key: "3", Node: "nsu=urn:plc;s=Temp", Channel: 2},
				}
			}),
			Entry("a write whose key is not its channel", func(s *server.Server) {
				s.Writes = []server.Write{{Key: "", Node: "i=85", Channel: 2}}
			}),
			Entry("two writes to one node", func(s *server.Server) {
				s.Writes = []server.Write{
					{Key: "2", Node: "i=85", Channel: 2},
					{Key: "3", Node: "ns=0;i=85", Channel: 3},
				}
			}),
		)

		It("Should store the node IDs in the form the Driver writes", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Reads = []server.Read{
				{Key: "2", Node: "NSU=urn:plc%3Bline;S=Temp", Channel: 2},
				{
					Key:     "3",
					Node:    "nsu=urn:plc;s=Temp",
					Field:   "a.b",
					Channel: 3,
				},
				{Key: "4", Node: "ns=0;I=0085", Channel: 4},
				{Key: "6", Node: "nsu=urn:plc;B=AQID", Channel: 6},
			}
			s.Writes = []server.Write{
				{
					Key:     "5",
					Node:    "nsu=http://opcfoundation.org/UA/;g=0E4B8F4C-6D2E-4B5A-9A63-2F9D8C7B1A00",
					Channel: 5,
				},
			}
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			got := retrieve(ctx, s.Key)
			Expect(got.Reads).To(Equal([]server.Read{
				{Key: "2", Node: "nsu=urn:plc%3Bline;s=Temp", Channel: 2},
				{
					Key:     "3",
					Node:    "nsu=urn:plc;s=Temp",
					Field:   "a.b",
					Channel: 3,
				},
				{Key: "4", Node: "i=85", Channel: 4},
				{Key: "6", Node: "nsu=urn:plc;b=AQID", Channel: 6},
			}))
			Expect(got.Writes[0].Node).
				To(Equal("g=0e4b8f4c-6d2e-4b5a-9a63-2f9d8c7b1a00"))
		})

		It(
			"Should store the edge cases that the Driver accepts",
			func(
				ctx SpecContext,
			) {
				s := newServer()
				s.Connection.Endpoint = "opc.tcp://[::ffff:192.168.1.10]:4840"
				s.Reads = []server.Read{
					{
						Key:     "4",
						Node:    "nsu=urn:HOST:CODESYS Control;s=Time",
						Channel: 4,
					},
					{
						Key:     "2",
						Node:    "nsu=urn:plc;s=Temp",
						Field:   "a&.b.c&&",
						Channel: 2,
					},
					{
						Key:     "3",
						Node:    "nsu=urn:plc;s=" + strings.Repeat("a", 4082),
						Channel: 3,
					},
				}
				Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			},
		)

		It("Should store a server that signs and logs in with a password", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
				Username: "op",
				Password: new(createSecret(ctx)),
			}}
			s.Connection.Security = signed(pinned(createCertificate(ctx, false)))
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(retrieve(ctx, s.Key).Connection).To(Equal(s.Connection))
		})

		It("Should store a certificate login whose certificate has a private key", func(
			ctx SpecContext,
		) {
			s := newServer()
			s.Connection.Auth = server.Auth{Variant: server.CertificateAuth{
				Certificate: createCertificate(ctx, true),
			}}
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		})

		DescribeTable(
			"Should check the private key of a file login certificate",
			func(ctx SpecContext, privateKey bool, matcher types.GomegaMatcher) {
				s := newServer()
				s.Connection.Auth = server.Auth{Variant: server.CertificateAuth{
					Certificate: createFileCertificate(
						ctx,
						e.racks.EmbeddedKey,
						privateKey,
					),
				}}
				Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(matcher)
			},
			Entry("with a key file", true, Succeed()),
			Entry(
				"without a key file",
				false,
				MatchError(ContainSubstring("has no private key")),
			),
		)

		It("Should refuse a client certificate that has no private key", func(
			ctx SpecContext,
		) {
			key := createCertificate(ctx, false)
			var channel server.SecuredChannel
			channel.SetDefaults()
			channel.Policy = server.SecurityPolicyBasic256Sha256
			channel.ClientCertificate = &key
			s := newServer()
			s.Connection.Security = server.Security{
				Variant: server.SignAndEncryptSecurity{SecuredChannel: channel},
			}
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("client_certificate")),
				MatchError(ContainSubstring("has no private key")),
			))
		})

		It(
			"Should refuse a certificate login whose certificate has no private key",
			func(
				ctx SpecContext,
			) {
				s := newServer()
				s.Connection.Auth = server.Auth{Variant: server.CertificateAuth{
					Certificate: createCertificate(ctx, false),
				}}
				Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("has no private key")),
				))
			},
		)
	})

	Describe("Apply", func() {
		set := func(path string, value any) server.Action {
			return server.NewSetAction(
				server.SetPayload{Path: []string{path}, Value: value},
			)
		}

		It("Should refuse a connection whose certificate has no private key", func(
			ctx SpecContext,
		) {
			s := create(ctx)
			key := createCertificate(ctx, false)
			var channel server.SecuredChannel
			channel.SetDefaults()
			channel.Policy = server.SecurityPolicyBasic256Sha256
			channel.ClientCertificate = &key
			conn := s.Connection
			conn.Security = server.Security{
				Variant: server.SignSecurity{SecuredChannel: channel},
			}
			Expect(e.svc.NewWriter(tx).Apply(ctx, s.Key, set("connection", conn))).
				Error().To(MatchError(ContainSubstring("has no private key")))
		})

		It("Should move the status with the rack", func(ctx SpecContext) {
			s := create(ctx)
			other := rack.Rack{Name: "Other"}
			Expect(e.racks.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			MustSucceed(e.svc.NewWriter(tx).Apply(ctx, s.Key, set("rack", other.Key)))
			Expect(retrieveStatus(ctx, s.Key).Details.Rack).To(Equal(other.Key))
		})
	})

	Describe("Pin", func() {
		firstUse := server.Trust{Variant: server.FirstUseTrust{}}
		// createSecured creates a server whose connection has the given security.
		createSecured := func(ctx context.Context, sec server.Security) server.Server {
			GinkgoHelper()
			s := newServer()
			s.Connection.Security = sec
			s.Reads = []server.Read{
				{Key: "5", Node: "nsu=urn:plc;s=Temp", Channel: 5},
			}
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			return s
		}
		pinOf := func(s server.Server, cert certificate.Key) server.PinPayload {
			return server.PinPayload{
				Endpoint:    s.Connection.Endpoint,
				Policy:      server.SecurityPolicyBasic256Sha256,
				Certificate: cert,
			}
		}
		pin := func(
			ctx context.Context,
			key server.Key,
			p server.PinPayload,
		) ([]server.Action, error) {
			return e.svc.NewWriter(tx).Apply(ctx, key, server.NewPinAction(p))
		}

		DescribeTable("Should pin the certificate and keep every other field",
			func(ctx SpecContext, secure func(server.Trust) server.Security) {
				s := createSecured(ctx, secure(firstUse))
				cert := createCertificate(ctx, false)
				Expect(MustSucceed(pin(ctx, s.Key, pinOf(s, cert)))).To(BeEmpty())
				want := s
				want.Connection.Security = secure(pinned(cert))
				Expect(retrieve(ctx, s.Key)).To(Equal(want))
			},
			Entry("signed", signed),
			Entry("signed and encrypted", encrypted),
		)

		It("Should succeed again for the certificate it already pins", func(
			ctx SpecContext,
		) {
			s := createSecured(ctx, encrypted(firstUse))
			cert := createCertificate(ctx, false)
			Expect(MustSucceed(pin(ctx, s.Key, pinOf(s, cert)))).To(BeEmpty())
			Expect(MustSucceed(pin(ctx, s.Key, pinOf(s, cert)))).To(BeEmpty())
			Expect(retrieve(ctx, s.Key).Connection.Security).
				To(Equal(encrypted(pinned(cert))))
		})

		DescribeTable("Should refuse a pin that does not match the stored server",
			func(
				ctx SpecContext,
				trust func(certificate.Key) server.Trust,
				change func(*server.PinPayload),
				msg string,
			) {
				s := createSecured(ctx, encrypted(trust(createCertificate(ctx, false))))
				p := pinOf(s, createCertificate(ctx, false))
				change(&p)
				Expect(pin(ctx, s.Key, p)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
				Expect(retrieve(ctx, s.Key)).To(Equal(s))
			},
			Entry("another pinned certificate", pinned, func(*server.PinPayload) {},
				"pins another certificate"),
			Entry(
				"validation disabled",
				func(certificate.Key) server.Trust {
					return server.Trust{
						Variant: server.ValidationDisabledTrust{},
					}
				},
				func(*server.PinPayload) {},
				"does not trust the first certificate",
			),
			Entry(
				"another endpoint",
				func(certificate.Key) server.Trust { return firstUse },
				func(p *server.PinPayload) { p.Endpoint = "opc.tcp://other:4840" },
				"differs from the endpoint",
			),
			Entry(
				"another policy",
				func(certificate.Key) server.Trust { return firstUse },
				func(p *server.PinPayload) {
					p.Policy = server.SecurityPolicyAes256Sha256RsaPss
				},
				"differs from the policy",
			),
		)

		It("Should refuse a connection without security", func(ctx SpecContext) {
			s := create(ctx)
			Expect(pin(ctx, s.Key, pinOf(s, uuid.New()))).Error().
				To(MatchError(ContainSubstring("is not secured")))
		})

		It("Should refuse a certificate that does not exist", func(ctx SpecContext) {
			s := createSecured(ctx, signed(firstUse))
			Expect(pin(ctx, s.Key, pinOf(s, uuid.New()))).Error().
				To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing server", func(ctx SpecContext) {
			Expect(pin(ctx, uuid.New(), server.PinPayload{})).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should remove the server and its status", func(ctx SpecContext) {
			s := create(ctx)
			Expect(e.svc.NewWriter(tx).Delete(ctx, s.Key)).To(Succeed())
			Expect(e.svc.NewRetrieve().
				Where(server.MatchKeys(s.Key)).
				Exists(ctx, tx)).To(BeFalse())
			var st server.Status
			Expect(e.status.NewRetrieve[server.StatusDetails]().
				Where(status.MatchOwners[server.StatusDetails](server.ResourceID(s.Key))).
				Entry(&st).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})

		It("Should be idempotent", func(ctx SpecContext) {
			Expect(e.svc.NewWriter(tx).Delete(ctx, uuid.New())).To(Succeed())
		})
	})

	It("Should refuse to delete a password that a server uses", func(ctx SpecContext) {
		s := newServer()
		password := createSecret(ctx)
		s.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
			Username: "op",
			Password: &password,
		}}
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(e.secret.NewWriter(tx).Delete(ctx, password)).
			To(MatchError(ContainSubstring(
				"because opcua_server %s references it through connection.auth.password",
				s.Key,
			)))
	})

	DescribeTable(
		"Should refuse to delete a certificate that a server uses",
		func(
			ctx SpecContext,
			path string,
			privateKey bool,
			use func(*server.Connection, certificate.Key),
		) {
			c := createCertificate(ctx, privateKey)
			s := newServer()
			use(&s.Connection, c)
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
			Expect(e.certs.NewWriter(tx).Delete(ctx, c)).
				To(MatchError(ContainSubstring(
					"because opcua_server %s references it through connection.%s",
					s.Key,
					path,
				)))
		},
		Entry(
			"for a login",
			"auth.certificate",
			true,
			func(c *server.Connection, k certificate.Key) {
				c.Auth = server.Auth{Variant: server.CertificateAuth{Certificate: k}}
			},
		),
		Entry(
			"as the client certificate",
			"security.client_certificate",
			true,
			func(c *server.Connection, k certificate.Key) {
				var channel server.SecuredChannel
				channel.SetDefaults()
				channel.Policy = server.SecurityPolicyBasic256Sha256
				channel.ClientCertificate = &k
				c.Security = server.Security{
					Variant: server.SignSecurity{SecuredChannel: channel},
				}
			},
		),
		Entry(
			"as the pinned server certificate",
			"security.server_trust.certificate",
			false,
			func(c *server.Connection, k certificate.Key) {
				c.Security = signed(pinned(k))
			},
		),
	)

	It("Should reject a password file of another rack", func(ctx SpecContext) {
		other := rack.Rack{Name: "Other"}
		Expect(e.racks.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		file := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: uuid.New().String()},
			Filename: "plc",
			Rack:     other.Key,
		}}
		Expect(e.secret.NewWriter(tx).Create(ctx, &file, nil)).To(Succeed())
		s := newServer()
		s.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
			Username: "op",
			Password: new(file.Base().Key),
		}}
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"is a file of rack %d, not of rack %d",
				other.Key,
				s.Rack,
			)),
		))
	})

	DescribeTable(
		"Should reject a certificate file of another rack",
		func(
			ctx SpecContext,
			path string,
			use func(*server.Connection, certificate.Key),
		) {
			other := rack.Rack{Name: "Other"}
			Expect(e.racks.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			s := newServer()
			use(&s.Connection, createFileCertificate(ctx, other.Key, true))
			Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("connection.%s: certificate", path)),
				MatchError(ContainSubstring(
					"is a file of rack %d, not of rack %d",
					other.Key,
					s.Rack,
				)),
			))
		},
		Entry(
			"for a login",
			"auth.certificate",
			func(c *server.Connection, k certificate.Key) {
				c.Auth = server.Auth{Variant: server.CertificateAuth{Certificate: k}}
			},
		),
		Entry(
			"as the client certificate",
			"security.client_certificate",
			func(c *server.Connection, k certificate.Key) {
				var channel server.SecuredChannel
				channel.SetDefaults()
				channel.Policy = server.SecurityPolicyBasic256Sha256
				channel.ClientCertificate = &k
				c.Security = server.Security{
					Variant: server.SignSecurity{SecuredChannel: channel},
				}
			},
		),
		Entry(
			"as the pinned server certificate",
			"security.server_trust.certificate",
			func(c *server.Connection, k certificate.Key) {
				c.Security = signed(pinned(k))
			},
		),
	)

	It("Should refuse to delete a rack that holds a server", func(ctx SpecContext) {
		other := rack.Rack{Name: "Other"}
		Expect(e.racks.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		s := newServer()
		s.Rack = other.Key
		Expect(e.svc.NewWriter(tx).Create(ctx, &s)).To(Succeed())
		Expect(e.racks.NewWriter(tx).Delete(ctx, nil, other.Key)).
			To(MatchError(ContainSubstring("because opcua_server %s references it", s.Key)))
	})

	Describe("Resources", func() {
		It("Should name a server by its resource ID", func(ctx SpecContext) {
			s := create(ctx)
			Expect(e.svc.Resources().Retrieve(ctx, tx, []resource.ID{s.ResourceID()})).
				To(Equal([]resource.Resource{{ID: s.ResourceID(), Name: s.Name}}))
		})

		It("Should find a server by its name", func(ctx SpecContext) {
			s := create(ctx)
			res := MustSucceed(e.svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: "boiler", Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(s.ResourceID()))
		})

		It("Should reject a resource ID with a malformed key", func(ctx SpecContext) {
			Expect(e.svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeOPCUAServer,
				Key:  "plc",
			}})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	racktestutil.DescribeGroups(
		"server",
		func() racktestutil.Groups[server.Key, server.Action] {
			return racktestutil.Groups[server.Key, server.Action]{
				Tx:    tx,
				Racks: e.racks,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (server.Key, rack.Key, error) {
					s := newServer()
					s.Group = g
					if err := e.svc.NewWriter(tx).Create(ctx, &s); err != nil {
						return uuid.Nil(), 0, err
					}
					return s.Key, s.Rack, nil
				},
				Apply: func(
					ctx context.Context,
					key server.Key,
					acts ...server.Action,
				) error {
					_, err := e.svc.NewWriter(tx).Apply(ctx, key, acts...)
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
