// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password_test

import (
	"context"
	"crypto/cipher"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apipassword "github.com/synnaxlabs/synnax/pkg/api/auth/password"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apipassword.ServiceConfig {
		return apipassword.ServiceConfig{
			DB:       &gorp.DB{},
			Auth:     &auth.Service{},
			Password: &password.Service{},
			User:     &user.Service{},
			RBAC:     &rbac.Service{},
			Throttle: &throttle.Throttle{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apipassword.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apipassword.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"auth",
				func(c *apipassword.ServiceConfig) { c.Auth = nil },
				"auth: must be non-nil",
			),
			Entry(
				"password",
				func(c *apipassword.ServiceConfig) { c.Password = nil },
				"password: must be non-nil",
			),
			Entry(
				"user",
				func(c *apipassword.ServiceConfig) { c.User = nil },
				"user: must be non-nil",
			),
			Entry(
				"throttle",
				func(c *apipassword.ServiceConfig) { c.Throttle = nil },
				"throttle: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apipassword.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apipassword.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.Throttle).To(BeIdenticalTo(cfg.Throttle))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(apipassword.ServiceConfig{}.Override(apipassword.ServiceConfig{
				RootUsername: "root",
			}).RootUsername).To(Equal("root"))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apipassword.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.Throttle).To(BeIdenticalTo(cfg.Throttle))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(apipassword.NewService(apipassword.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})

