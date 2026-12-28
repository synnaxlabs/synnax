// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apicontroller "github.com/synnaxlabs/synnax/pkg/api/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	controllerType = resource.ID{Type: resource.TypeLogixController}
	statusType     = resource.ID{Type: resource.TypeStatus}
	// channelType lets a user bind any channel, which a write needs to use it.
	channelType = resource.ID{Type: resource.TypeChannel}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	newController := func(overrides ...func(*controller.Controller)) controller.Controller {
		c := controller.Controller{
			Key:     uuid.New(),
			Rack:    svc.Rack.EmbeddedKey,
			Name:    "PLC-" + uuid.New().String(),
			Address: net.Address{Host: "plc"},
			Path:    "1,0",
		}
		for _, override := range overrides {
			override(&c)
		}
		return c
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, controllerType)
	}
	// grantWrites lets u write any Logix controller, its status, and the rack it sits
	// on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.GrantWrites(ctx, db, svc, u, controllerType, r.ResourceID())
	}
	retrieveController := func(ctx SpecContext, key controller.Key) controller.Controller {
		GinkgoHelper()
		var c controller.Controller
		Expect(svc.Logix.Controllers.NewRetrieve().
			Where(controller.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, db)).To(Succeed())
		return c
	}
	createController := func(ctx SpecContext, overrides ...func(*controller.Controller)) controller.Controller {
		GinkgoHelper()
		c := newController(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Logix.Controllers.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Logix.Controllers.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
		})
		return c
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apicontroller.ServiceConfig)) {
				cfg := apicontroller.ServiceConfig{
					Controller: svc.Logix.Controllers,
					Status:     svc.Status,
				}
				unset(&cfg)
				Expect(apicontroller.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("controller", "controller", func(c *apicontroller.ServiceConfig) {
				c.Controller = nil
			}),
			Entry("status", "status", func(c *apicontroller.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apicontroller.ServiceConfig{Controller: svc.Logix.Controllers}
			Expect(apicontroller.NewService(base, apicontroller.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named controller when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createController(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicontroller.RetrieveRequest{
					Where: &controller.Where{
						Key: &filter.Set[controller.Key]{Eq: &key},
					},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by rack and attach the status", func(ctx SpecContext) {
			c := createController(ctx)
			createController(ctx)
			st := controller.Status{
				Owner:   new(c.ResourceID()),
				Name:    c.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Controller connected",
				Details: controller.StatusDetails{
					Controller: c.Key,
					Connected:  true,
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicontroller.RetrieveRequest{
					Where: &controller.Where{
						Name: &filter.String{Eq: &c.Name},
						Rack: &filter.Set[rack.Key]{Eq: &c.Rack},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Controllers).To(HaveLen(1))
			Expect(res.Controllers[0].Key).To(Equal(c.Key))
			Expect(res.Controllers[0].Status.Message).To(Equal("Controller connected"))
			Expect(res.Controllers[0].Status.Details.Connected).To(BeTrue())
		})

		It("Should find a controller by its name", func(ctx SpecContext) {
			d := createController(
				ctx,
				func(c *controller.Controller) { c.Name = "Boiler PLC" },
			)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicontroller.RetrieveRequest{SearchTerm: "boiler plc"},
			))
			Expect(
				lo.Map(
					res.Controllers,
					func(c controller.Controller, _ int) controller.Key {
						return c.Key
					},
				),
			).To(ContainElement(d.Key))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apicontroller.RetrieveRequest{
				Where: &controller.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no controllers for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apicontroller.RetrieveRequest{
					Where: &controller.Where{
						Key: &filter.Set[controller.Key]{Eq: &missing},
					},
				},
			))
			Expect(res.Controllers).To(BeEmpty())
		})

		testutil.DescribeRetrieve(func() testutil.NameOrder[controller.Key] {
			return testutil.NameOrder[controller.Key]{
				Create: func(ctx SpecContext, name string) controller.Key {
					return createController(
						ctx,
						func(c *controller.Controller) { c.Name = name },
					).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[controller.Key],
				) ([]testutil.Named[controller.Key], error) {
					req := apicontroller.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &controller.Where{Name: &filter.String{In: q.Names}}
					}
					if q.Field != "" {
						req.Order = &apicontroller.Order{
							Field:      apicontroller.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apicontroller.Cursor{
							Key:  *q.After,
							Name: q.AfterName,
						}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make(
						[]testutil.Named[controller.Key],
						len(res.Controllers),
					)
					for i, e := range res.Controllers {
						named[i] = testutil.Named[controller.Key]{
							Key:  e.Key,
							Name: e.Name,
						}
					}
					return named, nil
				},
			}
		})
	})

	Describe("Create", func() {
		testutil.ItRenamesIfTaken(func(
			ctx context.Context, name string, renameIfTaken bool,
		) (string, error) {
			testutil.GrantWrites(
				ctx, db, svc, u, controllerType, svc.Rack.EmbeddedKey.ResourceID(),
			)
			c := newController()
			c.Key, c.Name = uuid.Nil(), name
			res, err := create(testutil.AuthedCtx(ctx, u), apicontroller.CreateRequest{
				Controllers:   []controller.Controller{c},
				RenameIfTaken: renameIfTaken,
			})
			if err != nil {
				return "", err
			}
			return res.Controllers[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				c := newController()
				c.Key = uuid.Nil()
				req := func() apicontroller.CreateRequest {
					return apicontroller.CreateRequest{
						Controllers: []controller.Controller{c},
					}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Controllers[0].Key).To(Equal(res.Controllers[0].Key))
				key := res.Controllers[0].Key
				Expect(key).ToNot(Equal(uuid.Nil()))
				Expect(retrieveController(ctx, key).Name).To(Equal(c.Name))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Logix.Controllers.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			c := newController()
			c.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{Controllers: []controller.Controller{c}},
			))
			key := res.Controllers[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(retrieveController(ctx, key).Name).To(Equal(c.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Logix.Controllers.NewWriter(tx).Delete(ctx, key)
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
				"sy_logix_controller_action_set",
			)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{
					Controllers: []controller.Controller{newController()},
					DispatchKey: "dk-create",
				},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Logix.Controllers.NewWriter(tx).
					Delete(ctx, res.Controllers[0].Key)
			})).To(Succeed())
			Expect(next(res.Controllers[0].Key)).To(Equal("dk-create"))
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			c := newController()
			c.Status = &controller.Status{Message: "Controller connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{Controllers: []controller.Controller{c}},
			))
			Expect(res.Controllers[0].Status).To(BeNil())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Logix.Controllers.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
		})

		It("Should reject the request without update access on the rack", func(
			ctx SpecContext,
		) {
			testutil.Grant(
				ctx,
				db,
				svc,
				u,
				testutil.Writes(),
				controllerType,
				statusType,
			)
			c := newController()
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{Controllers: []controller.Controller{c}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{
					Controllers: []controller.Controller{newController()},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid controller", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apicontroller.CreateRequest{Controllers: []controller.Controller{
					newController(
						func(c *controller.Controller) { c.Path = "" },
					),
				}},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Dispatch", func() {
		set := func(
			c controller.Controller,
			path string,
			value any,
		) apicontroller.DispatchRequest {
			return apicontroller.DispatchRequest{
				Key:         c.Key,
				DispatchKey: "dk",
				Actions: []controller.Action{
					controller.NewSetAction(controller.SetPayload{
						Path:  []string{path},
						Value: value,
					}),
				},
			}
		}

		It("Should rename the controller and keep its address", func(ctx SpecContext) {
			c := createController(ctx)
			grantWrites(ctx, c.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), set(c, "name", "Renamed")))
			got := retrieveController(ctx, c.Key)
			Expect(got.Name).To(Equal("Renamed"))
			Expect(got.Address).To(Equal(c.Address))
		})

		It("Should set the writes and keep the name", func(ctx SpecContext) {
			ch := MustSucceed(channeltestutil.CreateVirtual(ctx, db, svc.Channel, 1))
			c := createController(ctx)
			grantWrites(ctx, c.Rack)
			testutil.GrantRetrieve(ctx, db, svc, u, channelType)
			writes := []controller.Write{{
				Key:     ch[0].String(),
				Tag:     "Start",
				Channel: ch[0],
			}}
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), set(c, "writes", writes)))
			got := retrieveController(ctx, c.Key)
			Expect(got.Writes).To(Equal(writes))
			Expect(got.Name).To(Equal(c.Name))
		})

		It("Should move a controller only with update access on the new rack", func(
			ctx SpecContext,
		) {
			other := rack.Rack{
				Name:         "Other",
				Integrations: []rack.Integration{rack.IntegrationLogix},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Rack.NewWriter(tx).Delete(ctx, nil, other.Key)
				})).To(Succeed())
			})
			c := createController(ctx)
			move := set(c, "rack", other.Key)
			grantWrites(ctx, c.Rack)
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
			Expect(retrieveController(ctx, c.Key).Rack).To(Equal(other.Key))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			c := createController(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), set(c, "name", "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(retrieveController(ctx, c.Key).Name).To(Equal(c.Name))
		})
	})

	Describe("Delete", func() {
		It(
			"Should remove the controller when delete is granted",
			func(ctx SpecContext) {
				c := createController(ctx)
				grantWrites(ctx, c.Rack)
				MustSucceed(del(
					testutil.AuthedCtx(ctx, u),
					apicontroller.DeleteRequest{Keys: []controller.Key{c.Key}},
				))
				Expect(svc.Logix.Controllers.NewRetrieve().
					Where(controller.MatchKeys(c.Key)).
					Exists(ctx, db)).To(BeFalse())
			},
		)

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			c := createController(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apicontroller.DeleteRequest{Keys: []controller.Key{c.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveController(ctx, c.Key).Key).To(Equal(c.Key))
		})
	})
})
