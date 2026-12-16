// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apibroker "github.com/synnaxlabs/synnax/pkg/api/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	brokerType = resource.ID{Type: resource.TypeMqttBroker}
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

	newBroker := func(overrides ...func(*broker.Broker)) broker.Broker {
		var s broker.Broker
		s.SetDefaults()
		s.Key = uuid.New()
		s.Rack = svc.Rack.EmbeddedKey
		s.Name = "API-" + uuid.New().String()
		s.Address = net.Address{Host: "mqtt.example.com"}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.Grant(
			ctx,
			db,
			svc,
			u,
			[]access.Action{access.ActionRetrieve},
			brokerType,
		)
	}
	// grantWrites lets u write any MQTT broker, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.Grant(ctx, db, svc, u, allWrites, brokerType, statusType)
		testutil.Grant(
			ctx,
			db,
			svc,
			u,
			[]access.Action{access.ActionUpdate},
			r.ResourceID(),
		)
	}
	retrieveBroker := func(ctx SpecContext, key broker.Key) broker.Broker {
		GinkgoHelper()
		var s broker.Broker
		Expect(svc.MQTT.Brokers.NewRetrieve().
			Where(broker.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		return s
	}
	createBroker := func(ctx SpecContext, overrides ...func(*broker.Broker)) broker.Broker {
		GinkgoHelper()
		s := newBroker(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.MQTT.Brokers.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.MQTT.Brokers.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apibroker.ServiceConfig)) {
				cfg := apibroker.ServiceConfig{
					Broker: svc.MQTT.Brokers,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apibroker.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("broker", "broker", func(c *apibroker.ServiceConfig) {
				c.Broker = nil
			}),
			Entry("status", "status", func(c *apibroker.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apibroker.ServiceConfig{Broker: svc.MQTT.Brokers}
			Expect(apibroker.NewService(base, apibroker.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should order by name and resume past a cursor", func(ctx SpecContext) {
			b := createBroker(ctx, func(b *broker.Broker) { b.Name = "b" })
			a := createBroker(ctx, func(b *broker.Broker) { b.Name = "a" })
			grantRetrieve(ctx)
			byName := func(descending bool, after *apibroker.Cursor) []broker.Key {
				GinkgoHelper()
				res := MustSucceed(retrieve(
					testutil.AuthedCtx(ctx, u),
					apibroker.RetrieveRequest{
						Where: &broker.Where{
							Key: &filter.Set[broker.Key]{
								In: []broker.Key{a.Key, b.Key},
							},
						},
						After: after,
						Order: &apibroker.Order{
							Field:      apibroker.OrderFieldName,
							Descending: descending,
						},
					},
				))
				return lo.Map(
					res.Brokers,
					func(e broker.Broker, _ int) broker.Key { return e.Key },
				)
			}
			Expect(byName(false, nil)).To(Equal([]broker.Key{a.Key, b.Key}))
			Expect(byName(true, nil)).To(Equal([]broker.Key{b.Key, a.Key}))
			pastA := &apibroker.Cursor{Key: a.Key, Name: &a.Name}
			Expect(byName(false, pastA)).To(Equal([]broker.Key{b.Key}))
			pastB := &apibroker.Cursor{Key: b.Key, Name: &b.Name}
			Expect(byName(true, pastB)).To(Equal([]broker.Key{a.Key}))
		})

		DescribeTable("Should reject an ordered request",
			func(ctx SpecContext, req apibroker.RetrieveRequest, message string) {
				Expect(retrieve(testutil.AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
					BeAssignableToTypeOf(validate.PathError{}),
					MatchError(message),
				))
			},
			Entry(
				"that resumes an order by name without a name",
				apibroker.RetrieveRequest{
					Order: &apibroker.Order{Field: apibroker.OrderFieldName},
					After: &apibroker.Cursor{Key: uuid.New()},
				},
				"after.name: is required to resume an order by name: validation error",
			),
			Entry(
				"that sorts a search",
				apibroker.RetrieveRequest{
					SearchTerm: "a",
					Order:      &apibroker.Order{Field: apibroker.OrderFieldName},
				},
				"order: a search sorts by relevance: validation error",
			),
		)

		It("Should reject a named broker when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createBroker(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					Where: &broker.Where{Key: &filter.Set[broker.Key]{Eq: &key}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by rack and attach the status", func(ctx SpecContext) {
			s := createBroker(ctx)
			createBroker(ctx)
			st := broker.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Broker connected",
				Details: broker.StatusDetails{Broker: s.Key, Connected: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					Where: &broker.Where{
						Name: &filter.String{Eq: &s.Name},
						Rack: &filter.Set[rack.Key]{Eq: &s.Rack},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Brokers).To(HaveLen(1))
			Expect(res.Brokers[0].Key).To(Equal(s.Key))
			Expect(res.Brokers[0].Status.Message).To(Equal("Broker connected"))
			Expect(res.Brokers[0].Status.Details.Connected).To(BeTrue())
		})

		It("Should leave out the brokers the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			name := createBroker(ctx).Name
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					Where: &broker.Where{Name: &filter.String{Eq: &name}},
				},
			))
			Expect(res.Brokers).To(BeEmpty())
		})

		It("Should find a broker by its name", func(ctx SpecContext) {
			d := createBroker(ctx, func(s *broker.Broker) { s.Name = "Boiler PLC" })
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{SearchTerm: "boiler plc"},
			))
			Expect(lo.Map(res.Brokers, func(s broker.Broker, _ int) broker.Key {
				return s.Key
			})).To(ContainElement(d.Key))
		})

		It("Should cap the results at the limit", func(ctx SpecContext) {
			a := createBroker(ctx)
			b := createBroker(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					Where: &broker.Where{Key: &filter.Set[broker.Key]{
						In: []broker.Key{a.Key, b.Key},
					}},
					Limit: new(uint32(1)),
				},
			))
			Expect(res.Brokers).To(HaveLen(1))
		})

		It("Should page past the after key", func(ctx SpecContext) {
			a := createBroker(ctx)
			b := createBroker(ctx)
			grantRetrieve(ctx)
			authed := testutil.AuthedCtx(ctx, u)
			req := apibroker.RetrieveRequest{
				Where: &broker.Where{Key: &filter.Set[broker.Key]{
					In: []broker.Key{a.Key, b.Key},
				}},
				Limit: new(uint32(1)),
			}
			first := MustSucceed(retrieve(authed, req))
			Expect(first.Brokers).To(HaveLen(1))
			req.After = &apibroker.Cursor{Key: first.Brokers[0].Key}
			second := MustSucceed(retrieve(authed, req))
			Expect(second.Brokers).To(HaveLen(1))
			Expect(second.Brokers[0].Key).
				ToNot(Equal(first.Brokers[0].Key))
		})

		It("Should reject a search that resumes after a key", func(ctx SpecContext) {
			d := createBroker(ctx)
			grantRetrieve(ctx)
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					SearchTerm: d.Name,
					After:      &apibroker.Cursor{Key: d.Key},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apibroker.RetrieveRequest{
				Where: &broker.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no brokers for a zero limit", func(ctx SpecContext) {
			createBroker(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{Limit: new(uint32(0))},
			))
			Expect(res.Brokers).To(BeEmpty())
		})

		It("Should return no brokers for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apibroker.RetrieveRequest{
					Where: &broker.Where{Key: &filter.Set[broker.Key]{Eq: &missing}},
				},
			))
			Expect(res.Brokers).To(BeEmpty())
		})

		Describe("Order", func() {
			var (
				prefix string
				byName []broker.Key
			)
			BeforeEach(func(ctx SpecContext) {
				prefix = uuid.New().String()
				byName = testutil.CreateNameOrder(prefix, func(name string) broker.Key {
					return createBroker(
						ctx,
						func(b *broker.Broker) { b.Name = name },
					).Key
				})
				grantRetrieve(ctx)
			})
			page := func(ctx SpecContext, order apibroker.Order) []broker.Key {
				GinkgoHelper()
				var (
					keys  []broker.Key
					after *apibroker.Cursor
				)
				for {
					res := MustSucceed(retrieve(
						testutil.AuthedCtx(ctx, u),
						apibroker.RetrieveRequest{
							Where: &broker.Where{Name: &filter.String{
								In: testutil.OrderNames(prefix),
							}},
							Order: &order,
							After: after,
							Limit: new(uint32(1)),
						},
					))
					if len(res.Brokers) == 0 {
						return keys
					}
					last := res.Brokers[len(res.Brokers)-1]
					keys = append(keys, last.Key)
					after = &apibroker.Cursor{Key: last.Key, Name: &last.Name}
				}
			}

			It("Should page by name, ignoring case", func(ctx SpecContext) {
				order := apibroker.Order{Field: apibroker.OrderFieldName}
				Expect(page(ctx, order)).To(Equal(byName))
			})

			It("Should page by name in descending order", func(ctx SpecContext) {
				order := apibroker.Order{
					Field:      apibroker.OrderFieldName,
					Descending: true,
				}
				desc := slices.Clone(byName)
				slices.Reverse(desc)
				Expect(page(ctx, order)).To(Equal(desc))
			})

			DescribeTable("Should reject a request",
				func(ctx SpecContext, req apibroker.RetrieveRequest, message string) {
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
					apibroker.RetrieveRequest{
						Order: &apibroker.Order{Field: apibroker.OrderFieldName},
						After: &apibroker.Cursor{Key: uuid.New()},
					},
					"after.name: is required to resume an order by name: validation error",
				),
				Entry(
					"that sorts a search",
					apibroker.RetrieveRequest{
						SearchTerm: "Plant",
						Order:      &apibroker.Order{Field: apibroker.OrderFieldName},
					},
					"order: a search sorts by relevance: validation error",
				),
				Entry(
					"that sorts by an unknown field",
					apibroker.RetrieveRequest{
						Order: &apibroker.Order{Field: "color"},
					},
					`order.field: "color" is not a field to sort by: validation error`,
				),
			)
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
				s := newBroker()
				s.Key = uuid.Nil()
				req := func() apibroker.CreateRequest {
					return apibroker.CreateRequest{Brokers: []broker.Broker{s}}
				}
				res := MustSucceed(create(keyed(ctx), req()))
				again := MustSucceed(create(keyed(ctx), req()))
				Expect(again.Brokers[0].Key).To(Equal(res.Brokers[0].Key))
				Expect(create(keyed(ctx), apibroker.CreateRequest{})).Error().
					To(MatchError(idempotency.ErrMismatch))
				key := res.Brokers[0].Key
				Expect(key).ToNot(Equal(uuid.Nil()))
				Expect(retrieveBroker(ctx, key).Name).To(Equal(s.Name))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.MQTT.Brokers.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newBroker()
			s.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{Brokers: []broker.Broker{s}},
			))
			key := res.Brokers[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveBroker(ctx, key).Name).To(Equal(s.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.MQTT.Brokers.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			next := testutil.StreamDispatchKeys(
				ctx,
				db,
				svc,
				"sy_mqtt_broker_action_set",
			)
			s := newBroker()
			MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{
					Brokers:     []broker.Broker{s},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.MQTT.Brokers.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
			Expect(next(s.Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			s := newBroker()
			s.Status = &broker.Status{Message: "Broker connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{Brokers: []broker.Broker{s}},
			))
			Expect(res.Brokers[0].Status).To(BeNil())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.MQTT.Brokers.NewWriter(tx).Delete(ctx, s.Key)
			})).To(Succeed())
		})

		It("Should reject the request without update access on the rack", func(
			ctx SpecContext,
		) {
			testutil.Grant(ctx, db, svc, u, allWrites, brokerType, statusType)
			s := newBroker()
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{Brokers: []broker.Broker{s}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{Brokers: []broker.Broker{newBroker()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid broker", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apibroker.CreateRequest{Brokers: []broker.Broker{
					newBroker(
						func(s *broker.Broker) { s.Address.Host = "" },
					),
				}},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Dispatch", func() {
		set := func(
			s broker.Broker,
			path string,
			value any,
		) apibroker.DispatchRequest {
			return apibroker.DispatchRequest{
				Key:         s.Key,
				DispatchKey: "dk",
				Actions: []broker.Action{broker.NewSetAction(broker.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should rename the broker and keep its bindings", func(ctx SpecContext) {
			ch := createChannels(ctx, 2)
			s := createBroker(ctx, func(s *broker.Broker) {
				s.Reads = []broker.Read{{Variant: broker.SparkplugRead{
					Group:    "Plant",
					EdgeNode: "Line1",
					Tag:      "Pressure",
					Index:    ch[0],
					Channel:  ch[1],
				}}}
			})
			grantWrites(ctx, s.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed")))
			got := retrieveBroker(ctx, s.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Reads).To(Equal(s.Reads))
		})

		It("Should move a broker only with update access on the new rack", func(
			ctx SpecContext,
		) {
			other := rack.Rack{
				Name:         "Other",
				Integrations: []rack.Integration{broker.Integration},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			s := createBroker(ctx)
			move := set(s, "rack", other.Key)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), move)).
				Error().To(MatchError(access.ErrDenied))
			testutil.Grant(
				ctx,
				db,
				svc,
				u,
				[]access.Action{access.ActionUpdate},
				other.ResourceID(),
			)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), move))
			Expect(retrieveBroker(ctx, s.Key).Rack).To(Equal(other.Key))
		})

		It("Should reject an invalid write", func(ctx SpecContext) {
			s := createBroker(ctx)
			grantWrites(ctx, s.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", ""))).
				Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			s := createBroker(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(s, "name", "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveBroker(ctx, s.Key).Name).To(Equal(s.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the broker when delete is granted", func(ctx SpecContext) {
			s := createBroker(ctx)
			grantWrites(ctx, s.Rack)
			MustSucceed(del(
				testutil.AuthedCtx(ctx, u),
				apibroker.DeleteRequest{Keys: []broker.Key{s.Key}},
			))
			Expect(svc.MQTT.Brokers.NewRetrieve().
				Where(broker.MatchKeys(s.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			s := createBroker(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apibroker.DeleteRequest{Keys: []broker.Key{s.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveBroker(ctx, s.Key).Key).To(Equal(s.Key))
		})
	})
})
