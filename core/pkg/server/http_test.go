// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	fhttptestutil "github.com/synnaxlabs/freighter/http/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HTTP", func() {
	var (
		router *fhttp.Router
		base   string
	)
	// serve serves the router and fallback on a new insecure server.
	serve := func(
		fallback http.Handler,
		debug bool,
		configure ...func(*server.SecureHTTPBranch),
	) (stop func(ctx context.Context)) {
		GinkgoHelper()
		router = MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		branch := &server.SecureHTTPBranch{Router: router, Fallback: fallback}
		for _, c := range configure {
			c(branch)
		}
		srv, stop := start(server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Debug:     new(debug),
			Branches:  []server.Branch{branch},
		})
		base = "http://" + xnet.HostPort(srv.Addresses()[0], 0)
		return stop
	}
	do := func(
		ctx context.Context,
		method, path string,
		header http.Header,
	) httptestutil.Response {
		GinkgoHelper()
		req := MustSucceed(http.NewRequestWithContext(
			ctx, method, base+path, bytes.NewReader(MustSucceed(json.Marshal(1))),
		))
		if header != nil {
			req.Header = header
		}
		return MustSucceed(httptestutil.Send(http.DefaultClient.Do, req))
	}
	jsonHeader := func() http.Header {
		return http.Header{"Content-Type": {"application/json"}}
	}

	It("Should serve the router under /api/", func(ctx context.Context) {
		serve(nil, false)
		res := do(ctx, http.MethodPost, "/api/basic", jsonHeader())
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		var got int
		Expect(json.Unmarshal(res.Body, &got)).To(Succeed())
		Expect(got).To(Equal(2))
	})

	It(
		"Should send a request outside /api/ to the fallback",
		func(ctx context.Context) {
			serve(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusTeapot)
			}), false)
			Expect(do(ctx, http.MethodGet, "/channels", nil).StatusCode).
				To(Equal(http.StatusTeapot))
			Expect(do(ctx, http.MethodGet, "/api/missing", nil).StatusCode).
				To(Equal(http.StatusNotFound))
		},
	)

	It("Should prefer a handler of a path to the router", func(ctx context.Context) {
		serve(nil, false, func(b *server.SecureHTTPBranch) {
			b.Handlers = map[string]http.Handler{
				"/api/other": http.HandlerFunc(
					func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(http.StatusTeapot)
					},
				),
			}
		})
		Expect(do(ctx, http.MethodPost, "/api/other", nil).StatusCode).
			To(Equal(http.StatusTeapot))
		Expect(do(ctx, http.MethodPost, "/api/basic", jsonHeader()).StatusCode).
			To(Equal(http.StatusOK))
	})

	It("Should answer 404 outside /api/ without a fallback", func(ctx context.Context) {
		serve(nil, false)
		Expect(do(ctx, http.MethodGet, "/channels", nil).StatusCode).
			To(Equal(http.StatusNotFound))
	})

	Describe("Timeouts", func() {
		It("Should end a request whose body stalls", func(ctx context.Context) {
			readErr := make(chan error, 1)
			serve(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, err := io.ReadAll(r.Body)
				readErr <- err
			}), false, func(b *server.SecureHTTPBranch) {
				b.ReadTimeout = 50 * time.Millisecond
			})
			conn := MustSucceed(net.Dial("tcp", strings.TrimPrefix(base, "http://")))
			DeferCleanup(conn.Close)
			MustSucceed(io.WriteString(
				conn,
				"POST /upload HTTP/1.1\r\nHost: core\r\nContent-Length: 100\r\n\r\n",
			))
			Eventually(readErr).Should(Receive(MatchError(os.ErrDeadlineExceeded)))
		})

		It(
			"Should not end a handler that runs past the read timeout",
			func(ctx context.Context) {
				var (
					read     = make(chan struct{})
					canceled = make(chan struct{}, 1)
					release  = make(chan struct{})
				)
				serve(
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						MustSucceed(io.ReadAll(r.Body))
						close(read)
						select {
						case <-r.Context().Done():
							canceled <- struct{}{}
						case <-release:
						}
						w.WriteHeader(http.StatusOK)
					}),
					false,
					func(b *server.SecureHTTPBranch) {
						b.ReadTimeout = 50 * time.Millisecond
					},
				)
				sent := make(chan httptestutil.Response, 1)
				go func() {
					defer GinkgoRecover()
					sent <- do(ctx, http.MethodPost, "/slow", nil)
				}()
				Eventually(read).Should(BeClosed())
				Consistently(canceled, 250*time.Millisecond).ShouldNot(Receive())
				close(release)
				var res httptestutil.Response
				Eventually(sent).Should(Receive(&res))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
			},
		)

		DescribeTable(
			"Should close a request that outlasts the drain on Close",
			func(ctx SpecContext, shutdownTimeout, closeTimeout time.Duration) {
				var (
					started = make(chan struct{})
					release = make(chan struct{})
					done    = make(chan struct{})
				)
				stop := serve(
					http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
						defer close(done)
						close(started)
						<-release
					}),
					false,
					func(b *server.SecureHTTPBranch) {
						b.ShutdownTimeout = shutdownTimeout
					},
				)
				DeferCleanup(func() {
					close(release)
					Eventually(done).Should(BeClosed())
				})
				sent := make(chan error, 1)
				go func() {
					req, err := http.NewRequestWithContext(
						ctx, http.MethodGet, base+"/stuck", nil,
					)
					if err == nil {
						_, err = httptestutil.Send(http.DefaultClient.Do, req)
					}
					sent <- err
				}()
				Eventually(started).Should(BeClosed())
				closeCtx, cancel := context.WithTimeout(ctx, closeTimeout)
				DeferCleanup(cancel)
				stop(closeCtx)
				Eventually(sent).Should(Receive(MatchError(io.EOF)))
			},
			Entry("past the shutdown timeout", 50*time.Millisecond, time.Hour),
			Entry("past the end of the context", time.Hour, 50*time.Millisecond),
		)
	})

	Describe("CORS", func() {
		It(
			"Should let a page on any origin read a response",
			func(ctx context.Context) {
				serve(nil, false)
				header := jsonHeader()
				header.Set("Origin", "https://example.com")
				res := do(ctx, http.MethodPost, "/api/basic", header)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Access-Control-Allow-Origin")).To(Equal("*"))
			},
		)

		It("Should answer a preflight request", func(ctx context.Context) {
			serve(nil, false)
			res := do(ctx, http.MethodOptions, "/api/basic", http.Header{
				"Origin":                         {"https://example.com"},
				"Access-Control-Request-Method":  {"POST"},
				"Access-Control-Request-Headers": {"content-type, authorization"},
			})
			Expect(res.StatusCode).To(Equal(http.StatusNoContent))
			Expect(res.Header.Get("Access-Control-Allow-Origin")).To(Equal("*"))
			Expect(res.Header.Get("Access-Control-Allow-Methods")).
				To(ContainSubstring("POST"))
			Expect(res.Header.Get("Access-Control-Allow-Headers")).
				To(Equal("content-type, authorization"))
		})
	})

	DescribeTable("Should serve pprof only in debug mode",
		func(ctx context.Context, debug bool, status int) {
			serve(nil, debug)
			Expect(do(ctx, http.MethodGet, "/debug/pprof/", nil).StatusCode).
				To(Equal(status))
		},
		Entry("in debug mode", true, http.StatusOK),
		Entry("outside debug mode", false, http.StatusNotFound),
	)

	It("Should interrupt a request in flight when the run ends", func(
		ctx context.Context,
	) {
		stop := serve(nil, false)
		entered := make(chan struct{})
		router.NewUnaryServer[int, int]("/api/wait").BindHandler(
			func(ctx context.Context, _ int) (int, error) {
				close(entered)
				<-ctx.Done()
				return 0, ctx.Err()
			},
		)
		req := MustSucceed(http.NewRequestWithContext(
			ctx,
			http.MethodPost,
			base+"/api/wait",
			bytes.NewReader([]byte("1")),
		))
		req.Header = jsonHeader()
		res := make(chan httptestutil.Response, 1)
		go func() {
			defer GinkgoRecover()
			res <- MustSucceed(httptestutil.Send(http.DefaultClient.Do, req))
		}()
		Eventually(entered).Should(BeClosed())
		stop(ctx)
		var got httptestutil.Response
		Eventually(res).Should(Receive(&got))
		Expect(got.StatusCode).To(Equal(http.StatusBadRequest))
		var pld errors.Payload
		Expect(json.Unmarshal(got.Body, &pld)).To(Succeed())
		Expect(pld.Type).To(Equal("freighter.interrupted"))
	})

	It("Should run each request on a child of the run context", func(
		ctx SpecContext,
	) {
		var (
			entered = make(chan struct{})
			causes  = make(chan error, 1)
		)
		s := MustOpenContext(server.Open(ctx, server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches: []server.Branch{&server.SecureHTTPBranch{
				Fallback: http.HandlerFunc(
					func(_ http.ResponseWriter, r *http.Request) {
						close(entered)
						<-r.Context().Done()
						causes <- context.Cause(r.Context())
					},
				),
			}},
		}))
		runCtx, cancel := context.WithCancelCause(ctx)
		DeferCleanup(func() { cancel(nil) })
		ran := make(chan error, 1)
		go func() { ran <- s.Run(runCtx) }()
		sent := make(chan error, 1)
		go func() {
			req, err := http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				"http://"+xnet.HostPort(s.Addresses()[0], 0)+"/wait",
				nil,
			)
			if err == nil {
				_, err = httptestutil.Send(http.DefaultClient.Do, req)
			}
			sent <- err
		}()
		Eventually(entered).Should(BeClosed())
		ended := errors.New("the run ended")
		cancel(ended)
		Eventually(causes).Should(Receive(Equal(ended)))
		Eventually(ran).Should(Receive(Succeed()))
		Eventually(sent).Should(Receive(Succeed()))
	})

	It("Should end an open stream as canceled when the run ends with a cause", func(
		ctx SpecContext,
	) {
		router = MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		var (
			entered = make(chan struct{})
			ended   = make(chan error, 1)
		)
		router.NewStreamServer[int, int]("/api/stream").BindHandler(func(
			ctx context.Context,
			_ freighter.ServerStream[int, int],
		) error {
			close(entered)
			<-ctx.Done()
			ended <- context.Cause(ctx)
			return nil
		})
		StartRun(router.Run)
		s := MustOpenContext(server.Open(ctx, server.Config{
			Listeners: []server.Listener{{Address: localhost}},
			Security:  server.SecurityConfig{Insecure: new(true)},
			Branches:  []server.Branch{&server.SecureHTTPBranch{Router: router}},
		}))
		runCtx, cancel := context.WithCancelCause(ctx)
		DeferCleanup(func() { cancel(nil) })
		ran := make(chan error, 1)
		go func() { ran <- s.Run(runCtx) }()
		conn, _ := MustSucceed2(fhttptestutil.Dial(
			ctx,
			&ws.Dialer{},
			"ws://"+xnet.HostPort(s.Addresses()[0], 0)+"/api/stream",
			jsonHeader(),
		))
		DeferCleanup(conn.Close)
		Eventually(entered).Should(BeClosed())
		cancel(errors.New("server stopped"))
		Eventually(ended).Should(Receive(Equal(context.Canceled)))
		Eventually(ran).Should(Receive(Succeed()))
	})

	It("Should end an open stream when the run ends while the router runs", func(
		ctx SpecContext,
	) {
		stop := serve(nil, false)
		var (
			entered = make(chan struct{})
			ended   = make(chan error, 1)
		)
		router.NewStreamServer[int, int]("/api/stream").BindHandler(func(
			ctx context.Context,
			_ freighter.ServerStream[int, int],
		) error {
			close(entered)
			<-ctx.Done()
			ended <- context.Cause(ctx)
			return nil
		})
		StartRun(router.Run)
		conn, _ := MustSucceed2(fhttptestutil.Dial(
			ctx,
			&ws.Dialer{},
			"ws"+strings.TrimPrefix(base, "http")+"/api/stream",
			jsonHeader(),
		))
		DeferCleanup(conn.Close)
		Eventually(entered).Should(BeClosed())
		stop(ctx)
		Eventually(ended).Should(Receive(MatchError(context.Canceled)))
	})
})
