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
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	fhttptestutil "github.com/synnaxlabs/freighter/http/testutil"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stream", Ordered, func() {
	var (
		server freighter.StreamServer[testutil.Request, testutil.Response]
		client freighter.StreamClient[testutil.Request, testutil.Response]
		addr   address.Address
	)

	BeforeAll(func() {
		ShouldNotLeakGoroutines()
		router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
			Errors:              errorCodec(),
			StreamWriteDeadline: testutil.WriteDeadline,
		}))
		server = router.NewStreamServer[testutil.Request, testutil.Response]("/")
		client = &plainStreamClient{}
		addr = serveRouter(router)
	})

	testutil.StreamSuite(func() (
		freighter.StreamServer[testutil.Request, testutil.Response],
		freighter.StreamClient[testutil.Request, testutil.Response],
		address.Address,
	) {
		return server, client, addr
	})

	Describe("Report", func() {
		It(
			"should report the stream server's protocol and the content types it can negotiate at upgrade time",
			func() {
				report := server.Report()
				Expect(report["protocol"]).To(Equal("websocket"))
				Expect(report["encodings"]).To(Equal([]string{"application/json"}))
			},
		)
	})

	Describe("Upgrade Negotiation", func() {
		DescribeTable(
			"should return 415 Unsupported Media Type when the upgrade request advertises a Content-Type with no registered codec",
			func(ctx context.Context, contentType string) {
				headers := http.Header{}
				headers.Set("Content-Type", contentType)
				_, res, err := fhttptestutil.Dial(
					ctx,
					&ws.Dialer{},
					"ws://"+addr.String()+"/",
					headers,
				)
				Expect(err).To(MatchError(ws.ErrBadHandshake))
				Expect(res.StatusCode).To(Equal(http.StatusUnsupportedMediaType))
			},
			Entry("an unknown codec", "application/x-no-such-codec"),
		)

		It(
			"should return 426 Upgrade Required when the request is not a websocket upgrade",
			func() {
				req := MustSucceed(http.NewRequest(
					http.MethodGet, "http://"+addr.String()+"/", http.NoBody,
				))
				req.Close = true
				res := MustSucceed(httptestutil.Send(http.DefaultClient.Do, req))
				Expect(res.StatusCode).To(Equal(http.StatusUpgradeRequired))
			},
		)
	})

	Describe("Rejected stream", func() {
		It("Should release the stream when a server middleware rejects it", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				_ freighter.Next,
			) (freighter.Context, error) {
				return ctx, errors.New("rejected")
			}))
			ownAddr := serveRouter(router)
			// A context that never ends, so only the client can release the stream.
			Expect(client.Stream(context.Background(), ownAddr)).
				Error().
				To(MatchError(ContainSubstring("rejected")))
		})
	})

	Describe("Concurrent send and receive", func() {
		It("Should not race a Send against a Receive", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.BindHandler(func(
				ctx context.Context,
				srv freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				for {
					req, err := srv.Receive(ctx)
					if errors.Is(err, io.EOF) {
						return nil
					}
					if err != nil {
						return err
					}
					if err = srv.Send(ctx, testutil.Response{ID: req.ID}); err != nil {
						return err
					}
				}
			})
			ownAddr := serveRouter(router)
			stream := MustSucceed(client.Stream(ctx, ownAddr))
			const n = 200
			sent := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(sent)
				for i := range n {
					Expect(stream.Send(ctx, testutil.Request{ID: i})).To(Succeed())
				}
			}()
			for i := range n {
				Expect(MustSucceed(stream.Receive(ctx)).ID).To(Equal(i))
			}
			Eventually(sent).Should(BeClosed())
			Expect(stream.CloseSend()).To(Succeed())
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		})
	})

	Describe("Receive after the stream ends", func() {
		It("Should return the same error on every call", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.BindHandler(func(
				context.Context,
				freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				return nil
			})
			ownAddr := serveRouter(router)
			stream := MustSucceed(client.Stream(ctx, ownAddr))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		})
	})

	Describe("Server receive after the client closes", func() {
		It("Should return the same error on every call", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			errs := make(chan error, 2)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				_, err := stream.Receive(ctx)
				errs <- err
				_, err = stream.Receive(ctx)
				errs <- err
				return nil
			})
			ownAddr := serveRouter(router)
			stream := MustSucceed((&plainStreamClient{}).Stream(ctx, ownAddr))
			Expect(stream.CloseSend()).To(Succeed())
			Eventually(errs).Should(Receive(MatchError(io.EOF)))
			Eventually(errs).Should(Receive(MatchError(io.EOF)))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		})
	})

	Describe("Handler that returns while a Receive blocks", func() {
		It("Should not read the connection from two goroutines", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			StartRun(router.Run)
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			received := make(chan error, 1)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				started := make(chan struct{})
				go func() {
					close(started)
					_, err := stream.Receive(ctx)
					received <- err
				}()
				<-started
				return nil
			})
			served := make(chan any, 1)
			_, ownAddr := serve(http.HandlerFunc(func(
				w http.ResponseWriter,
				r *http.Request,
			) {
				defer func() { served <- recover() }()
				router.ServeHTTP(w, r)
			}), true)
			stream := MustSucceed(client.Stream(ctx, ownAddr))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
			Eventually(received).Should(Receive())
			Eventually(served).Should(Receive(BeNil()))
		})
	})

	Describe("Negative write deadline", func() {
		It("Should send with no write deadline", func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: -1,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				req, err := stream.Receive(ctx)
				if err != nil {
					return err
				}
				return stream.Send(ctx, testutil.Response(req))
			})
			ownAddr := serveRouter(router)
			stream := MustSucceed((&plainStreamClient{}).Stream(ctx, ownAddr))
			Expect(stream.Send(ctx, testutil.Request{ID: 3})).To(Succeed())
			Expect(MustSucceed(stream.Receive(ctx)).ID).To(Equal(3))
			Expect(stream.Receive(ctx)).Error().To(MatchError(io.EOF))
		})
	})

	Describe("Message size limit", func() {
		It("Should fail a stream whose peer sends a message past the limit", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:                 errorCodec(),
				StreamWriteDeadline:    testutil.WriteDeadline,
				StreamMessageSizeLimit: 64,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			received := make(chan error, 1)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				_, err := stream.Receive(ctx)
				received <- err
				return err
			})
			ownAddr := serveRouter(router)
			stream := MustSucceed(client.Stream(ctx, ownAddr))
			Expect(
				stream.Send(ctx, testutil.Request{Message: strings.Repeat("a", 128)}),
			).
				To(Succeed())
			Eventually(received).Should(Receive(MatchError(freighter.ErrStreamClosed)))
			Expect(stream.CloseSend()).To(Succeed())
		})

		It("Should fail a stream whose message goes past the limit in a later frame",
			func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:                 errorCodec(),
					StreamWriteDeadline:    testutil.WriteDeadline,
					StreamMessageSizeLimit: 64,
				}))
				received := receiveOnce(router)
				conn := dialRaw(
					ctx,
					serveRouter(router),
					&ws.Dialer{WriteBufferSize: 32},
				)
				// The dialer sends a 32 byte frame each time its buffer fills. With 88
				// bytes, the first two frames reach the limit and only the final frame,
				// sent by Close, goes past it. The server then closes the connection
				// after the last write, so no write races the close.
				msg := []byte(`{"type":"data","payload":{"message":"` +
					strings.Repeat("a", 48) + `"}}`)
				Expect(msg).To(HaveLen(88))
				w := MustSucceed(conn.NextWriter(ws.BinaryMessage))
				MustSucceed(w.Write(msg))
				Expect(w.Close()).To(Succeed())
				Eventually(
					received,
				).Should(Receive(MatchError(freighter.ErrStreamClosed)))
			})
	})

	Describe("Message that does not decode", func() {
		It("Should return the decode error to the handler and the peer", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			received := receiveOnce(router)
			conn := dialRaw(ctx, serveRouter(router), &ws.Dialer{})
			Expect(conn.WriteMessage(
				ws.BinaryMessage,
				[]byte(`{"type":"data","payload":{"id":"one"}}`),
			)).To(Succeed())
			var err error
			Eventually(received).Should(Receive(&err))
			Expect(err).ToNot(MatchError(freighter.ErrStreamClosed))
			Expect(err).To(MatchError(ContainSubstring("id")))
			_, closeMsg := MustSucceed2(conn.ReadMessage())
			var msg fhttp.WSMessage[testutil.Response]
			Expect(json.Codec.Decode(closeMsg, &msg)).To(Succeed())
			Expect(msg.Type).To(Equal(fhttp.WSMessageTypeClose))
			Expect(errorCodec().Decode(msg.Err)).
				ToNot(MatchError(freighter.ErrStreamClosed))
		})

		It("Should not take an empty message for the end of the stream", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			received := receiveOnce(router)
			conn := dialRaw(ctx, serveRouter(router), &ws.Dialer{})
			Expect(conn.WriteMessage(ws.BinaryMessage, nil)).To(Succeed())
			var err error
			Eventually(received).Should(Receive(&err))
			Expect(err).To(MatchError(ContainSubstring("incomplete stream message")))
			Expect(err).ToNot(MatchError(io.EOF))
			Expect(err).ToNot(MatchError(freighter.ErrStreamClosed))
			_, closeMsg := MustSucceed2(conn.ReadMessage())
			var msg fhttp.WSMessage[testutil.Response]
			Expect(json.Codec.Decode(closeMsg, &msg)).To(Succeed())
			Expect(msg.Type).To(Equal(fhttp.WSMessageTypeClose))
			Expect(errorCodec().Decode(msg.Err)).ToNot(MatchError(io.EOF))
		})
	})

	Describe("WithAdditionalCodec", func() {
		// Serves its own router: stopping the shared one would strand later specs.
		It(
			"should construct the codec with a live context that ends with the stream",
			func(ctx SpecContext) {
				const contentType = "application/x-test"
				codecCtx := make(chan context.Context, 1)
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:              errorCodec(),
					StreamWriteDeadline: testutil.WriteDeadline,
				}))
				ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
					"/",
					fhttp.WithAdditionalCodec(
						contentType,
						func(ctx context.Context) encoding.Codec {
							codecCtx <- ctx
							return json.Codec
						},
					),
				)
				ownServer.BindHandler(func(
					ctx context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					_, err := stream.Receive(ctx)
					return err
				})
				ownAddr := serveRouter(router)
				headers := http.Header{}
				headers.Set("Content-Type", contentType)
				conn, _ := MustSucceed2(fhttptestutil.Dial(
					ctx, &ws.Dialer{}, "ws://"+ownAddr.String()+"/", headers,
				))
				var got context.Context
				Eventually(codecCtx).Should(Receive(&got))
				Expect(got.Err()).To(Succeed())
				Expect(conn.Close()).To(Succeed())
				Eventually(got.Done()).Should(BeClosed())
			},
		)
	})

	Describe("Subprotocol token", func() {
		var (
			ownAddr address.Address
			params  chan freighter.Params
		)
		BeforeEach(func(ctx SpecContext) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			params = make(chan freighter.Params, 1)
			ownServer.Use(freighter.MiddlewareFunc(func(
				ctx freighter.Context,
				next freighter.Next,
			) (freighter.Context, error) {
				params <- ctx.Params
				return next(ctx)
			}))
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				_, err := stream.Receive(ctx)
				return err
			})
			ownAddr = serveRouter(router)
		})

		dial := func(
			ctx context.Context,
			query string,
			subprotocols ...string,
		) httptestutil.Response {
			GinkgoHelper()
			headers := http.Header{}
			headers.Set("Content-Type", "application/json")
			dialer := &ws.Dialer{Subprotocols: subprotocols}
			conn, res := MustSucceed2(fhttptestutil.Dial(
				ctx, dialer, "ws://"+ownAddr.String()+"/"+query, headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			return res
		}

		It("Should take the token from the subprotocol and reply with only synnax.v1",
			func(ctx SpecContext) {
				res := dial(ctx, "", "synnax.v1", "synnax.token.sys_abc")
				Expect(res.Header.Get("Sec-WebSocket-Protocol")).
					To(Equal("synnax.v1"))
				var p freighter.Params
				Eventually(params).Should(Receive(&p))
				Expect(p["Authorization"]).To(Equal("Bearer sys_abc"))
				for k := range p {
					Expect(strings.ToLower(k)).ToNot(Equal("sec-websocket-protocol"))
				}
			},
		)

		It("Should ignore a token in the query",
			func(ctx SpecContext) {
				query := "?freighterctxAuthorization=Bearer%20sys_q"
				res := dial(ctx, query, "synnax.v1")
				Expect(res.Header.Get("Sec-WebSocket-Protocol")).
					To(Equal("synnax.v1"))
				Eventually(params).Should(Receive(
					Not(HaveKey("Authorization")),
				))
			},
		)

		It("Should reply with no subprotocol when the client asks for none",
			func(ctx SpecContext) {
				res := dial(ctx, "")
				Expect(res.Header.Get("Sec-WebSocket-Protocol")).To(BeEmpty())
				Eventually(params).Should(Receive(
					Not(HaveKey("Authorization")),
				))
			},
		)
	})
})

