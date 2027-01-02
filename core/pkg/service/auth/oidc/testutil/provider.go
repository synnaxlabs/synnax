// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil runs a fake OpenID Connect provider for specs.
package testutil

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/go-jose/go-jose/v4"
	"github.com/samber/lo"
)

// ClientID is the client ID the fake provider issues ID tokens to.
const ClientID = "synnax"

// Grant is what the fake provider issues for one authorization code.
type Grant struct {
	// Subject is the ID token's `sub` claim.
	Subject string
	// Name is the ID token's `name` claim. Empty leaves it out.
	Name string
	// Email is the ID token's `email` claim. Empty leaves it out.
	Email string
	// PreferredUsername is the ID token's `preferred_username` claim. Empty leaves it
	// out.
	PreferredUsername string
	// Picture is the ID token's `picture` claim. Empty leaves it out.
	Picture string
	// UserInfo is the answer of the userinfo endpoint to the grant's access token. Nil
	// answers with an error that repeats the token.
	UserInfo map[string]any
	// Verifier is the PKCE code verifier the token request must present.
	Verifier string
	// Nonce is the ID token's `nonce` claim. Empty leaves it out.
	Nonce string
	// RedirectURI is the redirect URI the token request must present.
	RedirectURI string
	// Audience overrides the ID token's audience. Empty means [ClientID].
	Audience string
	// IDTokenOmitted leaves the ID token out of the token response.
	IDTokenOmitted bool
}

// Provider is an OpenID Connect provider that signs ID tokens with its own key and
// redeems the codes a spec grants. It serves plain HTTP and closes every connection
// after one request, so it leaves no idle goroutines behind.
type Provider struct {
	server *httptest.Server
	mux    *http.ServeMux
	key    *rsa.PrivateKey
	// omitted are the fields that the discovery document leaves out.
	omitted []string
	// keyReads counts the reads of the signing keys.
	keyReads atomic.Int64
	mu       sync.Mutex
	grants   map[string]Grant
}

// NewProvider starts a Provider whose discovery document leaves out the omitted fields.
// Close it when done.
func NewProvider(omitted ...string) *Provider {
	p := &Provider{
		mux:     http.NewServeMux(),
		key:     lo.Must(rsa.GenerateKey(rand.Reader, 2048)),
		omitted: omitted,
		grants:  make(map[string]Grant),
	}
	p.mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	p.mux.HandleFunc("GET /keys", p.keys)
	p.mux.HandleFunc("POST /token", p.token)
	p.mux.HandleFunc("GET /userinfo", p.userInfo)
	p.server = httptest.NewUnstartedServer(p.mux)
	p.server.Config.SetKeepAlivesEnabled(false)
	p.server.Start()
	return p
}

// Issuer returns the provider's issuer URL.
func (p *Provider) Issuer() string { return p.server.URL }

// Grant registers code so that the token endpoint redeems it for g.
func (p *Provider) Grant(code string, g Grant) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.grants[code] = g
}

// Serve answers GET requests at path, such as one for a picture, with handler, and
// returns the URL. A path takes one handler.
func (p *Provider) Serve(path string, handler http.HandlerFunc) string {
	p.mux.HandleFunc("GET "+path, handler)
	return p.Issuer() + path
}

// AccessToken returns the access token that the provider issues for code.
func AccessToken(code string) string { return "access-" + code }

// KeyReads returns how often the signing keys were read.
func (p *Provider) KeyReads() int64 { return p.keyReads.Load() }

// Close stops the provider.
func (p *Provider) Close() { p.server.Close() }

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, lo.OmitByKeys(map[string]any{
		"issuer":                                p.Issuer(),
		"authorization_endpoint":                p.Issuer() + "/authorize",
		"token_endpoint":                        p.Issuer() + "/token",
		"userinfo_endpoint":                     p.Issuer() + "/userinfo",
		"jwks_uri":                              p.Issuer() + "/keys",
		"id_token_signing_alg_values_supported": []string{string(jose.RS256)},
	}, p.omitted))
}

func (p *Provider) userInfo(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	p.mu.Lock()
	g := p.grants[strings.TrimPrefix(token, AccessToken(""))]
	p.mu.Unlock()
	if g.UserInfo == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "invalid token " + token,
		})
		return
	}
	writeJSON(w, http.StatusOK, g.UserInfo)
}

func (p *Provider) keys(w http.ResponseWriter, _ *http.Request) {
	p.keyReads.Add(1)
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key:       &p.key.PublicKey,
		KeyID:     "key",
		Algorithm: string(jose.RS256),
		Use:       "sig",
	}}})
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	g, ok := p.grants[r.PostFormValue("code")]
	p.mu.Unlock()
	if !ok ||
		g.Verifier != r.PostFormValue("code_verifier") ||
		g.RedirectURI != r.PostFormValue("redirect_uri") {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":             "invalid_grant",
			"error_description": "bad code " + r.PostFormValue("code"),
		})
		return
	}
	res := map[string]any{
		"access_token": AccessToken(r.PostFormValue("code")),
		"token_type":   "Bearer",
	}
	if !g.IDTokenOmitted {
		res["id_token"] = p.sign(g)
	}
	writeJSON(w, http.StatusOK, res)
}

func (p *Provider) sign(g Grant) string {
	audience := g.Audience
	if audience == "" {
		audience = ClientID
	}
	now := time.Now()
	claims := map[string]any{
		"iss": p.Issuer(),
		"sub": g.Subject,
		"aud": audience,
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	}
	for k, v := range map[string]string{
		"nonce":              g.Nonce,
		"name":               g.Name,
		"email":              g.Email,
		"preferred_username": g.PreferredUsername,
		"picture":            g.Picture,
	} {
		if v != "" {
			claims[k] = v
		}
	}
	return p.signClaims(claims)
}

// LogoutEvent is the event that each logout token names.
const LogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// LogoutToken returns a logout token for the account subject that a Core accepts once.
// Each entry of changes replaces a claim, or leaves it out when nil.
func (p *Provider) LogoutToken(subject string, changes map[string]any) string {
	now := time.Now()
	claims := map[string]any{
		"iss":    p.Issuer(),
		"sub":    subject,
		"aud":    ClientID,
		"iat":    now.Unix(),
		"exp":    now.Add(2 * time.Minute).Unix(),
		"jti":    uuid.New().String(),
		"events": map[string]any{LogoutEvent: map[string]any{}},
	}
	for k, v := range changes {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	return p.signClaims(claims)
}

// signClaims returns a JWT with the claims, signed with the key of the provider.
func (p *Provider) signClaims(claims map[string]any) string {
	signer := lo.Must(jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: p.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "key"),
	))
	payload := lo.Must(json.Marshal(claims))
	return lo.Must(lo.Must(signer.Sign(payload)).CompactSerialize())
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// a broken response fails the spec that reads it
	if err := json.NewEncoder(w).Encode(v); err != nil {
		panic(err)
	}
}
