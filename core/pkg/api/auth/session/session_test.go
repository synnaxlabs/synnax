// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"context"
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := func() session.ServiceConfig {
		return session.ServiceConfig{
			DB:       &gorp.DB{},
			Auth:     &auth.Service{},
			Password: &password.Service{},
			User:     &user.Service{},
			Throttle: &throttle.Throttle{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*session.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *session.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"auth",
				func(c *session.ServiceConfig) { c.Auth = nil },
				"auth: must be non-nil",
			),
			Entry(
				"password",
				func(c *session.ServiceConfig) { c.Password = nil },
				"password: must be non-nil",
			),
			Entry(
				"user",
				func(c *session.ServiceConfig) { c.User = nil },
				"user: must be non-nil",
			),
			Entry(
				"throttle",
				func(c *session.ServiceConfig) { c.Throttle = nil },
				"throttle: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := session.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.Throttle).To(BeIdenticalTo(cfg.Throttle))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(session.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.Throttle).To(BeIdenticalTo(cfg.Throttle))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(session.NewService(session.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("auth: must be non-nil")))
	})
})

var _ = Describe("Disabled password method", func() {
	It("Should refuse a password login and keep the password", func(ctx SpecContext) {
		own := auth.Credentials{
			Username: uuid.New().String(),
			Password: "the-old-password",
		}
		createUser(ctx, own.Username, own.Password)
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled := newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				APIKey: apiKeySvc,
			},
		})), newClock())
		proof := passwordProof(own.Username, own.Password)
		Expect(disabled.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: proof},
		)).Error().To(MatchError(validate.ErrValidation))
		MustSucceed(passwordSvc.Authenticate(ctx, proof))
	})
})

