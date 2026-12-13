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
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	apiserver "github.com/synnaxlabs/synnax/pkg/api/websocket/server"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	serverType = resource.ID{Type: resource.TypeWebsocketServer}
	statusType = resource.ID{Type: resource.TypeStatus}
	allWrites  = []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	newServer := func(overrides ...func(*server.Server)) server.Server {
		var s server.Server
		s.SetDefaults()
		s.Rack = svc.Rack.EmbeddedKey
		s.Name = "Feed"
		s.Address = net.Address{Host: "feed.example.com"}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	// grantWrites lets u write any WebSocket server, its status, and the rack it sits
	// on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, serverType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, serverType)
	}
	deleteServer := func(ctx SpecContext, key server.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.WebSocket.Servers.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	createServer := func(
		ctx SpecContext,
		overrides ...func(*server.Server),
	) server.Server {
		GinkgoHelper()
		s := newServer(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.WebSocket.Servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { deleteServer(ctx, s.Key) })
		return s
	}
	retrieveServer := func(ctx SpecContext, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.WebSocket.Servers.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}

	Describe("NewService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*apiserver.ServiceConfig)) {
				cfg := apiserver.ServiceConfig{
					Server: svc.WebSocket.Servers,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apiserver.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry(
				"server",
				"server",
				func(c *apiserver.ServiceConfig) { c.Server = nil },
			),
			Entry(
				"status",
				"status",
				func(c *apiserver.ServiceConfig) { c.Status = nil },
			),
		)

		It("Should let a later config override an earlier one", func() {
			base := apiserver.ServiceConfig{Server: svc.WebSocket.Servers}
			Expect(apiserver.NewService(base, apiserver.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		It("Should fail a replay of a record that no longer exists", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			Expect(apiSvc.Replay().Retrieve(
				ctx,
				tx,
				gorp.IdempotencyRecord[uuid.UUID]{Keys: []uuid.UUID{uuid.New()}},
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				idemKey := uuid.New().String()
				keyed := func(ctx SpecContext) freighter.Context {
					return testutil.KeyedCtx(testutil.AuthedCtx(ctx, u), idemKey)
				}
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				s := newServer()
				req := func() apiserver.CreateRequest {
					return apiserver.CreateRequest{Servers: []server.Server{s}}
				}
				res := MustSucceed(create(keyed(ctx), req()))
				again := MustSucceed(create(keyed(ctx), req()))
				Expect(again.Servers[0].Key).To(Equal(res.Servers[0].Key))
				Expect(create(keyed(ctx), apiserver.CreateRequest{})).Error().
					To(MatchError(idempotency.ErrMismatch))
				Expect(res.Servers[0].Key).ToNot(Equal(uuid.Nil()))
				deleteServer(ctx, res.Servers[0].Key)
			},
		)

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_websocket_server_action_set",
			)
			s := newServer()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{
					Servers:     []server.Server{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.WebSocket.Servers.NewWriter(tx).
					Delete(ctx, res.Servers[0].Key)
			})).To(Succeed())
			Expect(next(res.Servers[0].Key)).To(Equal("dk-create"))
		})

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{newServer()}},
			))
			Expect(res.Servers[0].Key).ToNot(Equal(uuid.Nil()))
			deleteServer(ctx, res.Servers[0].Key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newServer(func(s *server.Server) {
				s.Status = &server.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			))
			Expect(res.Servers[0].Status).To(BeNil())
			deleteServer(ctx, res.Servers[0].Key)
		})

		It("Should reject an address with port zero", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newServer(func(s *server.Server) { s.Address.Port = new(uint16(0)) })
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject a login that names a missing secret", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newServer(func(s *server.Server) {
				s.Auth = auth.Auth{Variant: auth.BearerAuth{Token: uuid.New()}}
			})
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{newServer()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Retrieve", func() {
		It("Should answer the seq of the commit that the retrieve reads", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Key: &filter.Set[server.Key]{Eq: &s.Key}},
				},
			))
			Expect(res.Servers).To(HaveLen(1))
			Expect(res.Seq).To(BeNumerically(">", uint64(0)))
		})

		It("Should attach the status", func(ctx SpecContext) {
			s := createServer(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{
						Key: &filter.Set[server.Key]{Eq: &s.Key},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Servers).To(HaveLen(1))
			Expect(res.Servers[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should leave out the servers the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Name: &filter.String{Eq: &s.Name}},
				},
			))
			Expect(res.Servers).To(BeEmpty())
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			r := createServer(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					SearchTerm: r.Name,
					After:      &apiserver.Cursor{Key: r.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apiserver.RetrieveRequest{
				Where: &server.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no servers for a zero limit", func(ctx SpecContext) {
			createServer(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Servers).To(BeEmpty())
		})

		It("Should return no servers for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Key: &filter.Set[server.Key]{Eq: &missing}},
				},
			))
			Expect(res.Servers).To(BeEmpty())
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []server.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				byName = testutil.CreateNameOrder(prefix, func(name string) server.Key {
					return createServer(
						ctx,
						func(s *server.Server) { s.Name = name },
					).Key
				})
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apiserver.Order) []server.Key {
				GinkgoHelper()
				var (
					keys  []server.Key
					after *apiserver.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apiserver.RetrieveRequest{
							Where: &server.Where{Name: &filter.String{
								In: testutil.OrderNames(prefix),
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Servers) == 0 {
						return keys
					}
					last := res.Servers[len(res.Servers)-1]
					keys = append(keys, last.Key)
					after = &apiserver.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apiserver.Order{Field: apiserver.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apiserver.Order{
					Field:      apiserver.OrderFieldName,
					Descending: true,
				}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apiserver.RetrieveRequest, message string) {
					Expect(
						retrieve(testutil.AuthedCtx(ctx, u), req),
					).Error().
						To(SatisfyAll(
							BeAssignableToTypeOf(validate.PathError{}),
							MatchError(message),
						))
				},
				Entry(
					"that resumes an order without the order's value",
					apiserver.RetrieveRequest{
						Order: &apiserver.Order{Field: apiserver.OrderFieldName},
						After: &apiserver.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apiserver.RetrieveRequest{
						SearchTerm: "Feed",
						Order:      &apiserver.Order{Field: apiserver.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apiserver.RetrieveRequest{
						Order: &apiserver.Order{Field: "color"},
					},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
		})
	})

	Describe("Dispatch", func() {
		set := func(key server.Key, path string, value any) apiserver.DispatchRequest {
			return apiserver.DispatchRequest{
				Key: key,
				Actions: []server.Action{server.NewSetAction(server.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should apply the actions", func(ctx SpecContext) {
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(s.Key, "name", "Renamed"),
			)).Error().ToNot(HaveOccurred())
			Expect(retrieveServer(ctx, s.Key).Name).To(Equal("Renamed"))
		})

		It("Should return not found for a missing server", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(uuid.New(), "name", "Missing"),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(s.Key, "name", "Renamed"),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveServer(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the server when delete is granted", func(ctx SpecContext) {
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiserver.DeleteRequest{Keys: []server.Key{s.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.WebSocket.Servers.NewRetrieve().
				Where(server.MatchKeys(s.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiserver.DeleteRequest{Keys: []server.Key{s.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveServer(ctx, s.Key).Key).To(Equal(s.Key))
		})
	})
})
