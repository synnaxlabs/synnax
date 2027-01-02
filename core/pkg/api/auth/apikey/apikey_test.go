// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package apikey_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiapikey "github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

func setBuiltinRole(ctx context.Context, subject user.Key, name string) {
	GinkgoHelper()
	var r role.Role
	Expect(rbacSvc.Role.NewRetrieve().
		Where(role.Match(func(_ gorp.Context, _ role.Retrieve, r *role.Role) (bool, error) {
			return r.Name == name, nil
		})).
		Entry(&r).
		Exec(ctx, db)).To(Succeed())
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return userSvc.NewWriter(tx).SetRole(ctx, r.Key, subject)
	})).To(Succeed())
}

var _ = Describe("ServiceConfig", func() {
	full := func() apiapikey.ServiceConfig {
		return apiapikey.ServiceConfig{
			Auth:   &auth.Service{},
			APIKey: &apikey.Service{},
			Seal:   seal,
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiapikey.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"auth",
				func(c *apiapikey.ServiceConfig) { c.Auth = nil },
				"auth: must be non-nil",
			),
			Entry(
				"api key",
				func(c *apiapikey.ServiceConfig) { c.APIKey = nil },
				"api_key: must be non-nil",
			),
			Entry(
				"seal",
				func(c *apiapikey.ServiceConfig) { c.Seal = nil },
				"seal: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiapikey.ServiceConfig{}.Override(cfg)
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.APIKey).To(BeIdenticalTo(cfg.APIKey))
			Expect(merged.Seal).To(BeIdenticalTo(cfg.Seal))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiapikey.ServiceConfig{})
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.APIKey).To(BeIdenticalTo(cfg.APIKey))
			Expect(merged.Seal).To(BeIdenticalTo(cfg.Seal))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(apiapikey.NewService(apiapikey.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("auth: must be non-nil")))
	})
})

var _ = Describe("Disabled API key method", func() {
	It("Should refuse a new API key", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled := newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				Password: passwordSvc,
			},
		})))
		Expect(disabled.Create(
			requestCtx(ctx),
			nil,
			apiapikey.CreateRequest{Name: "ci"},
		)).Error().To(MatchError(validate.ErrValidation))
	})
	It("Should refuse to rotate a key", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled := newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				Password: passwordSvc,
			},
		})))
		Expect(
			disabled.Rotate(requestCtx(ctx), nil, apiapikey.RotateRequest{}),
		).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should refuse to replay an API key create", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled := newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB:             other,
			Authenticators: auth.Authenticators{Password: passwordSvc},
		})))
		Expect(disabled.Replay().Retrieve(
			ctx,
			nil,
			gorp.IdempotencyRecord[apikey.Key]{Keys: []apikey.Key{uuid.New()}},
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("API key replay", func() {
	var (
		clock *timetestutil.Clock
		other *gorp.DB
		svc   *apiapikey.Service
		k     apikey.APIKey
	)
	BeforeEach(func(ctx SpecContext) {
		other = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		clock = timetestutil.NewClock(time.Now())
		keys := MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
			DB:    other,
			Clock: clock,
		}))
		svc = MustSucceed(apiapikey.NewService(apiapikey.ServiceConfig{
			Auth:   authSvc,
			APIKey: keys,
			Seal:   seal,
		}))
		users := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[user.Key, *user.User]{
			DB:   other,
			Name: string(resource.TypeUser),
		}))
		dave := user.User{Key: uuid.New(), Name: "dave"}
		Expect(users.NewCreate().Entry(&dave).Exec(ctx, other)).To(Succeed())
		Expect(other.WithTx(ctx, func(tx gorp.Tx) (err error) {
			k, _, err = keys.NewWriter(tx).Create(
				ctx,
				dave.ResourceID(),
				"driver",
				apikey.Expiry{Variant: apikey.LifetimeExpiry{Value: telem.Hour}},
			)
			return err
		})).To(Succeed())
	})

	replay := func(ctx context.Context, data []byte) error {
		return other.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Replay().Retrieve(ctx, tx, gorp.IdempotencyRecord[apikey.Key]{
				Keys: []apikey.Key{k.Key},
				Data: data,
			})
			return err
		})
	}

	It("Should refuse to replay the create of an expired key", func(ctx SpecContext) {
		clock.Advance(time.Hour)
		Expect(replay(ctx, []byte("sealed"))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("expired")),
		))
	})

	It("Should return not found when the record holds no token", func(
		ctx SpecContext,
	) {
		Expect(replay(ctx, nil)).To(MatchError(query.ErrNotFound))
	})

	It("Should refuse a token that was not sealed for the key", func(
		ctx SpecContext,
	) {
		wrong := uuid.New()
		sealed := seal.Seal(nil, nil, []byte("token"), wrong[:])
		Expect(replay(ctx, sealed)).
			To(MatchError(ContainSubstring("message authentication failed")))
	})
})

