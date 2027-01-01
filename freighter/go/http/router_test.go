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
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// pause reads as empty after a wait.
type pause time.Duration

func (p pause) Read([]byte) (int, error) {
	time.Sleep(time.Duration(p))
	return 0, io.EOF
}

// reportingBody reports its first read on read.
type reportingBody struct {
	io.Reader
	read chan<- struct{}
	once sync.Once
}

func (b *reportingBody) Read(p []byte) (int, error) {
	b.once.Do(func() { b.read <- struct{}{} })
	return b.Reader.Read(p)
}

func (b *reportingBody) Close() error { return nil }

var _ = Describe("Router", func() {
	Describe("Config", func() {
		Describe("Validate", func() {
			It("should reject a config without an error codec", func() {
				Expect(fhttp.RouterConfig{}.Validate()).
					To(MatchError(ContainSubstring("errors")))
			})

			It("should accept a fully populated config", func() {
				cfg := fhttp.RouterConfig{
					Instrumentation:     alamos.New("test"),
					Errors:              errorCodec(),
					StreamWriteDeadline: 100 * time.Millisecond,
					StreamPartSize:      1024,
					RequestSizeLimit:    1 << 20,
				}
				Expect(cfg.Validate()).To(Succeed())
			})

			It("should reject a config without a positive request size limit", func() {
				cfg := fhttp.RouterConfig{
					Errors:           errorCodec(),
					StreamPartSize:   1024,
					RequestSizeLimit: -1,
				}
				Expect(cfg.Validate()).
					To(MatchError(ContainSubstring("request_size_limit")))
			})

			It("should reject a config without a positive part size", func() {
				cfg := fhttp.RouterConfig{Errors: errorCodec(), StreamPartSize: -1}
				Expect(cfg.Validate()).
					To(MatchError(ContainSubstring("stream_part_size")))
			})
		})

		Describe("StreamMessageSizeLimit", func() {
			It("should return the configured limit", func() {
				router := MustSucceed(
					fhttp.NewRouter(fhttp.RouterConfig{
						Errors:                 errorCodec(),
						StreamMessageSizeLimit: 64,
					}),
				)
				Expect(router.StreamMessageSizeLimit()).To(Equal(int64(64)))
			})

			It("should default to 256 MiB", func() {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)
				Expect(router.StreamMessageSizeLimit()).To(Equal(int64(256 << 20)))
			})
		})

		Describe("Override", func() {
			It("should take the request size limit of the override when set", func() {
				base := fhttp.RouterConfig{RequestSizeLimit: 10}
				Expect(base.Override(fhttp.RouterConfig{RequestSizeLimit: 20}).
					RequestSizeLimit).To(Equal(int64(20)))
				Expect(base.Override(fhttp.RouterConfig{}).RequestSizeLimit).
					To(Equal(int64(10)))
			})

			It(
				"should fill StreamWriteDeadline from the override when receiver is zero",
				func() {
					base := fhttp.RouterConfig{}
					override := fhttp.RouterConfig{
						StreamWriteDeadline: 50 * time.Millisecond,
					}
					Expect(base.Override(override).StreamWriteDeadline).
						To(Equal(50 * time.Millisecond))
				},
			)

			It(
				"should preserve receiver's StreamWriteDeadline when the override is zero",
				func() {
					base := fhttp.RouterConfig{
						StreamWriteDeadline: 50 * time.Millisecond,
					}
					Expect(base.Override(fhttp.RouterConfig{}).StreamWriteDeadline).
						To(Equal(50 * time.Millisecond))
				},
			)

			DescribeTable(
				"should merge StreamMessageSizeLimit",
				func(base, override, expected int64) {
					Expect(fhttp.RouterConfig{StreamMessageSizeLimit: base}.Override(
						fhttp.RouterConfig{StreamMessageSizeLimit: override},
					).StreamMessageSizeLimit).To(Equal(expected))
				},
				Entry(
					"from the override when the receiver is zero",
					int64(0),
					int64(64),
					int64(64),
				),
				Entry(
					"from the receiver when the override is zero",
					int64(64),
					int64(0),
					int64(64),
				),
				Entry(
					"from a non-zero override over the receiver",
					int64(32),
					int64(64),
					int64(64),
				),
			)

			It("should fill and keep ResponseWriteDeadline", func() {
				set := fhttp.RouterConfig{ResponseWriteDeadline: 50 * time.Millisecond}
				Expect(fhttp.RouterConfig{}.Override(set).ResponseWriteDeadline).
					To(Equal(50 * time.Millisecond))
				Expect(set.Override(fhttp.RouterConfig{}).ResponseWriteDeadline).
					To(Equal(50 * time.Millisecond))
			})

			It("should let a non-zero override win over a non-zero receiver", func() {
				base := fhttp.RouterConfig{StreamWriteDeadline: 5 * time.Millisecond}
				override := fhttp.RouterConfig{
					StreamWriteDeadline: 50 * time.Millisecond,
				}
				Expect(base.Override(override).StreamWriteDeadline).
					To(Equal(50 * time.Millisecond))
			})

			It(
				"should fill Instrumentation from the override when receiver is zero",
				func() {
					ins := alamos.New("test")
					base := fhttp.RouterConfig{}
					override := fhttp.RouterConfig{Instrumentation: ins}
					Expect(
						base.Override(override).Instrumentation.IsZero(),
					).To(BeFalse())
				},
			)

			It(
				"should preserve receiver's Instrumentation when the override is zero",
				func() {
					ins := alamos.New("test")
					base := fhttp.RouterConfig{Instrumentation: ins}
					Expect(
						base.Override(fhttp.RouterConfig{}).Instrumentation.IsZero(),
					).
						To(BeFalse())
				},
			)
		})
	})

	Describe("New", func() {
		It("should construct a router with only an error codec", func() {
			r := MustSucceed(
				fhttp.NewRouter(
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			Expect(r).ToNot(BeNil())
		})

		It("should accept an explicit RouterConfig", func() {
			Expect(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: 25 * time.Millisecond,
			})).ToNot(BeNil())
		})

		It("should accept multiple RouterConfigs", func() {
			Expect(fhttp.NewRouter(
				fhttp.RouterConfig{
					Errors:              errorCodec(),
					StreamWriteDeadline: 5 * time.Millisecond,
				},
				fhttp.RouterConfig{StreamWriteDeadline: 50 * time.Millisecond},
			)).ToNot(BeNil())
		})
	})

	It("should report the method and path of each route", func(ctx SpecContext) {
		r := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}))
		r.NewUnaryServer[testutil.Request, testutil.Response]("/unary")
		r.NewStreamServer[testutil.Request, testutil.Response]("/stream")
		Expect(r.Report()).To(HaveKeyWithValue(
			"routes",
			[]string{"POST /unary", "GET /stream"},
		))
	})

	Describe("ServeHTTP", func() {
		DescribeTable("should read the request body",
			func(body io.Reader, length int64, status int) {
				router := MustSucceed(fhttp.NewRouter(
					fhttp.RouterConfig{Errors: errorCodec(), RequestSizeLimit: 64},
				))
				router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
					BindHandler(func(
						_ context.Context,
						req testutil.Request,
					) (testutil.Response, error) {
						return testutil.Response(req), nil
					})
				req := httptest.NewRequest(http.MethodPost, "/echo", body)
				req.ContentLength = length
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				Expect(rec.Code).To(Equal(status), rec.Body.String())
			},
			Entry(
				"of unknown length",
				io.MultiReader(bytes.NewReader([]byte(`{"id":1}`))),
				int64(-1),
				http.StatusOK,
			),
			Entry(
				"refusing a declared length past the limit",
				bytes.NewReader(make([]byte, 65)),
				int64(65),
				http.StatusRequestEntityTooLarge,
			),
			Entry(
				"refusing a body longer than its declared length",
				bytes.NewReader([]byte(`{"id":1}`)),
				int64(2),
				http.StatusBadRequest,
			),
		)

		// The TypeScript and Python HTTP clients refuse a body larger than this default
		// before they send it: REQUEST_SIZE_LIMIT in freighter/ts/src/http.ts and
		// freighter/py/freighter/http.py.
		DescribeTable("should read a body of at most 4 MiB by default",
			func(size int, declared bool, status int) {
				router := MustSucceed(fhttp.NewRouter(
					fhttp.RouterConfig{Errors: errorCodec()},
				))
				router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
					BindHandler(func(
						_ context.Context,
						req testutil.Request,
					) (testutil.Response, error) {
						return testutil.Response(req), nil
					})
				const msg = `"id":1}`
				body := "{" + strings.Repeat(" ", size-len(msg)-1) + msg
				Expect(body).To(HaveLen(size))
				req := httptest.NewRequest(
					http.MethodPost,
					"/echo",
					io.MultiReader(strings.NewReader(body)),
				)
				req.ContentLength = -1
				if declared {
					req.ContentLength = int64(size)
				}
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				Expect(rec.Code).To(Equal(status), rec.Body.String())
			},
			Entry("of a declared length", 4<<20, true, http.StatusOK),
			Entry(
				"refusing a declared length one byte past",
				4<<20+1,
				true,
				http.StatusRequestEntityTooLarge,
			),
			Entry("of unknown length", 4<<20, false, http.StatusOK),
			Entry(
				"refusing an unknown length one byte past",
				4<<20+1,
				false,
				http.StatusRequestEntityTooLarge,
			),
		)

		Describe("LargeRequests", func() {
			var (
				router  *fhttp.Router
				started chan int
				release chan struct{}
			)
			// post sends a body of size bytes to path and returns the status.
			post := func(ctx context.Context, path string, size int) int {
				const msg = `{"id":1}`
				body := msg + strings.Repeat(" ", size-len(msg))
				req := httptest.NewRequestWithContext(
					ctx,
					http.MethodPost,
					path,
					strings.NewReader(body),
				)
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				return rec.Code
			}
			// start posts a large body to a server that holds it, and returns where the
			// status arrives.
			start := func(ctx context.Context) <-chan int {
				status := make(chan int, 1)
				go func() { status <- post(ctx, "/hold", 128) }()
				return status
			}
			BeforeEach(func() {
				router = MustSucceed(fhttp.NewRouter(
					fhttp.RouterConfig{Errors: errorCodec(), RequestSizeLimit: 64},
				))
				large := fhttp.NewLargeRequests(128)
				Expect(large.SizeLimit()).To(Equal(int64(128)))
				started = make(chan int, 4)
				release = make(chan struct{})
				hold := func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					started <- req.ID
					<-release
					return testutil.Response(req), nil
				}
				echo := func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				}
				opt := fhttp.WithLargeRequests(large)
				router.NewUnaryServer[testutil.Request, testutil.Response](
					"/hold", opt,
				).BindHandler(hold)
				router.NewUnaryServer[testutil.Request, testutil.Response](
					"/large", opt,
				).BindHandler(echo)
				router.NewUnaryServer[testutil.Request, testutil.Response]("/small").
					BindHandler(echo)
			})

			DescribeTable("should limit the body of each server",
				func(ctx SpecContext, path string, size, status int) {
					Expect(post(ctx, path, size)).To(Equal(status))
				},
				Entry("at the large limit", "/large", 128, http.StatusOK),
				Entry(
					"past the large limit",
					"/large", 129, http.StatusRequestEntityTooLarge,
				),
				Entry("at the limit of the router", "/small", 64, http.StatusOK),
				Entry(
					"past the limit of the router",
					"/small", 65, http.StatusRequestEntityTooLarge,
				),
			)

			It("should read a large body past the read timeout of the server", func(
				ctx SpecContext,
			) {
				server := httptest.NewUnstartedServer(router)
				server.Config.ReadTimeout = 50 * time.Millisecond
				server.Start()
				DeferCleanup(server.Close)
				// slow sends the last bytes after the read timeout.
				slow := func(size int) (int, error) {
					GinkgoHelper()
					const msg = `{"id":1}`
					body := io.MultiReader(
						strings.NewReader(msg),
						pause(150*time.Millisecond),
						strings.NewReader(strings.Repeat(" ", size-len(msg))),
					)
					req := MustSucceed(http.NewRequestWithContext(
						ctx,
						http.MethodPost,
						server.URL+"/large",
						body,
					))
					req.ContentLength = int64(size)
					req.Header.Set("Content-Type", "application/json")
					res, err := httptestutil.Send(http.DefaultClient.Do, req)
					if err != nil {
						return 0, err
					}
					return res.StatusCode, nil
				}
				Expect(slow(128)).To(Equal(http.StatusOK))
				status, err := slow(64)
				Expect(err != nil || status != http.StatusOK).To(BeTrue())
			})

			It("should handle one large request at a time", func(ctx SpecContext) {
				first := start(ctx)
				Eventually(started).Should(Receive())
				second := start(ctx)
				Consistently(started, time.Millisecond*50).ShouldNot(Receive())
				release <- struct{}{}
				Eventually(first).Should(Receive(Equal(http.StatusOK)))
				Eventually(started).Should(Receive())
				release <- struct{}{}
				Eventually(second).Should(Receive(Equal(http.StatusOK)))
			})

			It("should refuse a large body that declares no length", func(
				ctx SpecContext,
			) {
				req := httptest.NewRequestWithContext(
					ctx,
					http.MethodPost,
					"/large",
					strings.NewReader(`{"id":1}`+strings.Repeat(" ", 100)),
				)
				req.ContentLength = -1
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				Expect(rec.Code).To(Equal(http.StatusRequestEntityTooLarge))
			})

			It("should hold at most four large bodies", func(ctx SpecContext) {
				statuses := make([]<-chan int, 0, 5)
				statuses = append(statuses, start(ctx))
				Eventually(started).Should(Receive())
				bodies := make(chan struct{}, 8)
				// tracked posts a body that reports its first read.
				tracked := func() <-chan int {
					status := make(chan int, 1)
					body := `{"id":1}` + strings.Repeat(" ", 120)
					req := httptest.NewRequestWithContext(
						ctx, http.MethodPost, "/hold", http.NoBody,
					)
					req.Body = &reportingBody{
						Reader: strings.NewReader(body), read: bodies,
					}
					req.ContentLength = int64(len(body))
					req.Header.Set("Content-Type", "application/json")
					go func() {
						rec := httptest.NewRecorder()
						router.ServeHTTP(rec, req)
						status <- rec.Code
					}()
					return status
				}
				for range 3 {
					statuses = append(statuses, tracked())
				}
				for range 3 {
					Eventually(bodies).Should(Receive())
				}
				gone, leave := context.WithCancel(ctx)
				left := start(gone)
				statuses = append(statuses, tracked())
				Consistently(bodies, time.Millisecond*50).ShouldNot(Receive())
				leave()
				Eventually(left).Should(Receive(Not(Equal(http.StatusOK))))
				release <- struct{}{}
				Eventually(bodies).Should(Receive())
				close(release)
				for _, status := range statuses {
					Eventually(status).Should(Receive(Equal(http.StatusOK)))
				}
			})

			It("should not hold a small request behind a large one", func(
				ctx SpecContext,
			) {
				first := start(ctx)
				Eventually(started).Should(Receive())
				Expect(post(ctx, "/large", 64)).To(Equal(http.StatusOK))
				close(release)
				Eventually(first).Should(Receive(Equal(http.StatusOK)))
			})

			It("should drop a large request whose client leaves", func(
				ctx SpecContext,
			) {
				first := start(ctx)
				Eventually(started).Should(Receive())
				gone, leave := context.WithCancel(ctx)
				second := start(gone)
				leave()
				Eventually(second).Should(Receive(Not(Equal(http.StatusOK))))
				close(release)
				Eventually(first).Should(Receive(Equal(http.StatusOK)))
				Expect(post(ctx, "/large", 128)).To(Equal(http.StatusOK))
				Expect(started).ToNot(Receive())
			})
		})

		Describe("refusing a request before its body is read", func() {
			// send writes a raw request, so the spec sees a connection that the server
			// closes while the client still sends.
			send := func(conn net.Conn, headers string, body []byte) {
				GinkgoHelper()
				Expect(conn.SetDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
				MustSucceed(io.WriteString(
					conn,
					"POST /echo HTTP/1.1\r\nHost: localhost\r\n"+headers+"\r\n",
				))
				MustSucceed(conn.Write(body))
			}
			var (
				conn   net.Conn
				reader *bufio.Reader
			)
			// receive reads a response, and returns its status and whether the server
			// closes the connection after it.
			receive := func() (status int, closes bool) {
				GinkgoHelper()
				res := MustSucceed(httptestutil.Send(
					func(req *http.Request) (*http.Response, error) {
						return http.ReadResponse(reader, req)
					},
					nil,
				))
				return res.StatusCode, res.Close
			}
			BeforeEach(func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:           errorCodec(),
					RequestSizeLimit: 64,
				}))
				server := router.NewUnaryServer[testutil.Request, testutil.Response](
					"/echo",
				)
				server.Use(freighter.MiddlewareFunc(func(
					ctx freighter.Context,
					next freighter.Next,
				) (freighter.Context, error) {
					if _, ok := ctx.Get("Refuse"); ok {
						return ctx, errors.New("refused")
					}
					return next(ctx)
				}))
				server.BindHandler(func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				})
				addr := serveRouter(router)
				conn = MustOpen((&net.Dialer{}).DialContext(ctx, "tcp", addr.String()))
				reader = bufio.NewReader(conn)
			})

			const size = 6 << 20
			declared := fmt.Sprintf("Content-Length: %d\r\n", size)
			const isJSON = "Content-Type: application/json\r\n"
			DescribeTable("should take the whole body",
				func(headers string, chunked bool, status int) {
					body := make([]byte, size)
					if chunked {
						body = slices.Concat(
							fmt.Appendf(
								nil,
								"%x\r\n",
								size,
							),
							body,
							[]byte("\r\n0\r\n\r\n"),
						)
					}
					send(conn, headers, body)
					got, closes := receive()
					if strings.Contains(headers, "Expect:") {
						Expect(got).To(Equal(http.StatusContinue))
						got, closes = receive()
					}
					Expect(got).To(Equal(status))
					if chunked {
						// net/http closes the connection of a body that passes its
						// limit as it reads.
						return
					}
					Expect(closes).To(BeFalse())
					send(conn, isJSON+"Content-Length: 8\r\n", []byte(`{"id":1}`))
					got, _ = receive()
					Expect(got).To(Equal(http.StatusOK))
				},
				Entry(
					"for a declared length past the limit",
					isJSON+declared, false, http.StatusRequestEntityTooLarge,
				),
				Entry(
					"for an unknown length past the limit",
					isJSON+"Transfer-Encoding: chunked\r\n",
					true,
					http.StatusRequestEntityTooLarge,
				),
				Entry(
					"for an unknown length past the limit after a 100 Continue",
					isJSON+"Expect: 100-continue\r\nTransfer-Encoding: chunked\r\n",
					true,
					http.StatusRequestEntityTooLarge,
				),
				Entry(
					"for a middleware that fails",
					isJSON+"Refuse: yes\r\n"+declared, false, http.StatusBadRequest,
				),
				Entry(
					"for an unknown content type",
					"Content-Type: text/x-unknown\r\n"+declared,
					false,
					http.StatusUnsupportedMediaType,
				),
				Entry(
					"for an unknown accepted type",
					isJSON+"Accept: text/x-unknown\r\n"+declared,
					false,
					http.StatusNotAcceptable,
				),
			)

			DescribeTable("should answer without the body",
				func(headers string) {
					send(conn, isJSON+headers, nil)
					got, closes := receive()
					Expect(got).To(Equal(http.StatusRequestEntityTooLarge))
					Expect(closes).To(BeTrue())
				},
				Entry(
					"when it is too large to discard",
					fmt.Sprintf("Content-Length: %d\r\n", 64<<20+1),
				),
				Entry(
					"when the client waits for a 100 Continue",
					"Expect: 100-continue\r\n"+declared,
				),
			)
		})

		It("should read a declared body larger than the first buffer", func() {
			router := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: errorCodec(), RequestSizeLimit: 1 << 20},
			))
			router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
				BindHandler(func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				})
			msg := strings.Repeat("a", 200*1024)
			body := []byte(`{"id":1,"message":"` + msg + `"}`)
			req := httptest.NewRequest(http.MethodPost, "/echo", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			var res testutil.Response
			Expect(json.Codec.Decode(rec.Body.Bytes(), &res)).To(Succeed())
			Expect(res.Message).To(Equal(msg))
			Expect(rec.Header().Get("Content-Length")).
				To(Equal(strconv.Itoa(rec.Body.Len())))
		})

		It("should declare the length of a small response", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: errorCodec()},
			))
			router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
				BindHandler(func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				})
			srv := httptest.NewServer(router)
			DeferCleanup(srv.Close)
			client := srv.Client()
			DeferCleanup(client.CloseIdleConnections)
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				srv.URL+"/echo",
				strings.NewReader(`{"id":1}`),
			))
			req.Header.Set("Content-Type", "application/json")
			res := MustSucceed(httptestutil.Send(client.Do, req))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.ContentLength).To(Equal(int64(len(res.Body))))
		})

		It("should answer a call whose error encodes as no error", func() {
			router := MustSucceed(fhttp.NewRouter(
				fhttp.RouterConfig{Errors: errorCodec()},
			))
			router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
				BindHandler(func(
					context.Context,
					testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response{
						ID: 7,
					}, errors.Payload{
						Type: errors.TypeNil,
					}
				})
			req := httptest.NewRequest(
				http.MethodPost,
				"/echo",
				strings.NewReader(`{"id":1}`),
			)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK), rec.Body.String())
			Expect(rec.Header().Get("Content-Type")).To(Equal("application/json"))
			var res testutil.Response
			Expect(json.Codec.Decode(rec.Body.Bytes(), &res)).To(Succeed())
			Expect(res.ID).To(Equal(7))
		})

		DescribeTable(
			"should serve a registered unary route",
			func(specCtx SpecContext, path string) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)
				server := router.NewUnaryServer[testutil.Request, testutil.Response](
					"/echo",
				)
				server.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				addr := serveRouter(router)

				res := MustSucceed(
					newUnaryClient(json.Codec).Send(
						specCtx,
						addr+address.Address(path),
						testutil.Request{ID: 1, Message: "hi"},
					),
				)
				Expect(res).To(Equal(testutil.Response{ID: 1, Message: "hi"}))
			},
			Entry("without a trailing slash", "/echo"),
			Entry("with a trailing slash", "/echo/"),
		)

		It("should write one header line for each string of a slice param", func() {
			router := MustSucceed(
				fhttp.NewRouter(
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			server := router.NewUnaryServer[testutil.Request, testutil.Response](
				"/echo",
			)
			server.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				oCtx, err := next(ctx)
				oCtx.Set("Set-Cookie", []string{"a=1", "b=2"})
				return oCtx, err
			}))
			server.BindHandler(
				func(_ context.Context, req testutil.Request) (testutil.Response, error) {
					return testutil.Response(req), nil
				},
			)
			req := httptest.NewRequest(
				http.MethodPost,
				"/echo",
				strings.NewReader("{}"),
			)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			Expect(rec.Code).To(Equal(http.StatusOK))
			Expect(rec.Result().Header.Values("Set-Cookie")).
				To(Equal([]string{"a=1", "b=2"}))
		})

		It("should report the TLS state of the connection", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors: errorCodec(),
			}))
			server := router.NewUnaryServer[testutil.Request, testutil.Response]("/tls")
			server.BindHandler(func(
				ctx context.Context,
				_ testutil.Request,
			) (testutil.Response, error) {
				sec := freighter.MDFromContext(ctx).Sec
				return testutil.Response{
					Message: fmt.Sprint(sec.TLS.Used, sec.TLS.HandshakeComplete),
				}, nil
			})
			srv := httptest.NewTLSServer(router)
			DeferCleanup(srv.Close)
			req := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, srv.URL+"/tls",
				bytes.NewReader(MustSucceed(json.Codec.Encode(testutil.Request{}))),
			))
			req.Header.Set("Content-Type", "application/json")
			req.Close = true
			res := MustSucceed(httptestutil.Send(srv.Client().Do, req))
			var got testutil.Response
			Expect(json.Codec.Decode(res.Body, &got)).To(Succeed())
			Expect(got.Message).To(Equal("true true"))
		})

		DescribeTable(
			"should refuse a request that no route takes",
			func(ctx SpecContext, method, path string, body []byte, status int) {
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:           errorCodec(),
					RequestSizeLimit: 16,
				}))
				router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
					BindHandler(func(
						_ context.Context,
						req testutil.Request,
					) (testutil.Response, error) {
						return testutil.Response(req), nil
					})
				router.NewStreamServer[testutil.Request, testutil.Response]("/stream")
				addr := serveRouter(router)
				req := MustSucceed(http.NewRequestWithContext(
					ctx,
					method,
					"http://"+addr.String()+path,
					bytes.NewReader(body),
				))
				req.Header.Set("Content-Type", "application/json")
				res := MustSucceed(httptestutil.Send(http.DefaultClient.Do, req))
				Expect(res.StatusCode).To(Equal(status))
			},
			Entry(
				"on a path with no route",
				http.MethodPost,
				"/missing",
				nil,
				http.StatusNotFound,
			),
			Entry(
				"with a method the route does not take",
				http.MethodGet,
				"/echo",
				nil,
				http.StatusMethodNotAllowed,
			),
			Entry(
				"with a body over the request size limit",
				http.MethodPost,
				"/echo",
				[]byte(`{"id":1,"message":"longer than sixteen bytes"}`),
				http.StatusRequestEntityTooLarge,
			),
			Entry(
				"on a stream route without a WebSocket upgrade",
				http.MethodGet,
				"/stream",
				nil,
				http.StatusUpgradeRequired,
			),
		)

		It(
			"should deliver a handler's result when it returns normally",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)
				server := router.NewStreamServer[testutil.Request, testutil.Response](
					"/stream",
				)
				server.Use(freighter.MiddlewareFunc(func(
					ctx freighter.Context,
					next freighter.Next,
				) (freighter.Context, error) {
					dCtx, cancel := context.WithCancelCause(ctx.Context)
					defer cancel(nil)
					ctx.Context = dCtx
					return next(ctx)
				}))
				server.BindHandler(func(
					_ context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					req, err := stream.Receive()
					if err != nil {
						return err
					}
					return stream.Send(testutil.Response(req))
				})
				addr := serveRouter(router)
				stream := MustSucceed(
					(&plainStreamClient{}).Stream(specCtx, addr+"/stream"),
				)
				Expect(
					stream.Send(testutil.Request{ID: 7, Message: "hello"}),
				).To(Succeed())
				Expect(MustSucceed(stream.Receive())).
					To(Equal(testutil.Response{ID: 7, Message: "hello"}))
				Expect(stream.Receive()).Error().To(MatchError(io.EOF))
			},
		)

		It(
			"should unblock a parked handler and tell the peer why when middleware cancels",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)
				errEnded := errors.New("session ended")
				endSession := make(chan struct{})
				server := router.NewStreamServer[testutil.Request, testutil.Response](
					"/stream",
				)
				server.Use(testutil.CancelOnClose(endSession, errEnded))
				handlerEntered := make(chan struct{})
				received := make(chan error, 1)
				server.BindHandler(func(
					_ context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					close(handlerEntered)
					_, err := stream.Receive()
					received <- err
					return err
				})
				addr := serveRouter(router)
				stream := MustSucceed(
					(&plainStreamClient{}).Stream(specCtx, addr+"/stream"),
				)
				Eventually(handlerEntered).Should(BeClosed())
				close(endSession)
				Eventually(received).Should(Receive())
				Expect(stream.Receive()).Error().
					To(MatchError(ContainSubstring("session ended")))
			},
		)
	})

	Describe("Use", func() {
		It(
			"should install middleware on every server registered before the call",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)

				var calls int
				server := router.NewUnaryServer[testutil.Request, testutil.Response](
					"/echo",
				)
				server.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				router.Use(freighter.MiddlewareFunc(func(
					ctx freighter.Context,
					next freighter.Next,
				) (freighter.Context, error) {
					calls++
					return next(ctx)
				}))
				addr := serveRouter(router)

				client := newUnaryClient(json.Codec)
				MustSucceed(
					client.Send(
						specCtx,
						addr+"/echo",
						testutil.Request{ID: 1, Message: "hi"},
					),
				)
				Expect(calls).To(Equal(1))
			},
		)

		It(
			"should not install middleware on servers registered after the call",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)

				var calls int
				router.Use(freighter.MiddlewareFunc(func(
					ctx freighter.Context,
					next freighter.Next,
				) (freighter.Context, error) {
					calls++
					return next(ctx)
				}))
				server := router.NewUnaryServer[testutil.Request, testutil.Response](
					"/echo",
				)
				server.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				addr := serveRouter(router)

				client := newUnaryClient(json.Codec)
				Expect(
					client.Send(
						specCtx,
						addr+"/echo",
						testutil.Request{ID: 1, Message: "hi"},
					),
				).To(Equal(testutil.Response{
					ID:      1,
					Message: "hi",
				}))
				Expect(calls).To(Equal(0))
			},
		)

		It(
			"should chain multiple middlewares in registration order",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)

				var order []string
				server := router.NewUnaryServer[testutil.Request, testutil.Response](
					"/echo",
				)
				server.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						order = append(order, "handler")
						return testutil.Response(req), nil
					},
				)
				router.Use(
					freighter.MiddlewareFunc(func(
						ctx freighter.Context,
						next freighter.Next,
					) (freighter.Context, error) {
						order = append(order, "first")
						return next(ctx)
					}),
					freighter.MiddlewareFunc(func(
						ctx freighter.Context,
						next freighter.Next,
					) (freighter.Context, error) {
						order = append(order, "second")
						return next(ctx)
					}),
				)
				addr := serveRouter(router)

				client := newUnaryClient(json.Codec)
				Expect(
					client.Send(
						specCtx,
						addr+"/echo",
						testutil.Request{ID: 1, Message: "hi"},
					),
				).To(Equal(testutil.Response{
					ID:      1,
					Message: "hi",
				}))
				Expect(order).To(Equal([]string{"first", "second", "handler"}))
			},
		)
	})
})

