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
	"bytes"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiserver "github.com/synnaxlabs/synnax/pkg/api/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	serverType = resource.ID{Type: resource.TypeModbusServer}
	statusType = resource.ID{Type: resource.TypeStatus}
	// channelType lets a user bind any channel, which a write needs to use it.
	channelType = resource.ID{Type: resource.TypeChannel}
	allWrites   = []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = createUser(ctx) })

	newServer := func(overrides ...func(*server.Server)) server.Server {
		s := server.Server{
			Key:        uuid.New(),
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "PLC-" + uuid.New().String(),
			Connection: tcp("plc"),
			RequestPolicy: server.RequestPolicy{
				MaxReadRegisters:  125,
				MaxWriteRegisters: 123,
				MaxReadBits:       2000,
				MaxWriteBits:      1968,
				MaxGap:            125,
				WriteFunction:     server.WriteFunctionMultiple,
			},
		}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, serverType)
	}
	// grantWrites lets u write any Modbus server, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, serverType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	retrieveServer := func(ctx SpecContext, key server.Key) server.Server {
		GinkgoHelper()
		var s server.Server
		Expect(svc.Modbus.Servers.NewRetrieve().
			Where(server.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	createServer := func(ctx SpecContext, overrides ...func(*server.Server)) server.Server {
		GinkgoHelper()
		s := newServer(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Modbus.Servers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Modbus.Servers.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apiserver.ServiceConfig)) {
				cfg := apiserver.ServiceConfig{
					Server: svc.Modbus.Servers,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apiserver.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("server", "server", func(c *apiserver.ServiceConfig) {
				c.Server = nil
			}),
			Entry("status", "status", func(c *apiserver.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apiserver.ServiceConfig{Server: svc.Modbus.Servers}
			Expect(apiserver.NewService(base, apiserver.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named server when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createServer(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Key: &filter.Set[server.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by rack and attach the status", func(ctx SpecContext) {
			s := createServer(ctx)
			createServer(ctx)
			st := server.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Server connected",
				Details: server.StatusDetails{
					Server:    s.Key,
					Connected: true,
					Stats:     &server.Stats{Requests: 3},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{
						Name: &filter.String{Eq: &s.Name},
						Rack: &filter.Set[rack.Key]{Eq: &s.Rack},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Servers).To(HaveLen(1))
			Expect(res.Servers[0].Key).To(Equal(s.Key))
			Expect(res.Servers[0].Status.Message).To(Equal("Server connected"))
			Expect(res.Servers[0].Status.Details.Connected).To(BeTrue())
			Expect(res.Servers[0].Status.Details.Stats.Requests).To(BeEquivalentTo(3))
		})

		It("Should leave out the servers the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			name := createServer(ctx).Name
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Name: &filter.String{Eq: &name}},
				},
			))
			Expect(res.Servers).To(BeEmpty())
		})

		It("Should find a server by its name", func(ctx SpecContext) {
			d := createServer(ctx, func(s *server.Server) { s.Name = "Boiler PLC" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{SearchTerm: "boiler plc"},
			))
			Expect(lo.Map(res.Servers, func(s server.Server, _ int) server.Key {
				return s.Key
			})).To(ContainElement(d.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			a := createServer(ctx)
			b := createServer(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					Where: &server.Where{Key: &filter.Set[server.Key]{
						In: []server.Key{a.Key, b.Key},
					}},
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Servers).To(HaveLen(1))
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createServer(ctx)
			b := createServer(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apiserver.RetrieveRequest{
				Where: &server.Where{Key: &filter.Set[server.Key]{
					In: []server.Key{a.Key, b.Key},
				}},
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Servers).To(HaveLen(1))
			req.After = &apiserver.Cursor{Key: first.Servers[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Servers).To(HaveLen(1))
			Expect(second.Servers[0].Key).
				ToNot(Equal(first.Servers[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			d := createServer(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiserver.RetrieveRequest{
					SearchTerm: d.Name,
					After:      &apiserver.Cursor{Key: d.Key},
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
				named := func(name string) server.Key {
					GinkgoHelper()
					return createServer(
						ctx,
						func(s *server.Server) { s.Name = prefix + name },
					).Key
				}
				beta := named("beta")
				upper := named("Alpha")
				gamma := named("Gamma")
				lower := named("alpha")
				tie := []server.Key{upper, lower}
				// Gorp orders equal names by the trailing bytes of the key.
				slices.SortFunc(tie, func(a, b server.Key) int {
					slices.Reverse(a[:])
					slices.Reverse(b[:])
					return bytes.Compare(a[:], b[:])
				})
				byName = []server.Key{tie[0], tie[1], beta, gamma}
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
						SearchTerm: "PLC",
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

	Describe("Create", func() {
		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newServer()
			s.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			))
			key := res.Servers[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveServer(ctx, key).Name).To(Equal(s.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Modbus.Servers.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newServer()
			s.Status = &server.Status{Message: "Server connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			))
			Expect(res.Servers[0].Status).To(BeNil())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Modbus.Servers.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})

		It("Should reject the request without update access on the rack", func(
			ctx SpecContext,
		) {
			grant(ctx, u, allWrites, serverType, statusType)
			s := newServer()
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{s}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{newServer()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid server", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiserver.CreateRequest{Servers: []server.Server{
					newServer(
						func(s *server.Server) { s.Connection = server.Connection{} },
					),
				}},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Update", func() {
		rename := func(s server.Server) apiserver.UpdateRequest {
			return apiserver.UpdateRequest{
				Key: s.Key,
				Update: server.Update{Variant: server.IdentityUpdate{
					Identity: server.Identity{
						Rack:          s.Rack,
						Name:          "Renamed",
						Connection:    s.Connection,
						RequestPolicy: s.RequestPolicy,
					},
				}},
			}
		}

		It("Should write only the identity group", func(ctx SpecContext) {
			ch := createChannels(ctx, 2)
			s := createServer(ctx, func(s *server.Server) {
				s.Reads = []server.Read{
					{
						Location: server.Location{
							Variant: server.CoilLocation{Address: 5},
						},
						Index:   ch[0],
						Channel: ch[1],
					},
				}
			})
			grantWrites(ctx, s.Rack)
			MustSucceed(update(testutil.AuthedCtx(ctx, u), rename(s)))
			got := retrieveServer(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Reads).To(Equal(s.Reads))
		})

		It("Should write only the configuration group", func(ctx SpecContext) {
			ch := createChannels(ctx, 1)
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			grant(ctx, u, []access.Action{access.ActionRetrieve}, channelType)
			MustSucceed(update(
				testutil.AuthedCtx(ctx, u),
				apiserver.UpdateRequest{
					Key: s.Key,
					Update: server.Update{Variant: server.ConfigurationUpdate{
						Configuration: server.Configuration{
							Writes: []server.Write{
								{
									Location: server.WriteLocation{
										Variant: server.CoilWriteLocation{Address: 1},
									},
									Channel: ch[0],
								},
							},
						},
					}},
				},
			))
			got := retrieveServer(ctx, s.Key)
			Expect(got.Writes).To(HaveLen(1))
			Expect(got.Writes[0].Channel).To(Equal(ch[0]))
			Expect(got.Name).To(Equal(s.Name))
		})

		It("Should move a server only with update access on the new rack", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			s := createServer(ctx)
			move := apiserver.UpdateRequest{
				Key: s.Key,
				Update: server.Update{Variant: server.IdentityUpdate{
					Identity: server.Identity{
						Rack:          other.Key,
						Name:          s.Name,
						Connection:    s.Connection,
						RequestPolicy: s.RequestPolicy,
					},
				}},
			}
			grantWrites(ctx, s.Rack)
			Expect(update(testutil.AuthedCtx(ctx, u), move)).
				Error().To(MatchError(access.ErrDenied))
			grant(ctx, u, []access.Action{access.ActionUpdate}, other.ResourceID())
			MustSucceed(update(testutil.AuthedCtx(ctx, u), move))
			Expect(retrieveServer(ctx, s.Key).Rack).To(Equal(other.Key))
		})

		It("Should reject a request with no group", func(ctx SpecContext) {
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				apiserver.UpdateRequest{Key: s.Key},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			Expect(update(testutil.AuthedCtx(ctx, u), rename(s))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveServer(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Dispatch", func() {
		set := func(
			s server.Server,
			path string,
			value any,
		) apiserver.DispatchRequest {
			return apiserver.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions: []server.Action{server.NewSetAction(server.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should rename the server and keep its connection", func(ctx SpecContext) {
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed")))
			got := retrieveServer(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Connection).To(Equal(s.Connection))
		})

		It("Should move a server only with update access on the new rack", func(
			ctx SpecContext,
		) {
			other := rack.Rack{Name: "Other"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			s := createServer(ctx)
			move := set(s, "rack", other.Key)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), move)).
				Error().To(MatchError(access.ErrDenied))
			grant(ctx, u, []access.Action{access.ActionUpdate}, other.ResourceID())
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), move))
			Expect(retrieveServer(ctx, s.Key).Rack).To(Equal(other.Key))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createServer(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveServer(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the server when delete is granted", func(ctx SpecContext) {
			s := createServer(ctx)
			grantWrites(ctx, s.Rack)
			MustSucceed(del(
				testutil.AuthedCtx(ctx, u),
				apiserver.DeleteRequest{Keys: []server.Key{s.Key}},
			))
			Expect(svc.Modbus.Servers.NewRetrieve().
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