var _ = Describe("Maximum lifetime", func() {
	const maxLifetime = 30 * telem.Day
	var capped *apiapikey.Service
	BeforeEach(func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		capped = MustSucceed(apiapikey.NewService(apiapikey.ServiceConfig{
			Auth: authSvc,
			APIKey: MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
				DB:          other,
				MaxLifetime: maxLifetime,
			})),
			Seal: seal,
		}))
	})
	DescribeTable(
		"Should refuse a key that outlives the maximum lifetime before it writes",
		func(ctx SpecContext, expiry func() apikey.Expiry) {
			Expect(capped.Create(
				requestCtx(ctx),
				nil,
				apiapikey.CreateRequest{Name: "capped", Expiry: expiry()},
			)).Error().To(MatchError(ContainSubstring("expiry.value: must be at most")))
		},
		Entry("a lifetime past the maximum", func() apikey.Expiry {
			return apikey.Expiry{
				Variant: apikey.LifetimeExpiry{Value: maxLifetime + telem.Hour},
			}
		}),
		Entry("a time past the maximum", func() apikey.Expiry {
			return apikey.Expiry{Variant: apikey.AtExpiry{
				Value: telem.Now().Add(maxLifetime + telem.Hour),
			}}
		}),
	)
})

var _ = Describe("API keys", func() {
	var (
		bob, eng           user.User
		bobToken, engToken string
		rootToken          string
		rackID             resource.ID
	)
	create := func(
		ctx context.Context,
		token string,
		subject resource.ID,
	) (apiapikey.CreateResponse, error) {
		return createKey(
			authed(ctx, token),
			apiapikey.CreateRequest{Subject: subject, Name: "ci"},
		)
	}
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "synnax-password")
		eng = createUser(ctx, "eng-"+uuid.New().String(), "synnax-password")
		setBuiltinRole(ctx, eng.Key, "Engineer")
		bobToken = logIn(ctx, passwordProof(bob.Name, "synnax-password"))
		engToken = logIn(ctx, passwordProof(eng.Name, "synnax-password"))
		rootToken = logIn(ctx, passwordProof(creds.Username, creds.Password))
		r := rack.Rack{Name: "rack-" + uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		rackID = r.ResourceID()
	})
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var key string
			BeforeEach(func() { key = uuid.New().String() })
			send := func(
				ctx context.Context,
				token string,
				req apiapikey.CreateRequest,
			) (apiapikey.CreateResponse, error) {
				return createKey(apitestutil.KeyedCtx(authed(ctx, token), key), req)
			}

			It("Should give a retry the same response, token included", func(
				ctx SpecContext,
			) {
				req := apiapikey.CreateRequest{Subject: rackID, Name: "driver"}
				first := MustSucceed(send(ctx, rootToken, req))
				session := logIn(ctx, keyProof(first.Token))
				again := MustSucceed(send(ctx, rootToken, req))
				Expect(again.Token).To(Equal(first.Token))
				Expect(again.Key.Key).To(Equal(first.Key.Key))
				Expect(authSvc.Authenticate(ctx, session)).
					To(HaveField("Subject", rackID))
				keys := MustSucceed(retrieveKeys(
					authed(ctx, rootToken),
					apiapikey.RetrieveRequest{Subjects: []resource.ID{rackID}},
				))
				Expect(keys.Keys).To(HaveLen(1))
			})

			It("Should give concurrent retries the same token", func(ctx SpecContext) {
				req := apiapikey.CreateRequest{Name: "ci"}
				first := MustSucceed(send(ctx, bobToken, req))
				results := make(chan error, 2)
				for range 2 {
					go func() {
						defer GinkgoRecover()
						res, err := send(ctx, bobToken, req)
						if err == nil && (res.Token != first.Token ||
							res.Key.Key != first.Key.Key) {
							err = errors.New("a retry got another API key or token")
						}
						results <- err
					}()
				}
				for range 2 {
					Eventually(results).Should(Receive(Or(
						BeNil(),
						MatchError(idempotency.ErrInProgress),
					)))
				}
				MustSucceed2(authSvc.LogIn(ctx, keyProof(first.Token), auth.Origin{}))
			})

			It("Should not store the token as plain text", func(ctx SpecContext) {
				first := MustSucceed(
					send(ctx, bobToken, apiapikey.CreateRequest{Name: "ci"}),
				)
				rec := MustSucceed(
					apiKeySvc.Idempotency().Get(db, bob.ResourceID().String(), key),
				)
				Expect(rec.Data).ToNot(BeEmpty())
				Expect(string(rec.Data)).ToNot(ContainSubstring(first.Token))
				body := first.Token[strings.Index(first.Token, "_")+1:]
				raw := MustSucceed(base64.RawURLEncoding.DecodeString(body))
				Expect(bytes.Contains(rec.Data, raw[len(raw)-32:])).To(BeFalse())
			})

			It("Should create a new key for a retry after the record expires", func(
				ctx SpecContext,
			) {
				req := apiapikey.CreateRequest{Name: "ci"}
				first := MustSucceed(send(ctx, bobToken, req))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := gorp.SweepIdempotency(ctx, tx, telem.TimeStampMax)
					return err
				})).To(Succeed())
				second := MustSucceed(send(ctx, bobToken, req))
				Expect(second.Key.Key).ToNot(Equal(first.Key.Key))
			})

			DescribeTable(
				"Should refuse a retry from a caller that lost a grant on the owner",
				func(ctx SpecContext, lost, kept access.Action) {
					carol := createUser(
						ctx,
						"carol-"+uuid.New().String(),
						"synnax-password",
					)
					p := MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						carol.Key,
						[]access.Action{lost},
						rackID,
					))
					grant(ctx, carol.Key, kept, rackID)
					carolToken := logIn(
						ctx,
						passwordProof(carol.Name, "synnax-password"),
					)
					req := apiapikey.CreateRequest{Subject: rackID, Name: "driver"}
					MustSucceed(send(ctx, carolToken, req))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
					})).To(Succeed())
					Expect(send(ctx, carolToken, req)).
						Error().To(MatchError(access.ErrDenied))
				},
				Entry("create", access.ActionCreate, access.ActionUpdate),
				Entry("update", access.ActionUpdate, access.ActionCreate),
			)

			It("Should return a not found error for a deleted key", func(
				ctx SpecContext,
			) {
				req := apiapikey.CreateRequest{Name: "ci"}
				first := MustSucceed(send(ctx, bobToken, req))
				MustSucceed(deleteKeys(
					authed(ctx, bobToken),
					apiapikey.DeleteRequest{Keys: []apikey.Key{first.Key.Key}},
				))
				Expect(send(ctx, bobToken, req)).
					Error().To(MatchError(query.ErrNotFound))
			})

			It("Should not return the old token for a retry after a rotation", func(
				ctx SpecContext,
			) {
				req := apiapikey.CreateRequest{Name: "ci"}
				first := MustSucceed(send(ctx, bobToken, req))
				MustSucceed(rotateKey(
					authed(ctx, logIn(ctx, keyProof(first.Token))),
					apiapikey.RotateRequest{Token: first.Token},
				))
				res, err := send(ctx, bobToken, req)
				Expect(err).To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("is gone")),
				))
				Expect(res.Token).ToNot(Equal(first.Token))
			})
		})

		It("Should create a key for the caller that logs in as the caller", func(
			ctx SpecContext,
		) {
			res := MustSucceed(create(ctx, bobToken, resource.ID{}))
			Expect(res.Token).To(HavePrefix("syk_"))
			Expect(res.Key.Subject).To(Equal(bob.ResourceID()))
			Expect(res.Key.Name).To(Equal("ci"))
			session := MustSucceed(authSvc.Authenticate(
				ctx,
				logIn(ctx, keyProof(res.Token)),
			))
			Expect(session.Subject).To(Equal(bob.ResourceID()))
			Expect(session.Credential).To(Equal(res.Key.Key))
		})
		It("Should record the caller as the creator of another subject's key", func(
			ctx SpecContext,
		) {
			res := MustSucceed(create(ctx, bobToken, resource.ID{}))
			Expect(res.Key.CreatedBy).To(HaveValue(Equal(bob.ResourceID())))
			res = MustSucceed(create(ctx, rootToken, rackID))
			Expect(
				res.Key.CreatedBy,
			).To(HaveValue(HaveField("Type", resource.TypeUser)))
		})
		It("Should return the last use of a key that logged in", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, bobToken, resource.ID{}))
			Expect(res.Key.LastUsed).To(BeNil())
			logIn(ctx, keyProof(res.Token))
			retrieved := MustSucceed(retrieveKeys(
				authed(ctx, bobToken),
				apiapikey.RetrieveRequest{},
			))
			Expect(retrieved.Keys).To(HaveExactElements(SatisfyAll(
				HaveField("Key", res.Key.Key),
				HaveField("LastUsed", Not(BeNil())),
			)))
		})
		It("Should return the key's expiry", func(ctx SpecContext) {
			expires := telem.Now().Add(telem.TimeSpan(time.Hour))
			res := MustSucceed(createKey(
				authed(ctx, bobToken),
				apiapikey.CreateRequest{
					Name:   "ci",
					Expiry: apikey.Expiry{Variant: apikey.AtExpiry{Value: expires}},
				},
			))
			Expect(res.Key.Expires).To(Equal(expires))
			retrieved := MustSucceed(retrieveKeys(
				authed(ctx, bobToken),
				apiapikey.RetrieveRequest{},
			))
			Expect(retrieved.Keys).To(ContainElement(res.Key))
		})
		It("Should give a key with no expiry the maximum expiry", func(
			ctx SpecContext,
		) {
			res := MustSucceed(createKey(
				authed(ctx, bobToken),
				apiapikey.CreateRequest{Name: "ci"},
			))
			Expect(res.Key.Expires).To(Equal(telem.TimeStampMax))
		})
		It("Should reject an expiry in the past", func(ctx SpecContext) {
			Expect(createKey(
				authed(ctx, bobToken),
				apiapikey.CreateRequest{
					Name:   "ci",
					Expiry: apikey.Expiry{Variant: apikey.AtExpiry{Value: 1}},
				},
			)).Error().
				To(MatchError(ContainSubstring("expiry.value: must be in the future")))
		})
		It("Should let an Engineer create a key for a rack", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, engToken, rackID))
			session := MustSucceed(authSvc.Authenticate(
				ctx,
				logIn(ctx, keyProof(res.Token)),
			))
			Expect(session.Subject).To(Equal(rackID))
		})
		// A create and a rack delete each run in one write transaction, and Gorp runs
		// one at a time, so these are the only two orders they can take.
		Describe("With a rack delete", func() {
			var r rack.Rack
			BeforeEach(func(ctx SpecContext) {
				r = rack.Rack{Name: "rack-" + uuid.New().String()}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackSvc.NewWriter(tx).Create(ctx, &r)
				})).To(Succeed())
			})
			deleteRack := func(ctx SpecContext) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)
				})).To(Succeed())
			}
			keyExists := func(ctx SpecContext) bool {
				GinkgoHelper()
				return MustSucceed(apiKeySvc.NewRetrieve().
					Where(apikey.MatchSubjects(r.ResourceID())).
					Exists(ctx, db))
			}
			It("Should refuse a key for a rack deleted first", func(ctx SpecContext) {
				deleteRack(ctx)
				Expect(create(ctx, rootToken, r.ResourceID())).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("does not exist")),
					))
				Expect(keyExists(ctx)).To(BeFalse())
			})
			It("Should delete a key created first", func(ctx SpecContext) {
				res := MustSucceed(create(ctx, rootToken, r.ResourceID()))
				deleteRack(ctx)
				Expect(keyExists(ctx)).To(BeFalse())
				Expect(authSvc.LogIn(ctx, keyProof(res.Token), auth.Origin{})).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			})
		})
		It("Should deny an Engineer a key for another user", func(ctx SpecContext) {
			Expect(create(ctx, engToken, bob.ResourceID())).Error().
				To(MatchError(access.ErrDenied))
		})
		It(
			"Should let a caller that may create and update a user create a key for it",
			func(
				ctx SpecContext,
			) {
				grant(ctx, bob.Key, access.ActionCreate, eng.ResourceID())
				grant(ctx, bob.Key, access.ActionUpdate, eng.ResourceID())
				res := MustSucceed(create(ctx, bobToken, eng.ResourceID()))
				Expect(res.Key.Subject).To(Equal(eng.ResourceID()))
			},
		)
		DescribeTable(
			"Should deny a key for another subject to a caller with one grant",
			func(ctx SpecContext, action access.Action, subject func() resource.ID) {
				grant(ctx, bob.Key, action, subject())
				Expect(create(ctx, bobToken, subject())).Error().
					To(MatchError(access.ErrDenied))
			},
			Entry("create on a user", access.ActionCreate, func() resource.ID {
				return eng.ResourceID()
			}),
			Entry("update on a user", access.ActionUpdate, func() resource.ID {
				return eng.ResourceID()
			}),
			Entry("create on a rack", access.ActionCreate, func() resource.ID {
				return rackID
			}),
			Entry("update on a rack", access.ActionUpdate, func() resource.ID {
				return rackID
			}),
		)
		It("Should deny a user without a role a key for a rack", func(ctx SpecContext) {
			Expect(create(ctx, bobToken, rackID)).Error().
				To(MatchError(access.ErrDenied))
		})
		It("Should deny a rack a key for another rack", func(ctx SpecContext) {
			own := MustSucceed(create(ctx, rootToken, rackID))
			rackToken := logIn(ctx, keyProof(own.Token))
			other := rack.Rack{Name: "rack-" + uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackSvc.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			Expect(create(ctx, rackToken, other.ResourceID())).Error().
				To(MatchError(access.ErrDenied))
		})
		It("Should let the Owner create a key for another user", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, rootToken, bob.ResourceID()))
			Expect(res.Key.Subject).To(Equal(bob.ResourceID()))
		})
		DescribeTable("Should reject a subject that is malformed or missing",
			func(ctx SpecContext, subject resource.ID, message string) {
				Expect(create(ctx, rootToken, subject)).Error().
					To(MatchError(ContainSubstring(message)))
			},
			Entry(
				"malformed user",
				resource.ID{Type: resource.TypeUser, Key: "missing"},
				`subject: "missing" is not a key of user`,
			),
			Entry(
				"malformed rack",
				resource.ID{Type: resource.TypeRack, Key: "missing"},
				`subject: "missing" is not a key of rack`,
			),
			Entry(
				"missing user",
				resource.ID{
					Type: resource.TypeUser,
					Key:  "00000000-0000-0000-0000-000000000001",
				},
				"subject: user 00000000-0000-0000-0000-000000000001 does not exist",
			),
			Entry(
				"missing rack",
				resource.ID{Type: resource.TypeRack, Key: "4000000000"},
				"subject: rack 4000000000 does not exist",
			),
		)
		It("Should reject a channel subject before it checks access", func(
			ctx SpecContext,
		) {
			channel := resource.ID{Type: resource.TypeChannel, Key: "1"}
			Expect(create(ctx, bobToken, channel)).Error().To(MatchError(
				ContainSubstring("subject: APIKey cannot reference channel 1"),
			))
		})
	})
	Describe("Retrieve", func() {
		It("Should list the caller's own keys by default", func(ctx SpecContext) {
			own := MustSucceed(create(ctx, bobToken, resource.ID{})).Key
			MustSucceed(create(ctx, rootToken, resource.ID{}))
			res := MustSucceed(retrieveKeys(
				authed(ctx, bobToken),
				apiapikey.RetrieveRequest{},
			))
			Expect(res.Keys).To(ConsistOf(own))
		})
		It("Should deny a user listing another subject's keys", func(ctx SpecContext) {
			Expect(retrieveKeys(
				authed(ctx, bobToken),
				apiapikey.RetrieveRequest{
					Subjects: []resource.ID{root.ResourceID()},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})
	Describe("Delete", func() {
		del := func(ctx context.Context, token string, keys ...apikey.Key) error {
			_, err := deleteKeys(
				authed(ctx, token),
				apiapikey.DeleteRequest{Keys: keys},
			)
			return err
		}
		It("Should delete the key and end the sessions it opened", func(
			ctx SpecContext,
		) {
			res := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(res.Token))
			Expect(del(ctx, bobToken, res.Key.Key)).To(Succeed())
			Expect(authSvc.Authenticate(ctx, keyToken)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			MustSucceed(authSvc.Authenticate(ctx, bobToken))
			Expect(authSvc.LogIn(ctx, keyProof(res.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should deny a user deleting another subject's key", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, rootToken, resource.ID{}))
			Expect(del(ctx, bobToken, res.Key.Key)).To(MatchError(access.ErrDenied))
			logIn(ctx, keyProof(res.Token))
		})
		It("Should deny a rack deleting another rack's key", func(ctx SpecContext) {
			own := MustSucceed(create(ctx, rootToken, rackID))
			rackToken := logIn(ctx, keyProof(own.Token))
			other := rack.Rack{Name: "rack-" + uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackSvc.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			res := MustSucceed(create(ctx, rootToken, other.ResourceID()))
			Expect(del(ctx, rackToken, res.Key.Key)).To(MatchError(access.ErrDenied))
		})
		It("Should let a caller that may delete on a subject delete its key", func(
			ctx SpecContext,
		) {
			res := MustSucceed(create(ctx, rootToken, eng.ResourceID()))
			grant(ctx, bob.Key, access.ActionDelete, eng.ResourceID())
			Expect(del(ctx, bobToken, res.Key.Key)).To(Succeed())
			Expect(authSvc.LogIn(ctx, keyProof(res.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should ignore unknown keys", func(ctx SpecContext) {
			res := MustSucceed(create(ctx, bobToken, resource.ID{}))
			Expect(del(ctx, bobToken, uuid.New(), res.Key.Key)).To(Succeed())
			Expect(authSvc.LogIn(ctx, keyProof(res.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should not end the sessions of a password whose key is sent", func(
			ctx SpecContext,
		) {
			var p password.Password
			Expect(passwordSvc.NewRetrieve().
				Where(password.MatchSubjects(bob.ResourceID())).
				Entry(&p).
				Exec(ctx, db)).To(Succeed())
			Expect(del(ctx, bobToken, p.Key)).To(Succeed())
			MustSucceed(authSvc.Authenticate(ctx, bobToken))
		})
	})
	Describe("Rotate", func() {
		rotate := func(
			ctx context.Context,
			sessionToken string,
			keyToken string,
		) (apiapikey.CreateResponse, error) {
			return rotateKey(
				authed(ctx, sessionToken),
				apiapikey.RotateRequest{Token: keyToken},
			)
		}
		It("Should replace the secret and keep the sessions of the key", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, rootToken, rackID))
			rackToken := logIn(ctx, keyProof(old.Token))
			other := logIn(ctx, keyProof(old.Token))
			caller := MustSucceed(authSvc.Authenticate(ctx, rackToken))
			ended, release := MustSucceed2(authSvc.Hold(ctx, caller.Key))
			defer release()
			res := MustSucceed(rotate(ctx, rackToken, old.Token))
			Expect(authSvc.CheckHolds(ctx)).To(Succeed())
			Consistently(ended).ShouldNot(BeClosed())
			Expect(res.Key.Key).To(Equal(old.Key.Key))
			Expect(res.Key.Subject).To(Equal(rackID))
			Expect(res.Key.Name).To(Equal(old.Key.Name))
			for _, token := range []string{rackToken, other} {
				session := MustSucceed(authSvc.Authenticate(ctx, token))
				Expect(session.Credential).To(Equal(res.Key.Key))
			}
			session := MustSucceed(authSvc.Authenticate(
				ctx,
				logIn(ctx, keyProof(res.Token)),
			))
			Expect(session.Subject).To(Equal(rackID))
			Expect(authSvc.LogIn(ctx, keyProof(old.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should rotate again with the old token when a response is lost", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(old.Token))
			MustSucceed(rotate(ctx, keyToken, old.Token))
			res := MustSucceed(rotate(ctx, logIn(ctx, keyProof(old.Token)), old.Token))
			logIn(ctx, keyProof(res.Token))
			Expect(authSvc.LogIn(ctx, keyProof(old.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should keep the lifetime of the old key", func(ctx SpecContext) {
			lifetime := telem.TimeSpan(30 * 24 * time.Hour)
			old := MustSucceed(createKey(
				authed(ctx, bobToken),
				apiapikey.CreateRequest{
					Name: "ci",
					Expiry: apikey.Expiry{
						Variant: apikey.LifetimeExpiry{Value: lifetime},
					},
				},
			))
			res := MustSucceed(rotate(ctx, logIn(ctx, keyProof(old.Token)), old.Token))
			Expect(res.Key.Rotated.Span(res.Key.Expires)).
				To(BeNumerically("~", lifetime, telem.Second))
		})
		It("Should replace a key that never expires with one that never expires", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			res := MustSucceed(rotate(ctx, logIn(ctx, keyProof(old.Token)), old.Token))
			Expect(res.Key.Expires).To(Equal(telem.TimeStampMax))
		})
		It("Should refuse a session that logged in with a password", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			Expect(rotate(ctx, bobToken, old.Token)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should refuse a session token without the key's token", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(old.Token))
			Expect(rotate(ctx, keyToken, "")).Error().
				To(MatchError(validate.ErrValidation))
		})
		It("Should refuse the token of another key", func(ctx SpecContext) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			other := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(old.Token))
			Expect(rotate(ctx, keyToken, other.Token)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should keep the sent token and refuse the first after two rotations", func(
			ctx SpecContext,
		) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(old.Token))
			second := MustSucceed(rotate(ctx, keyToken, old.Token))
			third := MustSucceed(rotate(ctx, keyToken, second.Token))
			Expect(rotate(ctx, keyToken, old.Token)).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			Expect(authSvc.LogIn(ctx, keyProof(old.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
			logIn(ctx, keyProof(second.Token))
			logIn(ctx, keyProof(third.Token))
		})
		It("Should end a rotated key when the key is deleted", func(ctx SpecContext) {
			old := MustSucceed(create(ctx, bobToken, resource.ID{}))
			keyToken := logIn(ctx, keyProof(old.Token))
			res := MustSucceed(rotate(ctx, keyToken, old.Token))
			MustSucceed(deleteKeys(
				authed(ctx, bobToken),
				apiapikey.DeleteRequest{Keys: []apikey.Key{old.Key.Key}},
			))
			Expect(authSvc.Authenticate(ctx, keyToken)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			Expect(authSvc.LogIn(ctx, keyProof(res.Token), auth.Origin{})).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
	})
})