// netConnListener wraps each connection it accepts in a netConn.
type netConnListener struct{ net.Listener }

func (l netConnListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	return netConn{Conn: conn}, err
}

// netConn hides the type of its connection behind a NetConn method.
type netConn struct{ net.Conn }

func (c netConn) NetConn() net.Conn { return c.Conn }

type userKey struct{}

// userConn names a user to each request on it.
type userConn struct{ net.Conn }

func (userConn) ConnContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, userKey{}, "Core A")
}

var _ = Describe("ConnContext", func() {
	It("should let a wrapped connection add to the context", func(ctx SpecContext) {
		plain, far := net.Pipe()
		DeferCleanup(plain.Close)
		DeferCleanup(far.Close)
		conn := netConn{Conn: &cmux.MuxConn{Conn: userConn{Conn: plain}}}
		Expect(fhttp.ConnContext(ctx, conn).Value(userKey{})).To(Equal("Core A"))
		Expect(fhttp.ConnContext(ctx, plain).Value(userKey{})).To(BeNil())
	})
	DescribeTable(
		"should carry the TLS state of a connection that a cmux listener accepts",
		func(ctx SpecContext, wrap func(net.Listener) net.Listener) {
			// The test server supplies a certificate and a client that trusts it.
			certSource := httptest.NewTLSServer(http.NotFoundHandler())
			client := certSource.Client()
			tlsCfg := certSource.TLS.Clone()
			certSource.Close()
			DeferCleanup(client.CloseIdleConnections)

			router := MustSucceed(
				fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}),
			)
			secure, usesTLS := make(chan bool, 1), make(chan bool, 1)
			server := router.NewUnaryServer[testutil.Request, testutil.Response]("/")
			server.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				secure <- ctx.Sec.TLS.Used &&
					ctx.Sec.TLS.HandshakeComplete
				return next(ctx)
			}))
			server.BindHandler(
				func(_ context.Context, req testutil.Request) (testutil.Response, error) {
					return testutil.Response(req), nil
				},
			)
			lis := tls.NewListener(
				MustSucceed(net.Listen("tcp", "localhost:0")),
				tlsCfg,
			)
			mux := cmux.New(lis)
			matched := mux.Match(cmux.Any())
			srv := &http.Server{
				Handler: http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						usesTLS <- fhttp.UsesTLS(r)
						router.ServeHTTP(w, r)
					},
				),
				ReadHeaderTimeout: 5 * time.Second,
				ConnContext:       fhttp.ConnContext,
			}
			served := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(served)
				err := srv.Serve(wrap(matched))
				Expect(errors.Skip(
					err,
					http.ErrServerClosed,
					cmux.ErrListenerClosed,
					cmux.ErrServerClosed,
				)).To(Succeed())
			}()
			muxed := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(muxed)
				Expect(errors.Skip(mux.Serve(), net.ErrClosed)).To(Succeed())
			}()
			DeferCleanup(func(ctx SpecContext) {
				Expect(srv.Shutdown(ctx)).To(Succeed())
				Expect(errors.Skip(lis.Close(), net.ErrClosed)).To(Succeed())
				Eventually(served).Should(BeClosed())
				Eventually(muxed).Should(BeClosed())
			})
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"https://"+lis.Addr().String()+"/",
				bytes.NewReader([]byte(`{}`)),
			))
			req.Header.Set("Content-Type", "application/json")
			res := MustSucceed(httptestutil.Send(client.Do, req))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Eventually(secure).Should(Receive(BeTrue()))
			Eventually(usesTLS).Should(Receive(BeTrue()))
		},
		Entry("as accepted", func(l net.Listener) net.Listener { return l }),
		Entry(
			"wrapped in a connection with a NetConn method",
			func(l net.Listener) net.Listener { return netConnListener{Listener: l} },
		),
	)
})

