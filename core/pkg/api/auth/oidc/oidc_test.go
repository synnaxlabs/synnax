// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apioidc "github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

const callbackURL = "http://127.0.0.1:4242/callback"

// grantAccount registers a code for sub at the fake provider and returns credentials
// that redeem it.
func grantAccount(sub string) auth.OIDCCredentials {
	code := uuid.New().String()
	provider.Grant(code, testutil.Grant{
		Subject:     sub,
		Email:       sub + "@example.com",
		Verifier:    "v",
		Nonce:       "n",
		RedirectURI: callbackURL,
	})
	return auth.OIDCCredentials{
		Provider:    "idp",
		Code:        code,
		Verifier:    "v",
		Nonce:       "n",
		RedirectURI: callbackURL,
	}
}

func linkAccount(ctx context.Context, token, sub string) oidc.Link {
	GinkgoHelper()
	return MustSucceed(linkOIDC(
		authed(ctx, token),
		apioidc.LinkRequest{Credentials: grantAccount(sub)},
	)).Link
}

var _ = Describe("ServiceConfig", func() {
	full := func() apioidc.ServiceConfig {
		return apioidc.ServiceConfig{
			Auth:     &auth.Service{},
			OIDC:     &oidc.Service{},
			Invite:   &invite.Service{},
			Session:  &session.Service{},
			Password: &password.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apioidc.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"auth",
				func(c *apioidc.ServiceConfig) { c.Auth = nil },
				"auth: must be non-nil",
			),
			Entry(
				"oidc",
				func(c *apioidc.ServiceConfig) { c.OIDC = nil },
				"oidc: must be non-nil",
			),
			Entry(
				"invite",
				func(c *apioidc.ServiceConfig) { c.Invite = nil },
				"invite: must be non-nil",
			),
			Entry(
				"session",
				func(c *apioidc.ServiceConfig) { c.Session = nil },
				"session: must be non-nil",
			),
			Entry(
				"password",
				func(c *apioidc.ServiceConfig) { c.Password = nil },
				"password: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apioidc.ServiceConfig{}.Override(cfg)
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.OIDC).To(BeIdenticalTo(cfg.OIDC))
			Expect(merged.Invite).To(BeIdenticalTo(cfg.Invite))
			Expect(merged.Session).To(BeIdenticalTo(cfg.Session))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apioidc.ServiceConfig{})
			Expect(merged.Auth).To(BeIdenticalTo(cfg.Auth))
			Expect(merged.OIDC).To(BeIdenticalTo(cfg.OIDC))
			Expect(merged.Invite).To(BeIdenticalTo(cfg.Invite))
			Expect(merged.Session).To(BeIdenticalTo(cfg.Session))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(apioidc.NewService(apioidc.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("auth: must be non-nil")))
	})
})

