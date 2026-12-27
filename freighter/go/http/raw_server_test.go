// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/recovery"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("RawServer", func() {
	const deadline = 100 * time.Millisecond
	var (
		router *fhttp.Router
		client *http.Client
	)
	BeforeEach(func() {
		transport := &http.Transport{}
		DeferCleanup(transport.CloseIdleConnections)
		client = &http.Client{Transport: transport}
		router = MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
			Errors:                errorCodec(),
			ResponseWriteDeadline: deadline,
		}))
	})
	request := func(
		ctx context.Context,
		method, url string,
		body io.Reader,
	) *http.Request {
		GinkgoHelper()
		return MustSucceed(http.NewRequestWithContext(ctx, method, url, body))
	}
	send := func(req *http.Request) httptestutil.Response {
		GinkgoHelper()
		return MustSucceed(httptestutil.Send(client.Do, req))
	}

	Describe("NewRawServer", func() {
		DescribeTable(
			"should serve each shape of pattern",
			func(ctx SpecContext, pattern, path, name, value string) {
				router.NewRawServer(pattern).BindHandler(
					func(w http.ResponseWriter, r *http.Request) error {
						_, err := io.WriteString(w, r.PathValue(name))
						return err
					},
				)
				addr := serveRouter(router)
				res := send(
					request(ctx, http.MethodGet, "http://"+string(addr)+path, nil),
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(string(res.Body)).To(Equal(value))
				Expect(router.Report()["routes"]).To(Equal([]string{pattern}))
			},
			Entry("a plain path", "GET /files", "/files", "", ""),
			Entry("a plain path with a slash", "GET /files", "/files/", "", ""),
			Entry("a key", "GET /files/{key}", "/files/a", "key", "a"),
			Entry("a key with a slash", "GET /files/{key}", "/files/a/", "key", "a"),
			Entry(
				"the rest of the path",
				"/files/{rest...}",
				"/files/a/b",
				"rest",
				"a/b",
			),
			Entry(
				"the rest of the path with a slash",
				"/files/{rest...}",
				"/files/a/b/",
				"rest",
				"a/b/",
			),
		)

		It("should keep an escaped path in the URL", func(ctx SpecContext) {
			paths := make(chan string, 1)
			router.NewRawServer("/files/{rest...}").BindHandler(
				func(_ http.ResponseWriter, r *http.Request) error {
					paths <- r.URL.EscapedPath()
					return nil
				},
			)
			addr := serveRouter(router)
			send(
				request(
					ctx,
					http.MethodGet,
					"http://"+string(addr)+"/files/a%2F%2E%2E/b",
					nil,
				),
			)
			Expect(paths).To(Receive(Equal("/files/a%2F%2E%2E/b")))
		})

		It("should report its protocol", func() {
			Expect(router.NewRawServer("/files").Report()).
				To(HaveKeyWithValue("protocol", fhttp.RawProtocol))
		})
	})

	Describe("Use", func() {
		It("should give the handler the context that the middleware passes on", func(
			ctx SpecContext,
		) {
			calls := make(chan freighter.Context, 1)
			router.NewRawServer("POST /files").BindHandler(
				func(_ http.ResponseWriter, r *http.Request) error {
					calls <- freighter.MDFromContext(r.Context())
					return nil
				},
			)
			router.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				ctx.Set("Subject", "alice")
				return next(ctx)
			}))
			addr := serveRouter(router)
			send(request(ctx, http.MethodPost, "http://"+string(addr)+"/files", nil))
			var call freighter.Context
			Expect(calls).To(Receive(&call))
			Expect(call.Params).To(HaveKeyWithValue("Subject", "alice"))
			Expect(call.Protocol).To(Equal(fhttp.RawProtocol))
			Expect(call.Variant).To(Equal(freighter.VariantStream))
			Expect(string(call.Target)).To(Equal("/files"))
		})

		It("should not call the handler of a request that a middleware refuses", func(
			ctx SpecContext,
		) {
			called := make(chan struct{}, 1)
			router.NewRawServer("POST /files").BindHandler(
				func(http.ResponseWriter, *http.Request) error {
					called <- struct{}{}
					return nil
				},
			)
			router.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				_ freighter.Next,
			) (freighter.Context, error) {
				return ctx, testutil.ErrCustom
			}))
			addr := serveRouter(router)
			res := send(request(
				ctx,
				http.MethodPost,
				"http://"+string(addr)+"/files",
				strings.NewReader(strings.Repeat("a", 1<<20)),
			))
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			var pld errors.Payload
			Expect(json.Codec.Decode(res.Body, &pld)).To(Succeed())
			Expect(errorCodec().Decode(pld)).To(MatchError(testutil.ErrCustom))
			Expect(called).ToNot(Receive())
		})
	})

	Describe("BindHandler", func() {
		var url string
		// bind serves handler at url, behind the recovery middleware of the Core.
		bind := func(handler fhttp.RawHandler) (stop func()) {
			GinkgoHelper()
			server := router.NewRawServer("/files")
			server.Use(recovery.Middleware(alamos.Instrumentation{}, fault.Guard{}))
			server.BindHandler(handler)
			stop = StartRun(router.Run)
			_, addr := serve(router, true)
			url = "http://" + string(addr) + "/files"
			return stop
		}

		It("should answer an error before the first write as a typed error", func(
			ctx SpecContext,
		) {
			bind(func(http.ResponseWriter, *http.Request) error {
				return testutil.ErrCustom
			})
			res := send(request(ctx, http.MethodGet, url, nil))
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			var pld errors.Payload
			Expect(json.Codec.Decode(res.Body, &pld)).To(Succeed())
			Expect(errorCodec().Decode(pld)).To(MatchError(testutil.ErrCustom))
		})

		It("should drop the encoding of a response that fails before a write", func(
			ctx SpecContext,
		) {
			bind(func(w http.ResponseWriter, _ *http.Request) error {
				w.Header().Set("Content-Encoding", "gzip")
				return testutil.ErrCustom
			})
			res := send(request(ctx, http.MethodGet, url, nil))
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			var pld errors.Payload
			Expect(json.Codec.Decode(res.Body, &pld)).To(Succeed())
			Expect(errorCodec().Decode(pld)).To(MatchError(testutil.ErrCustom))
		})

		DescribeTable(
			"should cut off a response that it started",
			func(ctx SpecContext, start func(http.ResponseWriter) error, end func() error) {
				bind(func(w http.ResponseWriter, _ *http.Request) error {
					if err := start(w); err != nil {
						return err
					}
					return end()
				})
				res, err := client.Do(request(ctx, http.MethodGet, url, nil))
				if err == nil {
					_, err = io.ReadAll(res.Body)
					Expect(res.Body.Close()).To(Succeed())
				}
				Expect(err).To(Or(MatchError(io.EOF), MatchError(io.ErrUnexpectedEOF)))
			},
			Entry(
				"when it fails after a write",
				func(w http.ResponseWriter) error {
					_, err := io.WriteString(w, "partial")
					return err
				},
				func() error { return testutil.ErrCustom },
			),
			Entry(
				"when it fails after a header",
				func(w http.ResponseWriter) error {
					w.WriteHeader(http.StatusOK)
					return nil
				},
				func() error { return testutil.ErrCustom },
			),
			Entry(
				"when it fails after a flush",
				func(w http.ResponseWriter) error {
					return http.NewResponseController(w).Flush()
				},
				func() error { return testutil.ErrCustom },
			),
			Entry(
				"when it aborts after a flush",
				func(w http.ResponseWriter) error {
					return http.NewResponseController(w).Flush()
				},
				func() error { panic(http.ErrAbortHandler) },
			),
			Entry(
				"when it aborts before a write",
				func(http.ResponseWriter) error { return nil },
				func() error { panic(http.ErrAbortHandler) },
			),
		)

		It("should contain a panic", func(ctx SpecContext) {
			bind(func(http.ResponseWriter, *http.Request) error { panic("boom") })
			res := send(request(ctx, http.MethodGet, url, nil))
			Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(string(res.Body)).To(ContainSubstring(recovery.ErrPanic.Error()))
		})

		It("should still answer with an error after an informational header", func(
			ctx SpecContext,
		) {
			bind(func(w http.ResponseWriter, _ *http.Request) error {
				w.WriteHeader(http.StatusEarlyHints)
				return testutil.ErrCustom
			})
			Expect(send(request(ctx, http.MethodGet, url, nil)).StatusCode).
				To(Equal(http.StatusBadRequest))
		})

		It("should end the call of a client that stops reading", func(ctx SpecContext) {
			ended := make(chan error, 1)
			bind(func(w http.ResponseWriter, _ *http.Request) error {
				block := make([]byte, 1<<20)
				for {
					if _, err := w.Write(block); err != nil {
						ended <- err
						return err
					}
				}
			})
			res := MustSucceed(
				client.Do(request(ctx, http.MethodGet, url, nil)),
			)
			DeferCleanup(res.Body.Close)
			Eventually(ended).Should(Receive(MatchError(ContainSubstring("timeout"))))
		})

		It("should serve a response that takes longer than one write may", func(
			ctx SpecContext,
		) {
			bind(func(w http.ResponseWriter, _ *http.Request) error {
				for range 4 {
					if _, err := io.WriteString(w, "part "); err != nil {
						return err
					}
					if err := http.NewResponseController(w).Flush(); err != nil {
						return err
					}
					time.Sleep(deadline / 2)
				}
				return nil
			})
			for range 2 {
				Expect(string(send(request(ctx, http.MethodGet, url, nil)).Body)).
					To(Equal("part part part part "))
			}
		})

		It("should end the context when the client goes away", func(ctx SpecContext) {
			entered, ended := make(chan struct{}), make(chan struct{})
			bind(func(_ http.ResponseWriter, r *http.Request) error {
				close(entered)
				<-r.Context().Done()
				close(ended)
				return r.Context().Err()
			})
			reqCtx, leave := context.WithCancel(ctx)
			defer leave()
			go func() {
				defer GinkgoRecover()
				Expect(client.Do(request(reqCtx, http.MethodGet, url, nil))).
					Error().To(MatchError(context.Canceled))
			}()
			Eventually(entered).Should(BeClosed())
			leave()
			Eventually(ended).Should(BeClosed())
		})

		It("should set no deadline on a connection that outlives its handler", func(
			ctx SpecContext,
		) {
			hijacked := make(chan net.Conn, 1)
			bind(func(w http.ResponseWriter, _ *http.Request) error {
				conn, _, err := http.NewResponseController(w).Hijack()
				if err == nil {
					hijacked <- conn
				}
				return err
			})
			host := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), "/files")
			peer := MustSucceed((&net.Dialer{}).DialContext(ctx, "tcp", host))
			DeferCleanup(peer.Close)
			MustSucceed(io.WriteString(
				peer, "GET /files HTTP/1.1\r\nHost: "+host+"\r\n\r\n",
			))
			var conn net.Conn
			Eventually(hijacked).Should(Receive(&conn))
			DeferCleanup(conn.Close)
			time.Sleep(2 * deadline)
			MustSucceed(io.WriteString(conn, "late"))
			got := make([]byte, 4)
			MustSucceed(io.ReadFull(peer, got))
			Expect(string(got)).To(Equal("late"))
		})

		It("should wait for a handler that hijacked its connection when Run ends", func(
			ctx SpecContext,
		) {
			release := make(chan struct{})
			stop := bind(func(w http.ResponseWriter, r *http.Request) error {
				conn, rw, err := http.NewResponseController(w).Hijack()
				if err != nil {
					return err
				}
				// A deadline of the router would end this echo.
				time.Sleep(2 * deadline)
				line, err := rw.ReadString('\n')
				if err == nil {
					_, err = io.WriteString(conn, line)
				}
				<-r.Context().Done()
				<-release
				return errors.Combine(err, conn.Close())
			})
			host := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), "/files")
			conn := MustSucceed((&net.Dialer{}).DialContext(ctx, "tcp", host))
			DeferCleanup(conn.Close)
			MustSucceed(io.WriteString(
				conn, "GET /files HTTP/1.1\r\nHost: "+host+"\r\n\r\nping\n",
			))
			Expect(bufio.NewReader(conn).ReadString('\n')).To(Equal("ping\n"))
			stopped := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				stop()
				close(stopped)
			}()
			Consistently(stopped, 20*time.Millisecond).ShouldNot(BeClosed())
			close(release)
			Eventually(stopped).Should(BeClosed())
			Expect(conn.Read(make([]byte, 1))).Error().To(MatchError(io.EOF))
		})
	})

	It("should not take a header that only a browser sets from the query", func(
		ctx SpecContext,
	) {
		calls := make(chan freighter.Params, 1)
		router.NewRawServer("/files").BindHandler(
			func(_ http.ResponseWriter, r *http.Request) error {
				calls <- freighter.MDFromContext(r.Context()).Params
				return nil
			},
		)
		addr := serveRouter(router)
		send(request(ctx, http.MethodGet, "http://"+string(addr)+
			"/files?freighterctxorigin=http://core&freighterctxSec-Fetch-Site=none"+
			"&freighterctxkeep_alive=1", nil))
		var params freighter.Params
		Expect(calls).To(Receive(&params))
		Expect(params).To(HaveKeyWithValue("keep_alive", "1"))
		Expect(params).ToNot(Or(
			HaveKey("origin"), HaveKey("Origin"), HaveKey("Sec-Fetch-Site"),
		))
	})
})