var _ = Describe("Create", func() {
	It("Should open a session for a password proof", func(ctx SpecContext) {
		res := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(
				creds.Username,
				creds.Password,
			)},
		))
		opened := MustSucceed(authSvc.Authenticate(ctx, res.Token))
		Expect(opened.Key).To(Equal(res.Session.Key))
		Expect(res.Session.Subject).To(Equal(root.ResourceID()))
		Expect(res.Session.Credential).To(Equal(opened.Credential))
		Expect(res.User.Key).To(Equal(root.Key))
	})
	It("Should send the user fields that 0.60 clients require", func(ctx SpecContext) {
		res := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(
				creds.Username,
				creds.Password,
			)},
		))
		expectLegacyUser(*res.User, creds.Username)
	})
	It("Should send an empty username for a user with no password", func(
		ctx SpecContext,
	) {
		u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "nopass-" + uuid.New().String(),
		}))
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: keyProof(createKey(ctx, u.ResourceID()))},
		))
		expectLegacyUser(*created.User, "")
		renewed := MustSucceed(apiSvc.Renew(authed(ctx, created.Token), struct{}{}))
		expectLegacyUser(*renewed.User, "")
	})
	It("Should leave the hash off the wire", func(ctx SpecContext) {
		res := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(
				creds.Username,
				creds.Password,
			)},
		))
		Expect(res.Session.Hash).ToNot(BeEmpty())
		var decoded map[string]any
		Expect(json.Codec.Decode(
			MustSucceed(json.Codec.Encode(res.Session)),
			&decoded,
		)).To(Succeed())
		Expect(decoded).To(HaveKey("key"))
		Expect(decoded).ToNot(HaveKey("hash"))
	})
	It("Should open a session that the scope narrows", func(ctx SpecContext) {
		scope := &auth.Scope{Name: "Alice, through Core B"}
		res := MustSucceed(apiSvc.Create(requestCtx(ctx), session.CreateRequest{
			Proof: passwordProof(creds.Username, creds.Password),
			Scope: scope,
		}))
		Expect(res.Session.Scope).To(Equal(scope))
		Expect(MustSucceed(authSvc.Authenticate(ctx, res.Token)).Scope).
			To(Equal(scope))
	})
	It("Should reject an invalid scope", func(ctx SpecContext) {
		Expect(apiSvc.Create(requestCtx(ctx), session.CreateRequest{
			Proof: passwordProof(creds.Username, creds.Password),
			Scope: &auth.Scope{},
		})).Error().To(MatchError(validate.ErrValidation))
	})
	It("Should reject a wrong password", func(ctx SpecContext) {
		Expect(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(creds.Username, "wrong")},
		)).Error().To(MatchError(auth.ErrInvalidCredentials))
	})
	DescribeTable("Should hold the answer to the fourth wrong password",
		func(ctx SpecContext, username string) {
			clock := newClock()
			svc := newService(authSvc, clock)
			attempt := func() error {
				GinkgoHelper()
				res, err := svc.Create(
					requestCtx(ctx),
					session.CreateRequest{Proof: passwordProof(username, "wrong")},
				)
				Expect(res).To(BeZero())
				return err
			}
			for range 3 {
				Expect(attempt()).To(MatchError(auth.ErrInvalidCredentials))
			}
			result := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				result <- attempt()
			}()
			Eventually(clock.Pending).Should(Equal(1))
			Expect(result).ToNot(Receive())
			clock.Advance(time.Second)
			Eventually(result).Should(Receive(MatchError(auth.ErrInvalidCredentials)))
		},
		Entry("for a known username", creds.Username),
		Entry("for an unknown username", "nobody"),
	)
	It("Should answer each wrong API key at once", func(ctx SpecContext) {
		svc := newService(authSvc, newClock())
		for range 10 {
			Expect(svc.Create(
				requestCtx(ctx),
				session.CreateRequest{Proof: keyProof("syk_wrong")},
			)).Error().To(MatchError(auth.ErrInvalidCredentials))
		}
	})
	It("Should not slow API keys and session tokens in a password flood", func(
		ctx SpecContext,
	) {
		clock := newClock()
		svc := newService(authSvc, clock)
		key := createKey(ctx, root.ResourceID())
		wrong := func(username string) (freighter.Context, session.CreateRequest) {
			dropped, cancel := context.WithCancel(ctx)
			cancel()
			req := requestCtx(dropped)
			req.Remote = "10.0.0.1:1"
			return req, session.CreateRequest{Proof: passwordProof(username, "wrong")}
		}
		for i := range 36 {
			Expect(svc.Create(wrong(fmt.Sprint("nobody", i)))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		}
		By("taking every place of the network")
		Expect(clock.Pending()).To(Equal(16))
		Expect(svc.Create(wrong("nobody"))).Error().To(MatchError(context.Canceled))
		req := requestCtx(ctx)
		req.Remote = "10.0.0.1:1"
		created := MustSucceed(
			svc.Create(req, session.CreateRequest{Proof: keyProof(key)}),
		)
		MustSucceed(svc.Renew(authed(ctx, created.Token), struct{}{}))
		Expect(clock.Pending()).To(Equal(16))
		clock.Advance(4 * time.Second)
	})
	It("Should reject a proof with no method", func(ctx SpecContext) {
		Expect(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{},
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Renew", func() {
	It("Should return the caller's session and user", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{
				Proof: passwordProof(creds.Username, creds.Password),
			},
		))
		res := MustSucceed(apiSvc.Renew(authed(ctx, created.Token), struct{}{}))
		Expect(res.Session.Key).To(Equal(created.Session.Key))
		Expect(res.Session.Subject).To(Equal(root.ResourceID()))
		Expect(res.User).ToNot(BeNil())
		Expect(res.User.Key).To(Equal(root.Key))
		expectLegacyUser(*res.User, creds.Username)
	})
})

