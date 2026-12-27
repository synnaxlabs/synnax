// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	stdpem "encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/x/encoding/pem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// serveAPI serves mux until the spec ends and returns the address of a repository on
// that host, with a client that trusts it.
func serveAPI(mux *http.ServeMux) (*url.URL, *http.Client) {
	GinkgoHelper()
	s := httptest.NewTLSServer(mux)
	DeferCleanup(s.Close)
	served := testutil.HTTPS{Server: s}
	return served.Repository(), newClient(served, patience)
}

func answer(w http.ResponseWriter, status int, body any) {
	GinkgoHelper()
	w.WriteHeader(status)
	Expect(json.NewEncoder(w).Encode(body)).To(Succeed())
}

var _ = Describe("API", func() {
	Describe("App", func() {
		var (
			key  = MustSucceed(rsa.GenerateKey(rand.Reader, 2048))
			text = stdpem.EncodeToMemory(MustSucceed(pem.FromPrivateKey(key)))
			app  = host.App{ClientID: "Iv23fridge", PrivateKey: text}
			now  = time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)
			end  = now.Add(time.Hour)
		)

		It("Should get a token for one repository, to read it", func(ctx SpecContext) {
			mux := http.NewServeMux()
			check := func(r *http.Request) {
				GinkgoHelper()
				token := MustSucceed(jwt.ParseSigned(
					r.Header.Get("Authorization")[len("Bearer "):],
					[]jose.SignatureAlgorithm{jose.RS256},
				))
				var claims jwt.Claims
				Expect(token.Claims(key.Public(), &claims)).To(Succeed())
				Expect(claims.Issuer).To(Equal("Iv23fridge"))
				Expect(
					claims.IssuedAt.Time(),
				).To(BeTemporally("==", now.Add(-time.Minute)))
				Expect(
					claims.Expiry.Time(),
				).To(BeTemporally("<=", now.Add(10*time.Minute)))
			}
			mux.HandleFunc("GET /api/v3/repos/fridge/rig/installation", func(
				w http.ResponseWriter, r *http.Request,
			) {
				defer GinkgoRecover()
				check(r)
				answer(w, http.StatusOK, map[string]any{"id": 42})
			})
			mux.HandleFunc("POST /api/v3/app/installations/42/access_tokens", func(
				w http.ResponseWriter, r *http.Request,
			) {
				defer GinkgoRecover()
				check(r)
				var body any
				Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
				Expect(body).To(Equal(map[string]any{
					"repositories": []any{"rig"},
					"permissions":  map[string]any{"contents": "read"},
				}))
				answer(w, http.StatusCreated, map[string]any{
					"token": "ghs_fridge", "expires_at": end,
				})
			})
			repository, client := serveAPI(mux)
			Expect(app.Token(ctx, client, repository, now)).To(Equal(host.Token{
				Password: host.Password{
					Username: "x-access-token", Password: "ghs_fridge",
				},
				Expires: end,
			}))
		})

		DescribeTable("Should tell why GitHub gives no token",
			func(ctx SpecContext, status int, reason error) {
				mux := http.NewServeMux()
				mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(status)
				})
				repository, client := serveAPI(mux)
				Expect(app.Token(ctx, client, repository, now)).Error().To(SatisfyAll(
					MatchError(reason),
					MatchError(ContainSubstring("GitHub App on fridge/rig")),
				))
			},
			Entry("a refused key", http.StatusUnauthorized, host.ErrCredential),
			Entry("no installation", http.StatusNotFound, host.ErrRepository),
		)

		It("Should name an answer that it does not know", func(ctx SpecContext) {
			mux := http.NewServeMux()
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
			})
			repository, client := serveAPI(mux)
			Expect(app.Token(ctx, client, repository, now)).Error().
				To(MatchError(ContainSubstring("answered 502 Bad Gateway")))
		})

		DescribeTable("Should refuse a private key that no App has",
			func(ctx SpecContext, private string) {
				repository, client := serveAPI(http.NewServeMux())
				app := host.App{ClientID: "Iv23fridge", PrivateKey: []byte(private)}
				Expect(app.Token(ctx, client, repository, now)).Error().To(SatisfyAll(
					MatchError(host.ErrCredential),
					MatchError(Not(ContainSubstring("correct-horse"))),
				))
			},
			Entry("no PEM", "correct-horse"),
			Entry("PEM of no key",
				"-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"),
		)
	})

	Describe("ParseGitHubPath", func() {
		DescribeTable("Should give the owner and the name",
			func(path string) {
				owner, name, err := host.ParseGitHubPath(path)
				Expect(err).ToNot(HaveOccurred())
				Expect(owner).To(Equal("fridge"))
				Expect(name).To(Equal("rig"))
			},
			Entry("with .git", "/fridge/rig.git"),
			Entry("without .git", "/fridge/rig"),
			Entry("with a slash at the end", "/fridge/rig/"),
		)

		DescribeTable("Should refuse a path of another form",
			func(path string) {
				Expect(host.ParseGitHubPath(path)).Error().
					To(MatchError(validate.ErrValidation))
			},
			Entry("no path", ""),
			Entry("only an owner", "/fridge"),
			Entry("a folder too many", "/fridge/stands/rig.git"),
			Entry("no name", "/fridge/.git"),
		)
	})

	Describe("GitLabExpiry", func() {
		DescribeTable("Should give the end of the token",
			func(ctx SpecContext, body map[string]any, expires time.Time) {
				mux := http.NewServeMux()
				mux.HandleFunc("GET /api/v4/personal_access_tokens/self", func(
					w http.ResponseWriter, r *http.Request,
				) {
					defer GinkgoRecover()
					Expect(r.Header.Get("PRIVATE-TOKEN")).To(Equal("glpat-fridge"))
					answer(w, http.StatusOK, body)
				})
				repository, client := serveAPI(mux)
				Expect(host.GitLabExpiry(ctx, client, repository, "glpat-fridge")).
					To(Equal(expires))
			},
			Entry("a date", map[string]any{"expires_at": "2027-01-20"},
				time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)),
			Entry("no end", map[string]any{"expires_at": nil}, time.Time{}),
		)

		It("Should tell a refused token, without the token", func(ctx SpecContext) {
			mux := http.NewServeMux()
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			})
			repository, client := serveAPI(mux)
			Expect(host.GitLabExpiry(ctx, client, repository, "glpat-fridge")).
				Error().To(SatisfyAll(
				MatchError(host.ErrCredential),
				MatchError(Not(ContainSubstring("glpat-fridge"))),
			))
		})
	})
})
