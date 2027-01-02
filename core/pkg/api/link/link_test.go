// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apilink "github.com/synnaxlabs/synnax/pkg/api/link"
	apisecret "github.com/synnaxlabs/synnax/pkg/api/secret"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	linkType   = resource.ID{Type: resource.TypeCoreLink}
	secretType = resource.ID{Type: resource.TypeSecret}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = testutil.CreateUser(ctx, db, svc) })

	newLink := func(
		overrides ...func(*link.Link),
	) link.Link {
		s := link.Link{
			Key:  uuid.New(),
			Name: "API-" + uuid.New().String(),
			Route: link.Route{Variant: link.DialRoute{
				Address:   net.Address{Host: "core-a.example.com"},
				Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			}},
			Secret: apiKey,
		}
		for _, override := range overrides {
			override(&s)
		}
		return s
	}
	// grantWrites lets u write any link and its status, and use any secret.
	grantWrites := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantWrites(ctx, db, svc, u, linkType)
		testutil.GrantRetrieve(ctx, db, svc, u, secretType)
	}
	retrieveLink := func(
		ctx SpecContext,
		key link.Key,
	) (link.Link, error) {
		var e link.Link
		err := svc.Link.NewRetrieve().
			Where(link.MatchKeys(key)).
			Entry(&e).
			Exec(ctx, db)
		return e, err
	}
	deleteLink := func(ctx SpecContext, key link.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Link.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		testutil.GrantRetrieve(ctx, db, svc, u, linkType)
	}
	createLink := func(
		ctx SpecContext,
		overrides ...func(*link.Link),
	) link.Link {
		GinkgoHelper()
		s := newLink(overrides...)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Link.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		DeferCleanup(deleteLink, s.Key)
		return s
	}

	Describe("NewService", func() {
		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*apilink.ServiceConfig)) {
				cfg := apilink.ServiceConfig{
					Link:   svc.Link,
					DB:     db,
					Access: svc.RBAC,
					Status: svc.Status,
				}
				unset(&cfg)
				Expect(apilink.NewService(cfg)).Error().
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("link", "link", func(c *apilink.ServiceConfig) {
				c.Link = nil
			}),
			Entry("db", "db", func(c *apilink.ServiceConfig) { c.DB = nil }),
			Entry("access", "access", func(c *apilink.ServiceConfig) {
				c.Access = nil
			}),
			Entry("status", "status", func(c *apilink.ServiceConfig) {
				c.Status = nil
			}),
		)

		It("Should let a later config override an earlier one", func() {
			base := apilink.ServiceConfig{Link: svc.Link, DB: db, Access: svc.RBAC}
			Expect(apilink.NewService(base, apilink.ServiceConfig{
				Status: svc.Status,
			})).ToNot(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should reject a named link when retrieve is not granted", func(
			ctx SpecContext,
		) {
			key := createLink(ctx).Key
			Expect(retrieve(
				testutil.AuthedCtx(ctx, u),
				apilink.RetrieveRequest{
					Where: &link.Where{
						Key: &filter.Set[link.Key]{Eq: &key},
					},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should filter by name and attach the status", func(ctx SpecContext) {
			s := createLink(ctx)
			createLink(ctx)
			st := link.Status{
				Owner:   new(s.ResourceID()),
				Name:    s.Name,
				Time:    telem.Now(),
				Variant: status.VariantSuccess,
				Message: "Connected",
				Details: link.StatusDetails{Link: s.Key, State: link.StateConnected},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apilink.RetrieveRequest{
					Where: &link.Where{
						Name: &filter.String{Eq: &s.Name},
					},
					IncludeStatus: true,
				},
			))
			Expect(res.Links).To(HaveLen(1))
			Expect(res.Links[0].Key).To(Equal(s.Key))
			Expect(
				res.Links[0].Status.Message,
			).To(Equal("Connected"))
			Expect(res.Links[0].Status.Details.State).To(Equal(link.StateConnected))
		})

		It("Should find a link by its name", func(ctx SpecContext) {
			d := createLink(
				ctx,
				func(s *link.Link) { s.Name = "Core A Boiler" },
			)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apilink.RetrieveRequest{SearchTerm: "boiler core"},
			))
			Expect(
				lo.Map(
					res.Links,
					func(s link.Link, _ int) link.Key {
						return s.Key
					},
				),
			).To(ContainElement(d.Key))
		})

		It("Should return a path error for a malformed where", func(ctx SpecContext) {
			grantRetrieve(ctx)
			Expect(retrieve(testutil.AuthedCtx(ctx, u), apilink.RetrieveRequest{
				Where: &link.Where{Name: &filter.String{Regex: new("(a")}},
			})).Error().To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError(ContainSubstring("where.name.regex: error parsing regexp")),
				MatchError(validate.ErrValidation),
			))
		})

		It("Should return no links for a missing key", func(ctx SpecContext) {
			grantRetrieve(ctx)
			missing := uuid.New()
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apilink.RetrieveRequest{
					Where: &link.Where{
						Key: &filter.Set[link.Key]{Eq: &missing},
					},
				},
			))
			Expect(res.Links).To(BeEmpty())
		})

		testutil.DescribeRetrieve(func() testutil.NameOrder[link.Key] {
			return testutil.NameOrder[link.Key]{
				Create: func(ctx SpecContext, name string) link.Key {
					return createLink(
						ctx,
						func(e *link.Link) { e.Name = name },
					).Key
				},
				Grant: grantRetrieve,
				Retrieve: func(
					ctx SpecContext,
					q testutil.OrderQuery[link.Key],
				) ([]testutil.Named[link.Key], error) {
					req := apilink.RetrieveRequest{
						SearchTerm: q.SearchTerm,
						Limit:      q.Limit,
					}
					if q.Names != nil {
						req.Where = &link.Where{
							Name: &filter.String{In: q.Names},
						}
					}
					if q.Field != "" {
						req.Order = &apilink.Order{
							Field:      apilink.OrderField(q.Field),
							Descending: q.Descending,
						}
					}
					if q.After != nil {
						req.After = &apilink.Cursor{
							Key:  *q.After,
							Name: q.AfterName,
						}
					}
					res, err := retrieve(testutil.AuthedCtx(ctx, u), req)
					if err != nil {
						return nil, err
					}
					named := make(
						[]testutil.Named[link.Key],
						len(res.Links),
					)
					for i, e := range res.Links {
						named[i] = testutil.Named[link.Key]{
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
		testutil.ItFailsMissingReplay(&db, &apiSvc)

		It(
			"Should replay a create that carries an idempotency key",
			func(ctx SpecContext) {
				grantWrites(ctx)
				grantRetrieve(ctx)
				e := newLink()
				e.Key = uuid.Nil()
				req := func() apilink.CreateRequest {
					return apilink.CreateRequest{
						Links: []link.Link{e},
					}
				}
				res, again := testutil.ReplayCreate(ctx, u, create, req)
				Expect(again.Links[0].Key).To(Equal(res.Links[0].Key))
				key := res.Links[0].Key
				Expect(key).ToNot(Equal(uuid.Nil()))
				Expect(
					MustSucceed(retrieveLink(ctx, key)).Name,
				).To(Equal(e.Name))
				deleteLink(ctx, key)
			},
		)

		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx)
			e := newLink()
			e.Key = uuid.Nil()
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apilink.CreateRequest{
					Links: []link.Link{e},
				},
			))
			key := res.Links[0].Key
			Expect(key).ToNot(Equal(uuid.Nil()))
			Expect(MustSucceed(retrieveLink(ctx, key)).Name).To(Equal(e.Name))
			deleteLink(ctx, key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx)
			e := newLink()
			e.Status = &link.Status{Message: "Connected"}
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apilink.CreateRequest{
					Links: []link.Link{e},
				},
			))
			Expect(res.Links[0].Status).To(BeNil())
			deleteLink(ctx, e.Key)
		})

		It("Should reject the request when the secret is not granted", func(
			ctx SpecContext,
		) {
			testutil.GrantWrites(ctx, db, svc, u, linkType)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apilink.CreateRequest{Links: []link.Link{newLink()}},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apilink.CreateRequest{
					Links: []link.Link{newLink()},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject an invalid link", func(ctx SpecContext) {
			grantWrites(ctx)
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apilink.CreateRequest{
					Links: []link.Link{newLink(
						func(e *link.Link) { e.Name = "" },
					)},
				},
			)).Error().To(MatchError(validate.ErrValidation))
		})
	})

	Describe("RetrieveTraffic", func() {
		It("Should leave out a link that is not connected", func(ctx SpecContext) {
			grantRetrieve(ctx)
			createLink(ctx)
			res := MustSucceed(retrieveTraffic(
				testutil.AuthedCtx(ctx, u), apilink.RetrieveTrafficRequest{},
			))
			Expect(res.Traffic).To(BeEmpty())
		})
	})

	Describe("Dispatch", func() {
		rename := func(
			key link.Key,
			name string,
		) apilink.DispatchRequest {
			return apilink.DispatchRequest{
				Key:         key,
				DispatchKey: "dk-1",
				Actions: []link.Action{
					link.NewSetAction(link.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				},
			}
		}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			e := createLink(ctx)
			grantWrites(ctx)
			MustSucceed(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, "Renamed")))
			Expect(MustSucceed(retrieveLink(ctx, e.Key)).Name).
				To(Equal("Renamed"))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			e := createLink(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, "Renamed"))).
				Error().To(MatchError(access.ErrDenied))
			Expect(MustSucceed(retrieveLink(ctx, e.Key)).Name).
				To(Equal(e.Name))
		})

		It("Should reject an invalid result", func(ctx SpecContext) {
			e := createLink(ctx)
			grantWrites(ctx)
			Expect(dispatch(testutil.AuthedCtx(ctx, u), rename(e.Key, ""))).
				Error().To(MatchError(validate.ErrValidation))
		})

		Describe("The secret", func() {
			var (
				key link.Key
				// checked dispatches through a binder that knows where a change sends
				// a secret, as the one of the Core does.
				checked freighter.UnaryHandler[apilink.DispatchRequest, struct{}]
			)
			BeforeEach(func(ctx SpecContext) {
				checked = bind.Write(MustSucceed(bind.NewService(bind.ServiceConfig{
					IdempotencySecret: svc.IdempotencySecret,
					Holders:           svc.TaskHolders,
					DB:                db,
					RBAC:              svc.RBAC,
					Held:              apiauth.HeldTables(),
					Vouched:           apisecret.Vouched(svc.Certificate),
					Redirects:         MustSucceed(svc.SecretRedirects(db)),
				})), apiSvc.Dispatch)
				key = createLink(ctx, func(l *link.Link) {
					l.Route.Variant = link.DialRoute{
						Address: net.Address{Host: "core-a.example.com"},
						Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
							ServerTrust: tls.ServerTrust{
								Variant: tls.SystemRootsServerTrust{},
							},
						}}},
					}
				}).Key
				testutil.GrantWrites(ctx, db, svc, u, linkType)
			})
			set := func(ctx context.Context, path []string, value any) error {
				_, err := checked(testutil.AuthedCtx(ctx, u), apilink.DispatchRequest{
					Key:         key,
					DispatchKey: "dk-1",
					Actions: []link.Action{
						link.NewSetAction(link.SetPayload{Path: path, Value: value}),
					},
				})
				return err
			}

			DescribeTable("Should need retrieve to change where or how it goes",
				func(ctx SpecContext, path []string, value any) {
					Expect(set(ctx, path, value)).To(testutil.Denied(
						u, access.ActionRetrieve, secret.ResourceID(apiKey),
					))
					testutil.GrantRetrieve(ctx, db, svc, u, secret.ResourceID(apiKey))
					Expect(set(ctx, path, value)).To(Succeed())
				},
				Entry("for the address", []string{"route", "address"},
					map[string]any{"host": "other.example.com"}),
				Entry("for the certificate checks", []string{"route", "transport"},
					map[string]any{
						"type":         "tls",
						"server_trust": map[string]any{"type": "validation_disabled"},
					}),
			)

			It("Should need no access for a new name", func(ctx SpecContext) {
				Expect(set(ctx, []string{"name"}, "Core C")).To(Succeed())
			})
		})
	})

	Describe("Delete", func() {
		It("Should remove the link when delete is granted", func(
			ctx SpecContext,
		) {
			e := createLink(ctx)
			grantWrites(ctx)
			MustSucceed(del(
				testutil.AuthedCtx(ctx, u),
				apilink.DeleteRequest{Keys: []link.Key{e.Key}},
			))
			Expect(retrieveLink(ctx, e.Key)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			e := createLink(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apilink.DeleteRequest{Keys: []link.Key{e.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(MustSucceed(retrieveLink(ctx, e.Key)).Key).To(Equal(e.Key))
		})
	})
})
