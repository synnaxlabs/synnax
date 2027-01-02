// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	"context"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

func requestCtx(ctx context.Context) freighter.Context {
	return freighter.Context{Context: ctx, Params: freighter.Params{}}
}

func passwordProof(username, pwd string) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Username: username, Password: pwd,
	}}
}

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(apiauth.NewService(apiauth.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("auth: must be non-nil")))
	})
})

// createCredentials writes one of each record that lets a caller log in as the root
// user, and returns its API key.
func createCredentials(ctx context.Context, tx gorp.Tx) apikey.APIKey {
	GinkgoHelper()
	k, _ := MustSucceed2(
		apiKeySvc.NewWriter(tx).
			Create(ctx, root.ResourceID(), "held", apikey.Expiry{}),
	)
	h := MustSucceed(passwordSvc.Hash(ctx, creds.Password))
	passwords := passwordSvc.NewWriter(tx)
	Expect(passwords.Set(ctx, root.ResourceID(), creds.Username, h)).To(Succeed())
	MustSucceed(oidcSvc.NewWriter(tx).Create(
		ctx,
		root.Key,
		oidc.Account{
			Provider: "idp",
			Issuer:   provider.Issuer(),
			ID:       uuid.New().String(),
		},
	))
	MustSucceed2(inviteSvc.NewWriter(tx).Create(ctx, root.Key))
	return k
}

// changedTables returns the table of each record that tx changed.
func changedTables(tx gorp.Tx) []string {
	return lo.Map(gorp.ChangesOf(tx), func(c gorp.Change, _ int) string {
		return c.Record.Table
	})
}

var _ = Describe("HeldTables", func() {
	It("Should name the tables of the records that a user holds", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		k := createCredentials(ctx, tx)
		MustSucceed2(
			authSvc.NewWriter(tx).Open(ctx, root.ResourceID(), k.Key, auth.Origin{}),
		)
		Expect(avatarSvc.NewWriter(tx).Remove(ctx, root.ResourceID())).To(Succeed())
		Expect(changedTables(tx)).To(ConsistOf(append(
			apiauth.HeldTables(),
			types.Name[auth.StoredOrigin](),
		)))
	})
})

var _ = Describe("MirrorTables", func() {
	It("Should name the tables that a revocation writes besides the session", func(
		ctx SpecContext,
	) {
		session, _ := MustSucceed2(authSvc.LogIn(ctx, auth.Proof{
			Variant: auth.PasswordProof{Credentials: creds},
		}, auth.Origin{}))
		tx := DeferClose(db.OpenTx())
		Expect(authSvc.NewWriter(tx).
			Revoke(ctx, auth.EndReasonRevoked, session.Key)).To(Succeed())
		Expect(changedTables(tx)).To(ConsistOf(append(
			apiauth.MirrorTables(),
			types.Name[auth.Session](),
		)))
	})
})

var _ = Describe("CredentialTables", func() {
	It("Should name the tables of the records that log a caller in as a user", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		createCredentials(ctx, tx)
		Expect(changedTables(tx)).To(ConsistOf(apiauth.CredentialTables()))
	})
	It("Should name only held tables", func() {
		Expect(apiauth.HeldTables()).To(ContainElements(apiauth.CredentialTables()))
	})
})

var _ = Describe("Methods", func() {
	It("Should list the methods the Core accepts and each provider's issuer", func(
		ctx SpecContext,
	) {
		Eventually(func() (apiauth.MethodsResponse, error) {
			return apiSvc.Methods(ctx, struct{}{})
		}).Should(MatchFields(IgnoreExtras, Fields{
			"Methods": Equal([]auth.Method{
				auth.MethodAPIKey,
				auth.MethodOIDC,
				auth.MethodPassword,
			}),
			"Providers": Equal([]apiauth.OIDCLogin{{
				Provider:              "idp",
				Issuer:                provider.Issuer(),
				AuthorizationEndpoint: provider.Issuer() + "/authorize",
				ClientID:              testutil.ClientID,
			}}),
		}))
	})
})

var _ = Describe("Disabled methods", func() {
	accepting := func(
		ctx SpecContext,
		authenticators auth.Authenticators,
	) *apiauth.Service {
		GinkgoHelper()
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		svc := MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB:             other,
			Authenticators: authenticators,
		}))
		return MustSucceed(apiauth.NewService(apiauth.ServiceConfig{
			Auth:   svc,
			OIDC:   oidcSvc,
			APIKey: apiKeySvc,
		}))
	}
	It("Should leave a disabled method out of the list", func(ctx SpecContext) {
		Expect(
			accepting(
				ctx,
				auth.Authenticators{APIKey: apiKeySvc, OIDC: oidcSvc},
			).Methods(ctx, struct{}{}),
		).
			To(HaveField("Methods", []auth.Method{auth.MethodAPIKey, auth.MethodOIDC}))
	})
	It("Should list no providers while oidc is off", func(ctx SpecContext) {
		Expect(
			accepting(
				ctx,
				auth.Authenticators{Password: passwordSvc, APIKey: apiKeySvc},
			).Methods(ctx, struct{}{}),
		).
			To(HaveField("Providers", BeEmpty()))
	})
	It("Should report no maximum API key lifetime by default", func(ctx SpecContext) {
		Expect(apiSvc.Methods(ctx, struct{}{})).
			To(HaveField("APIKeyMaxLifetime", telem.TimeSpan(0)))
	})
	It("Should report the maximum API key lifetime", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		capped := MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{
			DB:          db,
			MaxLifetime: telem.Day * 30,
		}))
		svc := MustSucceed(apiauth.NewService(apiauth.ServiceConfig{
			Auth:   authSvc,
			OIDC:   oidcSvc,
			APIKey: capped,
		}))
		Expect(svc.Methods(ctx, struct{}{})).
			To(HaveField("APIKeyMaxLifetime", telem.Day*30))
	})
})