var _ = Describe("Disabled password method", func() {
	var (
		own      auth.Credentials
		disabled *apipassword.Service
	)
	BeforeEach(func(ctx SpecContext) {
		own = auth.Credentials{
			Username: uuid.New().String(),
			Password: "the-old-password",
		}
		createUser(ctx, own.Username, own.Password)
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled = newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				APIKey: apiKeySvc,
			},
		})), newClock())
	})
	It("Should refuse to set a password and keep the old one", func(ctx SpecContext) {
		Expect(disabled.PrepareSet(
			requestCtx(ctx),
			apipassword.SetRequest{
				Password:        "the-new-password",
				CurrentPassword: "the-old-password",
			},
		)).Error().To(MatchError(validate.ErrValidation))
		MustSucceed(
			passwordSvc.Authenticate(
				ctx,
				passwordProof(own.Username, "the-old-password"),
			),
		)
	})
	It("Should refuse to dispatch to a password", func(ctx SpecContext) {
		Expect(disabled.Dispatch(
			requestCtx(ctx),
			nil,
			apipassword.DispatchRequest{Key: uuid.New()},
		)).Error().To(MatchError(validate.ErrValidation))
	})
	It("Should refuse to create a password", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "nopass-" + uuid.New().String(),
		}))
		Expect(disabled.PrepareCreate(
			requestCtx(ctx),
			apipassword.CreateRequest{
				Subject:  u.ResourceID(),
				Username: u.Name, Password: "synnax-password",
			},
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("Set", func() {
	var (
		bob       user.User
		bobToken  string
		rootToken string
	)
	set := func(
		ctx context.Context,
		token string,
		req apipassword.SetRequest,
	) (apipassword.SetResponse, error) {
		return setPassword(authed(ctx, token), req)
	}
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "the-old-password")
		bobToken = logIn(ctx, passwordProof(bob.Name, "the-old-password"))
		rootToken = logIn(ctx, passwordProof(creds.Username, creds.Password))
	})
	It("Should replace the caller's session when it sets its own password", func(
		ctx SpecContext,
	) {
		other := logIn(ctx, passwordProof(bob.Name, "the-old-password"))
		res := MustSucceed(set(ctx, bobToken, apipassword.SetRequest{
			Password:        "the-new-password",
			CurrentPassword: "the-old-password",
		}))
		Expect(res.Session).ToNot(BeNil())
		Expect(res.Session.Subject).To(Equal(bob.ResourceID()))
		Expect(MustSucceed(authSvc.Authenticate(ctx, res.Token)).Key).
			To(Equal(res.Session.Key))
		Expect(authSvc.Authenticate(ctx, other)).Error().
			To(HaveWireType("sy.auth.invalid_token.password_changed"))
		By("Letting the caller's requests in flight log in again")
		Expect(authSvc.Authenticate(ctx, bobToken)).Error().To(SatisfyAll(
			MatchError(auth.ErrInvalidToken),
			Not(HaveWireType("sy.auth.invalid_token.password_changed")),
		))
		logIn(ctx, passwordProof(bob.Name, "the-new-password"))
	})
	DescribeTable("Should name the client of the caller's new session",
		func(ctx SpecContext, client, expected string) {
			_, token := MustSucceed2(authSvc.LogIn(
				ctx,
				passwordProof(bob.Name, "the-old-password"),
				auth.Origin{Client: client, Address: "192.0.2.1"},
			))
			fctx := authed(ctx, token)
			fctx.Remote = "192.0.2.7:51000"
			fctx.Set("User-Agent", "Mozilla/5.0")
			res := MustSucceed(setPassword(fctx, apipassword.SetRequest{
				Password:        "the-new-password",
				CurrentPassword: "the-old-password",
			}))
			Expect(res.Session.Origin.Client).To(Equal(expected))
			Expect(res.Session.Origin.Address).To(Equal("192.0.2.7"))
		},
		Entry("as the old session", "Test bench", "Test bench"),
		Entry("from its user agent when the old one has no name", "", "Mozilla/5.0"),
	)
	It("Should put the caller's new token in a cookie when asked", func(
		ctx SpecContext,
	) {
		fctx := authed(ctx, bobToken)
		res := MustSucceed(setPassword(fctx, apipassword.SetRequest{
			Password:        "the-new-password",
			CurrentPassword: "the-old-password",
			Cookie:          true,
		}))
		Expect(res.Token).To(BeEmpty())
		v := MustBeOK(fctx.Get(apiauth.SessionCookieParam))
		cookie, ok := v.(apiauth.SessionCookie)
		Expect(ok).To(BeTrue())
		Expect(MustSucceed(authSvc.Authenticate(ctx, cookie.Token)).Key).
			To(Equal(res.Session.Key))
	})
	It("Should open no session for a caller logged in with an API key", func(
		ctx SpecContext,
	) {
		keyToken := logIn(ctx, keyProof(createKey(ctx, bob.ResourceID())))
		res := MustSucceed(set(ctx, keyToken, apipassword.SetRequest{
			Password:        "the-new-password",
			CurrentPassword: "the-old-password",
		}))
		Expect(res).To(Equal(apipassword.SetResponse{}))
		MustSucceed(authSvc.Authenticate(ctx, keyToken))
		Expect(authSvc.Authenticate(ctx, bobToken)).Error().
			To(MatchError(auth.ErrInvalidToken))
	})
	It("Should refuse the caller's own password with a wrong current one", func(
		ctx SpecContext,
	) {
		Expect(set(ctx, bobToken, apipassword.SetRequest{
			Password:        "the-new-password",
			CurrentPassword: "wrong",
		})).Error().To(MatchError(auth.ErrInvalidCredentials))
		logIn(ctx, passwordProof(bob.Name, "the-old-password"))
	})
	It("Should hold the answer to the fourth wrong current password", func(
		ctx SpecContext,
	) {
		clock := newClock()
		svc := newService(authSvc, clock)
		attempt := func() error {
			GinkgoHelper()
			hash, err := svc.PrepareSet(authed(ctx, bobToken), apipassword.SetRequest{
				Password:        "the-new-password",
				CurrentPassword: "wrong",
			})
			Expect(hash).To(BeZero())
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
		clock.Advance(time.Second)
		Eventually(result).Should(Receive(MatchError(auth.ErrInvalidCredentials)))
	})
	It("Should refuse a short new password of the caller", func(ctx SpecContext) {
		Expect(set(ctx, bobToken, apipassword.SetRequest{
			Password:        "short",
			CurrentPassword: "the-old-password",
		})).Error().
			To(MatchError(ContainSubstring("password: must be at least 15 characters")))
		logIn(ctx, passwordProof(bob.Name, "the-old-password"))
	})
	It("Should refuse a common new password", func(ctx SpecContext) {
		Expect(set(ctx, rootToken, apipassword.SetRequest{
			Subject:  bob.ResourceID(),
			Password: "ManchesterUnited",
		})).Error().To(MatchError(ContainSubstring("password: is too common")))
		logIn(ctx, passwordProof(bob.Name, "the-old-password"))
	})
	DescribeTable("Should refuse another user's new password outside the limits",
		func(ctx SpecContext, password, limit string) {
			Expect(set(ctx, rootToken, apipassword.SetRequest{
				Subject:  bob.ResourceID(),
				Password: password,
			})).Error().To(MatchError(ContainSubstring("password: must be " + limit)))
			logIn(ctx, passwordProof(bob.Name, "the-old-password"))
		},
		Entry("empty", "", "at least 15 characters"),
		Entry("short", "short", "at least 15 characters"),
		Entry("long", strings.Repeat("a", 257), "at most 256 characters"),
	)
	It("Should refuse the caller's own password without the current one", func(
		ctx SpecContext,
	) {
		Expect(
			set(ctx, bobToken, apipassword.SetRequest{Password: "the-new-password"}),
		).
			Error().
			To(MatchError(ContainSubstring("password: required")))
		logIn(ctx, passwordProof(bob.Name, "the-old-password"))
	})
	It("Should need the current password of a caller that names itself in another case",
		func(ctx SpecContext) {
			Expect(set(ctx, rootToken, apipassword.SetRequest{
				Subject: resource.ID{
					Type: resource.TypeUser,
					Key:  strings.ToUpper(root.Key.String()),
				},
				Password: "the-new-password",
			})).Error().To(MatchError(ContainSubstring("password: required")))
		},
	)
	It("Should set the password of a user named by a key in another case", func(
		ctx SpecContext,
	) {
		Expect(set(ctx, rootToken, apipassword.SetRequest{
			Subject: resource.ID{
				Type: resource.TypeUser,
				Key:  strings.ToUpper(bob.Key.String()),
			},
			Password: "the-new-password",
		})).To(Equal(apipassword.SetResponse{}))
		logIn(ctx, passwordProof(bob.Name, "the-new-password"))
	})
	It("Should let the owner set another user's password", func(ctx SpecContext) {
		Expect(set(ctx, rootToken, apipassword.SetRequest{
			Subject:  bob.ResourceID(),
			Password: "the-new-password",
		})).To(Equal(apipassword.SetResponse{}))
		MustSucceed(authSvc.Authenticate(ctx, rootToken))
		logIn(ctx, passwordProof(bob.Name, "the-new-password"))
		Expect(authSvc.Authenticate(ctx, bobToken)).Error().
			To(HaveWireType("sy.auth.invalid_token.password_changed"))
	})
	It(
		"Should let a caller that may update a signed-out user set its password",
		func(ctx SpecContext) {
			eng := createUser(ctx, "eng-"+uuid.New().String(), "synnax-password")
			grant(ctx, bob.Key, access.ActionUpdate, eng.ResourceID())
			Expect(set(ctx, bobToken, apipassword.SetRequest{
				Subject:  eng.ResourceID(),
				Password: "the-new-password",
			})).To(Equal(apipassword.SetResponse{}))
			logIn(ctx, passwordProof(eng.Name, "the-new-password"))
		},
	)
	It(
		"Should require delete on a signed-in user to set its password",
		func(ctx SpecContext) {
			eng := createUser(ctx, "eng-"+uuid.New().String(), "synnax-password")
			engToken := logIn(ctx, passwordProof(eng.Name, "synnax-password"))
			grant(ctx, bob.Key, access.ActionUpdate, eng.ResourceID())
			req := apipassword.SetRequest{
				Subject:  eng.ResourceID(),
				Password: "the-new-password",
			}
			Expect(set(ctx, bobToken, req)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("cannot delete %s", eng.ResourceID())),
			))
			MustSucceed(authSvc.Authenticate(ctx, engToken))
			grant(ctx, bob.Key, access.ActionDelete, eng.ResourceID())
			Expect(set(ctx, bobToken, req)).To(Equal(apipassword.SetResponse{}))
			Expect(authSvc.Authenticate(ctx, engToken)).Error().
				To(MatchError(auth.ErrInvalidToken))
		},
	)
	It("Should deny a user setting another user's password", func(ctx SpecContext) {
		Expect(set(ctx, bobToken, apipassword.SetRequest{
			Subject:  root.ResourceID(),
			Password: "the-new-password",
		})).Error().To(MatchError(access.ErrDenied))
	})
	It("Should reject a subject that is not a user", func(ctx SpecContext) {
		Expect(set(ctx, rootToken, apipassword.SetRequest{
			Subject:  resource.ID{Type: resource.TypeRack, Key: "1"},
			Password: "the-new-password",
		})).Error().To(MatchError(validate.ErrValidation))
	})
	It("Should report a user with no password as not found", func(ctx SpecContext) {
		u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
			Name: "nopass-" + uuid.New().String(),
		}))
		Expect(set(ctx, rootToken, apipassword.SetRequest{
			Subject:  u.ResourceID(),
			Password: "the-new-password",
		})).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Create", func() {
	var (
		bob       user.User
		bobToken  string
		rootToken string
		nopass    user.User
	)
	create := func(
		ctx context.Context,
		token string,
		req apipassword.CreateRequest,
	) (struct{}, error) {
		return createPassword(authed(ctx, token), req)
	}
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "the-old-password")
		bobToken = logIn(ctx, passwordProof(bob.Name, "the-old-password"))
		rootToken = logIn(ctx, passwordProof(creds.Username, creds.Password))
		nopass = MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			rbacSvc,
			userSvc,
			user.User{Name: "nopass-" + uuid.New().String()},
		))
	})
	It("Should let the owner give a user its first password", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: nopass.Name, Password: "synnax-password",
		})).Error().ToNot(HaveOccurred())
		logIn(ctx, passwordProof(nopass.Name, "synnax-password"))
	})
	It("Should let a user give itself its first password", func(ctx SpecContext) {
		token := logIn(ctx, keyProof(createKey(ctx, nopass.ResourceID())))
		Expect(create(ctx, token, apipassword.CreateRequest{
			Username: nopass.Name, Password: "synnax-password",
		})).Error().ToNot(HaveOccurred())
		logIn(ctx, passwordProof(nopass.Name, "synnax-password"))
	})
	It("Should deny a user giving another user a password", func(ctx SpecContext) {
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: nopass.Name, Password: "synnax-password",
		})).Error().To(MatchError(access.ErrDenied))
	})
	It("Should deny a caller that may only create users", func(ctx SpecContext) {
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			bob.Key,
			[]access.Action{access.ActionCreate},
			resource.ID{Type: resource.TypeUser},
		))
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: nopass.Name, Password: "synnax-password",
		})).Error().To(MatchError(access.ErrDenied))
	})
	It("Should deny a caller that may only update users", func(ctx SpecContext) {
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			bob.Key,
			[]access.Action{access.ActionUpdate},
			resource.ID{Type: resource.TypeUser},
		))
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: nopass.Name, Password: "synnax-password",
		})).Error().To(MatchError(access.ErrDenied))
	})
	It("Should refuse a user named by a key in another case", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject: resource.ID{
				Type: resource.TypeUser,
				Key:  strings.ToUpper(bob.Key.String()),
			},
			Username: "other", Password: "synnax-password",
		})).Error().To(MatchError(auth.ErrPasswordExists))
	})
	It("Should refuse a user that already has a password", func(ctx SpecContext) {
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Username: "other", Password: "the-new-password",
		})).Error().To(MatchError(auth.ErrPasswordExists))
	})
	It("Should refuse a user that already has a password before the hash", func(
		ctx SpecContext,
	) {
		Expect(apiSvc.PrepareCreate(
			authed(ctx, rootToken),
			apipassword.CreateRequest{
				Subject:  bob.ResourceID(),
				Username: "other", Password: "the-new-password",
			},
		)).Error().To(MatchError(auth.ErrPasswordExists))
	})
	It("Should refuse a username another user holds", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: creds.Username, Password: "synnax-password",
		})).Error().To(MatchError(auth.ErrRepeatedUsername))
	})
	It("Should refuse the root username to a user's own first password", func(
		ctx SpecContext,
	) {
		token := logIn(ctx, keyProof(createKey(ctx, nopass.ResourceID())))
		Expect(create(ctx, token, apipassword.CreateRequest{
			Username: configuredRoot, Password: "synnax-password",
		})).Error().To(MatchError(auth.ErrRepeatedUsername))
		Expect(create(ctx, token, apipassword.CreateRequest{
			Username: strings.ToUpper(configuredRoot), Password: "synnax-password",
		})).Error().To(MatchError(auth.ErrRepeatedUsername))
		Expect(create(ctx, token, apipassword.CreateRequest{
			Username: nopass.Name, Password: "synnax-password",
		})).Error().ToNot(HaveOccurred())
	})
	It("Should deny a caller without access that names the root username", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: configuredRoot, Password: "synnax-password",
		})).Error().To(MatchError(access.ErrDenied))
	})
	It("Should report an existing password before the root username", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, bobToken, apipassword.CreateRequest{
			Username: configuredRoot, Password: "synnax-password",
		})).Error().To(MatchError(auth.ErrPasswordExists))
	})
	It("Should reject a subject that is not a user", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  resource.ID{Type: resource.TypeRack, Key: "1"},
			Username: "rack", Password: "synnax-password",
		})).Error().To(MatchError(validate.ErrValidation))
	})
	It("Should report a user that does not exist as not found", func(
		ctx SpecContext,
	) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  user.ResourceID(uuid.New()),
			Username: "ghost", Password: "synnax-password",
		})).Error().To(MatchError(query.ErrNotFound))
	})
	DescribeTable("Should refuse a password outside the limits",
		func(ctx SpecContext, password, limit string) {
			Expect(create(ctx, rootToken, apipassword.CreateRequest{
				Subject:  nopass.ResourceID(),
				Username: nopass.Name,
				Password: password,
			})).Error().To(MatchError(ContainSubstring("password: must be " + limit)))
		},
		Entry("empty", "", "at least 15 characters"),
		Entry("short", "short", "at least 15 characters"),
		Entry("long", strings.Repeat("a", 257), "at most 256 characters"),
	)
	It("Should refuse a common password", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Username: nopass.Name,
			Password: "ManchesterUnited",
		})).Error().To(MatchError(ContainSubstring("password: is too common")))
	})
	It("Should reject an empty username", func(ctx SpecContext) {
		Expect(create(ctx, rootToken, apipassword.CreateRequest{
			Subject:  nopass.ResourceID(),
			Password: "synnax-password",
		})).Error().To(MatchError(ContainSubstring("username: required")))
	})
})

