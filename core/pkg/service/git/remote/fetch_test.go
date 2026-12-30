// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// isDownload reports whether r asks for a pack.
func isDownload(r *http.Request) bool {
	return r.Method == http.MethodPost &&
		strings.HasSuffix(r.URL.Path, "/git-upload-pack")
}

// countDownloads returns a wrapper of a server that counts the packs it sends.
func countDownloads(n *atomic.Int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isDownload(r) {
				n.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func answer(w http.ResponseWriter, body any) {
	GinkgoHelper()
	Expect(json.NewEncoder(w).Encode(body)).To(Succeed())
}

var _ = Describe("Run", func() {
	var (
		e          *env
		repository testutil.Repository
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		repository = testutil.NewRepository()
	})

	// files returns the files of the commit that the main branch of the Core holds.
	files := func(ctx context.Context) (map[string]string, error) {
		r := e.git.NewReader(e.db)
		head, err := r.Head(ctx, "main")
		if err != nil {
			return nil, err
		}
		return r.Files(ctx, head, "")
	}
	remoteHead := func(ctx context.Context, branch string) func() (git.Hash, error) {
		return func() (git.Hash, error) {
			return e.git.NewReader(e.db).RemoteHead(ctx, branch)
		}
	}

	DescribeTable("Should follow a repository",
		func(ctx SpecContext, connect func(context.Context) remote.Remote) {
			repository.Commit(map[string]string{"channels.json": "{}"})
			first := repository.Commit(map[string]string{
				"projects/rig/project.json": `{"name": "Rig"}`,
			})
			r := e.create(ctx, connect(ctx))
			StartRun(e.svc.Run)
			s := e.expectStatus(ctx, r.Key, "Fetched main")
			Expect(s.Variant).To(Equal(status.VariantSuccess))
			Expect(s.Name).To(Equal(r.URL))
			Expect(remoteHead(ctx, "main")()).To(Equal(first))
			Expect(files(ctx)).To(Equal(map[string]string{
				"channels.json":             "{}",
				"projects/rig/project.json": `{"name": "Rig"}`,
			}))

			second := repository.Commit(map[string]string{"channels.json": "[]"})
			e.tick(ctx)
			e.tick(ctx)
			Expect(remoteHead(ctx, "main")()).To(Equal(second))
			Expect(files(ctx)).
				To(HaveKeyWithValue("channels.json", "[]"))
			Expect(MustSucceed(e.git.NewReader(e.db).Retrieve(ctx, second)).Parents).
				To(Equal([]git.Hash{first}))
		},
		Entry("over HTTPS", func(ctx context.Context) remote.Remote {
			return e.viaToken(ctx, repository.ServeHTTPS(nil))
		}),
		Entry("over SSH", func(ctx context.Context) remote.Remote {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			return newRemote(s.Repository(), remote.SSHAuth{
				PrivateKey: e.secret(ctx, string(private)),
				HostKey:    s.HostKey,
			})
		}),
	)

	It("Should fetch at once when a person adds or changes the remote", func(
		ctx SpecContext,
	) {
		main := repository.Commit(map[string]string{"channels.json": "{}"})
		repository.Git(nil, "branch", "stand/3")
		StartRun(e.svc.Run)
		e.tick(ctx)
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		e.expectStatus(ctx, r.Key, "Fetched main")
		Expect(e.apply(ctx, r.Key, set("branch", "stand/3"))).To(Succeed())
		e.expectStatus(ctx, r.Key, "Fetched stand/3")
		Expect(remoteHead(ctx, "stand/3")()).To(Equal(main))
	})

	It("Should download only what is new, once", func(ctx SpecContext) {
		var downloads atomic.Int64
		repository.Commit(map[string]string{"channels.json": "{}"})
		s := repository.ServeHTTPS(countDownloads(&downloads))
		r := e.create(ctx, e.viaToken(ctx, s))
		StartRun(e.svc.Run)
		first := e.expectStatus(ctx, r.Key, "Fetched main")
		e.now.Add(int64(telem.Hour))
		e.tick(ctx)
		e.tick(ctx)
		Expect(downloads.Load()).To(BeEquivalentTo(1))
		Expect(e.lastStatus(ctx, r.Key)).To(Equal(first))
	})

	It("Should follow a branch that someone replaced", func(ctx SpecContext) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		repository.Commit(map[string]string{"channels.json": "[1]"})
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		StartRun(e.svc.Run)
		e.expectStatus(ctx, r.Key, "Fetched main")
		repository.Git(nil, "update-ref", "refs/heads/main", "main~1")
		other := repository.Commit(map[string]string{"channels.json": "[2]"})
		e.tick(ctx)
		e.tick(ctx)
		Expect(remoteHead(ctx, "main")()).To(Equal(other))
		Expect(files(ctx)).To(Equal(map[string]string{"channels.json": "[2]"}))
	})

	It("Should follow a branch back to an older commit", func(ctx SpecContext) {
		older := repository.Commit(map[string]string{"channels.json": "{}"})
		repository.Commit(map[string]string{"channels.json": "[1]"})
		repository.Commit(map[string]string{"channels.json": "[2]"})
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		StartRun(e.svc.Run)
		e.expectStatus(ctx, r.Key, "Fetched main")
		repository.Git(nil, "update-ref", "refs/heads/main", older)
		e.tick(ctx)
		e.tick(ctx)
		Expect(remoteHead(ctx, "main")()).To(Equal(older))
		Expect(files(ctx)).To(Equal(map[string]string{"channels.json": "{}"}))
	})

	It("Should wait for the first commit of a repository", func(ctx SpecContext) {
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		StartRun(e.svc.Run)
		s := e.expectStatus(ctx, r.Key, "Fetched main")
		Expect(s.Description).To(Equal("The repository has no commit yet."))
		Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
		first := repository.Commit(map[string]string{"channels.json": "{}"})
		e.tick(ctx)
		e.tick(ctx)
		Expect(remoteHead(ctx, "main")()).To(Equal(first))
	})

	It("Should store a repository with many files in parts, its commit last", func(
		ctx SpecContext,
	) {
		many := make(map[string]string)
		var commit strings.Builder
		commit.WriteString("commit refs/heads/main\n" +
			"committer Ada <ada@example.com> 0 +0000\ndata 0\n")
		for i := range 1200 {
			name := fmt.Sprintf("site/sensor_%d/channels.json", i)
			many[name] = name
			fmt.Fprintf(
				&commit,
				"M 644 inline %s\ndata %d\n%s\n",
				name,
				len(name),
				name,
			)
		}
		repository.Git(strings.NewReader(commit.String()), "fast-import", "--quiet")
		head := repository.Git(nil, "rev-parse", "main")
		blob := repository.Git(nil, "rev-parse", "main:site/sensor_0/channels.json")
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		// early counts the transactions after which the Core holds a file but not the
		// commit, and broken those after which it holds the commit but not its files.
		var early, broken atomic.Int64
		DeferCleanup(e.db.Observe().OnChange(func(ctx context.Context, _ gorp.Commit) {
			reader := e.git.NewReader(e.db)
			missing, err := reader.Missing(ctx, head, blob)
			if err == nil && slices.Equal(missing, []git.Hash{head}) {
				early.Add(1)
			}
			if err == nil && !slices.Contains(missing, head) {
				_, err = reader.Files(ctx, head, "")
			}
			if err != nil {
				broken.Add(1)
			}
		}))
		StartRun(e.svc.Run)
		e.expectStatus(ctx, r.Key, "Fetched main")
		Expect(files(ctx)).To(Equal(many))
		Expect(early.Load()).To(BeNumerically(">", 0))
		Expect(broken.Load()).To(BeZero())
	})

	It("Should start again when the remote changes during a download", func(
		ctx SpecContext,
	) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		repository.Git(nil, "branch", "stand_3")
		started, release := make(chan struct{}, 1), make(chan struct{})
		s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if isDownload(r) {
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
				}
				next.ServeHTTP(w, r)
			})
		})
		r := e.create(ctx, e.viaToken(ctx, s))
		StartRun(e.svc.Run)
		Eventually(ctx, started).Should(Receive())
		Expect(e.apply(ctx, r.Key, set("branch", "stand_3"))).To(Succeed())
		close(release)
		e.expectStatus(ctx, r.Key, "Fetched stand_3")
		Expect(remoteHead(ctx, "main")()).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should write no status for a remote that a person deletes", func(
		ctx SpecContext,
	) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		started, release := make(chan struct{}, 1), make(chan struct{})
		s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if isDownload(r) {
					started <- struct{}{}
					<-release
				}
				next.ServeHTTP(w, r)
			})
		})
		r := e.create(ctx, e.viaToken(ctx, s))
		StartRun(e.svc.Run)
		Eventually(ctx, started).Should(Receive())
		Expect(e.write(ctx, func(w remote.Writer) error {
			return w.Delete(ctx, r.Key)
		})).To(Succeed())
		close(release)
		e.tick(ctx)
		e.tick(ctx)
		Expect(e.lastStatus(ctx, r.Key)).Error().To(MatchError(query.ErrNotFound))
		Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
	})

	It("Should stop during a download and leave the status", func(ctx SpecContext) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		started := make(chan struct{}, 1)
		s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if isDownload(r) {
					started <- struct{}{}
					testutil.Stall(r)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		r := e.create(ctx, e.viaToken(ctx, s))
		stop := StartRun(e.svc.Run)
		Eventually(ctx, started).Should(Receive())
		stop()
		Expect(e.lastStatus(ctx, r.Key)).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should not move the branch when the host leaves out an object",
		func(ctx SpecContext, sent func(head string) []string, description string) {
			first := repository.Commit(map[string]string{"channels.json": "{}"})
			var revisions atomic.Pointer[[]string]
			r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(
				func(next http.Handler) http.Handler {
					return http.HandlerFunc(
						func(w http.ResponseWriter, r *http.Request) {
							held := revisions.Load()
							if held == nil || !isDownload(r) {
								next.ServeHTTP(w, r)
								return
							}
							MustSucceed(io.Copy(io.Discard, r.Body))
							data := MustSucceed(io.ReadAll(repository.Pack(*held...)))
							MustSucceed(fmt.Fprintf(
								w, "0008NAK\n%04x\x01%s0000", len(data)+5, data,
							))
						},
					)
				},
			)))
			StartRun(e.svc.Run)
			e.expectStatus(ctx, r.Key, "Fetched main")

			second := repository.Commit(map[string]string{
				"projects/rig/project.json": `{"name": "Rig"}`,
			})
			revisions.Store(new(sent(second)))
			e.tick(ctx)
			Expect(e.expectStatus(ctx, r.Key, "Failed to fetch main").Description).
				To(ContainSubstring(description))
			Expect(remoteHead(ctx, "main")()).To(Equal(first))
			Expect(files(ctx)).
				To(Equal(map[string]string{"channels.json": "{}"}))

			revisions.Store(nil)
			e.tick(ctx)
			e.tick(ctx)
			Expect(remoteHead(ctx, "main")()).To(Equal(second))
			Expect(files(ctx)).To(HaveLen(2))
		},
		Entry("a file", func(head string) []string {
			return []string{head, "^" + head + ":projects/rig/project.json"}
		}, "the host left out the object"),
		Entry("a folder", func(head string) []string {
			return []string{head, "^" + head + ":projects/rig"}
		}, "the host left out the object"),
		Entry("the commit", func(head string) []string {
			return []string{head + "^{tree}"}
		}, "not found"),
	)

	Describe("A repository that is too large", func() {
		It("Should keep nothing of it and download it once", func(ctx SpecContext) {
			var downloads atomic.Int64
			repository.Commit(map[string]string{
				"video.bin": strings.Repeat("a", 10_000_001),
			})
			s := repository.ServeHTTPS(countDownloads(&downloads))
			r := e.create(ctx, e.viaToken(ctx, s))
			StartRun(e.svc.Run)
			st := e.expectStatus(ctx, r.Key, "Failed to fetch main")
			Expect(st.Description).To(ContainSubstring("is too large for the Core"))
			e.tick(ctx)
			e.tick(ctx)
			Expect(downloads.Load()).To(BeEquivalentTo(1))
			Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())

			// A smaller repository in its place comes in.
			repository.Git(nil, "update-ref", "-d", "refs/heads/main")
			next := repository.Commit(map[string]string{"video.bin": "a"})
			e.tick(ctx)
			e.tick(ctx)
			Expect(remoteHead(ctx, "main")()).To(Equal(next))
		})

		It("Should stop a download at its limit", func(ctx SpecContext) {
			limited := openEnv(ctx, remote.ServiceConfig{MaxDownload: 100 * telem.Byte})
			repository.Commit(map[string]string{"channels.json": "{}"})
			r := limited.create(
				ctx,
				limited.viaToken(ctx, repository.ServeHTTPS(nil)),
			)
			StartRun(limited.svc.Run)
			Expect(
				limited.expectStatus(ctx, r.Key, "Failed to fetch main").Description,
			).
				To(ContainSubstring("is too large for the Core"))
		})
	})

	DescribeTable("Should say why a fetch failed and what to do",
		func(
			ctx SpecContext,
			connect func(ctx context.Context) remote.Remote,
			description string,
		) {
			repository.Commit(map[string]string{"channels.json": "{}"})
			r := e.create(ctx, connect(ctx))
			StartRun(e.svc.Run)
			s := e.expectStatus(ctx, r.Key, "Failed to fetch "+r.Branch)
			Expect(s.Variant).To(Equal(status.VariantError))
			Expect(s.Name).To(Equal(r.URL))
			Expect(s.Description).To(ContainSubstring(description))
			Expect(s.Description).To(ContainSubstring("The error was: "))
			Expect(s.Description).ToNot(ContainSubstring(testutil.Password))
			Expect(e.git.NewReader(e.db).Heads(ctx)).To(BeEmpty())
		},
		Entry("a refused token", func(ctx context.Context) remote.Remote {
			r := e.viaToken(ctx, repository.ServeHTTPS(nil))
			auth := tokenOf(r)
			auth.Token = e.secret(ctx, "wrong")
			r.Auth.Variant = auth
			return r
		}, "The host refused the credential."),
		Entry("no repository", func(ctx context.Context) remote.Remote {
			s := repository.ServeHTTPS(nil)
			r := e.viaToken(ctx, s)
			r.URL = s.URL + "/fridge/other.git"
			return r
		}, "The host found no repository at this address."),
		Entry("no branch", func(ctx context.Context) remote.Remote {
			r := e.viaToken(ctx, repository.ServeHTTPS(nil))
			r.Branch = "stand_3"
			return r
		}, "The repository does not have this branch."),
		Entry("a branch that moves back during the fetch", func(
			ctx context.Context,
		) remote.Remote {
			first := repository.Git(nil, "rev-parse", "main")
			repository.Commit(map[string]string{"channels.json": "[]"})
			return e.viaToken(ctx, repository.ServeHTTPS(
				func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(
						w http.ResponseWriter,
						r *http.Request,
					) {
						if isDownload(r) {
							repository.Git(nil, "update-ref", "refs/heads/main", first)
						}
						next.ServeHTTP(w, r)
					})
				},
			))
		}, "The Core tries again on its own."),
		Entry("another host key", func(ctx context.Context) remote.Remote {
			private, public := testutil.NewKeyPair()
			_, other := testutil.NewKeyPair()
			return newRemote(
				repository.ServeSSH(public, nil).Repository(),
				remote.SSHAuth{
					PrivateKey: e.secret(ctx, string(private)),
					HostKey:    other,
				},
			)
		}, "The host has another key than the one on the remote."),
		Entry("a redirect to another host", func(ctx context.Context) remote.Remote {
			return e.viaToken(ctx, repository.ServeHTTPS(
				func(http.Handler) http.Handler {
					return http.RedirectHandler(
						"https://git.example.com/fridge.git",
						http.StatusMovedPermanently,
					)
				},
			))
		}, "The host sent the Core to another address."),
		Entry("a host that needs more of the protocol", func(
			ctx context.Context,
		) remote.Remote {
			return e.viaToken(ctx, repository.ServeHTTPS(
				func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(
						w http.ResponseWriter,
						r *http.Request,
					) {
						if isDownload(r) {
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						next.ServeHTTP(w, r)
					})
				},
			))
		}, "Synnax can fetch from GitHub, GitLab, and Bitbucket Cloud."),
		Entry("a certificate that it does not trust", func(
			ctx context.Context,
		) remote.Remote {
			r := e.viaToken(ctx, repository.ServeHTTPS(nil))
			auth := tokenOf(r)
			auth.TLS = systemRoots
			r.Auth.Variant = auth
			return r
		}, "The Core does not trust the certificate of the host."),
	)

	It("Should say that a host does not answer", func(ctx SpecContext) {
		quick := openEnv(ctx, remote.ServiceConfig{Silence: 100 * time.Millisecond})
		s := repository.ServeHTTPS(func(http.Handler) http.Handler {
			return http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				testutil.Stall(r)
			})
		})
		r := quick.create(ctx, quick.viaToken(ctx, s))
		StartRun(quick.svc.Run)
		Expect(quick.expectStatus(ctx, r.Key, "Failed to fetch main").Description).
			To(ContainSubstring("The host does not answer."))
	})

	It("Should keep the time at which a failure started", func(ctx SpecContext) {
		r := e.viaToken(ctx, repository.ServeHTTPS(nil))
		auth := tokenOf(r)
		auth.Token = e.secret(ctx, "wrong")
		r.Auth.Variant = auth
		r = e.create(ctx, r)
		StartRun(e.svc.Run)
		first := e.expectStatus(ctx, r.Key, "Failed to fetch main")
		e.now.Add(int64(telem.Hour))
		e.tick(ctx)
		e.tick(ctx)
		Expect(e.lastStatus(ctx, r.Key)).To(Equal(first))
	})

	It("Should end an error status when the fetch works again", func(ctx SpecContext) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		r := e.viaToken(ctx, repository.ServeHTTPS(nil))
		auth := tokenOf(r)
		right := auth.Token
		auth.Token = e.secret(ctx, "wrong")
		r.Auth.Variant = auth
		r = e.create(ctx, r)
		StartRun(e.svc.Run)
		failed := e.expectStatus(ctx, r.Key, "Failed to fetch main")
		Expect(e.apply(ctx, r.Key, remote.NewSetAction(remote.SetPayload{
			Path:  []string{"auth", "token"},
			Value: right,
		}))).To(Succeed())
		Expect(e.expectStatus(ctx, r.Key, "Fetched main").Key).To(Equal(failed.Key))
	})

	Describe("A GitHub App", func() {
		var (
			tokens atomic.Int64
			// refused is the count of the token that GitHub ended early.
			refused atomic.Int64
		)
		BeforeEach(func() {
			tokens.Store(0)
			refused.Store(0)
			repository.Commit(map[string]string{"channels.json": "{}"})
		})
		connect := func(ctx context.Context) remote.Remote {
			GinkgoHelper()
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				mux := http.NewServeMux()
				mux.HandleFunc("GET /api/v3/repos/fridge/rig/installation", func(
					w http.ResponseWriter, _ *http.Request,
				) {
					defer GinkgoRecover()
					answer(w, map[string]any{"id": 42})
				})
				mux.HandleFunc("POST /api/v3/app/installations/42/access_tokens", func(
					w http.ResponseWriter, _ *http.Request,
				) {
					defer GinkgoRecover()
					tokens.Add(1)
					answer(w, map[string]any{
						"token": testutil.Password,
						"expires_at": telem.TimeStamp(e.now.Load()).
							Add(telem.Hour).
							Time(),
					})
				})
				mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
					name, token, _ := r.BasicAuth()
					if name == "x-access-token" && tokens.Load() != refused.Load() {
						r.SetBasicAuth(testutil.Username, token)
					}
					next.ServeHTTP(w, r)
				})
				return mux
			})
			key := MustSucceed(rsa.GenerateKey(rand.Reader, 2048))
			return newRemote(s.Repository(), remote.GithubAppAuth{
				TLS:      e.trust(ctx, s),
				ClientID: "Iv23fridge",
				PrivateKey: e.secret(ctx, string(pem.EncodeToMemory(
					MustSucceed(xpem.FromPrivateKey(key)),
				))),
			})
		}

		It("Should ask for a new token before the last one ends", func(
			ctx SpecContext,
		) {
			r := e.create(ctx, connect(ctx))
			StartRun(e.svc.Run)
			e.expectStatus(ctx, r.Key, "Fetched main")
			e.tick(ctx)
			e.tick(ctx)
			Expect(tokens.Load()).To(BeEquivalentTo(1))
			e.now.Add(int64(56 * telem.Minute))
			e.tick(ctx)
			e.tick(ctx)
			Expect(tokens.Load()).To(BeEquivalentTo(2))
		})

		It("Should ask for a new token when GitHub ends one early", func(
			ctx SpecContext,
		) {
			r := e.create(ctx, connect(ctx))
			StartRun(e.svc.Run)
			e.expectStatus(ctx, r.Key, "Fetched main")
			refused.Store(1)
			e.tick(ctx)
			e.expectStatus(ctx, r.Key, "Failed to fetch main")
			e.tick(ctx)
			e.expectStatus(ctx, r.Key, "Fetched main")
			Expect(tokens.Load()).To(BeEquivalentTo(2))
		})
	})

	Describe("A GitLab token", func() {
		var (
			asked   atomic.Int64
			expires atomic.Value
		)
		BeforeEach(func() {
			asked.Store(0)
			expires.Store("2027-01-20")
			repository.Commit(map[string]string{"channels.json": "{}"})
		})
		connect := func(ctx context.Context, status int) remote.Remote {
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				mux := http.NewServeMux()
				mux.HandleFunc("GET /api/v4/personal_access_tokens/self", func(
					w http.ResponseWriter, _ *http.Request,
				) {
					defer GinkgoRecover()
					asked.Add(1)
					w.WriteHeader(status)
					answer(w, map[string]any{"expires_at": expires.Load()})
				})
				mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
					if name, token, _ := r.BasicAuth(); name == "oauth2" {
						r.SetBasicAuth(testutil.Username, token)
					}
					next.ServeHTTP(w, r)
				})
				return mux
			})
			return newRemote(s.Repository(), remote.GitlabTokenAuth{
				TLS:   e.trust(ctx, s),
				Token: e.secret(ctx, testutil.Password),
			})
		}

		It("Should warn 30 days before it expires", func(ctx SpecContext) {
			r := e.create(ctx, connect(ctx, http.StatusOK))
			StartRun(e.svc.Run)
			s := e.expectStatus(ctx, r.Key, "Access token expires soon")
			Expect(s.Variant).To(Equal(status.VariantWarning))
			Expect(s.Description).To(ContainSubstring("January 20, 2027"))
			head := repository.Commit(map[string]string{"channels.json": "[]"})
			expires.Store("2028-01-20")
			e.now.Add(int64(telem.Hour))
			e.tick(ctx)
			e.expectStatus(ctx, r.Key, "Fetched main")
			Expect(remoteHead(ctx, "main")()).To(Equal(head))
			Expect(asked.Load()).To(BeEquivalentTo(2))
		})

		It("Should ask once in an hour", func(ctx SpecContext) {
			expires.Store("2028-01-20")
			r := e.create(ctx, connect(ctx, http.StatusOK))
			StartRun(e.svc.Run)
			e.expectStatus(ctx, r.Key, "Fetched main")
			e.now.Add(int64(59 * telem.Minute))
			e.tick(ctx)
			e.tick(ctx)
			Expect(asked.Load()).To(BeEquivalentTo(1))
		})

		It("Should fetch from a host that does not say when it expires", func(
			ctx SpecContext,
		) {
			r := e.create(ctx, connect(ctx, http.StatusForbidden))
			StartRun(e.svc.Run)
			Expect(e.expectStatus(ctx, r.Key, "Fetched main").Variant).
				To(Equal(status.VariantSuccess))
		})
	})

	It("Should keep a commit of the Core that the remote lacks", func(
		ctx SpecContext,
	) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		r := e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(nil)))
		StartRun(e.svc.Run)
		e.expectStatus(ctx, r.Key, "Fetched main")
		var own git.Hash
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			own, err = e.git.NewWriter(tx).Commit(ctx, "main", git.Change{
				Author:  git.Author{Name: "Ana Ruiz"},
				Message: "Rename the pump",
				Files:   map[string]string{"channels.json": "[1]"},
			})
			return err
		})).To(Succeed())
		next := repository.Commit(map[string]string{"channels.json": "[2]"})
		e.tick(ctx)
		e.tick(ctx)
		Expect(remoteHead(ctx, "main")()).To(Equal(next))
		Expect(e.git.NewReader(e.db).Head(ctx, "main")).To(Equal(own))
	})
})
