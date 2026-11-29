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
	"context"
	"io"
	"time"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	. "github.com/synnaxlabs/x/testutil"
)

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
				}
				Expect(cfg.Validate()).To(Succeed())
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
		It("should end the context only after the bound app shuts down", func() {
			router := MustSucceed(
				fhttp.NewRouter(
					GinkgoT().Context(),
					fhttp.RouterConfig{Errors: errorCodec()},
				),
			)
			app := newFiberApp(fiber.Config{})
			router.BindTo(app)
			ctx := router.Context()
			Expect(ctx.Err()).ToNot(HaveOccurred())
			Expect(app.Shutdown()).To(Succeed())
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

	Describe("BindTo", func() {
		It(
			"should register a unary route on the bound fiber app",
			func(specCtx SpecContext) {
				app := newFiberApp(fiber.Config{DisableKeepalive: true})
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
				router.BindTo(app)
				addr := serveApp(app)

				Eventually(func(g Gomega) {
					g.Expect(pollHealth("http://" + addr.String() + "/echo")).
						To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())

				client := MustSucceed(
					fhttp.NewUnaryClient[testutil.Request, testutil.Response](
						fhttp.UnaryClientConfig{
							Errors:   errorCodec(),
							Encoder:  json.Codec,
							Decoders: []xhttp.Decoder{json.Codec},
						},
					),
				)
				res := MustSucceed(
					client.Send(
						specCtx,
						addr+"/echo",
						testutil.Request{ID: 1, Message: "hi"},
					),
				)
				Expect(res).To(Equal(testutil.Response{ID: 1, Message: "hi"}))
			},
		)

		It(
			"should cancel in-flight streams when the bound fiber app shuts down",
			func(specCtx SpecContext) {
				app := newFiberApp(fiber.Config{})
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
				router.BindTo(app)

				addr := serveApp(app)

				Eventually(func(g Gomega) {
					g.Expect(
						pollHealth("http://" + addr.String() + "/anything"),
					).To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())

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

				Expect(app.Shutdown()).To(Succeed())
				Eventually(handlerCtxDone).Should(BeClosed())
				Expect(stream.CloseSend()).To(Succeed())
			},
		)

		It(
			"should deliver a handler's result when it returns normally",
			func(specCtx SpecContext) {
				app := newFiberApp(fiber.Config{})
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
				router.BindTo(app)
				addr := serveApp(app)
				Eventually(func(g Gomega) {
					g.Expect(pollHealth("http://" + addr.String() + "/anything")).
						To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())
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
				app := newFiberApp(fiber.Config{})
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
				server.Use(freighter.MiddlewareFunc(func(
					ctx freighter.Context,
					next freighter.Next,
				) (freighter.Context, error) {
					dCtx, cancel := context.WithCancelCause(ctx.Context)
					defer cancel(nil)
					go func() {
						select {
						case <-endSession:
							cancel(errEnded)
						case <-dCtx.Done():
						}
					}()
					ctx.Context = dCtx
					oCtx, err := next(ctx)
					if cause := context.Cause(dCtx); errors.Is(cause, errEnded) {
						return oCtx, cause
					}
					return oCtx, err
				}))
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
				router.BindTo(app)
				addr := serveApp(app)
				Eventually(func(g Gomega) {
					g.Expect(
						pollHealth("http://" + addr.String() + "/anything"),
					).To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())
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
				app := newFiberApp(fiber.Config{DisableKeepalive: true})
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
				router.BindTo(app)

				addr := serveApp(app)
				Eventually(func(g Gomega) {
					g.Expect(
						pollHealth("http://" + addr.String() + "/anything"),
					).To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())

				client := MustSucceed(
					fhttp.NewUnaryClient[testutil.Request, testutil.Response](
						fhttp.UnaryClientConfig{
							Errors:   errorCodec(),
							Encoder:  json.Codec,
							Decoders: []xhttp.Decoder{json.Codec},
						},
					),
				)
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
				app := newFiberApp(fiber.Config{DisableKeepalive: true})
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
				router.BindTo(app)

				addr := serveApp(app)
				Eventually(func(g Gomega) {
					g.Expect(
						pollHealth("http://" + addr.String() + "/anything"),
					).To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())

				client := MustSucceed(
					fhttp.NewUnaryClient[testutil.Request, testutil.Response](
						fhttp.UnaryClientConfig{
							Errors:   errorCodec(),
							Encoder:  json.Codec,
							Decoders: []xhttp.Decoder{json.Codec},
						},
					),
				)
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
				app := newFiberApp(fiber.Config{DisableKeepalive: true})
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
				router.BindTo(app)

				addr := serveApp(app)
				Eventually(func(g Gomega) {
					g.Expect(
						pollHealth("http://" + addr.String() + "/anything"),
					).To(Succeed())
				}).WithPolling(time.Millisecond).Should(Succeed())

				client := MustSucceed(
					fhttp.NewUnaryClient[testutil.Request, testutil.Response](
						fhttp.UnaryClientConfig{
							Errors:   errorCodec(),
							Encoder:  json.Codec,
							Decoders: []xhttp.Decoder{json.Codec},
						},
					),
				)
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
