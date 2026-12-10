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
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	ws "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Router", func() {
	Describe("BindTo", func() {
		// serveFiber serves router through Fiber, as the Core does until it moves to
		// net/http.
		serveFiber := func(router *fhttp.Router) address.Address {
			GinkgoHelper()
			app := fiber.New()
			app.Server().MaxIdleWorkerDuration = 100 * time.Millisecond
			router.BindTo(app)
			lis := MustSucceed(net.Listen("tcp", "localhost:0"))
			DeferCleanup(func() {
				Expect(app.Shutdown()).To(Succeed())
				Expect(errors.Skip(lis.Close(), net.ErrClosed)).To(Succeed())
			})
			go func() {
				defer GinkgoRecover()
				err := app.Listener(
					lis,
					fiber.ListenConfig{DisableStartupMessage: true},
				)
				Expect(errors.Skip(err, net.ErrClosed)).To(Succeed())
			}()
			return address.Address(lis.Addr().String())
		}

		It("should serve unary routes with their params", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
				Errors: errorCodec(),
			}))
			router.NewUnaryServer[testutil.Request, testutil.Response]("/echo").
				BindHandler(func(
					ctx context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					params := freighter.MDFromContext(ctx).Params
					host, _ := params.Get("Host")
					name, _ := params.Get("file_name")
					return testutil.Response{
						ID:      req.ID,
						Message: fmt.Sprint(host, "|", name),
					}, nil
				})
			addr := serveFiber(router)
			res := MustSucceed(newUnaryClient().Send(
				ctx,
				addr+"/echo?freighterctxfile_name=a&freighterctxHost=evil",
				testutil.Request{ID: 1},
			))
			Expect(res).To(Equal(testutil.Response{
				ID:      1,
				Message: addr.String() + "|a",
			}))
		})

		// post sends a JSON request to a Fiber-served route and returns the response.
		post := func(
			ctx context.Context,
			url string,
			req testutil.Request,
			header http.Header,
		) *http.Response {
			GinkgoHelper()
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, url,
				bytes.NewReader(MustSucceed(json.Codec.Encode(req))),
			))
			maps.Copy(httpReq.Header, header)
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Close = true
			res := MustSucceed((&http.Client{
				Transport: &http.Transport{DisableCompression: true},
			}).Do(httpReq))
			DeferCleanup(func() { Expect(res.Body.Close()).To(Succeed()) })
			return res
		}

		It("should pass the cookies to a unary handler", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
				Errors: errorCodec(),
			}))
			router.NewUnaryServer[testutil.Request, testutil.Response]("/cookie").
				BindHandler(func(
					ctx context.Context,
					_ testutil.Request,
				) (testutil.Response, error) {
					cookie, _ := freighter.MDFromContext(ctx).Get("Cookie")
					return testutil.Response{Message: fmt.Sprint(cookie)}, nil
				})
			addr := serveFiber(router)
			res := post(ctx, "http://"+addr.String()+"/cookie", testutil.Request{},
				http.Header{"Cookie": {"session=abc; theme=dark"}})
			var got testutil.Response
			Expect(json.Codec.Decode(MustSucceed(io.ReadAll(res.Body)), &got)).
				To(Succeed())
			Expect(got.Message).To(Equal("session=abc; theme=dark"))
		})

		It(
			"should gzip a streamed response for a client that accepts gzip",
			func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
					Errors: errorCodec(),
				}))
				router.NewUnaryServer[testutil.Request, testutil.Response](
					"/streaming",
					fhttp.WithRequestDecoders(json.Codec),
					fhttp.WithResponseEncoders(repeatingEncoder{}),
					fhttp.WithStreamingResponse(repeatingEncoder{}),
				).BindHandler(func(
					_ context.Context,
					req testutil.Request,
				) (testutil.Response, error) {
					return testutil.Response(req), nil
				})
				addr := serveFiber(router)
				res := post(
					ctx,
					"http://"+addr.String()+"/streaming",
					testutil.Request{ID: 3, Message: "ab"},
					http.Header{
						"Accept":          {"application/x-repeat"},
						"Accept-Encoding": {"gzip"},
					},
				)
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Encoding")).To(Equal("gzip"))
				gz := MustSucceed(gzip.NewReader(res.Body))
				Expect(io.ReadAll(gz)).To(Equal([]byte("ababab")))
			},
		)

		It(
			"should encode a unary request that shutdown cancels as interrupted",
			func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
					Errors: errorCodec(),
				}))
				entered := make(chan struct{})
				router.NewUnaryServer[testutil.Request, testutil.Response]("/wait").
					BindHandler(func(
						ctx context.Context,
						_ testutil.Request,
					) (testutil.Response, error) {
						close(entered)
						<-ctx.Done()
						return testutil.Response{}, ctx.Err()
					})
				app := fiber.New()
				app.Server().MaxIdleWorkerDuration = 100 * time.Millisecond
				router.BindTo(app)
				lis := MustSucceed(net.Listen("tcp", "localhost:0"))
				served := make(chan error, 1)
				go func() {
					served <- app.Listener(
						lis,
						fiber.ListenConfig{DisableStartupMessage: true},
					)
				}()
				res := make(chan *http.Response, 1)
				go func() {
					defer GinkgoRecover()
					res <- post(ctx, "http://"+lis.Addr().String()+"/wait",
						testutil.Request{}, nil)
				}()
				Eventually(entered).Should(BeClosed())
				Expect(app.Shutdown()).To(Succeed())
				var serveErr error
				Eventually(served).Should(Receive(&serveErr))
				Expect(errors.Skip(serveErr, net.ErrClosed)).To(Succeed())
				var r *http.Response
				Eventually(res).Should(Receive(&r))
				Expect(r.StatusCode).To(Equal(http.StatusBadRequest))
				var pld errors.Payload
				Expect(json.Codec.Decode(MustSucceed(io.ReadAll(r.Body)), &pld)).
					To(Succeed())
				Expect(pld.Type).To(Equal("freighter.interrupted"))
			},
		)

		It(
			"should take the stream token from the subprotocol and end the stream "+
				"when the app shuts down",
			func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
					Errors: errorCodec(),
				}))
				auth := make(chan any, 1)
				ended := make(chan struct{})
				router.NewStreamServer[testutil.Request, testutil.Response]("/hold").
					BindHandler(func(
						ctx context.Context,
						_ freighter.ServerStream[testutil.Request, testutil.Response],
					) error {
						v, _ := freighter.MDFromContext(ctx).Get("Authorization")
						auth <- v
						<-ctx.Done()
						close(ended)
						return ctx.Err()
					})
				app := fiber.New()
				app.Server().MaxIdleWorkerDuration = 100 * time.Millisecond
				router.BindTo(app)
				lis := MustSucceed(net.Listen("tcp", "localhost:0"))
				served := make(chan error, 1)
				go func() {
					served <- app.Listener(
						lis,
						fiber.ListenConfig{DisableStartupMessage: true},
					)
				}()
				dialer := &ws.Dialer{
					Subprotocols: []string{"synnax.v1", "synnax.token.sys_abc"},
				}
				conn, wsRes := MustSucceed2(dialer.DialContext(
					ctx,
					"ws://"+lis.Addr().String()+"/hold",
					http.Header{"Content-Type": {"application/json"}},
				))
				DeferCleanup(conn.Close)
				Expect(wsRes.Body.Close()).To(Succeed())
				Eventually(auth).Should(Receive(Equal("Bearer sys_abc")))
				Expect(app.Shutdown()).To(Succeed())
				var serveErr error
				Eventually(served).Should(Receive(&serveErr))
				Expect(errors.Skip(serveErr, net.ErrClosed)).To(Succeed())
				Eventually(ended).Should(BeClosed())
			},
		)

		It("should serve stream routes", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
				Errors: errorCodec(),
			}))
			router.NewStreamServer[testutil.Request, testutil.Response]("/stream").
				BindHandler(func(
					_ context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					req, err := stream.Receive()
					if err != nil {
						return err
					}
					return stream.Send(testutil.Response(req))
				})
			addr := serveFiber(router)
			client := MustSucceed(
				fhttp.NewStreamClient[testutil.Request, testutil.Response](
					fhttp.StreamClientConfig{Codec: json.Codec, Errors: errorCodec()},
				),
			)
			stream := MustSucceed(client.Stream(ctx, addr+"/stream"))
			Expect(stream.Send(testutil.Request{ID: 2, Message: "hi"})).To(Succeed())
			Expect(stream.Receive()).
				To(Equal(testutil.Response{ID: 2, Message: "hi"}))
			Expect(stream.CloseSend()).To(Succeed())
			Expect(stream.Receive()).Error().To(MatchError(io.EOF))
		})
	})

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
					fhttp.NewRouter(GinkgoT().Context(), fhttp.RouterConfig{
						Errors:                 errorCodec(),
						StreamMessageSizeLimit: 64,
					}),
				)
				Expect(router.StreamMessageSizeLimit()).To(Equal(int64(64)))
			})

			It("should default to 256 MiB", func() {
				router := MustSucceed(
					fhttp.NewRouter(
						GinkgoT().Context(),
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
					GinkgoT().Context(),
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			Expect(r).ToNot(BeNil())
		})

		It("should accept an explicit RouterConfig", func() {
			Expect(fhttp.NewRouter(GinkgoT().Context(), fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: 25 * time.Millisecond,
			})).ToNot(BeNil())
		})

		It("should accept multiple RouterConfigs", func() {
			Expect(fhttp.NewRouter(
				GinkgoT().Context(),
				fhttp.RouterConfig{
					Errors:              errorCodec(),
					StreamWriteDeadline: 5 * time.Millisecond,
				},
				fhttp.RouterConfig{StreamWriteDeadline: 50 * time.Millisecond},
			)).ToNot(BeNil())
		})
	})

	Describe("Context", func() {
		It("should end the context only after the router stops", func() {
			router := MustSucceed(
				fhttp.NewRouter(
					GinkgoT().Context(),
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			ctx := router.Context()
			Expect(ctx.Err()).To(Succeed())
			router.Stop()
			Expect(ctx.Done()).To(BeClosed())
		})
	})

	It(
		"should report an empty Report — the router itself is a passive container",
		func() {
			r := MustSucceed(
				fhttp.NewRouter(
					GinkgoT().Context(),
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			Expect(r.Report()).To(BeEmpty())
		},
	)

	Describe("ServeHTTP", func() {
		DescribeTable("should read the request body",
			func(body io.Reader, length int64, status int) {
				router := MustSucceed(fhttp.NewRouter(
					GinkgoT().Context(),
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

		It("should read a declared body larger than the first buffer", func() {
			router := MustSucceed(fhttp.NewRouter(
				GinkgoT().Context(),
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

		It("should declare the length of a small response", func() {
			router := MustSucceed(fhttp.NewRouter(
				GinkgoT().Context(),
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
			res := MustSucceed(client.Post(
				srv.URL+"/echo",
				"application/json",
				strings.NewReader(`{"id":1}`),
			))
			body := MustSucceed(io.ReadAll(res.Body))
			Expect(res.Body.Close()).To(Succeed())
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.ContentLength).To(Equal(int64(len(body))))
		})

		It("should answer a call whose error encodes as no error", func() {
			router := MustSucceed(fhttp.NewRouter(
				GinkgoT().Context(),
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
						GinkgoT().Context(),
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
					newUnaryClient().Send(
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

		It("should report the TLS state of the connection", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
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
			DeferCleanup(router.Stop)
			req := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, srv.URL+"/tls",
				bytes.NewReader(MustSucceed(json.Codec.Encode(testutil.Request{}))),
			))
			req.Header.Set("Content-Type", "application/json")
			req.Close = true
			res := MustSucceed(srv.Client().Do(req))
			DeferCleanup(res.Body.Close)
			var got testutil.Response
			Expect(json.Codec.Decode(MustSucceed(io.ReadAll(res.Body)), &got)).
				To(Succeed())
			Expect(got.Message).To(Equal("true true"))
		})

		DescribeTable(
			"should refuse a request that no route takes",
			func(ctx SpecContext, method, path string, body []byte, status int) {
				router := MustSucceed(fhttp.NewRouter(ctx, fhttp.RouterConfig{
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
				res := MustSucceed(http.DefaultClient.Do(req))
				Expect(res.Body.Close()).To(Succeed())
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
			"should cancel in-flight streams when the router stops",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						GinkgoT().Context(),
						fhttp.RouterConfig{Errors: errorCodec()},
					),
				)

				handlerEntered := make(chan struct{})
				handlerCtxDone := make(chan struct{})
				server := router.NewStreamServer[testutil.Request, testutil.Response](
					"/stream",
				)
				server.BindHandler(func(
					ctx context.Context,
					_ freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					close(handlerEntered)
					<-ctx.Done()
					close(handlerCtxDone)
					return ctx.Err()
				})
				addr := serveRouter(router)

				client := MustSucceed(
					fhttp.NewStreamClient[testutil.Request, testutil.Response](
						fhttp.StreamClientConfig{
							Codec:  json.Codec,
							Errors: errorCodec(),
						},
					),
				)
				stream := MustSucceed(client.Stream(specCtx, addr+"/stream"))
				Eventually(handlerEntered).Should(BeClosed())

				router.Stop()
				Eventually(handlerCtxDone).Should(BeClosed())
				Expect(stream.CloseSend()).To(Succeed())
			},
		)

		It(
			"should deliver a handler's result when it returns normally",
			func(specCtx SpecContext) {
				router := MustSucceed(
					fhttp.NewRouter(
						GinkgoT().Context(),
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
				client := MustSucceed(
					fhttp.NewStreamClient[testutil.Request, testutil.Response](
						fhttp.StreamClientConfig{
							Codec:  json.Codec,
							Errors: errorCodec(),
						},
					),
				)
				stream := MustSucceed(client.Stream(specCtx, addr+"/stream"))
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
						GinkgoT().Context(),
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
				client := MustSucceed(
					fhttp.NewStreamClient[testutil.Request, testutil.Response](
						fhttp.StreamClientConfig{
							Codec:  json.Codec,
							Errors: errorCodec(),
						},
					),
				)
				stream := MustSucceed(client.Stream(specCtx, addr+"/stream"))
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
						GinkgoT().Context(),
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

				client := newUnaryClient()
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
						GinkgoT().Context(),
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

				client := newUnaryClient()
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
						GinkgoT().Context(),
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

				client := newUnaryClient()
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

// newUnaryClient returns a JSON unary client of test requests and responses.
func newUnaryClient() freighter.UnaryClient[testutil.Request, testutil.Response] {
	GinkgoHelper()
	return MustSucceed(fhttp.NewUnaryClient[testutil.Request, testutil.Response](
		fhttp.UnaryClientConfig{
			Errors:   errorCodec(),
			Encoder:  json.Codec,
			Decoders: []xhttp.Decoder{json.Codec},
		},
	))
}