var _ = Describe("Middleware", func() {
	var (
		mw    freighter.Middleware
		token string
	)
	BeforeEach(func(ctx SpecContext) {
		mw = apiauth.Middleware(authSvc)
		_, token = MustSucceed2(
			authSvc.LogIn(
				ctx,
				passwordProof(creds.Username, creds.Password),
				auth.Origin{},
			),
		)
	})
	withToken := func(ctx context.Context, variant freighter.Variant) freighter.Context {
		fctx := requestCtx(ctx)
		fctx.Variant = variant
		fctx.Set("Authorization", "Bearer "+token)
		return fctx
	}
	exec := func(fctx freighter.Context, next freighter.Next) error {
		_, err := mw.Exec(fctx, next)
		return err
	}
	passthrough := freighter.FinalizerFunc(
		func(c freighter.Context) (freighter.Context, error) { return c, nil },
	)
	It("Should put the subject on a unary request", func(ctx SpecContext) {
		var seen freighter.Context
		MustSucceed(mw.Exec(
			withToken(ctx, freighter.VariantUnary),
			freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					seen = c
					return c, nil
				},
			),
		))
		Expect(apiauth.GetSubject(seen)).To(Equal(root.ResourceID()))
	})
	It("Should put the session on a unary request", func(ctx SpecContext) {
		var seen freighter.Context
		MustSucceed(mw.Exec(
			withToken(ctx, freighter.VariantUnary),
			freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					seen = c
					return c, nil
				},
			),
		))
		Expect(apiauth.GetSession(seen)).
			To(Equal(MustSucceed(authSvc.Authenticate(ctx, token))))
	})
	It("Should reject a request without a token", func(ctx SpecContext) {
		Expect(mw.Exec(requestCtx(ctx), passthrough)).Error().
			To(MatchError(auth.ErrMissingCredentials))
	})
	It("Should accept the lowercase header that gRPC sends", func(ctx SpecContext) {
		fctx := requestCtx(ctx)
		fctx.Set("authorization", "Bearer "+token)
		Expect(exec(fctx, passthrough)).To(Succeed())
	})
	DescribeTable(
		"Should run no handler for a header that it refuses",
		func(ctx SpecContext, header any, expected error, message string) {
			fctx := requestCtx(ctx)
			fctx.Set("Authorization", header)
			ran := false
			Expect(exec(fctx, freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					ran = true
					return c, nil
				},
			))).To(SatisfyAll(
				MatchError(expected),
				MatchError(ContainSubstring(message)),
			))
			Expect(ran).To(BeFalse())
		},
		Entry(
			"another scheme",
			"Basic abc",
			auth.ErrAuth,
			"invalid authorization token. Format should be "+
				"'Authorization: Bearer <token>'",
		),
		Entry("not text", 12, auth.ErrMissingCredentials, "no authentication token"),
		Entry("an unknown token", "Bearer nope", auth.ErrInvalidToken, "invalid token"),
	)
	It("Should refuse the next request after a revocation in the middle of one", func(
		ctx SpecContext,
	) {
		key := MustSucceed(authSvc.Authenticate(ctx, token)).Key
		Expect(exec(
			withToken(ctx, freighter.VariantUnary),
			freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					return c, db.WithTx(c, func(tx gorp.Tx) error {
						return authSvc.NewWriter(tx).
							Revoke(c, auth.EndReasonRevoked, key)
					})
				},
			),
		)).To(Succeed())
		Expect(exec(withToken(ctx, freighter.VariantUnary), passthrough)).To(SatisfyAll(
			MatchError(auth.ErrInvalidToken),
			MatchError(ContainSubstring("session revoked")),
		))
	})
	It("Should tell the transport about a caller with a session only", func(
		ctx SpecContext,
	) {
		calls := 0
		hooked := freighter.WithOnAuthenticated(ctx, func() { calls++ })
		Expect(mw.Exec(requestCtx(hooked), passthrough)).Error().
			To(MatchError(auth.ErrAuth))
		Expect(calls).To(BeZero())
		Expect(exec(withToken(hooked, freighter.VariantUnary), passthrough)).
			To(Succeed())
		Expect(calls).To(Equal(1))
	})
	It("Should close a stream when its session ends", func(ctx SpecContext) {
		key := MustSucceed(authSvc.Authenticate(ctx, token)).Key
		errs := make(chan error, 1)
		var oCtx freighter.Context
		go func() {
			defer GinkgoRecover()
			var err error
			oCtx, err = mw.Exec(
				withToken(ctx, freighter.VariantStream),
				freighter.FinalizerFunc(
					func(c freighter.Context) (freighter.Context, error) {
						Eventually(c.Done()).Should(BeClosed())
						return c, c.Err()
					},
				),
			)
			errs <- err
		}()
		Consistently(errs).ShouldNot(Receive())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return authSvc.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(auth.ErrSessionEnded)))
		Expect(oCtx).To(BeZero())
	})
	It("Should pass a stream's own error through", func(ctx SpecContext) {
		errBoom := errors.New("boom")
		Expect(exec(
			withToken(ctx, freighter.VariantStream),
			freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					return c, errBoom
				},
			),
		)).To(MatchError(errBoom))
	})
})

