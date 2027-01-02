// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-jose/go-jose/v4"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Provider", func() {
	var p *testutil.Provider
	BeforeEach(func() {
		p = testutil.NewProvider()
		DeferCleanup(p.Close)
	})
	post := func(form url.Values) *http.Response {
		GinkgoHelper()
		return MustSucceed(http.Post(
			p.Issuer()+"/token",
			"application/x-www-form-urlencoded",
			strings.NewReader(form.Encode()),
		))
	}
	get := func(path string) *http.Response {
		GinkgoHelper()
		return MustSucceed(http.Get(p.Issuer() + path))
	}
	redeem := func(form url.Values) (int, map[string]any) {
		GinkgoHelper()
		res := post(form)
		data := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		var body map[string]any
		Expect(json.Unmarshal(data, &body)).To(Succeed())
		return res.StatusCode, body
	}
	// claims verifies the ID token of a token response against the provider's
	// published keys and returns its claims.
	claims := func(body map[string]any) map[string]any {
		GinkgoHelper()
		res := get("/keys")
		data := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		var keys jose.JSONWebKeySet
		Expect(json.Unmarshal(data, &keys)).To(Succeed())
		idToken, ok := body["id_token"].(string)
		Expect(ok).To(BeTrue())
		signed := MustSucceed(jose.ParseSignedCompact(
			idToken,
			[]jose.SignatureAlgorithm{jose.RS256},
		))
		key := keys.Key(signed.Signatures[0].Header.KeyID)
		Expect(key).To(HaveLen(1))
		var c map[string]any
		Expect(json.Unmarshal(MustSucceed(signed.Verify(key[0])), &c)).To(Succeed())
		return c
	}
	It("Should issue a logout token with the changed claims", func() {
		token := p.LogoutToken("ada", map[string]any{"aud": "other", "exp": nil})
		Expect(p.KeyReads()).To(BeZero())
		c := claims(map[string]any{"id_token": token})
		Expect(p.KeyReads()).To(Equal(int64(1)))
		Expect(c).To(HaveKeyWithValue("iss", p.Issuer()))
		Expect(c).To(HaveKeyWithValue("sub", "ada"))
		Expect(c).To(HaveKeyWithValue("aud", "other"))
		Expect(c).To(HaveKeyWithValue(
			"events",
			HaveKeyWithValue(testutil.LogoutEvent, BeEmpty()),
		))
		Expect(c).To(HaveKey("jti"))
		Expect(c).ToNot(HaveKey("exp"))
	})
	It("Should serve a discovery document for its issuer", func() {
		res := get("/.well-known/openid-configuration")
		data := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		var doc map[string]any
		Expect(json.Unmarshal(data, &doc)).To(Succeed())
		Expect(doc).To(HaveKeyWithValue("issuer", p.Issuer()))
		Expect(doc).To(HaveKeyWithValue("token_endpoint", p.Issuer()+"/token"))
	})
	It("Should redeem a granted code for an ID token", func() {
		p.Grant("code", testutil.Grant{
			Subject: "ada", Verifier: "v", Nonce: "n",
			RedirectURI: "r",
		})
		status, body := redeem(url.Values{
			"code": {"code"}, "code_verifier": {"v"}, "redirect_uri": {"r"},
		})
		Expect(status).To(Equal(http.StatusOK))
		c := claims(body)
		Expect(c).To(HaveKeyWithValue("iss", p.Issuer()))
		Expect(c).To(HaveKeyWithValue("sub", "ada"))
		Expect(c).To(HaveKeyWithValue("aud", testutil.ClientID))
	})
	It(
		"Should issue the ID token to the audience the grant names",
		func() {
			p.Grant(
				"code",
				testutil.Grant{
					Verifier: "v", Nonce: "n",
					RedirectURI: "r", Audience: "other",
				},
			)
			_, body := redeem(url.Values{
				"code": {"code"}, "code_verifier": {"v"}, "redirect_uri": {"r"},
			})
			Expect(claims(body)).
				To(HaveKeyWithValue("aud", "other"))
		},
	)
	It("Should put only the profile claims the grant sets", func() {
		p.Grant("code", testutil.Grant{
			Email: "ada@example.com", Verifier: "v", Nonce: "n", RedirectURI: "r",
		})
		_, body := redeem(url.Values{
			"code": {"code"}, "code_verifier": {"v"}, "redirect_uri": {"r"},
		})
		c := claims(body)
		Expect(c).To(HaveKeyWithValue("email", "ada@example.com"))
		Expect(c).ToNot(HaveKey("name"))
		Expect(c).ToNot(HaveKey("preferred_username"))
	})
	It("Should leave the ID token out when the grant says so", func() {
		p.Grant(
			"code",
			testutil.Grant{
				Verifier: "v", Nonce: "n",
				RedirectURI: "r", IDTokenOmitted: true,
			},
		)
		_, body := redeem(url.Values{
			"code": {"code"}, "code_verifier": {"v"}, "redirect_uri": {"r"},
		})
		Expect(body).ToNot(HaveKey("id_token"))
	})
	It("Should refuse a code with the wrong verifier", func() {
		p.Grant("code", testutil.Grant{Verifier: "v", Nonce: "n", RedirectURI: "r"})
		status, body := redeem(url.Values{
			"code": {"code"}, "code_verifier": {"x"}, "redirect_uri": {"r"},
		})
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(body).To(HaveKeyWithValue("error", "invalid_grant"))
	})
})