var _ = Describe("TLSConn", func() {
	var plain net.Conn
	BeforeEach(func() {
		plain, _ = net.Pipe()
		DeferCleanup(plain.Close)
	})
	It("should find the TLS connection under a wrapped connection", func() {
		want := tls.Server(plain, &tls.Config{})
		Expect(MustBeOK(fhttp.TLSConn(want))).To(BeIdenticalTo(want))
		wrapped := netConn{Conn: &cmux.MuxConn{Conn: netConn{Conn: want}}}
		Expect(MustBeOK(fhttp.TLSConn(wrapped))).To(BeIdenticalTo(want))
	})
	It("should find none under a plain connection", func() {
		got, ok := fhttp.TLSConn(netConn{Conn: plain})
		Expect(ok).To(BeFalse())
		Expect(got).To(BeNil())
	})
})

var _ = Describe("Router.Run", func() {
	// newEchoRouter returns a router with an echo stream server at /stream, whose
	// handler sends each ctx it runs on to handled.
	newEchoRouter := func(handled chan<- context.Context) *fhttp.Router {
		GinkgoHelper()
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
			Errors:              errorCodec(),
			StreamWriteDeadline: testutil.WriteDeadline,
		}))
		router.NewStreamServer[testutil.Request, testutil.Response]("/stream").
			BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				handled <- ctx
				for {
					req, err := stream.Receive()
					if err != nil {
						return errors.Skip(err, io.EOF)
					}
					if err = stream.Send(testutil.Response(req)); err != nil {
						return err
					}
				}
			})
		return router
	}

	// endableRequests serves router, and ends the context of each request in flight
	// when end closes.
	endableRequests := func(
		router *fhttp.Router,
		end <-chan struct{},
	) address.Address {
		GinkgoHelper()
		_, addr := serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go func() {
				select {
				case <-end:
					cancel()
				case <-ctx.Done():
				}
			}()
			router.ServeHTTP(w, r.WithContext(ctx))
		}), true)
		return addr
	}

	echo := func(stream freighter.ClientStream[testutil.Request, testutil.Response]) {
		GinkgoHelper()
		Expect(stream.Send(testutil.Request{ID: 4, Message: "dog"})).To(Succeed())
		Expect(stream.Receive()).To(Equal(testutil.Response{ID: 4, Message: "dog"}))
	}

	It("should run a stream that opens before Run starts", func(ctx SpecContext) {
		handled := make(chan context.Context, 1)
		router := newEchoRouter(handled)
		_, addr := serve(router, true)
		opened := make(
			chan freighter.ClientStream[testutil.Request, testutil.Response],
			1,
		)
		go func() {
			defer GinkgoRecover()
			opened <- MustSucceed((&plainStreamClient{}).Stream(ctx, addr+"/stream"))
		}()
		Consistently(opened, 20*time.Millisecond).ShouldNot(Receive())
		StartRun(router.Run)
		var stream freighter.ClientStream[testutil.Request, testutil.Response]
		Eventually(opened).Should(Receive(&stream))
		Eventually(handled).Should(Receive())
		echo(stream)
		Expect(stream.CloseSend()).To(Succeed())
		Expect(stream.Receive()).Error().To(MatchError(io.EOF))
	})

	It("should give a stream the values of its request", func(ctx SpecContext) {
		handled := make(chan context.Context, 1)
		router := newEchoRouter(handled)
		StartRun(router.Run)
		_, addr := serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			router.ServeHTTP(w, r.WithContext(
				context.WithValue(r.Context(), userKey{}, "Core A"),
			))
		}), true)
		stream := MustSucceed((&plainStreamClient{}).Stream(ctx, addr+"/stream"))
		var streamCtx context.Context
		Eventually(handled).Should(Receive(&streamCtx))
		Expect(streamCtx.Value(userKey{})).To(Equal("Core A"))
		Expect(stream.CloseSend()).To(Succeed())
		Expect(stream.Receive()).Error().To(MatchError(io.EOF))
	})

	It("should fail a stream that opens after Run ends", func(ctx SpecContext) {
		handled := make(chan context.Context, 1)
		router := newEchoRouter(handled)
		StartRun(router.Run)()
		_, addr := serve(router, true)
		Expect((&plainStreamClient{}).Stream(ctx, addr+"/stream")).Error().
			To(MatchError(freighter.ErrStreamClosed))
		Consistently(handled, 20*time.Millisecond).ShouldNot(Receive())
	})

	It("should fail a stream whose request ends before Run starts", func(
		ctx SpecContext,
	) {
		handled := make(chan context.Context, 1)
		router := newEchoRouter(handled)
		end := make(chan struct{})
		addr := endableRequests(router, end)
		errs := make(chan error, 1)
		go func() {
			_, err := (&plainStreamClient{}).Stream(ctx, addr+"/stream")
			errs <- err
		}()
		Consistently(errs, 20*time.Millisecond).ShouldNot(Receive())
		close(end)
		Eventually(errs).Should(Receive(MatchError(freighter.ErrStreamClosed)))
		StartRun(router.Run)
		Consistently(handled, 20*time.Millisecond).ShouldNot(Receive())
	})

	It("should end a stream when its request ends", func(ctx SpecContext) {
		handled := make(chan context.Context, 1)
		router := newEchoRouter(handled)
		StartRun(router.Run)
		end := make(chan struct{})
		addr := endableRequests(router, end)
		stream := MustSucceed((&plainStreamClient{}).Stream(ctx, addr+"/stream"))
		var handlerCtx context.Context
		Eventually(handled).Should(Receive(&handlerCtx))
		echo(stream)
		Consistently(handlerCtx.Done(), 20*time.Millisecond).ShouldNot(BeClosed())
		close(end)
		Eventually(handlerCtx.Done()).Should(BeClosed())
		Expect(context.Cause(handlerCtx)).To(MatchError(context.Canceled))
		Expect(stream.Receive()).Error().To(MatchError(context.Canceled))
	})

	It("should end an open stream when its ctx ends and wait for its handler", func(
		ctx SpecContext,
	) {
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
			Errors:              errorCodec(),
			StreamWriteDeadline: testutil.WriteDeadline,
		}))
		var (
			entered = make(chan struct{})
			ended   = make(chan struct{})
			release = make(chan struct{})
		)
		router.NewStreamServer[testutil.Request, testutil.Response]("/stream").
			BindHandler(func(
				ctx context.Context,
				_ freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				close(entered)
				<-ctx.Done()
				close(ended)
				<-release
				return nil
			})
		stop := StartRun(router.Run)
		_, addr := serve(router, true)
		stream := MustSucceed((&plainStreamClient{}).Stream(ctx, addr+"/stream"))
		Eventually(entered).Should(BeClosed())
		Consistently(ended, 20*time.Millisecond).ShouldNot(BeClosed())
		stopped := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			stop()
			close(stopped)
		}()
		Eventually(ended).Should(BeClosed())
		Consistently(stopped, 20*time.Millisecond).ShouldNot(BeClosed())
		close(release)
		Eventually(stopped).Should(BeClosed())
		Expect(stream.Receive()).Error().To(MatchError(context.Canceled))
	})

	It("should fail a second Run", func(ctx SpecContext) {
		router := MustSucceed(
			fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}),
		)
		StartRun(router.Run)
		Expect(router.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	It("should leave no goroutine of a stream after Run returns", func(
		ctx SpecContext,
	) {
		ShouldNotLeakGoroutines()
		handled := make(chan context.Context, 3)
		router := newEchoRouter(handled)
		stop := StartRun(router.Run)
		_, addr := serve(router, true)
		streams := make(
			[]freighter.ClientStream[testutil.Request, testutil.Response],
			3,
		)
		for i := range streams {
			streams[i] = MustSucceed((&plainStreamClient{}).Stream(ctx, addr+"/stream"))
			Eventually(handled).Should(Receive())
			echo(streams[i])
		}
		Expect(streams[0].CloseSend()).To(Succeed())
		Expect(streams[0].Receive()).Error().To(MatchError(io.EOF))
		stop()
		for _, s := range streams[1:] {
			Expect(s.Receive()).Error().To(MatchError(context.Canceled))
		}
	})
})