var _ = Describe("ResolveUser", func() {
	var (
		caller = user.ResourceID(uuid.New())
		other  = user.ResourceID(uuid.New())
	)
	resolve := func(ctx context.Context, id resource.ID) (resource.ID, error) {
		return apiauth.ResolveUser(apitestutil.SubjectCtx(ctx, caller), id)
	}
	It("Should return the caller for an empty ID", func(ctx SpecContext) {
		Expect(resolve(ctx, resource.ID{})).To(Equal(caller))
	})
	It("Should return the user that the ID names", func(ctx SpecContext) {
		Expect(resolve(ctx, other)).To(Equal(other))
	})
	It("Should return the canonical form of a key", func(ctx SpecContext) {
		upper := resource.ID{Type: resource.TypeUser, Key: strings.ToUpper(other.Key)}
		Expect(resolve(ctx, upper)).To(Equal(other))
	})
	It("Should reject an ID that is not a user", func(ctx SpecContext) {
		Expect(resolve(ctx, resource.ID{Type: resource.TypeRack, Key: "1"})).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("subject: must be a user, not a rack")),
			))
	})
	It("Should reject a malformed key", func(ctx SpecContext) {
		Expect(resolve(ctx, resource.ID{Type: resource.TypeUser, Key: "nope"})).
			Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Deliver", func() {
	const token = "session-token"
	It("Should return the token unchanged", func(ctx SpecContext) {
		fctx := requestCtx(ctx)
		Expect(apiauth.Deliver(fctx, authSvc, token, false)).To(Equal(token))
		Expect(fctx.Params).ToNot(HaveKey(apiauth.SessionCookieParam))
	})
	It("Should put the token in the session cookie", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		svc := MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				Password: passwordSvc,
			},
			IdleTimeout: time.Hour,
		}))
		fctx := requestCtx(ctx)
		Expect(apiauth.Deliver(fctx, svc, token, true)).To(BeEmpty())
		Expect(MustBeOK(fctx.Get(apiauth.SessionCookieParam))).To(Equal(
			apiauth.SessionCookie{Token: token, Lifetime: time.Hour},
		))
	})
})

var _ = Describe("OriginOf", func() {
	origin := func(
		ctx context.Context,
		remote address.Address,
		params freighter.Params,
		client string,
	) auth.Origin {
		return apiauth.OriginOf(
			freighter.Context{Context: ctx, Remote: remote, Params: params},
			client,
		)
	}
	It("Should prefer the name that the client gives", func(ctx SpecContext) {
		params := freighter.Params{"User-Agent": "Mozilla/5.0"}
		Expect(origin(ctx, "192.0.2.7:51000", params, "Console on macOS")).To(Equal(
			auth.Origin{Client: "Console on macOS", Address: "192.0.2.7"},
		))
	})
	DescribeTable("Should fall back to the user agent",
		func(ctx SpecContext, header string) {
			params := freighter.Params{header: "agent/1"}
			Expect(origin(ctx, "192.0.2.7:51000", params, "").Client).
				To(Equal("agent/1"))
		},
		Entry("of an HTTP request", "User-Agent"),
		Entry("of a gRPC request", "user-agent"),
	)
	It("Should ignore the address headers that a caller can set", func(
		ctx SpecContext,
	) {
		params := freighter.Params{
			"X-Forwarded-For": "198.51.100.1",
			"X-Real-Ip":       "198.51.100.1",
			"Forwarded":       "for=198.51.100.1",
		}
		Expect(origin(ctx, "192.0.2.7:51000", params, "")).
			To(Equal(auth.Origin{Address: "192.0.2.7"}))
	})
	DescribeTable("Should read the address of the connection",
		func(ctx SpecContext, remote, expected string) {
			Expect(origin(ctx, address.Address(remote), nil, "").Address).
				To(Equal(expected))
		},
		Entry("IPv6", "[2001:db8::1]:51000", "2001:db8::1"),
		Entry("IPv4 in IPv6", "[::ffff:192.0.2.7]:51000", "192.0.2.7"),
		Entry("no IP address", "pipe", ""),
	)
})
