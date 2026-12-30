// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apienvironment "github.com/synnaxlabs/synnax/pkg/api/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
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
	environmentType = resource.ID{Type: resource.TypeSiftEnvironment}
	statusType      = resource.ID{Type: resource.TypeStatus}
	secretType      = resource.ID{Type: resource.TypeSecret}
	allWrites       = []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	newEnvironment := func(
		overrides ...func(*environment.Environment),
	) environment.Environment {
		s := environment.Environment{
			Key:  uuid.New(),
			Rack: svc.Rack.EmbeddedKey,
			Name: "API-" + uuid.New().String(),
			Transport: environment.Transport{
				Variant: environment.PlaintextTransport{},
			},
			Address: net.Address{Host: "plc.example.com"},
			APIKey:  &apiKey,
		}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	// grantWrites lets u write any Sift environment and its status, use any secret, and
	// update the rack r.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		testutil.GrantWrites(ctx, db, svc, u, environmentType, r.ResourceID())
		testutil.GrantRetrieve(ctx, db, svc, u, secretType)
	}
	retrieveEnvironment := func(
		ctx SpecContext,
		key environment.Key,
	) (environment.Environment, error) {
		var e environment.Environment
		err := svc.Sift.Environments.NewRetrieve().
			Where(environment.MatchKeys(key)).
			Entry(&e).
			Exec(ctx, db)
		return e, err
	}
	deleteEnvironment := func(ctx SpecContext, key environment.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Sift.Environments.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, environmentType)
	}
	createEnvironment := func(
		ctx SpecContext,
		overrides ...func(*environment.Environment),
	) environment.Environment {
		GinkgoHelper()
		s := newEnvironment(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Sift.Environments.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(deleteEnvironment, s.Key)
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apienvironment.ServiceConfig)) {
				cfg := apienvironment.ServiceConfig{
					Environment: svc.Sift.Environments,
					Status:      svc.Status,
				}
				unset(&cfg)
				Expect(apienvironment.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("environment", "environment", func(c *apienvironment.ServiceConfig) {
				c.Environment = nil
			}),
			Entry("status", "status", func(c *apienvironment.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apienvironment.ServiceConfig{Environment: svc.Sift.Environments}
			Expect(apienvironment.NewService(base, apienvironment.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named environment when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createEnvironment(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apienvironment.RetrieveRequest{
					Where: &environment.Where{
						Key: &filter.Set[environment.Key]{Eq: &key},
					},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by rack and attach the status", func(ctx SpecContext) {
			s := createEnvironment(ctx)
			createEnvironment(ctx)
			st := environment.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Environment connected",
				Details: environment.StatusDetails{Environment: s.Key, Connected: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apienvironment.RetrieveRequest{
					Where: &environment.Where{
						Name: &filter.String{Eq: &s.Name},
						Rack: &filter.Set[rack.Key]{Eq: &s.Rack},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Environments).To(HaveLen(1))
			Expect(res.Environments[0].Key).To(Equal(s.Key))
			Expect(
				res.Environments[0].Status.Message,
			).To(Equal("Environment connected"))
			Expect(res.Environments[0].Status.Details.Connected).To(BeTrue())
		})

		It("Should find an environment by its name", func(ctx SpecContext) {
			d := createEnvironment(
				ctx,
				func(s *environment.Environment) { s.Name = "Boiler Environment" },
			)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apienvironment.RetrieveRequest{SearchTerm: "boiler plc"},
			))
			Expect(
				lo.Map(
					res.Environments,
					func(s environment.Environment, _ int) environment.Key {
						return s.Key
					},
				),
			).To(ContainElement(d.Key))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apienvironment.RetrieveRequest{
				Where: &environment.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no environments for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apienvironment.RetrieveRequest{
					Where: &environment.Where{
						Key: &filter.Set[environment.Key]{Eq: &missing},
					},
				},
			))
			Expect(res.Environments).To(BeEmpty())
		})

		testutil.DescribeRetrieve(func() testutil.NameOrder[environment.Key] {
			return testutil.NameOrder[environment.Key]{
				Create: func(ctx SpecContext, name string) environment.Key {
					return createEnvironment(
						ctx,
						func(e *environment.Environment) { e.Name = name },
					).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[environment.Key],
				) ([]testutil.Named[environment.Key], error) {
					req := apienvironment.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &environment.Where{
							Name: &filter.String{In: q.Names},
						}
					}
					if q.Field != "" {
						req.Order = &apienvironment.Order{
							Field:      apienvironment.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apienvironment.Cursor{
							Key:  *q.After,
							Name: q.AfterName,
						}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make(
						[]testutil.Named[environment.Key],
						len(res.Environments),
					)
					for i, e := range res.Environments {
						named[i] = testutil.Named[environment.Key]{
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
				ctx, db, svc, u, environmentType, svc.Rack.EmbeddedKey.ResourceID(),
			)
			testutil.GrantRetrieve(ctx, db, svc, u, secretType)
			record := newEnvironment()
			record.Key, record.Name = uuid.Nil(), name
			res, err := create(testutil.AuthedCtx(ctx, u), apienvironment.CreateRequest{
				Environments:  []environment.Environment{record},
				RenameIfTaken: renameIfTaken,
			})
			if err != nil {
				return "", err
			}
			return res.Environments[0].Name, nil
		})

		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx, svc.Rack.EmbeddedKey)
				grantRetrieve(ctx)
				e := newEnvironment()
				e.Key = uuid.Nil()
				req := func() apienvironment.CreateRequest {
					return apienvironment.CreateRequest{
						Environments: []environment.Environment{e},
					}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Environments[0].Key).To(Equal(res.Environments[0].Key))
				key := res.Environments[0].Key
				Expect(key).ToNot(Equal(uuid.Nil()))
				Expect(
					MustSucceed(retrieveEnvironment(ctx, key)).Name,
				).To(Equal(e.Name))
				deleteEnvironment(ctx, key)
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			e := newEnvironment()
			e.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apienvironment.CreateRequest{
					Environments: []environment.Environment{e},
				},
			))
			key := res.Environments[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(MustSucceed(retrieveEnvironment(ctx, key)).Name).To(Equal(e.Name))
			deleteEnvironment(ctx, key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			e := newEnvironment()
			e.Status = &environment.Status{Message: "Environment connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apienvironment.CreateRequest{
					Environments: []environment.Environment{e},
				},
			))
			Expect(res.Environments[0].Status).To(BeNil())
			deleteEnvironment(ctx, e.Key)
		})

		It("Should reject the request without update access on the rack", func(
			ctx SpecContext,
		) {
			testutil.Grant(ctx, db, svc, u, allWrites, environmentType, statusType)
			testutil.GrantRetrieve(ctx, db, svc, u, secretType)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apienvironment.CreateRequest{
					Environments: []environment.Environment{newEnvironment()},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apienvironment.CreateRequest{
					Environments: []environment.Environment{newEnvironment()},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid environment", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apienvironment.CreateRequest{
					Environments: []environment.Environment{newEnvironment(
						func(e *environment.Environment) { e.Name = "" },
					)},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Dispatch", func() {
		rename := func(
			key environment.Key,
			name string,
		) apienvironment.DispatchRequest {
			return apienvironment.DispatchRequest{
				Key:         key,
				DispatchKey: "dk-1",
				Actions: []environment.Action{
					environment.NewSetAction(environment.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				},
			}
		}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			e := createEnvironment(ctx)
			grantWrites(ctx, e.Rack)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, "Renamed")))
			Expect(MustSucceed(retrieveEnvironment(ctx, e.Key)).Name).
				To(Equal("Renamed"))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			e := createEnvironment(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(MustSucceed(retrieveEnvironment(ctx, e.Key)).Name).
				To(Equal(e.Name))
		})

		It("Should reject an invalid result", func(ctx SpecContext) {
			e := createEnvironment(ctx)
			grantWrites(ctx, e.Rack)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, ""))).
				Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("Delete", func() {
		It("Should remove the environment when delete is granted", func(
			ctx SpecContext,
		) {
			e := createEnvironment(ctx)
			grantWrites(ctx, e.Rack)
			MustSucceed(del(
				testutil.AuthedCtx(ctx, u),
				apienvironment.DeleteRequest{Keys: []environment.Key{e.Key}},
			))
			Expect(retrieveEnvironment(ctx, e.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			e := createEnvironment(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apienvironment.DeleteRequest{Keys: []environment.Key{e.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(MustSucceed(retrieveEnvironment(ctx, e.Key)).Key).To(Equal(e.Key))
		})
	})
})
