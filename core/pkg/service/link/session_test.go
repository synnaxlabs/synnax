// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Session", func() {
	const (
		path = "/api/v1/greet"
		tar  = "application/x-tar"
	)
	type greeting struct {
		Name string `json:"name"`
	}
	var (
		a, b *runningCore
		key  link.Key
	)
	BeforeEach(func(ctx SpecContext) {
		a, b = openCore(ctx, "Core A"), openCore(ctx, "Core B")
		a.api = func(w http.ResponseWriter, r *http.Request) {
			var req greeting
			Expect(json.Codec.DecodeStream(r.Body, &req)).To(Succeed())
			a.respond(w, http.StatusOK, greeting{Name: "Hello " + req.Name})
		}
		key = b.dial(ctx, a, "Core A", false)
		b.keep()
		Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
	})
	open := func(ctx context.Context) *link.Session {
		GinkgoHelper()
		s := MustSucceed(b.link.Session(ctx, key))
		DeferCleanup(s.Close)
		return s
	}
	greet := func(ctx context.Context, s *link.Session) (greeting, error) {
		return s.Send[greeting, greeting](ctx, path, greeting{Name: "Core A"})
	}

	It("Should do all that the user of the link can do", func(ctx SpecContext) {
		s := open(ctx)
		Expect(a.guests.scopes()).To(ConsistOf(BeNil()))
		Expect(s.User()).To(Equal(user.User{Key: a.user, Name: "Backup of Core B"}))
		Expect(greet(ctx, s)).To(Equal(greeting{Name: "Hello Core A"}))
	})

	It("Should call with the TLS of the link", func(ctx SpecContext) {
		s := a.serveTLS(nil)
		b.remove(ctx, key)
		key = b.create(ctx, "Core A", b.overTLS(ctx, s, s.Certificate()))
		Eventually(b.statusOf).WithArguments(ctx, key).Should(beConnected())
		serve, isTLS := a.api, make(chan bool, 1)
		a.api = func(w http.ResponseWriter, r *http.Request) {
			isTLS <- fhttp.UsesTLS(r)
			serve(w, r)
		}
		Expect(greet(ctx, open(ctx))).To(Equal(greeting{Name: "Hello Core A"}))
		Expect(isTLS).To(Receive(BeTrue()))
	})

	It("Should return a refusal of the other Core", func(ctx SpecContext) {
		s := open(ctx)
		a.api = func(w http.ResponseWriter, _ *http.Request) {
			a.refuse(w, access.ErrDenied)
		}
		Expect(greet(ctx, s)).Error().To(MatchError(access.ErrDenied))
		Expect(s.Download(ctx, path, tar, greeting{})).Error().
			To(MatchError(access.ErrDenied))
	})

	It("Should download the bytes of an answer", func(ctx SpecContext) {
		a.api = func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.Header.Get("Accept")).To(Equal(tar))
			MustSucceed(io.WriteString(w, "an archive"))
		}
		body := DeferClose(MustSucceed(open(ctx).Download(ctx, path, tar, greeting{})))
		Expect(io.ReadAll(body)).To(BeEquivalentTo("an archive"))
	})

	It("Should end a download that the link cuts with an error",
		func(ctx SpecContext) {
			a.half.Store(new(
				"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n4\r\ndone\r\n",
			))
			a.api = a.sendHalf
			body := MustSucceed(open(ctx).Download(ctx, path, tar, greeting{}))
			var got strings.Builder
			// The bytes from before the cut arrive, so the count is not zero here.
			n, err := io.Copy(writerFunc(func(p []byte) (int, error) {
				a.line.cut()
				return got.Write(p)
			}), body)
			Expect(err).To(SatisfyAll(
				MatchError(freighter.ErrInterrupted),
				Not(MatchError(auth.ErrSessionEnded)),
			))
			Expect(n).To(BeEquivalentTo(len("done")))
			Expect(got.String()).To(Equal("done"))
			Expect(body.Close()).To(Succeed())
		})

	Describe("Stream", func() {
		start := func(
			ctx context.Context, s *link.Session,
		) (freighter.ClientStream[greeting, greeting], error) {
			return s.Stream[greeting, greeting](ctx, path, json.Codec)
		}
		BeforeEach(func() {
			codec := errors.NewCodec(freighter.ErrorProvider())
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: codec}))
			route := router.NewStreamServer[greeting, greeting](path)
			route.BindHandler(func(
				_ context.Context, stream freighter.ServerStream[greeting, greeting],
			) error {
				for {
					req, err := stream.Receive()
					if err != nil {
						return errors.Skip(err, io.EOF)
					}
					if err := stream.Send(
						greeting{Name: "Hello " + req.Name},
					); err != nil {
						return err
					}
				}
			})
			StartRun(router.Run)
			a.api = router.ServeHTTP
		})

		It("Should exchange messages until both sides end", func(ctx SpecContext) {
			stream := MustSucceed(start(ctx, open(ctx)))
			Expect(stream.Send(greeting{Name: "Core A"})).To(Succeed())
			Expect(stream.Receive()).To(Equal(greeting{Name: "Hello Core A"}))
			Expect(stream.CloseSend()).To(Succeed())
			Expect(stream.Receive()).Error().To(MatchError(io.EOF))
		})

		It("Should never take a cut of the link for the end of the stream", func(
			ctx SpecContext,
		) {
			stream := MustSucceed(start(ctx, open(ctx)))
			a.line.cut()
			Expect(stream.Receive()).Error().To(SatisfyAll(
				MatchError(freighter.ErrStreamClosed), Not(MatchError(io.EOF)),
			))
		})

		It("Should fail with ErrDown while the link is down", func(ctx SpecContext) {
			s := open(ctx)
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(""))
			Expect(start(ctx, s)).Error().To(MatchError(link.ErrDown))
		})
	})

	It("Should say that the session ended when its link ends in a download",
		func(ctx SpecContext) {
			a.api = func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				MustSucceed(io.Copy(io.Discard, r.Body))
				MustSucceed(io.WriteString(w, "half"))
				Expect(http.NewResponseController(w).Flush()).To(Succeed())
				<-r.Context().Done()
			}
			body := DeferClose(
				MustSucceed(open(ctx).Download(ctx, path, tar, greeting{})),
			)
			Expect(io.ReadFull(body, make([]byte, len("half")))).To(Equal(len("half")))
			b.remove(ctx, key)
			Expect(body.Read(make([]byte, 1))).Error().To(SatisfyAll(
				MatchError(auth.ErrSessionEnded),
				MatchError(freighter.ErrInterrupted),
			))
		}, SpecTimeout(20*time.Second))

	It("Should say that the other Core may have acted when its answer is cut short",
		func(ctx SpecContext) {
			a.api = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				MustSucceed(io.WriteString(w, `{"name":`))
			}
			Expect(greet(ctx, open(ctx))).Error().To(SatisfyAll(
				MatchError(freighter.ErrInterrupted),
				Not(MatchError(auth.ErrSessionEnded)),
			))
		})

	Describe("Core", func() {
		It("Should return the key of the cluster of the other Core",
			func(ctx SpecContext) {
				Expect(open(ctx).Core(ctx)).To(Equal(a.cluster))
			})

		It("Should fail when the other Core does not say its key",
			func(ctx SpecContext) {
				s := open(ctx)
				a.cluster = uuid.Nil()
				Expect(s.Core(ctx)).Error().
					To(MatchError("Core A did not say which Core it is"))
			})

		It("Should fail once the link is gone", func(ctx SpecContext) {
			s := open(ctx)
			b.remove(ctx, key)
			Eventually(func() error {
				_, err := s.Core(ctx)
				return err
			}).Should(MatchError(auth.ErrSessionEnded))
		})
	})

	Describe("Close", func() {
		It("Should log out", func(ctx SpecContext) {
			s := open(ctx)
			s.Close()
			Expect(a.guests.scopes()).To(BeEmpty())
			Expect(greet(ctx, s)).Error().To(MatchError(auth.ErrInvalidToken))
		})

		It("Should log out after a call that was canceled", func(ctx SpecContext) {
			called, cancel := context.WithCancel(ctx)
			s := open(called)
			a.api = func(_ http.ResponseWriter, r *http.Request) {
				// A server sees that its client is gone only after it read the body.
				MustSucceed(io.Copy(io.Discard, r.Body))
				cancel()
				<-r.Context().Done()
			}
			Expect(greet(called, s)).Error().To(MatchError(context.Canceled))
			s.Close()
			Expect(a.guests.scopes()).To(BeEmpty())
		})

		It("Should return while the link is down", func(ctx SpecContext) {
			s := open(ctx)
			a.line.cut()
			Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(""))
			s.Close()
			Expect(a.guests.scopes()).To(HaveLen(1))
		})
	})

	It("Should live through a cut of the link", func(ctx SpecContext) {
		s := open(ctx)
		a.line.cut()
		Eventually(b.statusOf).WithArguments(ctx, key).Should(beDown(""))
		Expect(greet(ctx, s)).Error().To(MatchError(link.ErrDown))
		Eventually(func() (greeting, error) {
			b.clock.Advance(maxWait)
			return greet(ctx, s)
		}).Should(Equal(greeting{Name: "Hello Core A"}))
		Expect(a.guests.count()).To(Equal(1))
	}, SpecTimeout(20*time.Second))

	DescribeTable("Should end with the link that it was opened on",
		func(ctx SpecContext, change func(context.Context)) {
			s := open(ctx)
			change(ctx)
			Eventually(func() error {
				_, err := greet(ctx, s)
				return err
			}).Should(MatchError(auth.ErrSessionEnded))
		},
		Entry("when the link gets a new secret", func(ctx context.Context) {
			GinkgoHelper()
			var changed secret.Key
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				changed = b.createSecret(ctx, tx)
				return nil
			})).To(Succeed())
			b.apply(ctx, key, link.NewSetAction(link.SetPayload{
				Path: []string{"secret"}, Value: changed,
			}))
		}),
		Entry("when the link is deleted", func(ctx context.Context) {
			GinkgoHelper()
			b.remove(ctx, key)
		}),
	)

	It("Should say that the other Core may have acted when its link ends in a call",
		func(ctx SpecContext) {
			s := open(ctx)
			got := make(chan struct{}, 1)
			a.api = func(_ http.ResponseWriter, r *http.Request) {
				// A server sees that its client is gone only after it read the body.
				MustSucceed(io.Copy(io.Discard, r.Body))
				got <- struct{}{}
				<-r.Context().Done()
			}
			failed := make(chan error, 1)
			go func() {
				_, err := greet(ctx, s)
				failed <- err
			}()
			Eventually(got).Should(Receive())
			b.remove(ctx, key)
			Eventually(failed).Should(Receive(SatisfyAll(
				MatchError(auth.ErrSessionEnded),
				MatchError(freighter.ErrInterrupted),
			)))
		}, SpecTimeout(20*time.Second))

	Describe("A login that fails", func() {
		It("Should fail with ErrDown for a link that does not exist",
			func(ctx SpecContext) {
				Expect(b.link.Session(ctx, uuid.New())).
					Error().To(MatchError(link.ErrDown))
			})

		It("Should say that the other Core refused the key", func(ctx SpecContext) {
			a.guests.refuseKey()
			Expect(b.link.Session(ctx, key)).Error().To(SatisfyAll(
				MatchError(link.ErrDown),
				MatchError(
					"Core A refused the key of this Core, so the call was not sent",
				),
			))
		})

		It("Should fail with ErrDown for a Core of another minor release",
			func(ctx SpecContext) {
				b.remove(ctx, key)
				a.version.Store(new("9.41.0"))
				other := b.dial(ctx, a, "Core A after its update", false)
				Eventually(b.statusOf).WithArguments(ctx, other).
					Should(passOnlyUpdate("Core A after its update", "Core B"))
				Expect(b.link.Session(ctx, other)).Error().To(SatisfyAll(
					MatchError(link.ErrDown),
					MatchError(ContainSubstring("runs 9.41.0 and this Core runs")),
				))
			})

		It("Should return the error of its context", func(ctx SpecContext) {
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(b.link.Session(ended, key)).Error().To(SatisfyAll(
				MatchError(context.Canceled), Not(MatchError(link.ErrDown)),
			))
		})
	})
})
