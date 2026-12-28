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
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/crypto/ssh"
)

var _ = Describe("PushSession", func() {
	// repository is on the host, and local holds the commits to push.
	var repository, local testutil.Repository
	BeforeEach(func() {
		repository = testutil.NewRepository()
		local = testutil.NewRepository()
	})
	// move pushes what follows from in local.
	move := func(branch, from, to string) host.Move {
		return host.Move{
			Branch: branch,
			From:   from,
			To:     to,
			Pack: func(w io.Writer) error {
				revisions := []string{to}
				if from != "" {
					revisions = append(revisions, "^"+from)
				}
				_, err := io.Copy(w, local.Pack(revisions...))
				return err
			},
		}
	}
	commit := func(content string) string {
		GinkgoHelper()
		return local.Commit(map[string]string{"projects/fridge/a.json": content})
	}
	head := func(branch string) string {
		GinkgoHelper()
		return repository.Git(nil, "rev-parse", "refs/heads/"+branch)
	}

	type open = func(ctx context.Context) (*host.PushSession, error)
	overHTTPS := func() open {
		s := repository.ServeHTTPS(nil)
		c := newClient(s, patient)
		return func(ctx context.Context) (*host.PushSession, error) {
			return host.OpenHTTPSPush(ctx, c, s.Repository(), password)
		}
	}
	overSSH := func() open {
		private, public := testutil.NewKeyPair()
		s := repository.ServeSSH(public, nil)
		return func(ctx context.Context) (*host.PushSession, error) {
			return host.OpenSSHPush(
				ctx,
				s.Repository(),
				host.Key{Private: private, Host: s.HostKey},
				patient,
			)
		}
	}

	DescribeTableSubtree("Push", func(serve func() open) {
		// push opens a session of its own, as each push needs one.
		push := func(ctx context.Context, connect open, m host.Move) host.Answer {
			GinkgoHelper()
			return MustSucceed(MustOpen(connect(ctx)).Push(ctx, m))
		}

		It("Should fill an empty repository, then move its branch", func(
			ctx SpecContext,
		) {
			connect := serve()
			first := commit("1")
			s := MustOpen(connect(ctx))
			Expect(s.Head("main")).To(BeEmpty())
			Expect(s.Push(ctx, move("main", "", first))).
				To(Equal(host.Answer{Moved: true}))
			Expect(head("main")).To(Equal(first))

			second := commit("2")
			s = MustOpen(connect(ctx))
			Expect(s.Head("main")).To(Equal(first))
			Expect(s.Push(ctx, move("main", first, second))).
				To(Equal(host.Answer{Moved: true}))
			Expect(head("main")).To(Equal(second))
			repository.Git(nil, "fsck", "--strict")
		})

		It("Should make a new branch", func(ctx SpecContext) {
			connect := serve()
			first := commit("1")
			push(ctx, connect, move("main", "", first))
			second := commit("2")
			Expect(push(ctx, connect, move("synnax/fridge", "", second)).Moved).
				To(BeTrue())
			Expect(head("synnax/fridge")).To(Equal(second))
			Expect(head("main")).To(Equal(first))
		})

		It("Should tell a branch that a rule protects", func(ctx SpecContext) {
			connect := serve()
			first := commit("1")
			push(ctx, connect, move("main", "", first))
			repository.Hook("pre-receive", "echo 'GH006: Protected branch.'\nexit 1")
			Expect(push(ctx, connect, move("main", first, commit("2")))).
				To(Equal(host.Answer{
					Status: "pre-receive hook declined",
					Words:  "GH006: Protected branch.",
				}))
			Expect(head("main")).To(Equal(first))
		})

		It("Should not move a branch that somebody else moved", func(ctx SpecContext) {
			connect := serve()
			first := commit("1")
			push(ctx, connect, move("main", "", first))
			late := MustOpen(connect(ctx))
			second := commit("2")
			push(ctx, connect, move("main", first, second))
			a := MustSucceed(late.Push(ctx, move("main", first, commit("3"))))
			Expect(a.Moved).To(BeFalse())
			Expect(a.Status).ToNot(BeEmpty())
			Expect(head("main")).To(Equal(second))
		})

		It("Should return what the host says after its report", func(ctx SpecContext) {
			repository.Hook("post-receive", `printf 'To open one, visit:\n'
printf '  \033[1mhttps://git.example.com/new\033[0m\n'`)
			Expect(push(ctx, serve(), move("main", "", commit("1")))).
				To(Equal(host.Answer{
					Moved: true,
					Words: "To open one, visit: [1mhttps://git.example.com/new[0m",
				}))
		})

		It("Should keep only the start of a long text", func(ctx SpecContext) {
			repository.Hook(
				"post-receive",
				"i=0; while [ $i -lt 2000 ]; do echo 12345678; i=$((i+1)); done",
			)
			a := push(ctx, serve(), move("main", "", commit("1")))
			Expect(a.Moved).To(BeTrue())
			Expect(a.Words).To(HavePrefix("12345678 12345678"))
			Expect(len(a.Words)).To(BeNumerically("<=", 4096))
		})

		It("Should make no branch when the pack lacks an object", func(
			ctx SpecContext,
		) {
			first, second := commit("1"), commit("2")
			m := move("main", first, second)
			m.From = ""
			a := push(ctx, serve(), m)
			Expect(a.Moved).To(BeFalse())
			Expect(a.Status).To(Equal("missing necessary objects"))
			Expect(repository.Git(nil, "for-each-ref")).To(BeEmpty())
		})

		It("Should return the error of the pack", func(ctx SpecContext) {
			gone := errors.New("an object is gone")
			m := move("main", "", commit("1"))
			m.Pack = func(io.Writer) error { return gone }
			Expect(MustOpen(serve()(ctx)).Push(ctx, m)).Error().To(MatchError(gone))
			Expect(repository.Git(nil, "for-each-ref")).To(BeEmpty())
		})
	},
		Entry("over HTTPS", overHTTPS),
		Entry("over SSH", overSSH),
	)

	Describe("OpenHTTPSPush", func() {
		It("Should tell a credential that may only read", func(ctx SpecContext) {
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.Contains(r.URL.String(), "git-receive-pack") {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					next.ServeHTTP(w, r)
				})
			})
			c := newClient(s, patient)
			MustOpen(host.OpenHTTPS(ctx, c, s.Repository(), password))
			Expect(host.OpenHTTPSPush(ctx, c, s.Repository(), password)).
				Error().To(MatchError(host.ErrCredential))
		})

		It("Should push where the host sends it", func(ctx SpecContext) {
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				mux := http.NewServeMux()
				mux.Handle("/", next)
				mux.HandleFunc("/fridge/rig/info/refs", func(
					w http.ResponseWriter, r *http.Request,
				) {
					to := testutil.Path + "/info/refs?" + r.URL.RawQuery
					http.Redirect(w, r, to, http.StatusMovedPermanently)
				})
				return mux
			})
			session := MustOpen(host.OpenHTTPSPush(ctx, newClient(s, patient),
				MustSucceed(url.Parse(s.URL+"/fridge/rig")), password,
			))
			first := commit("1")
			Expect(session.Push(ctx, move("main", "", first))).
				To(HaveField("Moved", BeTrue()))
			Expect(head("main")).To(Equal(first))
		})

		DescribeTable("Should tell why there is no answer to a push",
			func(ctx SpecContext, answer http.HandlerFunc, matcher OmegaMatcher) {
				s := repository.ServeHTTPS(answering(answer))
				session := MustOpen(host.OpenHTTPSPush(
					ctx, newClient(s, patient), s.Repository(), password,
				))
				Expect(session.Push(ctx, move("main", "", commit("1")))).Error().
					To(matcher)
			},
			Entry("when it sends the Core to another host",
				func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, "https://git.example.com/fridge.git",
						http.StatusTemporaryRedirect)
				},
				MatchError(host.ErrRedirect),
			),
			Entry("when it refuses the credential only now",
				func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusForbidden)
				},
				MatchError(host.ErrCredential),
			),
			Entry("when it sends no report",
				func(http.ResponseWriter, *http.Request) {},
				MatchError(ContainSubstring("read what the host did with the push")),
			),
			Entry("when it could not store the commits",
				func(w http.ResponseWriter, _ *http.Request) {
					MustSucceed(io.WriteString(
						w, "0026\x01001d"+"unpack index-pack failed\n00000000",
					))
				},
				MatchError(ContainSubstring(
					"the host did not store the commits: index-pack failed",
				)),
			),
			Entry("when it says nothing about the branch",
				func(w http.ResponseWriter, _ *http.Request) {
					MustSucceed(io.WriteString(w, "0017\x01000e"+"unpack ok\n00000000"))
				},
				MatchError(ContainSubstring(`did not say if it moved "main"`)),
			),
		)

		It("Should fail when the host stops before its answer", func(ctx SpecContext) {
			var wait silence
			s := repository.ServeHTTPS(answering(func(
				_ http.ResponseWriter, r *http.Request,
			) {
				MustSucceed(io.Copy(io.Discard, r.Body))
				wait.end()
				<-r.Context().Done()
			}))
			session := MustOpen(host.OpenHTTPSPush(
				ctx, newClient(s, wait.dialer()), s.Repository(), password,
			))
			Expect(session.Push(ctx, move("main", "", commit("1")))).Error().
				To(MatchError(host.ErrSilent))
		})

		It("Should keep the answer when the connection breaks after it", func(
			ctx SpecContext,
		) {
			const report = "000e" + "unpack ok\n0017ok refs/heads/main\n0000"
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						next.ServeHTTP(w, r)
						return
					}
					func() {
						defer GinkgoRecover()
						MustSucceed(io.Copy(io.Discard, r.Body))
						MustSucceed(
							io.WriteString(w, "002e\x01"+report+"00ff\x02Visit"),
						)
						Expect(http.NewResponseController(w).Flush()).To(Succeed())
					}()
					// The server ends the connection when a handler panics with this
					// error.
					panic(http.ErrAbortHandler)
				})
			})
			session := MustOpen(host.OpenHTTPSPush(
				ctx, newClient(s, patient), s.Repository(), password,
			))
			Expect(session.Push(ctx, move("main", "", commit("1")))).
				To(HaveField("Moved", BeTrue()))
		})

		It("Should need a host that reports", func(ctx SpecContext) {
			s := repository.ServeHTTPS(func(http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					MustSucceed(io.WriteString(w, "001f# service=git-receive-pack\n"+
						"00000046"+strings.Repeat("0", 40)+" capabilities^{}\x00ofs-delta0000"))
				})
			})
			session := MustOpen(host.OpenHTTPSPush(
				ctx, newClient(s, patient), s.Repository(), password,
			))
			Expect(session.Push(ctx, move("main", "", commit("1")))).Error().To(
				MatchError(ContainSubstring("does not say what it does with a push")),
			)
		})
	})

	Describe("OpenSSHPush", func() {
		It("Should give the words of a host that takes no push", func(ctx SpecContext) {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, func(_ string, c ssh.Channel) bool {
				defer GinkgoRecover()
				MustSucceed(io.WriteString(
					c.Stderr(), "ERROR: The key is marked as read only.\n",
				))
				Expect(c.Close()).To(Succeed())
				return true
			})
			Expect(host.OpenSSHPush(ctx, s.Repository(),
				host.Key{Private: private, Host: s.HostKey}, patient,
			)).Error().To(SatisfyAll(
				MatchError(host.ErrRepository),
				MatchError(ContainSubstring("The key is marked as read only.")),
			))
		})

		DescribeTable("Should give an answer that comes before the push ends",
			func(ctx SpecContext, rest, report string, answer host.Answer) {
				private, public := testutil.NewKeyPair()
				pushing, closed := make(chan struct{}), make(chan struct{})
				s := repository.ServeSSH(public, func(_ string, c ssh.Channel) bool {
					defer GinkgoRecover()
					defer close(closed)
					MustSucceed(io.WriteString(c, "004b"+strings.Repeat("0", 40)+
						" capabilities^{}\x00report-status\n0000"))
					Eventually(ctx, pushing).Should(BeClosed())
					MustSucceed(io.WriteString(c, "000e"+"unpack ok\n"+report+"0000"))
					Expect(c.Close()).To(Succeed())
					// The input ends once the client knows that the command ended.
					MustSucceed(io.Copy(io.Discard, c))
					return true
				})
				session := MustOpen(host.OpenSSHPush(ctx, s.Repository(),
					host.Key{Private: private, Host: s.HostKey}, patient))
				Expect(session.Push(ctx, host.Move{
					Branch: "main",
					To:     commit("1"),
					Pack: func(w io.Writer) error {
						close(pushing)
						Eventually(ctx, closed).Should(BeClosed())
						_, err := io.WriteString(w, rest)
						return err
					},
				})).To(Equal(answer))
			},
			Entry("because it refuses the push", "PACK",
				"0021ng refs/heads/main too large\n",
				host.Answer{Status: "too large"}),
			Entry("because it has the whole pack", "",
				"0017ok refs/heads/main\n",
				host.Answer{Moved: true}),
		)

		It("Should give the words of a host that ends with no report", func(
			ctx SpecContext,
		) {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, func(_ string, c ssh.Channel) bool {
				defer GinkgoRecover()
				MustSucceed(io.WriteString(c, "004b"+strings.Repeat("0", 40)+
					" capabilities^{}\x00report-status\n0000"))
				MustSucceed(io.Copy(io.Discard, c))
				MustSucceed(io.WriteString(c.Stderr(), "fatal: the disk is full\n"))
				Expect(c.Close()).To(Succeed())
				return true
			})
			session := MustOpen(host.OpenSSHPush(ctx, s.Repository(),
				host.Key{Private: private, Host: s.HostKey}, patient))
			Expect(session.Push(ctx, move("main", "", commit("1")))).Error().To(
				MatchError("the host ended the command with no answer: " +
					"fatal: the disk is full"),
			)
		})

		It("Should fail when the host stops before the push", func(ctx SpecContext) {
			private, public := testutil.NewKeyPair()
			closed := make(chan struct{})
			s := repository.ServeSSH(public, func(_ string, c ssh.Channel) bool {
				defer GinkgoRecover()
				defer close(closed)
				MustSucceed(io.WriteString(c, "004b"+strings.Repeat("0", 40)+
					" capabilities^{}\x00report-status\n0000"))
				Expect(io.Copy(io.Discard, c)).To(BeZero())
				return true
			})
			var wait silence
			session := MustOpen(host.OpenSSHPush(ctx, s.Repository(),
				host.Key{Private: private, Host: s.HostKey}, wait.dialer()))
			wait.end()
			Eventually(ctx, closed).Should(BeClosed())
			Expect(session.Push(ctx, move("main", "", commit("1")))).Error().
				To(MatchError(host.ErrSilent))
		})
	})
})
