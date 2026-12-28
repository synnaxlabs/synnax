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
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/crypto/ssh"
)

var patient = host.Dialer{Silence: 30 * time.Second}

var password = host.Password{Username: testutil.Username, Password: testutil.Password}

// download reads a whole pack and returns it with its count of objects.
func download(
	ctx context.Context,
	s *host.Session,
	want string,
	haves ...string,
) (pack []byte, objects uint32) {
	GinkgoHelper()
	r := MustSucceed(s.Pack(ctx, want, haves))
	pack = MustSucceed(io.ReadAll(r))
	Expect(r.Close()).To(Succeed())
	return pack, binary.BigEndian.Uint32(pack[8:12])
}

func newClient(s testutil.HTTPS, d host.Dialer) *http.Client {
	c := host.NewClient(&tls.Config{RootCAs: s.Roots()}, d)
	DeferCleanup(c.CloseIdleConnections)
	return c
}

// quickToPack limits only the silence of a pack request. The test server starts Git to
// list the branches, which can take longer on a busy machine than a short limit.
type quickToPack struct{ branches, pack http.RoundTripper }

// RoundTrip implements http.RoundTripper.
func (q quickToPack) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		return q.branches.RoundTrip(r)
	}
	return q.pack.RoundTrip(r)
}

// newQuickClient returns a client that soon gives up on a pack that does not come.
func newQuickClient(s testutil.HTTPS) *http.Client {
	c := newClient(s, patient)
	c.Transport = quickToPack{
		branches: newClient(s, patient).Transport,
		pack:     newClient(s, host.Dialer{Silence: 200 * time.Millisecond}).Transport,
	}
	return c
}