var _ = Describe("Renew of a narrowed session", func() {
	It("Should keep the scope", func(ctx SpecContext) {
		scope := &auth.Scope{Name: "Alice, through Core B"}
		created := MustSucceed(apiSvc.Create(requestCtx(ctx), session.CreateRequest{
			Proof: passwordProof(creds.Username, creds.Password),
			Scope: scope,
		}))
		res := MustSucceed(apiSvc.Renew(authed(ctx, created.Token), struct{}{}))
		Expect(res.Session.Key).To(Equal(created.Session.Key))
		Expect(res.Session.Scope).To(Equal(scope))
	})
	It("Should return the user with no username", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(requestCtx(ctx), session.CreateRequest{
			Proof: passwordProof(creds.Username, creds.Password),
			Scope: &auth.Scope{Name: "Alice, through Core B"},
		}))
		res := MustSucceed(apiSvc.Renew(authed(ctx, created.Token), struct{}{}))
		for _, u := range []*session.User{created.User, res.User} {
			Expect(u).ToNot(BeNil())
			Expect(u.Key).To(Equal(root.Key))
			Expect(u.Username).To(BeEmpty())
		}
	})
})

var _ = Describe("Respond", func() {
	open := func(ctx SpecContext, subject resource.ID, credential uuid.UUID) (
		auth.Session,
		string,
	) {
		GinkgoHelper()
		var (
			ses   auth.Session
			token string
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			ses, token, err = authSvc.NewWriter(tx).Open(ctx, subject, credential, nil)
			return err
		})).To(Succeed())
		return ses, token
	}
	It("Should return the session, its token, and its user", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(creds.Username, creds.Password)},
		))
		ses, token := open(ctx, root.ResourceID(), created.Session.Credential)
		res := MustSucceed(apiSvc.Respond(requestCtx(ctx), ses, token, false))
		Expect(res.Token).To(Equal(token))
		Expect(res.Session).To(Equal(ses))
		Expect(res.User).ToNot(BeNil())
		expectLegacyUser(*res.User, creds.Username)
	})
	It("Should hand the token to the transport for a cookie", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(creds.Username, creds.Password)},
		))
		ses, token := open(ctx, root.ResourceID(), created.Session.Credential)
		fctx := requestCtx(ctx)
		res := MustSucceed(apiSvc.Respond(fctx, ses, token, true))
		Expect(res.Token).To(BeEmpty())
		Expect(MustBeOK(fctx.Get(apiauth.SessionCookieParam))).To(Equal(
			apiauth.SessionCookie{Token: token, Lifetime: authSvc.IdleTimeout()},
		))
	})
	It("Should return no user for a subject that is not a user", func(ctx SpecContext) {
		ses := auth.Session{Subject: resource.ID{Type: resource.TypeRack, Key: "1"}}
		res := MustSucceed(apiSvc.Respond(requestCtx(ctx), ses, "sys_token", false))
		Expect(res.User).To(BeNil())
		Expect(res.Token).To(Equal("sys_token"))
	})
})

var _ = Describe("Session cookie", func() {
	It(
		"Should hand the token to the transport instead of the body",
		func(ctx SpecContext) {
			fctx := requestCtx(ctx)
			res := MustSucceed(apiSvc.Create(fctx, session.CreateRequest{
				Proof:  passwordProof(creds.Username, creds.Password),
				Cookie: true,
			}))
			Expect(res.Token).To(BeEmpty())
			v := MustBeOK(fctx.Get(apiauth.SessionCookieParam))
			cookie, ok := v.(apiauth.SessionCookie)
			Expect(ok).To(BeTrue())
			Expect(cookie.Token).To(HavePrefix("sys_"))
			Expect(cookie.Lifetime).To(Equal(authSvc.IdleTimeout()))
			Expect(MustSucceed(apiSvc.Renew(
				authed(ctx, cookie.Token),
				struct{}{},
			)).Session.Key).To(Equal(res.Session.Key))
		},
	)
	It(
		"Should ask the transport to refresh the cookie on every unary request",
		func(ctx SpecContext) {
			created := MustSucceed(apiSvc.Create(
				requestCtx(ctx),
				session.CreateRequest{
					Proof: passwordProof(creds.Username, creds.Password),
				},
			))
			fctx := authed(ctx, created.Token)
			Expect(MustBeOK(fctx.Get(apiauth.SessionCookieParam))).
				To(Equal(apiauth.SessionCookie{Lifetime: authSvc.IdleTimeout()}))
		},
	)
	It("Should ask the transport to clear the cookie on logout", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{
				Proof: passwordProof(creds.Username, creds.Password),
			},
		))
		fctx := authed(ctx, created.Token)
		MustSucceed(deleteSessions(fctx, session.DeleteRequest{
			Keys: []auth.SessionKey{created.Session.Key},
		}))
		Expect(MustBeOK(fctx.Get(apiauth.SessionCookieParam))).
			To(Equal(apiauth.SessionCookie{}))
	})
	It("Should keep the cookie when ending other sessions", func(ctx SpecContext) {
		created := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{
				Proof: passwordProof(creds.Username, creds.Password),
			},
		))
		other := MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{
				Proof: passwordProof(creds.Username, creds.Password),
			},
		))
		fctx := authed(ctx, created.Token)
		MustSucceed(deleteSessions(fctx, session.DeleteRequest{
			Keys: []auth.SessionKey{other.Session.Key},
		}))
		Expect(MustBeOK(fctx.Get(apiauth.SessionCookieParam))).
			To(Equal(apiauth.SessionCookie{Lifetime: authSvc.IdleTimeout()}))
	})
})

