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
	"io"
	"net/http"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Pictures", func() {
	var (
		svc *oidc.Service
		// fresh is the DB of the service that openWith opened last.
		fresh *gorp.DB
	)
	openWith := func(
		ctx SpecContext,
		p *testutil.Provider,
		cfg oidc.ServiceConfig,
	) *oidc.Service {
		GinkgoHelper()
		fresh = DeferClose(gorp.Wrap(memkv.New()))
		cfg.DB = fresh
		cfg.User, cfg.NewUserRole = openUsers(ctx, cfg.DB)
		if cfg.Providers == nil {
			cfg.Providers = []oidc.Provider{{
				Name: "idp", Issuer: p.Issuer(), ClientID: testutil.ClientID,
				UserCreationEnabled: true,
			}}
		}
		return run(MustOpen(oidc.OpenService(ctx, cfg)))
	}
	// grant returns the credentials of a login that p answers with g.
	grant := func(p *testutil.Provider, g testutil.Grant) auth.OIDCCredentials {
		g.Subject, g.Verifier, g.RedirectURI = "ada", "v", redirect
		g.Nonce = "n"
		code := uuid.New().String()
		p.Grant(code, g)
		return credentials("idp", code, "v")
	}
	// serve serves body at a new path of the provider.
	serve := func(body string) string {
		return provider.Serve(
			"/"+uuid.New().String(),
			func(w http.ResponseWriter, _ *http.Request) {
				MustSucceed(io.WriteString(w, body))
			},
		)
	}

	Describe("DownloadPicture", func() {
		BeforeEach(func(ctx SpecContext) {
			svc = openWith(ctx, provider, oidc.ServiceConfig{})
		})
		download := func(ctx SpecContext, g testutil.Grant) ([]byte, error) {
			GinkgoHelper()
			return MustSucceed(svc.Verify(ctx, grant(provider, g))).DownloadPicture(ctx)
		}
		It("Should read the picture that the ID token names", func(ctx SpecContext) {
			Expect(download(ctx, testutil.Grant{Picture: serve("claim")})).
				To(BeEquivalentTo("claim"))
		})
		It("Should ask userinfo when the ID token names no picture", func(
			ctx SpecContext,
		) {
			Expect(download(ctx, testutil.Grant{UserInfo: map[string]any{
				"sub": "ada", "picture": serve("userinfo"),
			}})).To(BeEquivalentTo("userinfo"))
		})
		It("Should report an account with no picture", func(ctx SpecContext) {
			Expect(download(ctx, testutil.Grant{
				UserInfo: map[string]any{"sub": "ada"},
			})).Error().To(MatchError(oidc.ErrNoPicture))
		})
		It("Should refuse a userinfo answer about another account", func(
			ctx SpecContext,
		) {
			Expect(download(ctx, testutil.Grant{UserInfo: map[string]any{
				"sub": "eve", "picture": serve("eve"),
			}})).Error().To(MatchError(ContainSubstring("about another account")))
		})
		It("Should not call an account with an unknown picture one with none", func(
			ctx SpecContext,
		) {
			p := testutil.NewProvider("userinfo_endpoint")
			DeferCleanup(p.Close)
			other := openWith(ctx, p, oidc.ServiceConfig{})
			account := MustSucceed(other.Verify(ctx, grant(p, testutil.Grant{})))
			Expect(account.DownloadPicture(ctx)).Error().To(SatisfyAll(
				Not(MatchError(oidc.ErrNoPicture)),
				MatchError(ContainSubstring("has no userinfo endpoint")),
			))
		})
		It("Should keep the token out of an error", func(ctx SpecContext) {
			Expect(download(ctx, testutil.Grant{})).Error().To(SatisfyAll(
				MatchError(ContainSubstring("invalid token [token]")),
				Not(MatchError(ContainSubstring(testutil.AccessToken("")))),
			))
		})
		It("Should send the token to the server of the userinfo endpoint", func(
			ctx SpecContext,
		) {
			sent := make(chan string, 1)
			u := provider.Serve(
				"/"+uuid.New().String(),
				func(w http.ResponseWriter, r *http.Request) {
					sent <- r.Header.Get("Authorization")
					MustSucceed(io.WriteString(w, "picture"))
				},
			)
			creds := grant(provider, testutil.Grant{Picture: u})
			account := MustSucceed(svc.Verify(ctx, creds))
			Expect(account.DownloadPicture(ctx)).To(BeEquivalentTo("picture"))
			Eventually(sent).
				Should(Receive(Equal("Bearer " + testutil.AccessToken(creds.Code))))
		})
		It("Should refuse a picture on a private network", func(ctx SpecContext) {
			Expect(download(ctx, testutil.Grant{
				Picture: "https://169.254.169.254/latest/meta-data",
			})).Error().To(MatchError(ContainSubstring("is not a public address")))
		})
		It("Should refuse an answer that is not a success", func(ctx SpecContext) {
			Expect(download(ctx, testutil.Grant{
				Picture: provider.Issuer() + "/missing",
			})).Error().To(MatchError(ContainSubstring("404 Not Found")))
		})
	})

	Describe("CopyPicture", func() {
		type call struct {
			link    oidc.Link
			account oidc.Account
			stored  bool
		}
		var calls []call
		// recording returns a config whose hook records each call, and whether another
		// transaction already saw the link.
		recording := func(ctx SpecContext, disabled bool) oidc.ServiceConfig {
			calls = nil
			return oidc.ServiceConfig{
				Providers: []oidc.Provider{{
					Name:                "idp",
					Issuer:              provider.Issuer(),
					ClientID:            testutil.ClientID,
					UserCreationEnabled: true,
					PicturesDisabled:    disabled,
				}},
				CopyPicture: func(l oidc.Link, a oidc.Account) {
					calls = append(calls, call{
						link: l, account: a,
						stored: MustSucceed(svc.NewRetrieve().
							Where(oidc.MatchKeys(l.Key)).
							Exists(ctx, fresh)),
					})
				},
			}
		}
		It("Should hand over each login once it committed", func(ctx SpecContext) {
			svc = openWith(ctx, provider, recording(ctx, false))
			identity := MustSucceed(svc.Authenticate(
				ctx, proof(grant(provider, testutil.Grant{})),
			))
			Expect(calls).To(HaveLen(1))
			Expect(calls[0].link.Key).To(Equal(identity.Credential))
			Expect(calls[0].account.ID).To(Equal("ada"))
			Expect(calls[0].stored).To(BeTrue())
		})
		It("Should hand over no refused login", func(ctx SpecContext) {
			cfg := recording(ctx, false)
			cfg.Providers[0].UserCreationEnabled = false
			svc = openWith(ctx, provider, cfg)
			Expect(svc.Authenticate(
				ctx, proof(grant(provider, testutil.Grant{})),
			)).Error().To(MatchError(auth.ErrAccountUnlinked))
			Expect(calls).To(BeEmpty())
		})
		It("Should hand over no login of a provider that cannot send a picture", func(
			ctx SpecContext,
		) {
			p := testutil.NewProvider("userinfo_endpoint")
			DeferCleanup(p.Close)
			cfg := recording(ctx, false)
			cfg.Providers[0].Issuer = p.Issuer()
			svc = openWith(ctx, p, cfg)
			MustSucceed(svc.Authenticate(ctx, proof(grant(p, testutil.Grant{}))))
			Expect(calls).To(BeEmpty())
			// The ID token can still name a picture.
			MustSucceed(svc.Authenticate(
				ctx, proof(grant(p, testutil.Grant{Picture: p.Issuer() + "/ada"})),
			))
			Expect(calls).To(HaveLen(1))
		})
		It("Should hand over no login when pictures are off", func(ctx SpecContext) {
			svc = openWith(ctx, provider, recording(ctx, true))
			MustSucceed(svc.Authenticate(
				ctx, proof(grant(provider, testutil.Grant{})),
			))
			Expect(calls).To(BeEmpty())
		})
	})
})