// Each spec serves its own router, so the specs can run in parallel.
var _ = Describe("Stream", func() {
	Describe("Keep-alive", func() {
		var ownAddr address.Address
		BeforeEach(func() {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				_, err := stream.Receive(ctx)
				return err
			})
			ownAddr = serveRouter(router)
		})

		dial := func(ctx context.Context, query string) *ws.Conn {
			GinkgoHelper()
			headers := http.Header{}
			headers.Set("Content-Type", "application/json")
			conn, _ := MustSucceed2(fhttptestutil.Dial(
				ctx, &ws.Dialer{}, "ws://"+ownAddr.String()+"/"+query, headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			return conn
		}

		read := func(conn *ws.Conn) fhttp.WSMessage[testutil.Response] {
			GinkgoHelper()
			t, data := MustSucceed2(conn.ReadMessage())
			Expect(t).To(Equal(ws.BinaryMessage))
			var msg fhttp.WSMessage[testutil.Response]
			Expect(json.Codec.Decode(data, &msg)).To(Succeed())
			return msg
		}

		readKeepAlive := func(conn *ws.Conn) time.Duration {
			GinkgoHelper()
			t, data := MustSucceed2(conn.ReadMessage())
			Expect(t).To(Equal(ws.TextMessage))
			var msg struct {
				Type    string `json:"type"`
				Elapsed int64  `json:"elapsed"`
			}
			Expect(json.Codec.Decode(data, &msg)).To(Succeed())
			Expect(msg.Type).To(Equal("keep_alive"))
			return time.Duration(msg.Elapsed)
		}

		It("Should send a keep-alive before the open ack and on each interval", func(
			ctx SpecContext,
		) {
			conn := dial(ctx, "?freighterctxkeep_alive=1000000000")
			readKeepAlive(conn)
			Expect(read(conn).Type).To(Equal(fhttp.WSMessageTypeOpen))
			start := time.Now()
			readKeepAlive(conn)
			Expect(time.Since(start)).
				To(BeNumerically("~", time.Second, 500*time.Millisecond))
		})

		It("Should stamp each keep-alive with the time since the first one", func(
			ctx SpecContext,
		) {
			conn := dial(ctx, "?freighterctxkeep_alive=1000000000")
			first := readKeepAlive(conn)
			Expect(first).To(BeZero())
			Expect(read(conn).Type).To(Equal(fhttp.WSMessageTypeOpen))
			Expect(readKeepAlive(conn) - first).
				To(BeNumerically("~", time.Second, 100*time.Millisecond))
		})

		DescribeTable("Should send no keep-alive when the client asks for none", func(
			ctx SpecContext,
			query string,
		) {
			conn := dial(ctx, query)
			Expect(read(conn).Type).To(Equal(fhttp.WSMessageTypeOpen))
			received := make(chan int, 1)
			// Ends when the cleanup closes the connection.
			go func() {
				if t, _, err := conn.ReadMessage(); err == nil {
					received <- t
				}
			}()
			Consistently(received, 1500*time.Millisecond).ShouldNot(Receive())
		},
			Entry("no parameter", ""),
			Entry("a zero interval", "?freighterctxkeep_alive=0"),
		)

		DescribeTable(
			"Should fail the open on an invalid interval",
			func(
				ctx SpecContext,
				value string,
				message string,
			) {
				conn := dial(ctx, "?freighterctxkeep_alive="+value)
				msg := read(conn)
				Expect(msg.Type).To(Equal(fhttp.WSMessageTypeClose))
				Expect(msg.Err.Data).To(ContainSubstring(message))
			},
			Entry(
				"below the minimum",
				"999999999",
				"keep_alive: must be greater than or equal to 1s",
			),
			Entry(
				"not an integer",
				"5s",
				"keep_alive: must be an integer of nanoseconds",
			),
		)

		It("Should end a blocked Receive when a keep-alive cannot be sent", func(
			ctx SpecContext,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:              errorCodec(),
				StreamWriteDeadline: testutil.WriteDeadline,
			}))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			received := make(chan error, 1)
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				// Fills the socket of a peer that never reads, until a send passes the
				// write deadline and breaks the connection's writes.
				go func() {
					msg := testutil.Response{Message: strings.Repeat("a", 1<<20)}
					for {
						if err := stream.Send(ctx, msg); err != nil {
							return
						}
					}
				}()
				_, err := stream.Receive(ctx)
				received <- err
				return err
			})
			ownAddr := serveRouter(router)
			headers := http.Header{}
			headers.Set("Content-Type", "application/json")
			conn, _ := MustSucceed2(fhttptestutil.Dial(
				ctx,
				&ws.Dialer{},
				"ws://"+ownAddr.String()+"/?freighterctxkeep_alive=1000000000",
				headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			Eventually(received, 5*time.Second).
				Should(Receive(MatchError(freighter.ErrStreamClosed)))
		})
	})

	Describe("Parts", func() {
		const (
			partSize  = 256
			keepAlive = "?freighterctxkeep_alive=1000000000"
		)
		var (
			long  testutil.Response
			short testutil.Response
		)
		BeforeEach(func() {
			long = testutil.Response{ID: 1, Message: strings.Repeat("a", 2000)}
			short = testutil.Response{ID: 2}
		})

		// serveHandler serves handler on its own router.
		serveHandler := func(
			cfg fhttp.RouterConfig,
			handler func(
				context.Context,
				freighter.ServerStream[testutil.Request, testutil.Response],
			) error,
		) address.Address {
			GinkgoHelper()
			cfg.Errors = errorCodec()
			router := MustSucceed(fhttp.NewRouter(cfg))
			ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
				"/",
			)
			ownServer.BindHandler(handler)
			ownAddr := serveRouter(router)
			return ownAddr
		}

		// serve sends msgs on each stream, then waits for the client to close it.
		serve := func(
			cfg fhttp.RouterConfig,
			msgs ...testutil.Response,
		) address.Address {
			GinkgoHelper()
			return serveHandler(cfg, func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				for _, msg := range msgs {
					if err := stream.Send(ctx, msg); err != nil {
						return err
					}
				}
				_, err := stream.Receive(ctx)
				return err
			})
		}

		dial := func(ctx context.Context, addr address.Address, query string) *ws.Conn {
			GinkgoHelper()
			headers := http.Header{}
			headers.Set("Content-Type", "application/json")
			conn, _ := MustSucceed2(fhttptestutil.Dial(
				ctx, &ws.Dialer{}, "ws://"+addr.String()+"/"+query, headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			return conn
		}

		type received struct {
			msg   fhttp.WSMessage[testutil.Response]
			parts int
			// interleaved is whether a keep-alive arrived between two parts.
			interleaved bool
		}

		// readPaced joins the parts of the next message, and sleeps for pause(r) after
		// each part but the last.
		readPaced := func(
			conn *ws.Conn,
			size int,
			pause func(r received) time.Duration,
		) received {
			GinkgoHelper()
			var (
				r      received
				joined []byte
				marked bool
			)
			for {
				t, data := MustSucceed2(conn.ReadMessage())
				if t == ws.TextMessage {
					if string(data) == `{"type":"part"}` {
						Expect(marked).To(BeFalse())
						marked = true
						continue
					}
					Expect(string(data)).To(HavePrefix(`{"type":"keep_alive"`))
					r.interleaved = r.interleaved || r.parts > 0
					continue
				}
				r.parts++
				joined = append(joined, data...)
				if !marked {
					Expect(len(data)).To(BeNumerically("<=", size))
					break
				}
				Expect(data).To(HaveLen(size))
				marked = false
				time.Sleep(pause(r))
			}
			Expect(json.Codec.Decode(joined, &r.msg)).To(Succeed())
			return r
		}

		// read joins the parts of the next message, and sleeps for pause after each
		// part but the last.
		read := func(conn *ws.Conn, size int, pause time.Duration) received {
			GinkgoHelper()
			return readPaced(conn, size, func(received) time.Duration { return pause })
		}

		It("Should send a large message in parts to a client that asks for "+
			"keep-alives", func(ctx SpecContext) {
			addr := serve(fhttp.RouterConfig{StreamPartSize: partSize}, long, short)
			conn := dial(ctx, addr, keepAlive)
			Expect(read(conn, partSize, 0).msg.Type).To(Equal(fhttp.WSMessageTypeOpen))
			r := read(conn, partSize, 0)
			Expect(r.msg.Payload).To(Equal(long))
			Expect(r.parts).To(BeNumerically(">", 1))
			r = read(conn, partSize, 0)
			Expect(r.msg.Payload).To(Equal(short))
			Expect(r.parts).To(Equal(1))
		})

		DescribeTable("Should mark every part but the last of a message that fills "+
			"its parts", func(ctx SpecContext, parts int) {
			msg := long
			var buf bytes.Buffer
			for {
				buf.Reset()
				Expect(json.Codec.EncodeStream(&buf, fhttp.WSMessage[testutil.Response]{
					Type:    fhttp.WSMessageTypeData,
					Payload: msg,
				})).To(Succeed())
				if buf.Len()%parts == 0 {
					break
				}
				msg.Message += "a"
			}
			size := buf.Len() / parts
			addr := serve(fhttp.RouterConfig{StreamPartSize: size}, msg)
			conn := dial(ctx, addr, keepAlive)
			read(conn, size, 0)
			r := read(conn, size, 0)
			Expect(r.msg.Payload).To(Equal(msg))
			Expect(r.parts).To(Equal(parts))
		},
			Entry("one part", 1),
			Entry("three parts", 3),
		)

		It("Should send a keep-alive between the parts of a message", func(
			ctx SpecContext,
		) {
			huge := testutil.Response{Message: strings.Repeat("a", 32<<20)}
			size := 64 << 10
			addr := serve(fhttp.RouterConfig{StreamPartSize: size}, huge)
			conn := dial(ctx, addr, keepAlive)
			read(conn, size, 0)
			// The server encodes the whole message before its first part, which takes
			// more than one interval under the race detector. Slow reads from the first
			// part on keep the server inside the message for several intervals.
			r := readPaced(conn, size, func(r received) time.Duration {
				if r.interleaved {
					return 0
				}
				return 20 * time.Millisecond
			})
			Expect(r.msg.Payload).To(Equal(huge))
			Expect(r.interleaved).To(BeTrue())
		})

		It("Should apply the write deadline to each part", func(ctx SpecContext) {
			huge := testutil.Response{Message: strings.Repeat("a", 16<<20)}
			size := 256 << 10
			deadline := time.Second
			sent := make(chan time.Duration, 1)
			addr := serveHandler(fhttp.RouterConfig{
				StreamPartSize:      size,
				StreamWriteDeadline: deadline,
			}, func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, testutil.Response],
			) error {
				start := time.Now()
				if err := stream.Send(ctx, huge); err != nil {
					return err
				}
				sent <- time.Since(start)
				_, err := stream.Receive(ctx)
				return err
			})
			conn := dial(ctx, addr, keepAlive)
			read(conn, size, 0)
			// Each part waits about one pause for room in the socket buffers, far below
			// the deadline.
			r := read(conn, size, 50*time.Millisecond)
			Expect(r.msg.Payload).To(Equal(huge))
			Eventually(sent).Should(Receive(BeNumerically(">", deadline)))
		})

		It("Should default the part size to 1 MiB", func(ctx SpecContext) {
			huge := testutil.Response{Message: strings.Repeat("a", 3<<20)}
			addr := serve(fhttp.RouterConfig{}, huge)
			conn := dial(ctx, addr, keepAlive)
			read(conn, 1<<20, 0)
			r := read(conn, 1<<20, 0)
			Expect(r.msg.Payload).To(Equal(huge))
			Expect(r.parts).To(Equal(4))
		})

		It("Should send a large message whole to a client that asks for no "+
			"keep-alives", func(ctx SpecContext) {
			addr := serve(fhttp.RouterConfig{StreamPartSize: partSize}, long)
			conn := dial(ctx, addr, "")
			t, data := MustSucceed2(conn.ReadMessage())
			Expect(t).To(Equal(ws.BinaryMessage))
			var msg fhttp.WSMessage[testutil.Response]
			Expect(json.Codec.Decode(data, &msg)).To(Succeed())
			Expect(msg.Type).To(Equal(fhttp.WSMessageTypeOpen))
			t, data = MustSucceed2(conn.ReadMessage())
			Expect(t).To(Equal(ws.BinaryMessage))
			Expect(len(data)).To(BeNumerically(">", partSize))
			Expect(json.Codec.Decode(data, &msg)).To(Succeed())
			Expect(msg.Payload).To(Equal(long))
		})
	})

	Describe("Failed encode", func() {
		type floatResponse struct {
			Message string  `json:"message"`
			Value   float64 `json:"value"`
		}

		// next joins the parts of the next message and decodes it.
		next := func(conn *ws.Conn) fhttp.WSMessage[floatResponse] {
			GinkgoHelper()
			var (
				joined []byte
				marked bool
			)
			for {
				t, data := MustSucceed2(conn.ReadMessage())
				if t == ws.TextMessage {
					marked = string(data) == `{"type":"part"}`
					continue
				}
				joined = append(joined, data...)
				if !marked {
					break
				}
				marked = false
			}
			var msg fhttp.WSMessage[floatResponse]
			Expect(json.Codec.Decode(joined, &msg)).To(Succeed())
			return msg
		}

		DescribeTable("Should send nothing of a message that fails to encode", func(
			ctx SpecContext,
			query string,
		) {
			router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
				Errors:         errorCodec(),
				StreamPartSize: 256,
			}))
			ownServer := router.NewStreamServer[testutil.Request, floatResponse]("/")
			ownServer.BindHandler(func(
				ctx context.Context,
				stream freighter.ServerStream[testutil.Request, floatResponse],
			) error {
				// JSON has no NaN, so the codec fails after it writes the message.
				Expect(stream.Send(ctx, floatResponse{
					Message: strings.Repeat("a", 4096),
					Value:   math.NaN(),
				})).To(MatchError(ContainSubstring("unsupported value: NaN")))
				Expect(stream.Send(ctx, floatResponse{Message: "ok", Value: 1})).
					To(Succeed())
				_, err := stream.Receive(ctx)
				return err
			})
			ownAddr := serveRouter(router)
			headers := http.Header{}
			headers.Set("Content-Type", "application/json")
			conn, _ := MustSucceed2(fhttptestutil.Dial(
				ctx, &ws.Dialer{}, "ws://"+ownAddr.String()+"/"+query, headers,
			))
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			Expect(next(conn).Type).To(Equal(fhttp.WSMessageTypeOpen))
			Expect(next(conn).Payload).
				To(Equal(floatResponse{Message: "ok", Value: 1}))
		},
			Entry("in parts", "?freighterctxkeep_alive=1000000000"),
			Entry("whole", ""),
		)
	})

	Describe("Shutdown", func() {
		It(
			"should stop serving a stream whose peer never answers the close message",
			func(ctx SpecContext) {
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:              errorCodec(),
					StreamWriteDeadline: testutil.WriteDeadline,
				}))
				ownServer := router.NewStreamServer[testutil.Request, testutil.Response](
					"/",
				)
				serving := make(chan struct{})
				ownServer.BindHandler(func(
					ctx context.Context,
					stream freighter.ServerStream[testutil.Request, testutil.Response],
				) error {
					close(serving)
					_, err := stream.Receive(ctx)
					return err
				})
				stop := StartRun(router.Run)
				_, ownAddr := serve(router, true)

				// A raw peer that upgrades and then never reads. Control frames are
				// only processed inside a read, so the close message goes unanswered.
				headers := http.Header{}
				headers.Set("Content-Type", "application/json")
				conn, _ := MustSucceed2(fhttptestutil.Dial(
					ctx, &ws.Dialer{}, "ws://"+ownAddr.String()+"/", headers,
				))
				DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
				Eventually(serving).Should(BeClosed())

				stopped := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					stop()
					close(stopped)
				}()
				Eventually(stopped, 5*time.Second).Should(BeClosed())
			},
		)
	})
})

