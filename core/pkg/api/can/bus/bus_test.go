// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apibus "github.com/synnaxlabs/synnax/pkg/api/can/bus"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	busType    = resource.ID{Type: resource.TypeCANBus}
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

	newBus := func(overrides ...func(*bus.Bus)) bus.Bus {
		p := bus.Bus{
			Rack:    svc.Rack.EmbeddedKey,
			Name:    "Engine bus",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
		}
		for _, override := range overrides {
			override(&p)
		}
		return p
	}
	// grantWrites lets u write any CAN bus, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, busType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, busType)
	}
	deleteBus := func(ctx SpecContext, key bus.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.CAN.Buses.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	createBus := func(ctx SpecContext, overrides ...func(*bus.Bus)) bus.Bus {
		GinkgoHelper()
		p := newBus(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.CAN.Buses.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { deleteBus(ctx, p.Key) })
		return p
	}
	retrieveBus := func(ctx SpecContext, key bus.Key) bus.Bus {
		GinkgoHelper()
		var p bus.Bus
		Expect(svc.CAN.Buses.NewRetrieve().
			Where(bus.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}

	Describe("NewService", func() {
		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*apibus.ServiceConfig)) {
				cfg := apibus.ServiceConfig{Bus: svc.CAN.Buses, Status: svc.Status}
				unset(&cfg)
				Expect(apibus.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("bus", "bus", func(c *apibus.ServiceConfig) { c.Bus = nil }),
			Entry(
				"status",
				"status",
				func(c *apibus.ServiceConfig) { c.Status = nil },
			),
		)

		It("Should let a later config override an earlier one", func() {
			base := apibus.ServiceConfig{Bus: svc.CAN.Buses}
			Expect(apibus.NewService(base, apibus.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Create", func() {
		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_can_bus_action_set",
			)
			s := newBus()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{
					Buses:       []bus.Bus{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.CAN.Buses.NewWriter(tx).Delete(ctx, res.Buses[0].Key)
			})).To(Succeed())
			Expect(next(res.Buses[0].Key)).To(Equal("dk-create"))
		})

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{Buses: []bus.Bus{newBus()}},
			))
			Expect(res.Buses[0].Key).ToNot(Equal(uuid.Nil()))
			deleteBus(ctx, res.Buses[0].Key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newBus(func(p *bus.Bus) {
				p.Status = &bus.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{Buses: []bus.Bus{p}},
			))
			Expect(res.Buses[0].Status).To(BeNil())
			deleteBus(ctx, res.Buses[0].Key)
		})

		It("Should reject an empty interface", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newBus(func(p *bus.Bus) {
				p.Adapter = bus.Adapter{Variant: bus.SocketcanAdapter{}}
			})
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{Buses: []bus.Bus{p}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{Buses: []bus.Bus{newBus()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Replace", func() {
		It("Should refuse a key that another bus holds", func(ctx SpecContext) {
			p := createBus(ctx)
			grantWrites(ctx, p.Rack)
			replaced := p
			replaced.Name = "Replaced"
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibus.CreateRequest{Buses: []bus.Bus{replaced}},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(retrieveBus(ctx, p.Key).Name).To(Equal(p.Name))
		})
	})

	Describe("Retrieve", func() {
		byKeys := func(keys ...bus.Key) *bus.Where {
			return &bus.Where{Key: &filter.Set[bus.Key]{In: keys}}
		}

		It("Should reject a named bus when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createBus(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					Where: &bus.Where{Key: &filter.Set[bus.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should answer the seq of the commit that the retrieve reads", func(
			ctx SpecContext,
		) {
			key := createBus(ctx).Key
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{Where: byKeys(key)},
			))
			Expect(res.Buses).To(HaveLen(1))
			Expect(res.Seq).To(BeNumerically(">", uint64(0)))
		})

		It("Should find a bus by its name", func(ctx SpecContext) {
			p := createBus(ctx, func(p *bus.Bus) { p.Name = "Pump scale" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{SearchTerm: "pump scale"},
			))
			Expect(lo.Map(res.Buses, func(p bus.Bus, _ int) bus.Key {
				return p.Key
			})).To(ContainElement(p.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			a := createBus(ctx)
			b := createBus(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					Where: byKeys(a.Key, b.Key),
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Buses).To(HaveLen(1))
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createBus(ctx)
			b := createBus(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apibus.RetrieveRequest{
				Where: byKeys(a.Key, b.Key),
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Buses).To(HaveLen(1))
			req.After = &apibus.Cursor{Key: first.Buses[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Buses).To(HaveLen(1))
			Expect(second.Buses[0].Key).ToNot(Equal(first.Buses[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			p := createBus(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					SearchTerm: p.Name,
					After:      &apibus.Cursor{Key: p.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apibus.RetrieveRequest{
				Where: &bus.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no buses for a zero limit", func(ctx SpecContext) {
			createBus(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Buses).To(BeEmpty())
		})

		It("Should return no buses for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{Where: byKeys(uuid.New())},
			))
			Expect(res.Buses).To(BeEmpty())
		})

		It("Should attach the status", func(ctx SpecContext) {
			p := createBus(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					Where:         &bus.Where{Key: &filter.Set[bus.Key]{Eq: &p.Key}},
					IncludeStatus: true,
				},
			))
			Expect(res.Buses).To(HaveLen(1))
			Expect(res.Buses[0].Status.Message).To(Equal("Waiting for the Driver"))
		})

		It("Should attach a closed status when a client set one with no details", func(
			ctx SpecContext,
		) {
			p := createBus(ctx)
			grantRetrieve(ctx)
			owner := p.ResourceID()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
					Owner:   &owner,
					Variant: status.VariantWarning,
					Message: "Wiring under repair",
					Time:    telem.Now(),
				})
			})).To(Succeed())
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					Where:         &bus.Where{Key: &filter.Set[bus.Key]{Eq: &p.Key}},
					IncludeStatus: true,
				},
			))
			Expect(res.Buses).To(HaveLen(1))
			Expect(res.Buses[0].Status.Message).To(Equal("Wiring under repair"))
			Expect(res.Buses[0].Status.Details.State).To(Equal(bus.StateClosed))
		})

		It("Should leave out the buses the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			p := createBus(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibus.RetrieveRequest{
					Where: &bus.Where{Name: &filter.String{Eq: &p.Name}},
				},
			))
			Expect(res.Buses).To(BeEmpty())
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []bus.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				byName = testutil.CreateNameOrder(prefix, func(name string) bus.Key {
					return createBus(
						ctx,
						func(p *bus.Bus) { p.Name = name },
					).Key
				})
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apibus.Order) []bus.Key {
				GinkgoHelper()
				var (
					keys  []bus.Key
					after *apibus.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apibus.RetrieveRequest{
							Where: &bus.Where{Name: &filter.String{
								In: testutil.OrderNames(prefix),
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Buses) == 0 {
						return keys
					}
					last := res.Buses[len(res.Buses)-1]
					keys = append(keys, last.Key)
					after = &apibus.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apibus.Order{Field: apibus.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apibus.Order{Field: apibus.OrderFieldName, Descending: true}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apibus.RetrieveRequest, message string) {
					Expect(retrieve(testutil.AuthedCtx(ctx, u), req)).Error().
						To(SatisfyAll(
							BeAssignableToTypeOf(validate.PathError{}),
							MatchError(message),
						))
				},
				Entry(
					"that resumes an order without the order's value",
					apibus.RetrieveRequest{
						Order: &apibus.Order{Field: apibus.OrderFieldName},
						After: &apibus.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apibus.RetrieveRequest{
						SearchTerm: "Engine",
						Order:      &apibus.Order{Field: apibus.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apibus.RetrieveRequest{Order: &apibus.Order{Field: "color"}},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
		})
	})

	Describe("Dispatch", func() {
		set := func(key bus.Key, path string, value any) apibus.DispatchRequest {
			return apibus.DispatchRequest{
				Key: key,
				Actions: []bus.Action{bus.NewSetAction(bus.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should apply the actions", func(ctx SpecContext) {
			p := createBus(ctx)
			grantWrites(ctx, p.Rack)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().ToNot(HaveOccurred())
			Expect(retrieveBus(ctx, p.Key).Name).To(Equal("Renamed"))
		})

		It("Should return not found for a missing bus", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(uuid.New(), "name", "Missing"),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			p := createBus(ctx)
			Expect(dispatch(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveBus(ctx, p.Key).Name).To(Equal(p.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the bus when delete is granted", func(ctx SpecContext) {
			p := createBus(ctx)
			grantWrites(ctx, p.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apibus.DeleteRequest{Keys: []bus.Key{p.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.CAN.Buses.NewRetrieve().
				Where(bus.MatchKeys(p.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			p := createBus(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apibus.DeleteRequest{Keys: []bus.Key{p.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveBus(ctx, p.Key).Key).To(Equal(p.Key))
		})
	})
})