var _ = Describe("Sessions", func() {
	var (
		bob       user.User
		bobToken  string
		rootToken string
	)
	logIn := func(ctx context.Context, username, pwd string) session.CreateResponse {
		GinkgoHelper()
		return MustSucceed(apiSvc.Create(
			requestCtx(ctx),
			session.CreateRequest{Proof: passwordProof(username, pwd)},
		))
	}
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "synnax-password")
		bobToken = logIn(ctx, bob.Name, "synnax-password").Token
		rootToken = logIn(ctx, creds.Username, creds.Password).Token
	})
	Describe("Retrieve", func() {
		It("Should list the caller's own sessions by default", func(ctx SpecContext) {
			res := MustSucceed(retrieveSessions(
				authed(ctx, bobToken),
				session.RetrieveRequest{},
			))
			Expect(res.Sessions).To(HaveLen(1))
			Expect(res.Sessions[0].Subject).To(Equal(bob.ResourceID()))
		})
		It(
			"Should let the owner list another subject's sessions",
			func(ctx SpecContext) {
				res := MustSucceed(retrieveSessions(
					authed(ctx, rootToken),
					session.RetrieveRequest{
						Subjects: []resource.ID{bob.ResourceID()},
					},
				))
				Expect(res.Sessions).To(HaveLen(1))
				Expect(res.Sessions[0].Subject).To(Equal(bob.ResourceID()))
			},
		)
		It(
			"Should return an empty list for a subject with no sessions",
			func(ctx SpecContext) {
				idle := createUser(ctx, "idle-"+uuid.New().String(), "synnax-password")
				res := MustSucceed(retrieveSessions(
					authed(ctx, rootToken),
					session.RetrieveRequest{
						Subjects: []resource.ID{idle.ResourceID()},
					},
				))
				Expect(res.Sessions).ToNot(BeNil())
				Expect(res.Sessions).To(BeEmpty())
			},
		)
		It(
			"Should deny a user listing another subject's sessions",
			func(ctx SpecContext) {
				Expect(retrieveSessions(
					authed(ctx, bobToken),
					session.RetrieveRequest{
						Subjects: []resource.ID{root.ResourceID()},
					},
				)).Error().To(MatchError(access.ErrDenied))
			},
		)
	})
	Describe("Delete", func() {
		It("Should end the caller's own session", func(ctx SpecContext) {
			key := MustSucceed(authSvc.Authenticate(ctx, bobToken)).Key
			Expect(deleteSessions(
				authed(ctx, bobToken),
				session.DeleteRequest{Keys: []auth.SessionKey{key}},
			)).Error().ToNot(HaveOccurred())
			Expect(authSvc.Authenticate(ctx, bobToken)).Error().To(SatisfyAll(
				MatchError(auth.ErrInvalidToken),
				Not(HaveWireType("sy.auth.invalid_token.session_revoked")),
			))
		})
		It("Should tell the caller's other clients of a revocation", func(
			ctx SpecContext,
		) {
			other := logIn(ctx, bob.Name, "synnax-password")
			own := MustSucceed(authSvc.Authenticate(ctx, bobToken)).Key
			MustSucceed(deleteSessions(
				authed(ctx, bobToken),
				session.DeleteRequest{Keys: []auth.SessionKey{own, other.Session.Key}},
			))
			Expect(authSvc.Authenticate(ctx, other.Token)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			Expect(authSvc.Authenticate(ctx, bobToken)).Error().
				ToNot(HaveWireType("sy.auth.invalid_token.session_revoked"))
		})
		It(
			"Should deny a user ending another subject's session",
			func(ctx SpecContext) {
				key := MustSucceed(authSvc.Authenticate(ctx, rootToken)).Key
				Expect(deleteSessions(
					authed(ctx, bobToken),
					session.DeleteRequest{Keys: []auth.SessionKey{key}},
				)).Error().To(MatchError(access.ErrDenied))
				MustSucceed(authSvc.Authenticate(ctx, rootToken))
			},
		)
		It(
			"Should let a caller that may delete on a subject end its session",
			func(ctx SpecContext) {
				eng := createUser(ctx, "eng-"+uuid.New().String(), "synnax-password")
				engToken := logIn(ctx, eng.Name, "synnax-password").Token
				key := MustSucceed(authSvc.Authenticate(ctx, engToken)).Key
				grant(ctx, bob.Key, access.ActionDelete, eng.ResourceID())
				Expect(deleteSessions(
					authed(ctx, bobToken),
					session.DeleteRequest{Keys: []auth.SessionKey{key}},
				)).Error().ToNot(HaveOccurred())
				Expect(authSvc.Authenticate(ctx, engToken)).Error().
					To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			},
		)
		It("Should let the owner end another subject's session", func(ctx SpecContext) {
			key := MustSucceed(authSvc.Authenticate(ctx, bobToken)).Key
			Expect(deleteSessions(
				authed(ctx, rootToken),
				session.DeleteRequest{Keys: []auth.SessionKey{key}},
			)).Error().ToNot(HaveOccurred())
			Expect(authSvc.Authenticate(ctx, bobToken)).Error().
				To(MatchError(auth.ErrInvalidToken))
		})
		Describe("In a narrowed session", func() {
			open := func(ctx SpecContext) session.CreateResponse {
				GinkgoHelper()
				return MustSucceed(apiSvc.Create(requestCtx(ctx), session.CreateRequest{
					Proof: passwordProof(creds.Username, creds.Password),
					Scope: &auth.Scope{
						Name: "Alice, through Core B",
						Permissions: []auth.Permission{{
							Types:   []resource.Type{resource.TypeUser},
							Actions: access.AllActions,
						}},
					},
				}))
			}
			It("Should end itself", func(ctx SpecContext) {
				narrowed := open(ctx)
				MustSucceed(deleteSessions(
					authed(ctx, narrowed.Token),
					session.DeleteRequest{
						Keys: []auth.SessionKey{narrowed.Session.Key},
					},
				))
				Expect(authSvc.Authenticate(ctx, narrowed.Token)).Error().
					To(MatchError(auth.ErrInvalidToken))
			})
			It("Should end no other session of its user", func(ctx SpecContext) {
				narrowed, other := open(ctx), open(ctx)
				Expect(deleteSessions(
					authed(ctx, narrowed.Token),
					session.DeleteRequest{Keys: []auth.SessionKey{
						narrowed.Session.Key, other.Session.Key,
					}},
				)).Error().To(MatchError(access.ErrDenied))
				MustSucceed(authSvc.Authenticate(ctx, narrowed.Token))
				MustSucceed(authSvc.Authenticate(ctx, other.Token))
			})
		})
		It("Should ignore unknown keys", func(ctx SpecContext) {
			Expect(deleteSessions(
				authed(ctx, bobToken),
				session.DeleteRequest{Keys: []auth.SessionKey{uuid.New()}},
			)).Error().ToNot(HaveOccurred())
		})
	})
})