// receiveOnce binds a JSON stream server at "/" on router that receives one message,
// and returns a channel with the error of that receive.
func receiveOnce(router *fhttp.Router) <-chan error {
	GinkgoHelper()
	server := router.NewStreamServer[testutil.Request, testutil.Response]("/")
	received := make(chan error, 1)
	server.BindHandler(func(
		ctx context.Context,
		stream freighter.ServerStream[testutil.Request, testutil.Response],
	) error {
		_, err := stream.Receive(ctx)
		received <- err
		return err
	})
	return received
}

// dialRaw opens a JSON WebSocket stream at addr with dialer and reads its open message.
func dialRaw(ctx context.Context, addr address.Address, dialer *ws.Dialer) *ws.Conn {
	GinkgoHelper()
	headers := http.Header{}
	headers.Set("Content-Type", json.Codec.ContentType())
	conn, res, err := dialer.DialContext(ctx, "ws://"+addr.String()+"/", headers)
	if res != nil {
		_, copyErr := io.Copy(io.Discard, res.Body)
		err = errors.Combine(err, errors.Combine(copyErr, res.Body.Close()))
	}
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(conn.Close)
	_, open := MustSucceed2(conn.ReadMessage())
	Expect(string(open)).To(ContainSubstring(`"open"`))
	return conn
}
