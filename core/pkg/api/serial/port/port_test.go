// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apiport "github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	portType   = resource.ID{Type: resource.TypeSerialPort}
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

	newPort := func(overrides ...func(*port.Port)) port.Port {
		p := port.Port{
			Rack: svc.Rack.EmbeddedKey,
			Name: "Scale",
			Path: "/dev/ttyUSB0",
			Line: port.Line{
				BaudRate:    9600,
				DataBits:    8,
				Parity:      port.ParityNone,
				StopBits:    port.StopBitsOne,
				FlowControl: port.FlowControlNone,
			},
		}
		for _, override := range overrides {
			override(&p)
		}
		return p
	}
	// grantWrites lets u write any serial port, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, portType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, portType)
	}
	deletePort := func(ctx SpecContext, key port.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Serial.Ports.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	createPort := func(ctx SpecContext, overrides ...func(*port.Port)) port.Port {
		GinkgoHelper()
		p := newPort(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Serial.Ports.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { deletePort(ctx, p.Key) })
		return p
	}
	retrievePort := func(ctx SpecContext, key port.Key) port.Port {
		GinkgoHelper()
		var p port.Port
		Expect(svc.Serial.Ports.NewRetrieve().
			Where(port.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}

	Describe("NewService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*apiport.ServiceConfig)) {
				cfg := apiport.ServiceConfig{Port: svc.Serial.Ports, Status: svc.Status}
				unset(&cfg)
				Expect(apiport.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("port", "port", func(c *apiport.ServiceConfig) { c.Port = nil }),
			Entry(
				"status",
				"status",
				func(c *apiport.ServiceConfig) { c.Status = nil },
			),
		)

		It("Should let a later config override an earlier one", func() {
			base := apiport.ServiceConfig{Port: svc.Serial.Ports}
			Expect(apiport.NewService(base, apiport.ServiceConfig{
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
				p := newPort()
				req := func() apiport.CreateRequest {
					return apiport.CreateRequest{Ports: []port.Port{p}}
				}
				res := MustSucceed(create(keyed(ctx), req()))
				again := MustSucceed(create(keyed(ctx), req()))
				Expect(again.Ports[0].Key).To(Equal(res.Ports[0].Key))
				Expect(create(keyed(ctx), apiport.CreateRequest{})).Error().
					To(MatchError(idempotency.ErrMismatch))
				Expect(res.Ports[0].Key).ToNot(Equal(uuid.Nil()))
				deletePort(ctx, res.Ports[0].Key)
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
				"sy_serial_port_action_set",
			)
			s := newPort()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{
					Ports:       []port.Port{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Serial.Ports.NewWriter(tx).Delete(ctx, res.Ports[0].Key)
			})).To(Succeed())
			Expect(next(res.Ports[0].Key)).To(Equal("dk-create"))
		})

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{newPort()}},
			))
			Expect(res.Ports[0].Key).ToNot(Equal(uuid.Nil()))
			deletePort(ctx, res.Ports[0].Key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newPort(func(p *port.Port) {
				p.Status = &port.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{p}},
			))
			Expect(res.Ports[0].Status).To(BeNil())
			deletePort(ctx, res.Ports[0].Key)
		})

		It("Should reject an empty path", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newPort(func(p *port.Port) { p.Path = "" })
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{p}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{newPort()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Replace", func() {
		It("Should refuse a key that another port holds", func(ctx SpecContext) {
			p := createPort(ctx)
			grantWrites(ctx, p.Rack)
			replaced := p
			replaced.Name = "Replaced"
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{replaced}},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(retrievePort(ctx, p.Key).Name).To(Equal(p.Name))
		})
	})

	Describe("Retrieve", func() {
		byKeys := func(keys ...port.Key) *port.Where {
			return &port.Where{Key: &filter.Set[port.Key]{In: keys}}
		}

		It("Should reject a named port when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createPort(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where: &port.Where{Key: &filter.Set[port.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should answer the seq of the commit that the retrieve reads", func(
			ctx SpecContext,
		) {
			key := createPort(ctx).Key
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{Where: byKeys(key)},
			))
			Expect(res.Ports).To(HaveLen(1))
			Expect(res.Seq).To(BeNumerically(">", uint64(0)))
		})

		It("Should find a port by its name", func(ctx SpecContext) {
			p := createPort(ctx, func(p *port.Port) { p.Name = "Pump scale" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{SearchTerm: "pump scale"},
			))
			Expect(lo.Map(res.Ports, func(p port.Port, _ int) port.Key {
				return p.Key
			})).To(ContainElement(p.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			a := createPort(ctx)
			b := createPort(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where: byKeys(a.Key, b.Key),
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Ports).To(HaveLen(1))
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createPort(ctx)
			b := createPort(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apiport.RetrieveRequest{
				Where: byKeys(a.Key, b.Key),
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Ports).To(HaveLen(1))
			req.After = &apiport.Cursor{Key: first.Ports[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Ports).To(HaveLen(1))
			Expect(second.Ports[0].Key).ToNot(Equal(first.Ports[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			p := createPort(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					SearchTerm: p.Name,
					After:      &apiport.Cursor{Key: p.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apiport.RetrieveRequest{
				Where: &port.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no ports for a zero limit", func(ctx SpecContext) {
			createPort(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Ports).To(BeEmpty())
		})

		It("Should return no ports for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{Where: byKeys(uuid.New())},
			))
			Expect(res.Ports).To(BeEmpty())
		})

		It("Should attach the status", func(ctx SpecContext) {
			p := createPort(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where:         &port.Where{Key: &filter.Set[port.Key]{Eq: &p.Key}},
					IncludeStatus: true,
				},
			))
			Expect(res.Ports).To(HaveLen(1))
			Expect(res.Ports[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should leave out the ports the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where: &port.Where{Name: &filter.String{Eq: &p.Name}},
				},
			))
			Expect(res.Ports).To(BeEmpty())
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []port.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				byName = testutil.CreateNameOrder(prefix, func(name string) port.Key {
					return createPort(
						ctx,
						func(p *port.Port) { p.Name = name },
					).Key
				})
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apiport.Order) []port.Key {
				GinkgoHelper()
				var (
					keys  []port.Key
					after *apiport.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apiport.RetrieveRequest{
							Where: &port.Where{Name: &filter.String{
								In: testutil.OrderNames(prefix),
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Ports) == 0 {
						return keys
					}
					last := res.Ports[len(res.Ports)-1]
					keys = append(keys, last.Key)
					after = &apiport.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apiport.Order{Field: apiport.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apiport.Order{Field: apiport.OrderFieldName, Descending: true}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apiport.RetrieveRequest, message string) {
					Expect(retrieve(testutil.AuthedCtx(ctx, u), req)).Error().
						To(SatisfyAll(
							BeAssignableToTypeOf(validate.PathError{}),
							MatchError(message),
						))
				},
				Entry(
					"that resumes an order without the order's value",
					apiport.RetrieveRequest{
						Order: &apiport.Order{Field: apiport.OrderFieldName},
						After: &apiport.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apiport.RetrieveRequest{
						SearchTerm: "GPS",
						Order:      &apiport.Order{Field: apiport.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apiport.RetrieveRequest{Order: &apiport.Order{Field: "color"}},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
		})
	})

	Describe("Dispatch", func() {
		set := func(key port.Key, path string, value any) apiport.DispatchRequest {
			return apiport.DispatchRequest{
				Key: key,
				Actions: []port.Action{port.NewSetAction(port.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should apply the actions", func(ctx SpecContext) {
			p := createPort(ctx)
			grantWrites(ctx, p.Rack)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().ToNot(HaveOccurred())
			Expect(retrievePort(ctx, p.Key).Name).To(Equal("Renamed"))
		})

		It("Should return not found for a missing port", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(uuid.New(), "name", "Missing"),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrievePort(ctx, p.Key).Name).To(Equal(p.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the port when delete is granted", func(ctx SpecContext) {
			p := createPort(ctx)
			grantWrites(ctx, p.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiport.DeleteRequest{Keys: []port.Key{p.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.Serial.Ports.NewRetrieve().
				Where(port.MatchKeys(p.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiport.DeleteRequest{Keys: []port.Key{p.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrievePort(ctx, p.Key).Key).To(Equal(p.Key))
		})
	})
})
