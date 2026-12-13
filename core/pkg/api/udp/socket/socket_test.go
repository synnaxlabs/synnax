// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	"bytes"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	apisocket "github.com/synnaxlabs/synnax/pkg/api/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	socketType = resource.ID{Type: resource.TypeUDPSocket}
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

	newSocket := func(overrides ...func(*socket.Socket)) socket.Socket {
		s := socket.Socket{
			Rack:   svc.Rack.EmbeddedKey,
			Name:   "Telemetry",
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	// invalidLocal gives s a local address that the writer refuses.
	invalidLocal := func(s *socket.Socket) { s.Local.Host = new("localhost") }
	// grantWrites lets u write any UDP socket, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, socketType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, socketType)
	}
	deleteSocket := func(ctx SpecContext, key socket.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.UDP.Sockets.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	createSocket := func(ctx SpecContext) socket.Socket {
		GinkgoHelper()
		s := newSocket()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.UDP.Sockets.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { deleteSocket(ctx, s.Key) })
		return s
	}
	retrieveSocket := func(ctx SpecContext, key socket.Key) socket.Socket {
		GinkgoHelper()
		var s socket.Socket
		Expect(svc.UDP.Sockets.NewRetrieve().
			Where(socket.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}

	Describe("NewService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*apisocket.ServiceConfig)) {
				cfg := apisocket.ServiceConfig{
					Socket: svc.UDP.Sockets,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apisocket.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry(
				"socket",
				"socket",
				func(c *apisocket.ServiceConfig) { c.Socket = nil },
			),
			Entry(
				"status",
				"status",
				func(c *apisocket.ServiceConfig) { c.Status = nil },
			),
		)

		It("Should let a later config override an earlier one", func() {
			base := apisocket.ServiceConfig{Socket: svc.UDP.Sockets}
			Expect(apisocket.NewService(base, apisocket.ServiceConfig{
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
				s := newSocket()
				req := func() apisocket.CreateRequest {
					return apisocket.CreateRequest{Sockets: []socket.Socket{s}}
				}
				res := MustSucceed(create(keyed(ctx), req()))
				again := MustSucceed(create(keyed(ctx), req()))
				Expect(again.Sockets[0].Key).To(Equal(res.Sockets[0].Key))
				Expect(create(keyed(ctx), apisocket.CreateRequest{})).Error().
					To(MatchError(idempotency.ErrMismatch))
				Expect(res.Sockets[0].Key).ToNot(Equal(uuid.Nil()))
				deleteSocket(ctx, res.Sockets[0].Key)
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
				"sy_udp_socket_action_set",
			)
			s := newSocket()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apisocket.CreateRequest{
					Sockets:     []socket.Socket{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.UDP.Sockets.NewWriter(tx).Delete(ctx, res.Sockets[0].Key)
			})).To(Succeed())
			Expect(next(res.Sockets[0].Key)).To(Equal("dk-create"))
		})

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apisocket.CreateRequest{Sockets: []socket.Socket{newSocket()}},
			))
			Expect(res.Sockets[0].Key).ToNot(Equal(uuid.Nil()))
			deleteSocket(ctx, res.Sockets[0].Key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newSocket(func(s *socket.Socket) {
				s.Status = &socket.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apisocket.CreateRequest{Sockets: []socket.Socket{s}},
			))
			Expect(res.Sockets[0].Status).To(BeNil())
			deleteSocket(ctx, res.Sockets[0].Key)
		})

		It("Should reject an invalid local address", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newSocket(invalidLocal)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apisocket.CreateRequest{Sockets: []socket.Socket{s}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apisocket.CreateRequest{Sockets: []socket.Socket{newSocket()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named socket when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createSocket(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					Where: &socket.Where{Key: &filter.Set[socket.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should answer the seq of the commit that the retrieve reads", func(
			ctx SpecContext,
		) {
			s := createSocket(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					Where: &socket.Where{Key: &filter.Set[socket.Key]{Eq: &s.Key}},
				},
			))
			Expect(res.Sockets).To(HaveLen(1))
			Expect(res.Seq).To(BeNumerically(">", uint64(0)))
		})

		It("Should attach the status", func(ctx SpecContext) {
			s := createSocket(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					Where: &socket.Where{
						Key: &filter.Set[socket.Key]{Eq: &s.Key},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Sockets).To(HaveLen(1))
			Expect(res.Sockets[0].Status.Message).To(Equal("Connection not monitored"))
		})

		It("Should leave out the sockets the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			s := createSocket(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					Where: &socket.Where{Name: &filter.String{Eq: &s.Name}},
				},
			))
			Expect(res.Sockets).To(BeEmpty())
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			r := createSocket(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					SearchTerm: r.Name,
					After:      &apisocket.Cursor{Key: r.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apisocket.RetrieveRequest{
				Where: &socket.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no sockets for a zero limit", func(ctx SpecContext) {
			createSocket(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Sockets).To(BeEmpty())
		})

		It("Should return no sockets for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apisocket.RetrieveRequest{
					Where: &socket.Where{Key: &filter.Set[socket.Key]{Eq: &missing}},
				},
			))
			Expect(res.Sockets).To(BeEmpty())
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []socket.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				named := func(name string) socket.Key {
					GinkgoHelper()
					s := newSocket(func(s *socket.Socket) { s.Name = prefix + name })
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.UDP.Sockets.NewWriter(tx).Create(ctx, &s)
					})).To(Succeed())
					DeferCleanup(func(ctx SpecContext) { deleteSocket(ctx, s.Key) })
					return s.Key
				}
				beta := named("beta")
				upper := named("Alpha")
				gamma := named("Gamma")
				lower := named("alpha")
				tie := []socket.Key{upper, lower}
				// Gorp orders equal names by the trailing bytes of the key.
				slices.SortFunc(tie, func(a, b socket.Key) int {
					slices.Reverse(a[:])
					slices.Reverse(b[:])
					return bytes.Compare(a[:], b[:])
				})
				byName = []socket.Key{tie[0], tie[1], beta, gamma}
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apisocket.Order) []socket.Key {
				GinkgoHelper()
				var (
					keys  []socket.Key
					after *apisocket.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apisocket.RetrieveRequest{
							Where: &socket.Where{Name: &filter.String{
								In: []string{
									prefix + "beta",
									prefix + "Alpha",
									prefix + "Gamma",
									prefix + "alpha",
								},
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Sockets) == 0 {
						return keys
					}
					last := res.Sockets[len(res.Sockets)-1]
					keys = append(keys, last.Key)
					after = &apisocket.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apisocket.Order{Field: apisocket.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apisocket.Order{
					Field:      apisocket.OrderFieldName,
					Descending: true,
				}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apisocket.RetrieveRequest, message string) {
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
					apisocket.RetrieveRequest{
						Order: &apisocket.Order{Field: apisocket.OrderFieldName},
						After: &apisocket.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apisocket.RetrieveRequest{
						SearchTerm: "Plant",
						Order:      &apisocket.Order{Field: apisocket.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apisocket.RetrieveRequest{
						Order: &apisocket.Order{Field: "color"},
					},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
		})
	})

	Describe("Dispatch", func() {
		set := func(key socket.Key, path string, value any) apisocket.DispatchRequest {
			return apisocket.DispatchRequest{
				Key: key,
				Actions: []socket.Action{socket.NewSetAction(socket.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should apply the actions", func(ctx SpecContext) {
			s := createSocket(ctx)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(s.Key, "name", "Renamed"),
			)).Error().ToNot(HaveOccurred())
			Expect(retrieveSocket(ctx, s.Key).Name).To(Equal("Renamed"))
		})

		It("Should return not found for a missing socket", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(uuid.New(), "name", "Missing"),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createSocket(ctx)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(s.Key, "name", "Renamed"),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveSocket(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the socket when delete is granted", func(ctx SpecContext) {
			s := createSocket(ctx)
			grantWrites(ctx, s.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apisocket.DeleteRequest{Keys: []socket.Key{s.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.UDP.Sockets.NewRetrieve().
				Where(socket.MatchKeys(s.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			s := createSocket(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apisocket.DeleteRequest{Keys: []socket.Key{s.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveSocket(ctx, s.Key).Key).To(Equal(s.Key))
		})
	})
})