var _ = Describe("Session", func() {
	var repository testutil.Repository
	BeforeEach(func() { repository = testutil.NewRepository() })

	type open = func(ctx context.Context) (*host.Session, error)
	overHTTPS := func() open {
		s := repository.ServeHTTPS(nil)
		c := newClient(s, patient)
		return func(ctx context.Context) (*host.Session, error) {
			return host.OpenHTTPS(ctx, c, s.Repository(), password)
		}
	}
	overSSH := func() open {
		private, public := testutil.NewKeyPair()
		s := repository.ServeSSH(public, nil)
		return func(ctx context.Context) (*host.Session, error) {
			return host.OpenSSH(
				ctx,
				s.Repository(),
				host.Key{Private: private, Host: s.HostKey},
				patient,
			)
		}
	}

	DescribeTableSubtree("Fetch", func(serve func() open) {
		It("Should download a branch and then only what is new", func(ctx SpecContext) {
			first := repository.Commit(map[string]string{
				"channels/site/power/channels.json":            "{}",
				"projects/fridge/channels/stage/channels.json": "{}",
			})
			connect := serve()
			copied := testutil.NewRepository()

			s := MustOpen(connect(ctx))
			Expect(s.Head("main")).To(Equal(first))
			pack, all := download(ctx, s, first)
			copied.Receive(bytes.NewReader(pack), first)

			second := repository.Commit(map[string]string{
				"projects/fridge/channels/stage/channels.json": `{"version": 1}`,
			})
			s = MustOpen(connect(ctx))
			Expect(s.Head("main")).To(Equal(second))
			pack, added := download(ctx, s, second, first)
			copied.Receive(bytes.NewReader(pack), second)
			// The commit, the changed file, and the five folders above it.
			Expect(added).To(Equal(uint32(7)))
			Expect(added).To(BeNumerically("<", all))
		})

		It("Should give no head for an empty repository", func(ctx SpecContext) {
			s := MustOpen(serve()(ctx))
			Expect(s.Head("main")).To(BeEmpty())
		})

		It("Should name a branch that the repository lacks", func(ctx SpecContext) {
			repository.Commit(map[string]string{"README.md": "Fridge"})
			s := MustOpen(serve()(ctx))
			Expect(s.Head("release")).Error().To(SatisfyAll(
				MatchError(host.ErrBranch),
				MatchError(ContainSubstring(`"release"`)),
			))
		})

		It("Should refuse a commit that the host does not have", func(ctx SpecContext) {
			repository.Commit(map[string]string{"README.md": "Fridge"})
			s := MustOpen(serve()(ctx))
			missing := "1111111111111111111111111111111111111111"
			r, err := s.Pack(ctx, missing, nil)
			if err == nil {
				_, err = io.ReadAll(r)
			}
			Expect(err).To(SatisfyAll(
				MatchError(host.ErrCommit),
				MatchError(ContainSubstring("not our ref "+missing)),
			))
		})
	},
		Entry("over HTTPS", overHTTPS),
		Entry("over SSH", overSSH),
	)

	Describe("OpenHTTPS", func() {
		It("Should tell a refused credential", func(ctx SpecContext) {
			s := repository.ServeHTTPS(nil)
			Expect(host.OpenHTTPS(ctx, newClient(s, patient), s.Repository(),
				host.Password{Username: "rig", Password: "wrong"},
			)).Error().To(SatisfyAll(
				MatchError(host.ErrCredential),
				MatchError(Not(ContainSubstring("wrong"))),
			))
		})

		It("Should tell a repository that is not there", func(ctx SpecContext) {
			s := repository.ServeHTTPS(nil)
			Expect(host.OpenHTTPS(ctx, newClient(s, patient),
				MustSucceed(url.Parse(s.URL+"/fridge/other.git")), password,
			)).Error().To(MatchError(host.ErrRepository))
		})

		It("Should refuse a server that it does not trust", func(ctx SpecContext) {
			s := repository.ServeHTTPS(nil)
			c := host.NewClient(&tls.Config{}, patient)
			DeferCleanup(c.CloseIdleConnections)
			Expect(host.OpenHTTPS(ctx, c, s.Repository(), password)).
				Error().To(MatchError(host.ErrCertificate))
		})

		It("Should say when the certificate of a server is valid", func(
			ctx SpecContext,
		) {
			s := repository.ServeHTTPS(nil)
			c := host.NewClient(&tls.Config{
				RootCAs: s.Roots(),
				Time: func() time.Time {
					return s.Certificate().NotAfter.Add(time.Hour)
				},
			}, patient)
			DeferCleanup(c.CloseIdleConnections)
			Expect(host.OpenHTTPS(ctx, c, s.Repository(), password)).
				Error().To(SatisfyAll(
				MatchError(host.ErrCertificate),
				MatchError(ContainSubstring(
					"to "+s.Certificate().NotAfter.Format(time.RFC3339),
				)),
				MatchError(Not(ContainSubstring("current time"))),
			))
		})

		It("Should follow a redirect inside the host", func(ctx SpecContext) {
			hash := repository.Commit(map[string]string{"README.md": "Fridge"})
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
			session := MustOpen(host.OpenHTTPS(ctx, newClient(s, patient),
				MustSucceed(url.Parse(s.URL+"/fridge/rig")), password,
			))
			_, objects := download(ctx, session, hash)
			Expect(objects).To(Equal(uint32(3)))
		})

		It("Should not follow a redirect to another host", func(ctx SpecContext) {
			reached := false
			other := repository.ServeHTTPS(func(http.Handler) http.Handler {
				return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					reached = true
				})
			})
			s := repository.ServeHTTPS(func(http.Handler) http.Handler {
				return http.RedirectHandler(
					other.URL+testutil.Path+"/info/refs",
					http.StatusFound,
				)
			})
			Expect(
				host.OpenHTTPS(ctx, newClient(s, patient), s.Repository(), password),
			).
				Error().
				To(SatisfyAll(
					MatchError(host.ErrRedirect),
					MatchError(ContainSubstring(other.URL)),
				))
			Expect(reached).To(BeFalse())
		})

		It("Should fail when the host stops in a pack", func(ctx SpecContext) {
			hash := repository.Commit(map[string]string{"README.md": "Fridge"})
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						next.ServeHTTP(w, r)
						return
					}
					// The server closes the request when the answer starts, so read it
					// first. Then comes a block of the pack whose end never comes.
					MustSucceed(io.Copy(io.Discard, r.Body))
					MustSucceed(io.WriteString(w, "0008NAK\n00ff\x01PACK"))
					Expect(http.NewResponseController(w).Flush()).To(Succeed())
					<-r.Context().Done()
				})
			})
			var pack io.ReadCloser
			// A busy machine can also be silent for too long before the pack starts.
			Eventually(func() (err error) {
				session := MustOpen(
					host.OpenHTTPS(ctx, newQuickClient(s), s.Repository(), password),
				)
				pack, err = session.Pack(ctx, hash, nil)
				return err
			}).WithTimeout(patient.Silence).Should(Succeed())
			Expect(io.Copy(io.Discard, DeferClose(pack))).Error().
				To(MatchError(host.ErrSilent))
		})

		It("Should fail when the host stays silent on a pack request", func(
			ctx SpecContext,
		) {
			hash := repository.Commit(map[string]string{"README.md": "Fridge"})
			var asked atomic.Bool
			s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						next.ServeHTTP(w, r)
						return
					}
					asked.Store(true)
					testutil.Stall(r)
				})
			})
			// A busy machine can also be silent for too long before the host gets the
			// request.
			Eventually(func(g Gomega) {
				session := MustOpen(
					host.OpenHTTPS(ctx, newQuickClient(s), s.Repository(), password),
				)
				g.Expect(session.Pack(ctx, hash, nil)).Error().
					To(MatchError(host.ErrSilent))
				g.Expect(asked.Load()).To(BeTrue())
			}).WithTimeout(patient.Silence).Should(Succeed())
		})

		DescribeTable("Should tell why the host sends no pack",
			func(ctx SpecContext, answer http.HandlerFunc, cause error) {
				hash := repository.Commit(map[string]string{"README.md": "Fridge"})
				s := repository.ServeHTTPS(func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(
						w http.ResponseWriter,
						r *http.Request,
					) {
						if r.Method == http.MethodGet {
							next.ServeHTTP(w, r)
							return
						}
						answer(w, r)
					})
				})
				session := MustOpen(
					host.OpenHTTPS(
						ctx,
						newClient(s, patient),
						s.Repository(),
						password,
					),
				)
				Expect(session.Pack(ctx, hash, nil)).Error().To(MatchError(cause))
			},
			Entry(
				"when it sends the Core to another host",
				func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(
						w,
						r,
						"https://git.example.com/fridge.git",
						http.StatusTemporaryRedirect,
					)
				},
				host.ErrRedirect,
			),
			Entry(
				"when it sends the download to another address of its own",
				func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, "/moved.git", http.StatusTemporaryRedirect)
				},
				host.ErrRedirect,
			),
			Entry(
				"when it needs more of the protocol, as Azure DevOps does",
				func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
				},
				host.ErrUnsupported,
			),
			Entry(
				"when it refuses the credential only now",
				func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusForbidden)
				},
				host.ErrCredential,
			),
		)
	})

	Describe("OpenSSH", func() {
		It("Should tell a refused key", func(ctx SpecContext) {
			_, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			other, _ := testutil.NewKeyPair()
			Expect(host.OpenSSH(ctx, s.Repository(),
				host.Key{Private: other, Host: s.HostKey}, patient,
			)).Error().To(MatchError(host.ErrCredential))
		})

		It("Should refuse a host with another key", func(ctx SpecContext) {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			_, other := testutil.NewKeyPair()
			Expect(host.OpenSSH(ctx, s.Repository(),
				host.Key{Private: private, Host: other}, patient,
			)).Error().To(MatchError(host.ErrHostKey))
		})

		It("Should tell a repository that is not there", func(ctx SpecContext) {
			private, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			address := s.Repository()
			address.Path = "/fridge/other.git"
			Expect(host.OpenSSH(ctx, address,
				host.Key{Private: private, Host: s.HostKey}, patient,
			)).Error().To(SatisfyAll(
				MatchError(host.ErrRepository),
				MatchError(ContainSubstring("does not appear to be a git repository")),
			))
		})

		DescribeTable("Should tell a host that stops after the login",
			func(ctx SpecContext, sent string) {
				hash := repository.Commit(map[string]string{"README.md": "Fridge"})
				private, public := testutil.NewKeyPair()
				s := repository.ServeSSH(public, func(c ssh.Channel) {
					MustSucceed(
						io.WriteString(c, strings.ReplaceAll(sent, "HASH", hash)),
					)
				})
				session, err := host.OpenSSH(ctx, s.Repository(),
					host.Key{Private: private, Host: s.HostKey},
					host.Dialer{Silence: 200 * time.Millisecond})
				if err == nil {
					DeferClose(session)
					var pack io.ReadCloser
					if pack, err = session.Pack(ctx, hash, nil); err == nil {
						_, err = io.Copy(io.Discard, pack)
					}
				}
				Expect(err).To(MatchError(host.ErrSilent))
			},
			Entry("before its branches", ""),
			Entry("in a pack", "004bHASH refs/heads/main\x00side-band-64k\n0000"+
				"0008NAK\n00ff\x01PACK"),
		)

		It("Should not show a private key that it cannot read", func(ctx SpecContext) {
			_, public := testutil.NewKeyPair()
			s := repository.ServeSSH(public, nil)
			Expect(host.OpenSSH(ctx, s.Repository(),
				host.Key{Private: []byte("correct-horse"), Host: s.HostKey}, patient,
			)).Error().To(SatisfyAll(
				MatchError(host.ErrCredential),
				MatchError(Not(ContainSubstring("correct-horse"))),
			))
		})
	})

	Describe("A host that accepts and stays silent", func() {
		var address string
		BeforeEach(func() {
			l := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
			address = l.Addr().String()
			DeferClose(l)
		})
		private, public := testutil.NewKeyPair()
		viaHTTPS := func(ctx context.Context, d host.Dialer) error {
			GinkgoHelper()
			c := host.NewClient(&tls.Config{}, d)
			defer c.CloseIdleConnections()
			_, err := host.OpenHTTPS(ctx, c,
				MustSucceed(url.Parse("https://"+address+testutil.Path)), password)
			return err
		}
		viaSSH := func(ctx context.Context, d host.Dialer) error {
			GinkgoHelper()
			_, err := host.OpenSSH(ctx,
				MustSucceed(url.Parse("ssh://git@"+address+testutil.Path)),
				host.Key{Private: private, Host: public}, d)
			return err
		}

		DescribeTable("Should fail after the time of silence",
			func(
				ctx SpecContext,
				connect func(context.Context, host.Dialer) error,
			) {
				quick := host.Dialer{Silence: 100 * time.Millisecond}
				err := connect(ctx, quick)
				Expect(err).To(SatisfyAll(
					MatchError(host.ErrSilent),
					MatchError(ContainSubstring(address)),
				))
				// Each connection has another port, which the text must not hold.
				Expect(connect(ctx, quick)).To(MatchError(err.Error()))
			},
			Entry("over HTTPS", viaHTTPS),
			Entry("over SSH", viaSSH),
		)

		DescribeTable("Should stop with its context",
			func(
				ctx SpecContext,
				connect func(context.Context, host.Dialer) error,
			) {
				stopped, stop := context.WithTimeout(ctx, 100*time.Millisecond)
				defer stop()
				Expect(connect(stopped, patient)).
					To(MatchError(context.DeadlineExceeded))
			},
			Entry("over HTTPS", viaHTTPS),
			Entry("over SSH", viaSSH),
		)
	})

	It("Should give one text for each failure of the DNS server", func(
		ctx SpecContext,
	) {
		closed := MustSucceed(net.ListenPacket("udp", "127.0.0.1:0"))
		server := closed.LocalAddr().String()
		Expect(closed.Close()).To(Succeed())
		d := patient
		d.Resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "udp", server)
			},
		}
		private, public := testutil.NewKeyPair()
		repository := MustSucceed(url.Parse("ssh://git@git.example.com/fridge/rig.git"))
		connect := func() error {
			_, err := host.OpenSSH(ctx, repository,
				host.Key{Private: private, Host: public}, d)
			return err
		}
		err := connect()
		Expect(err).To(MatchError(ContainSubstring("lookup git.example.com")))
		Expect(connect()).To(MatchError(err.Error()))
	})

	DescribeTable("ParseHostKey",
		func(line, message string) {
			Expect(host.ParseHostKey(line)).Error().
				To(MatchError(ContainSubstring(message)))
		},
		Entry("no key", "", "must be a public key"),
		Entry("a fingerprint", "SHA256:abc", "must be a public key"),
	)
})