var _ = Describe("Disabled OIDC method", func() {
	It("Should refuse to link a provider account", func(ctx SpecContext) {
		other := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(other.Run)
		disabled := newService(MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
			DB: other,
			Authenticators: auth.Authenticators{
				Password: passwordSvc,
			},
		})))
		Expect(disabled.PrepareLink(
			requestCtx(ctx),
			apioidc.LinkRequest{},
		)).Error().To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("OIDC links", func() {
	var (
		bob       user.User
		bobToken  string
		rootToken string
	)
	BeforeEach(func(ctx SpecContext) {
		bob = createUser(ctx, "bob-"+uuid.New().String())
		bobToken = logIn(ctx, passwordProof(bob.Name, "synnax-password"))
		rootToken = logIn(ctx, passwordProof(creds.Username, creds.Password))
	})

	Describe("Link", func() {
		It(
			"Should link the account to the caller so it logs in",
			func(ctx SpecContext) {
				sub := uuid.New().String()
				link := linkAccount(ctx, bobToken, sub)
				Expect(link.User).To(Equal(bob.Key))
				Expect(link.Account).To(Equal(sub))
				Expect(link.Label).To(Equal(sub + "@example.com"))
				session, _ := MustSucceed2(authSvc.LogIn(ctx, auth.Proof{
					Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
				}))
				Expect(session.Subject).To(Equal(bob.ResourceID()))
				Expect(session.Credential).To(Equal(link.Key))
			},
		)
		It("Should refuse an account the provider rejects", func(ctx SpecContext) {
			creds := grantAccount(uuid.New().String())
			creds.Verifier = "wrong"
			Expect(linkOIDC(
				authed(ctx, bobToken),
				apioidc.LinkRequest{Credentials: creds},
			)).Error().To(MatchError(auth.ErrProviderRefused))
		})
		It("Should refuse a caller that is not a user", func(ctx SpecContext) {
			r := rack.Rack{Name: "rack-" + uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackSvc.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
			key := createKey(ctx, r.ResourceID())
			Expect(linkOIDC(
				authed(ctx, logIn(ctx, keyProof(key))),
				apioidc.LinkRequest{Credentials: grantAccount(uuid.New().String())},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(retrieveOIDCLinks(
				authed(ctx, rootToken),
				apioidc.RetrieveRequest{Subjects: []resource.ID{r.ResourceID()}},
			)).To(Equal(apioidc.RetrieveResponse{Links: []oidc.Link{}}))
		})
		It("Should refuse an account linked to another user", func(ctx SpecContext) {
			sub := uuid.New().String()
			linkAccount(ctx, bobToken, sub)
			Expect(linkOIDC(
				authed(ctx, rootToken),
				apioidc.LinkRequest{Credentials: grantAccount(sub)},
			)).Error().To(MatchError(ContainSubstring("provider account is linked to another user")))
		})
		It("Should refuse a second account of one provider", func(ctx SpecContext) {
			linkAccount(ctx, bobToken, uuid.New().String())
			Expect(linkOIDC(
				authed(ctx, bobToken),
				apioidc.LinkRequest{Credentials: grantAccount(uuid.New().String())},
			)).Error().To(MatchError(ContainSubstring("user already has an account of the provider linked")))
		})
	})

	Describe("Retrieve", func() {
		It("Should list the caller's links by default", func(ctx SpecContext) {
			link := linkAccount(ctx, bobToken, uuid.New().String())
			Expect(retrieveOIDCLinks(
				authed(ctx, bobToken),
				apioidc.RetrieveRequest{},
			)).To(Equal(apioidc.RetrieveResponse{Links: []oidc.Link{link}}))
		})
		It(
			"Should return an empty list for a user with no links",
			func(ctx SpecContext) {
				Expect(retrieveOIDCLinks(
					authed(ctx, bobToken),
					apioidc.RetrieveRequest{},
				)).To(Equal(apioidc.RetrieveResponse{Links: []oidc.Link{}}))
			},
		)
		It("Should let the owner list another user's links", func(ctx SpecContext) {
			link := linkAccount(ctx, bobToken, uuid.New().String())
			Expect(retrieveOIDCLinks(
				authed(ctx, rootToken),
				apioidc.RetrieveRequest{Subjects: []resource.ID{bob.ResourceID()}},
			)).To(Equal(apioidc.RetrieveResponse{Links: []oidc.Link{link}}))
		})
		It("Should deny a user listing another user's links", func(ctx SpecContext) {
			Expect(retrieveOIDCLinks(
				authed(ctx, bobToken),
				apioidc.RetrieveRequest{Subjects: []resource.ID{root.ResourceID()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Unlink", func() {
		It("Should remove the link and end its sessions", func(ctx SpecContext) {
			sub := uuid.New().String()
			link := linkAccount(ctx, bobToken, sub)
			linkedToken := logIn(ctx, auth.Proof{
				Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
			})
			Expect(unlinkOIDC(
				authed(ctx, bobToken),
				apioidc.UnlinkRequest{Keys: []oidc.LinkKey{link.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(oidcSvc.NewRetrieve().Where(oidc.MatchKeys(link.Key)).
				Entry(&oidc.Link{}).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(authSvc.Authenticate(ctx, linkedToken)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
		})
		It("Should refuse a login and an invite of a disabled user", func(
			ctx SpecContext,
		) {
			sub := uuid.New().String()
			linkAccount(ctx, bobToken, sub)
			invited := createUser(ctx, "invited-"+uuid.New().String())
			created := MustSucceed(createInvite(
				authed(ctx, rootToken),
				apioidc.CreateInviteRequest{User: invited.Key},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				disable := user.NewSetAction(
					user.SetPayload{Path: []string{"disabled"}, Value: true},
				)
				w := userSvc.NewWriter(tx)
				return errors.Combine(
					w.Apply(ctx, bob.Key, disable),
					w.Apply(ctx, invited.Key, disable),
				)
			})).To(Succeed())
			Expect(authSvc.LogIn(ctx, auth.Proof{
				Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
			})).Error().To(HaveWireType("sy.auth.user_disabled"))
			Expect(redeem(ctx, created.Token, grantAccount(uuid.New().String()))).
				Error().To(HaveWireType("sy.auth.user_disabled"))
		})
		It("Should deny a user removing another user's link", func(ctx SpecContext) {
			alice := createUser(ctx, "alice-"+uuid.New().String())
			link := linkAccount(
				ctx,
				logIn(ctx, passwordProof(alice.Name, "synnax-password")),
				uuid.New().String(),
			)
			Expect(unlinkOIDC(
				authed(ctx, bobToken),
				apioidc.UnlinkRequest{Keys: []oidc.LinkKey{link.Key}},
			)).Error().To(MatchError(access.ErrDenied))
		})
		It("Should ignore unknown keys", func(ctx SpecContext) {
			Expect(unlinkOIDC(
				authed(ctx, bobToken),
				apioidc.UnlinkRequest{Keys: []oidc.LinkKey{uuid.New()}},
			)).Error().ToNot(HaveOccurred())
		})
	})

	Describe("LogOut", func() {
		It("Should end only the sessions of the account", func(ctx SpecContext) {
			sub := uuid.New().String()
			linkAccount(ctx, bobToken, sub)
			linkedToken := logIn(ctx, auth.Proof{
				Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
			})
			Expect(apiSvc.LogOut(ctx, provider.LogoutToken(sub, nil))).To(Succeed())
			Expect(authSvc.Authenticate(ctx, linkedToken)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			Expect(authSvc.Authenticate(ctx, bobToken)).Error().
				ToNot(HaveOccurred())
			logIn(ctx, auth.Proof{
				Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
			})
		})
		It("Should keep the sessions when a token is used again", func(
			ctx SpecContext,
		) {
			sub := uuid.New().String()
			linkAccount(ctx, bobToken, sub)
			token := provider.LogoutToken(sub, nil)
			Expect(apiSvc.LogOut(ctx, token)).To(Succeed())
			linkedToken := logIn(ctx, auth.Proof{
				Variant: auth.OIDCProof{OIDCCredentials: grantAccount(sub)},
			})
			Expect(apiSvc.LogOut(ctx, token)).To(MatchError(validate.ErrValidation))
			Expect(authSvc.Authenticate(ctx, linkedToken)).Error().
				ToNot(HaveOccurred())
		})
	})
})
