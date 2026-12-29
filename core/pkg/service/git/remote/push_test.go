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
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/crypto/ssh"
)

// isPush reports whether r sends commits, and not only asks for the branches.
func isPush(r *http.Request) bool {
	return r.Method == http.MethodPost &&
		strings.HasSuffix(r.URL.Path, "/git-receive-pack")
}

// asksToPush reports whether r asks for the branches before a push.
func asksToPush(r *http.Request) bool {
	return r.URL.Query().Get("service") == "git-receive-pack"
}

var _ = Describe("Push", func() {
	const refuseMain = `while read -r old new ref; do
if [ "$ref" = refs/heads/main ]; then echo "GH006: Protected branch."; exit 1; fi
done`
	var (
		e          *env
		repository testutil.Repository
		// first is the commit that both sides hold at the start.
		first git.Hash
		// taken are the pushes that were recorded.
		taken []remote.Taken
		// before can change what happens before a request to the host.
		before func(*http.Request)
		// afterPush happens once, after the host took a push and before it answers.
		afterPush atomic.Pointer[func()]
		author    = git.Author{Name: "Ana Ruiz", Email: "ana@synnax.local"}
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		repository = testutil.NewRepository()
		taken = nil
		before = func(*http.Request) {}
		afterPush.Store(nil)
	})

	serve := func() testutil.HTTPS {
		GinkgoHelper()
		return repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				before(r)
				next.ServeHTTP(w, r)
				if !isPush(r) {
					return
				}
				if f := afterPush.Swap(nil); f != nil {
					(*f)()
				}
			})
		})
	}
	onPushed := func(f func()) { afterPush.Store(&f) }
	push := func(ctx context.Context) (remote.Push, error) {
		return e.svc.Push(ctx, author, func(
			_ context.Context, _ gorp.Tx, t remote.Taken,
		) error {
			taken = append(taken, t)
			return nil
		})
	}
	commit := func(ctx context.Context, files map[string]string) (own git.Hash) {
		GinkgoHelper()
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			own, err = e.git.NewWriter(tx).Commit(ctx, "main", git.Change{
				Author: author, Message: "Rename the pump", Files: files,
			})
			return err
		})).To(Succeed())
		return own
	}
	own := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		return MustSucceed(e.git.NewReader(e.db).Head(ctx, "main"))
	}
	followed := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		return MustSucceed(e.git.NewReader(e.db).RemoteHead(ctx, "main"))
	}
	onHost := func(revision string) git.Hash {
		GinkgoHelper()
		return repository.Git(nil, "rev-parse", revision)
	}
	// start makes both sides hold first.
	start := func(ctx context.Context) remote.Remote {
		GinkgoHelper()
		first = repository.Commit(map[string]string{
			"channels.json":             "{}",
			"projects/rig/project.json": `{"name": "Rig"}`,
		})
		r := e.create(ctx, e.viaToken(ctx, serve()))
		Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
		Expect(own(ctx)).To(Equal(first))
		return r
	}

	// viaSSHWith uses a server with answer, which is that of
	// testutil.Repository.ServeSSH.
	viaSSHWith := func(
		ctx context.Context,
		answer func(command string, c ssh.Channel) bool,
	) remote.Remote {
		GinkgoHelper()
		private, public := testutil.NewKeyPair()
		s := repository.ServeSSH(public, answer)
		return newRemote(s.Repository(), remote.SSHAuth{
			PrivateKey: e.secret(ctx, string(private)),
			HostKey:    s.HostKey,
		})
	}
	viaSSH := func(ctx context.Context) remote.Remote {
		GinkgoHelper()
		return viaSSHWith(ctx, nil)
	}

	DescribeTable("Should push the commits of the Core",
		func(ctx SpecContext, connect func(context.Context) remote.Remote) {
			first = repository.Commit(map[string]string{"channels.json": "{}"})
			r := connect(ctx)
			r.Folder = "synnax"
			e.create(ctx, r)
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
			commit(ctx, map[string]string{"channels.json": "[1]"})
			to := commit(ctx, map[string]string{"channels.json": "[2]"})
			Expect(push(ctx)).
				To(Equal(remote.Push{Variant: remote.PushedPush{Commit: to}}))
			Expect(taken).To(Equal([]remote.Taken{
				{From: first, To: to, Folder: "synnax"},
			}))
			Expect(onHost("main")).To(Equal(to))
			Expect(onHost("main~2")).To(Equal(first))
			Expect(repository.Git(nil, "show", "main:channels.json")).To(Equal("[2]"))
			repository.Git(nil, "fsck", "--strict")
			Expect(followed(ctx)).To(Equal(to))
			Expect(own(ctx)).To(Equal(to))
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
			Expect(taken).To(HaveLen(1))
		},
		Entry("over HTTPS", func(ctx context.Context) remote.Remote {
			return e.viaToken(ctx, serve())
		}),
		Entry("over SSH", viaSSH),
	)

	It("Should make the first commit of a repository", func(ctx SpecContext) {
		e.create(ctx, e.viaToken(ctx, serve()))
		Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
		to := commit(ctx, map[string]string{"channels.json": "[1]"})
		Expect(push(ctx)).
			To(Equal(remote.Push{Variant: remote.PushedPush{Commit: to}}))
		Expect(taken).To(Equal([]remote.Taken{{To: to}}))
		Expect(onHost("main")).To(Equal(to))
		Expect(followed(ctx)).To(Equal(to))
	})

	It("Should send nothing when only the host has new commits", func(
		ctx SpecContext,
	) {
		start(ctx)
		next := repository.Commit(map[string]string{"channels.json": "[2]"})
		Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
		Expect(own(ctx)).To(Equal(next))
		Expect(taken).To(BeEmpty())
	})

	It("Should return an error when the Core has no remote", func(ctx SpecContext) {
		Expect(push(ctx)).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring("the Core has no Git remote")),
		))
	})

	Describe("When the host has other commits", func() {
		// merged checks a merge of theirs and mine, and that both sides hold it.
		merged := func(ctx context.Context, p remote.Push, theirs, mine git.Hash) {
			GinkgoHelper()
			to := onHost("main")
			Expect(p).To(Equal(remote.Push{Variant: remote.PushedPush{Commit: to}}))
			Expect(onHost("main^1")).To(Equal(theirs))
			Expect(onHost("main^2")).To(Equal(mine))
			Expect(onHost("main^{tree}")).To(Equal(
				repository.Git(nil, "merge-tree", "--write-tree", theirs, mine),
			))
			Expect(repository.Git(nil, "log", "-1", "--format=%an <%ae>: %s", "main")).
				To(Equal("Ana Ruiz <ana@synnax.local>: " +
					"Merge changes from Synnax into main"))
			Expect(followed(ctx)).To(Equal(to))
			Expect(own(ctx)).To(Equal(to))
		}

		It("Should merge changes of different files", func(ctx SpecContext) {
			start(ctx)
			theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
			mine := commit(ctx, map[string]string{"projects/rig/a.json": "1"})
			p := MustSucceed(push(ctx))
			merged(ctx, p, theirs, mine)
			Expect(taken).To(Equal([]remote.Taken{
				{From: theirs, To: onHost("main")},
			}))
		})

		It("Should use a new branch when both changed one file", func(
			ctx SpecContext,
		) {
			start(ctx)
			theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
			mine := commit(ctx, map[string]string{
				"channels.json": "[1]", "projects/rig/a.json": "1",
			})
			branch := "synnax/" + mine[:10]
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.ConflictPush{
				PushBranch: remote.PushBranch{Branch: branch},
				Files:      []string{"channels.json"},
			}}))
			Expect(onHost("main")).To(Equal(theirs))
			Expect(onHost(branch)).To(Equal(mine))
			repository.Git(nil, "fsck", "--strict")
			Expect(followed(ctx)).To(Equal(theirs))
			Expect(own(ctx)).To(Equal(theirs))
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
			Expect(taken).To(BeEmpty())
		})

		It("Should use a new branch when the two share no commit", func(
			ctx SpecContext,
		) {
			mine := commit(ctx, map[string]string{"projects/rig/a.json": "1"})
			theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
			e.create(ctx, e.viaToken(ctx, serve()))
			branch := "synnax/" + mine[:10]
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.ConflictPush{
				PushBranch: remote.PushBranch{Branch: branch},
			}}))
			Expect(onHost("main")).To(Equal(theirs))
			Expect(onHost(branch)).To(Equal(mine))
			Expect(own(ctx)).To(Equal(theirs))
		})

		DescribeTable("Should merge a commit that comes in during the push",
			func(ctx SpecContext, isMoment func(*http.Request) bool) {
				start(ctx)
				mine := commit(ctx, map[string]string{"projects/rig/a.json": "1"})
				var theirs git.Hash
				before = func(r *http.Request) {
					if theirs == "" && isMoment(r) {
						theirs = repository.Commit(
							map[string]string{"channels.json": "[2]"},
						)
					}
				}
				p := MustSucceed(push(ctx))
				merged(ctx, p, theirs, mine)
				Expect(taken).To(Equal([]remote.Taken{
					{From: theirs, To: onHost("main")},
				}))
				Expect(repository.Git(nil, "for-each-ref", "refs/heads/synnax")).
					To(BeEmpty())
			},
			Entry("before the host names its branches", asksToPush),
			Entry("after the host named its branches", isPush),
		)

		It("Should stop when the branch keeps moving", func(ctx SpecContext) {
			start(ctx)
			mine := commit(ctx, map[string]string{"projects/rig/a.json": "1"})
			var moves atomic.Int64
			before = func(r *http.Request) {
				if asksToPush(r) {
					moves.Add(1)
					repository.Commit(map[string]string{
						"channels.json": strings.Repeat("1", int(moves.Load())),
					})
				}
			}
			Expect(push(ctx)).Error().To(SatisfyAll(
				MatchError(git.ErrMoved),
				MatchError(ContainSubstring(`others kept changing "main" on the host`)),
			))
			Expect(moves.Load()).To(BeEquivalentTo(3))
			Expect(own(ctx)).To(Equal(mine))
			Expect(taken).To(BeEmpty())
		})
	})

	Describe("When the host refuses the branch", func() {
		It("Should use a new branch", func(ctx SpecContext) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Hook("pre-receive", refuseMain)
			branch := "synnax/" + mine[:10]
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.RefusedPush{
				PushBranch: remote.PushBranch{Branch: branch},
				Message:    "pre-receive hook declined: GH006: Protected branch.",
			}}))
			Expect(onHost("main")).To(Equal(first))
			Expect(onHost(branch)).To(Equal(mine))
			Expect(own(ctx)).To(Equal(first))
			Expect(taken).To(BeEmpty())
		})

		It("Should send only the commits that the host lacks", func(ctx SpecContext) {
			large := make([]byte, 1<<16)
			MustSucceed(rand.Read(large))
			repository.Commit(map[string]string{"large": string(large)})
			start(ctx)
			commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Hook("pre-receive", refuseMain)
			var sent []int64
			before = func(r *http.Request) {
				if isPush(r) {
					sent = append(sent, r.ContentLength)
				}
			}
			MustSucceed(push(ctx))
			Expect(sent).To(HaveLen(2))
			Expect(sent).To(HaveEach(SatisfyAll(
				BeNumerically(">", 0), BeNumerically("<", len(large)),
			)))
		})

		It("Should use a new branch for the first commit", func(ctx SpecContext) {
			e.create(ctx, e.viaToken(ctx, serve()))
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Hook("pre-receive", refuseMain)
			branch := "synnax/" + mine[:10]
			Expect(push(ctx)).To(HaveField(
				"Variant.PushBranch", remote.PushBranch{Branch: branch},
			))
			Expect(onHost(branch)).To(Equal(mine))
			Expect(own(ctx)).To(Equal(mine))
		})

		It("Should fail when the host refuses the new branch too", func(
			ctx SpecContext,
		) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Hook("pre-receive", "echo 'The repository is closed.'\nexit 1")
			Expect(push(ctx)).Error().To(MatchError(SatisfyAll(
				ContainSubstring(`refused the new branch "synnax/`+mine[:10]+`"`),
				ContainSubstring("The repository is closed."),
			)))
			Expect(own(ctx)).To(Equal(mine))
		})

		It("Should go on after a push that made the new branch", func(
			ctx SpecContext,
		) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			branch := "synnax/" + mine[:10]
			var pack bytes.Buffer
			Expect(e.git.NewReader(e.db).WritePack(ctx, &pack, mine, first)).
				To(Succeed())
			repository.Receive(&pack, mine)
			repository.Git(nil, "branch", branch, mine)
			repository.Hook("pre-receive", refuseMain)
			Expect(push(ctx)).To(HaveField(
				"Variant.PushBranch", remote.PushBranch{Branch: branch},
			))
			Expect(own(ctx)).To(Equal(first))
		})

		It("Should fail when the new branch holds other commits", func(
			ctx SpecContext,
		) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Git(nil, "branch", "synnax/"+mine[:10], first)
			repository.Hook("pre-receive", refuseMain)
			Expect(push(ctx)).Error().To(MatchError(ContainSubstring(
				`other commits on the branch "synnax/` + mine[:10] + `"`,
			)))
			Expect(own(ctx)).To(Equal(mine))
		})

		It("Should pass on the page that the host names", func(ctx SpecContext) {
			r := start(ctx)
			commit(ctx, map[string]string{"channels.json": "[1]"})
			page := strings.TrimSuffix(r.URL, ".git") + "/new?branch=synnax"
			repository.Hook("pre-receive", refuseMain)
			repository.Hook("post-receive", "echo 'To open one: "+page+"'")
			Expect(push(ctx)).
				To(HaveField("Variant.PushBranch.PullRequestURL", HaveValue(Equal(page))))
		})
	})

	Describe("After the host took the push", func() {
		It("Should go on when a fetch finds it first", func(ctx SpecContext) {
			start(ctx)
			StartRun(e.svc.Run)
			theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
			commit(ctx, map[string]string{"projects/rig/a.json": "1"})
			onPushed(func() {
				e.tick(ctx)
				e.tick(ctx)
				Expect(followed(ctx)).To(Equal(onHost("main")))
				Expect(own(ctx)).To(Equal(onHost("main")))
			})
			to := MustSucceed(push(ctx))
			Expect(to).To(Equal(remote.Push{
				Variant: remote.PushedPush{Commit: onHost("main")},
			}))
			Expect(taken).To(Equal([]remote.Taken{
				{From: theirs, To: onHost("main")},
			}))
			Expect(own(ctx)).To(Equal(onHost("main")))
		})

		It("Should keep a commit that the Core makes meanwhile", func(ctx SpecContext) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			var next git.Hash
			onPushed(func() {
				next = commit(ctx, map[string]string{"channels.json": "[2]"})
			})
			Expect(push(ctx)).
				To(Equal(remote.Push{Variant: remote.PushedPush{Commit: mine}}))
			Expect(followed(ctx)).To(Equal(mine))
			Expect(own(ctx)).To(Equal(next))
			Expect(push(ctx)).
				To(Equal(remote.Push{Variant: remote.PushedPush{Commit: next}}))
		})

		DescribeTable("Should store nothing when the settings changed",
			func(ctx SpecContext, change func(context.Context, remote.Key) error) {
				r := start(ctx)
				mine := commit(ctx, map[string]string{"channels.json": "[1]"})
				onPushed(func() { Expect(change(ctx, r.Key)).To(Succeed()) })
				Expect(push(ctx)).Error().To(MatchError(ContainSubstring(
					"the settings of the Git remote changed during the push",
				)))
				Expect(onHost("main")).To(Equal(mine))
				Expect(own(ctx)).To(Equal(mine))
				Expect(taken).To(BeEmpty())
			},
			Entry("with another folder", func(ctx context.Context, k remote.Key) error {
				return e.apply(ctx, k, set("folder", "synnax"))
			}),
			Entry("with another branch", func(ctx context.Context, k remote.Key) error {
				return e.apply(ctx, k, set("branch", "stand_3"))
			}),
			Entry("with no remote", func(ctx context.Context, k remote.Key) error {
				return e.write(ctx, func(w remote.Writer) error {
					return w.Delete(ctx, k)
				})
			}),
		)

		It("Should find it at the next push when nothing was stored", func(
			ctx SpecContext,
		) {
			start(ctx)
			theirs := repository.Commit(map[string]string{"channels.json": "[2]"})
			mine := commit(ctx, map[string]string{"projects/rig/a.json": "1"})
			stopped := errors.New("the Core stopped")
			Expect(e.svc.Push(ctx, author, func(
				context.Context, gorp.Tx, remote.Taken,
			) error {
				return stopped
			})).Error().To(MatchError(stopped))
			Expect(followed(ctx)).To(Equal(theirs))
			Expect(own(ctx)).To(Equal(mine))
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
			Expect(followed(ctx)).To(Equal(onHost("main")))
			Expect(own(ctx)).To(Equal(onHost("main")))
		})

		It("Should store it when the caller hangs up", func(ctx SpecContext) {
			start(ctx)
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			caller, hangUp := context.WithCancel(ctx)
			Expect(e.svc.Push(caller, author, func(
				ctx context.Context, _ gorp.Tx, _ remote.Taken,
			) error {
				hangUp()
				return ctx.Err()
			})).To(Equal(remote.Push{Variant: remote.PushedPush{Commit: mine}}))
			Expect(followed(ctx)).To(Equal(mine))
		})
	})

	It("Should start over with no branch when the settings change early", func(
		ctx SpecContext,
	) {
		r := start(ctx)
		mine := commit(ctx, map[string]string{"channels.json": "[1]"})
		repository.Commit(map[string]string{"channels.json": "[2]"})
		before = func(req *http.Request) {
			GinkgoHelper()
			if isDownload(req) {
				before = func(*http.Request) {}
				Expect(e.apply(ctx, r.Key, set("branch", "stand_3"))).To(Succeed())
			}
		}
		Expect(push(ctx)).Error().To(MatchError(ContainSubstring(
			"the settings of the Git remote changed during the push",
		)))
		Expect(own(ctx)).To(Equal(mine))
	})

	It("Should make no branch when the connection breaks", func(ctx SpecContext) {
		repository.Commit(map[string]string{"channels.json": "{}"})
		// The server ends the connection when a handler panics with this error.
		e.create(ctx, e.viaToken(ctx, repository.ServeHTTPS(
			func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if isPush(r) {
						if _, err := io.Copy(io.Discard, r.Body); err == nil {
							panic(http.ErrAbortHandler)
						}
					}
					next.ServeHTTP(w, r)
				})
			},
		)))
		Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
		mine := commit(ctx, map[string]string{"channels.json": "[1]"})
		Expect(push(ctx)).Error().To(MatchError(ContainSubstring("EOF")))
		Expect(repository.Git(nil, "for-each-ref", "refs/heads/synnax")).To(BeEmpty())
		Expect(own(ctx)).To(Equal(mine))
	})

	Describe("A credential", func() {
		// readOnly makes the host refuse a push of any credential, as status says.
		readOnly := func(status int) func(http.Handler) http.Handler {
			return func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if asksToPush(r) {
						w.WriteHeader(status)
						return
					}
					_, token, _ := r.BasicAuth()
					r.SetBasicAuth(testutil.Username, token)
					next.ServeHTTP(w, r)
				})
			}
		}
		DescribeTable("Should say which right a push needs",
			func(
				ctx SpecContext,
				connect func(context.Context) remote.Remote,
				right string,
			) {
				repository.Commit(map[string]string{"channels.json": "{}"})
				e.create(ctx, connect(ctx))
				Expect(push(ctx)).
					To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
				commit(ctx, map[string]string{"channels.json": "[1]"})
				Expect(push(ctx)).Error().
					To(MatchError(ContainSubstring("a push needs " + right)))
			},
			Entry("a token", func(ctx context.Context) remote.Remote {
				return e.viaToken(ctx, repository.ServeHTTPS(
					readOnly(http.StatusForbidden),
				))
			}, "a token with write access"),
			Entry("a token that sees no repository to write", func(
				ctx context.Context,
			) remote.Remote {
				return e.viaToken(ctx, repository.ServeHTTPS(
					readOnly(http.StatusNotFound),
				))
			}, "a token with write access"),
			Entry("a GitLab token", func(ctx context.Context) remote.Remote {
				s := repository.ServeHTTPS(readOnly(http.StatusForbidden))
				return newRemote(s.Repository(), remote.GitlabTokenAuth{
					TLS:   e.trust(ctx, s),
					Token: e.secret(ctx, testutil.Password),
				})
			}, "a GitLab token with the scope `write_repository`"),
			Entry("an SSH key", func(ctx context.Context) remote.Remote {
				return viaSSHWith(ctx, func(command string, c ssh.Channel) bool {
					if !strings.HasPrefix(command, "git-receive-pack ") {
						return false
					}
					defer GinkgoRecover()
					MustSucceed(io.WriteString(
						c.Stderr(), "ERROR: The key is marked as read only.\n",
					))
					Expect(c.Close()).To(Succeed())
					return true
				})
			}, "an SSH key with write access"),
		)
	})

	Describe("A GitHub App", func() {
		var (
			// asked holds the access of each token that the Core asked for.
			asked []string
			// mayWrite is whether the owner of the App granted write access.
			mayWrite bool
		)
		BeforeEach(func(ctx SpecContext) {
			asked, mayWrite = nil, true
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				mux := http.NewServeMux()
				mux.HandleFunc("GET /api/v3/repos/fridge/rig/installation", func(
					w http.ResponseWriter, _ *http.Request,
				) {
					defer GinkgoRecover()
					answer(w, map[string]any{"id": 42})
				})
				mux.HandleFunc("POST /api/v3/app/installations/42/access_tokens", func(
					w http.ResponseWriter, r *http.Request,
				) {
					defer GinkgoRecover()
					var body struct {
						Permissions struct {
							Contents string `json:"contents"`
						} `json:"permissions"`
					}
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					access := body.Permissions.Contents
					asked = append(asked, access)
					if access == "write" && !mayWrite {
						w.WriteHeader(http.StatusUnprocessableEntity)
						return
					}
					answer(w, map[string]any{
						"token": testutil.Password,
						"expires_at": telem.TimeStamp(e.now.Load()).
							Add(telem.Hour).Time(),
					})
				})
				mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
					_, token, _ := r.BasicAuth()
					r.SetBasicAuth(testutil.Username, token)
					next.ServeHTTP(w, r)
				})
				return mux
			})
			key := MustSucceed(rsa.GenerateKey(rand.Reader, 2048))
			first = repository.Commit(map[string]string{"channels.json": "{}"})
			e.create(ctx, newRemote(s.Repository(), remote.GithubAppAuth{
				TLS:      e.trust(ctx, s),
				ClientID: "Iv23fridge",
				PrivateKey: e.secret(ctx, string(pem.EncodeToMemory(
					MustSucceed(xpem.FromPrivateKey(key)),
				))),
			}))
			Expect(push(ctx)).To(Equal(remote.Push{Variant: remote.UpToDatePush{}}))
			Expect(asked).To(Equal([]string{"read"}))
			asked = nil
		})

		It("Should ask for write access only to push", func(ctx SpecContext) {
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			Expect(push(ctx)).
				To(Equal(remote.Push{Variant: remote.PushedPush{Commit: mine}}))
			Expect(asked).To(Equal([]string{"read", "write"}))
		})

		It("Should give the page that opens a pull request", func(ctx SpecContext) {
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			repository.Hook("pre-receive", refuseMain)
			branch := "synnax/" + mine[:10]
			Expect(push(ctx)).To(HaveField(
				"Variant.PushBranch.PullRequestURL", HaveValue(SatisfyAll(
					HavePrefix("https://127.0.0.1:"),
					HaveSuffix(
						"/fridge/rig/compare/main..."+branch+"?quick_pull=1",
					),
				)),
			))
			Expect(asked).To(Equal([]string{"read", "write"}))
		})

		It("Should name the permission that the App lacks", func(ctx SpecContext) {
			mayWrite = false
			mine := commit(ctx, map[string]string{"channels.json": "[1]"})
			Expect(push(ctx)).Error().To(MatchError(ContainSubstring(
				"the repository permission `Contents: Read and write`",
			)))
			Expect(own(ctx)).To(Equal(mine))
			Expect(onHost("main")).To(Equal(first))
		})
	})
})