// heldAEAD reports an Open to entered, then holds it until release closes.
type heldAEAD struct {
	cipher.AEAD
	entered chan struct{}
	release chan struct{}
}

func (a heldAEAD) Open([]byte, []byte, []byte, []byte) ([]byte, error) {
	close(a.entered)
	<-a.release
	return nil, errors.New("held")
}

var _ = Describe("A Core with no free hash slot", func() {
	It("Should refuse the own password of a user, and hash those of an owner", func(
		ctx SpecContext,
	) {
		held := heldAEAD{
			AEAD:    secrettestutil.NewCipher(),
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		core := authtestutil.Open(ctx, creds, password.ServiceConfig{
			Cipher:              held,
			MaxConcurrentHashes: 1,
			HashWait:            time.Millisecond,
		})
		logins := core.OpenAuth(ctx, nil)
		svc := MustSucceed(apipassword.NewService(apipassword.ServiceConfig{
			DB:       core.DB,
			Auth:     logins,
			Password: core.Password,
			User:     core.User,
			RBAC:     core.RBAC,
			Throttle: MustSucceed(throttle.New()),
		}))
		bob := core.CreateUser(ctx, "bob", "the-old-password")
		alice := MustSucceed(rbactestutil.CreateUser(
			ctx,
			core.DB,
			core.RBAC,
			core.User,
			user.User{Name: "alice"},
		))
		as := func(u user.User) freighter.Context {
			GinkgoHelper()
			_, token := MustSucceed2(
				logins.LogIn(
					ctx,
					keyProof(core.CreateKey(ctx, u.ResourceID())),
					auth.Origin{},
				),
			)
			return authtestutil.Authed(ctx, logins, token)
		}
		owner, asBob, asAlice := as(core.Root), as(bob), as(alice)
		By("holding the slot with a login")
		login, hashes := make(chan error, 1), make(chan error, 2)
		go func() {
			defer GinkgoRecover()
			_, err := core.Password.Authenticate(
				ctx,
				passwordProof("bob", "the-old-password"),
			)
			login <- err
		}()
		Eventually(held.entered).Should(BeClosed())
		go func() {
			defer GinkgoRecover()
			_, err := svc.PrepareCreate(owner, apipassword.CreateRequest{
				Subject:  alice.ResourceID(),
				Username: "alice", Password: "the-new-password",
			})
			hashes <- err
		}()
		go func() {
			defer GinkgoRecover()
			_, err := svc.PrepareSet(owner, apipassword.SetRequest{
				Subject: bob.ResourceID(), Password: "the-new-password",
			})
			hashes <- err
		}()
		Expect(svc.PrepareCreate(asAlice, apipassword.CreateRequest{
			Username: "alice", Password: "the-new-password",
		})).Error().To(MatchError(auth.ErrBusy))
		Expect(svc.PrepareSet(asBob, apipassword.SetRequest{
			CurrentPassword: "the-old-password", Password: "the-new-password",
		})).Error().To(MatchError(auth.ErrBusy))
		close(held.release)
		Eventually(login).Should(Receive(MatchError(ContainSubstring("held"))))
		for range cap(hashes) {
			Eventually(hashes).Should(Receive(BeNil()))
		}
	})
})

var _ = Describe("Passwords", func() {
	var (
		bob       user.User
		bobToken  string
		rootToken string
	)
	keyOf := func(ctx context.Context, subject resource.ID) password.Key {
		GinkgoHelper()
		var p password.Password
		Expect(passwordSvc.NewRetrieve().
			Where(password.MatchSubjects(subject)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p.Key
	}
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String(), "synnax-password")
		bobToken = logIn(ctx, passwordProof(bob.Name, "synnax-password"))
		rootToken = logIn(ctx, passwordProof(creds.Username, creds.Password))
	})
	Describe("Retrieve", func() {
		retrieve := func(
			ctx context.Context,
			token string,
			req apipassword.RetrieveRequest,
		) ([]apipassword.Password, error) {
			res, err := retrievePasswords(authed(ctx, token), req)
			return res.Passwords, err
		}
		It("Should return the caller's password by default", func(ctx SpecContext) {
			Expect(retrieve(ctx, bobToken, apipassword.RetrieveRequest{})).
				To(ConsistOf(apipassword.Password{
					Key:      keyOf(ctx, bob.ResourceID()),
					Subject:  bob.ResourceID(),
					Username: bob.Name,
				}))
		})
		It("Should find a password by its username", func(ctx SpecContext) {
			Expect(retrieve(ctx, rootToken, apipassword.RetrieveRequest{
				Usernames: []string{bob.Name},
			})).To(ConsistOf(HaveField("Subject", bob.ResourceID())))
		})
		It("Should find a password by its subject", func(ctx SpecContext) {
			Expect(retrieve(ctx, rootToken, apipassword.RetrieveRequest{
				Subjects: []resource.ID{bob.ResourceID()},
			})).To(ConsistOf(HaveField("Username", bob.Name)))
		})
		It("Should ignore an unknown username", func(ctx SpecContext) {
			Expect(retrieve(ctx, rootToken, apipassword.RetrieveRequest{
				Usernames: []string{"unknown-" + uuid.New().String()},
			})).To(BeEmpty())
		})
		It("Should deny a user another user's password by subject", func(
			ctx SpecContext,
		) {
			Expect(retrieve(ctx, bobToken, apipassword.RetrieveRequest{
				Subjects: []resource.ID{root.ResourceID()},
			})).Error().To(MatchError(access.ErrDenied))
		})
		It("Should leave out another user's password by username", func(
			ctx SpecContext,
		) {
			Expect(retrieve(ctx, bobToken, apipassword.RetrieveRequest{
				Usernames: []string{creds.Username, bob.Name},
			})).To(ConsistOf(HaveField("Subject", bob.ResourceID())))
		})
	})
	Describe("Dispatch", func() {
		rename := func(
			ctx context.Context,
			token string,
			key password.Key,
			username string,
		) error {
			action := password.NewSetUsernameAction(
				password.SetUsernamePayload{Username: username},
			)
			_, err := dispatchPassword(
				authed(ctx, token),
				apipassword.DispatchRequest{
					Key:     key,
					Actions: []password.Action{action},
				},
			)
			return err
		}
		It("Should report that the Core added no actions", func(ctx SpecContext) {
			res := MustSucceed(dispatchPassword(
				authed(ctx, rootToken),
				apipassword.DispatchRequest{
					Key: keyOf(ctx, bob.ResourceID()),
					Actions: []password.Action{password.NewSetUsernameAction(
						password.SetUsernamePayload{
							Username: "renamed-" + uuid.New().String(),
						},
					)},
				},
			))
			Expect(res.Actions).To(Equal([]password.Action{}))
		})
		It("Should let the owner rename another user's password", func(
			ctx SpecContext,
		) {
			username := "renamed-" + uuid.New().String()
			Expect(rename(ctx, rootToken, keyOf(ctx, bob.ResourceID()), username)).
				To(Succeed())
			logIn(ctx, passwordProof(username, "synnax-password"))
			MustSucceed(authSvc.Authenticate(ctx, bobToken))
			Expect(
				authSvc.LogIn(
					ctx,
					passwordProof(bob.Name, "synnax-password"),
					auth.Origin{},
				),
			).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should let a user that may update itself rename its own password", func(
			ctx SpecContext,
		) {
			MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				rbacSvc,
				userSvc,
				bob.Key,
				[]access.Action{access.ActionUpdate},
				bob.ResourceID(),
			))
			username := "self-" + uuid.New().String()
			Expect(rename(ctx, bobToken, keyOf(ctx, bob.ResourceID()), username)).
				To(Succeed())
			logIn(ctx, passwordProof(username, "synnax-password"))
		})
		It("Should deny a self-rename without update on the user", func(
			ctx SpecContext,
		) {
			Expect(rename(
				ctx,
				bobToken,
				keyOf(ctx, bob.ResourceID()),
				"self-"+uuid.New().String(),
			)).To(MatchError(access.ErrDenied))
			logIn(ctx, passwordProof(bob.Name, "synnax-password"))
		})
		It("Should keep the username when it does not change", func(ctx SpecContext) {
			Expect(rename(ctx, rootToken, keyOf(ctx, bob.ResourceID()), bob.Name)).
				To(Succeed())
			logIn(ctx, passwordProof(bob.Name, "synnax-password"))
		})
		It("Should refuse a username another user holds", func(ctx SpecContext) {
			Expect(rename(
				ctx,
				rootToken,
				keyOf(ctx, bob.ResourceID()),
				creds.Username,
			)).To(MatchError(auth.ErrRepeatedUsername))
		})
		It("Should deny a user renaming another user's password", func(
			ctx SpecContext,
		) {
			Expect(rename(
				ctx,
				bobToken,
				keyOf(ctx, root.ResourceID()),
				"taken-"+uuid.New().String(),
			)).To(MatchError(access.ErrDenied))
			logIn(ctx, passwordProof(creds.Username, creds.Password))
		})
		It("Should report a password that does not exist as not found", func(
			ctx SpecContext,
		) {
			Expect(rename(ctx, rootToken, uuid.New(), "nopass-"+uuid.New().String())).
				To(MatchError(query.ErrNotFound))
		})
		It("Should reject an empty username", func(ctx SpecContext) {
			Expect(rename(ctx, rootToken, keyOf(ctx, bob.ResourceID()), "")).
				To(MatchError(validate.ErrValidation))
		})
	})
})
