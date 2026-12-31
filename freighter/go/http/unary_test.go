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
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/gob"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	unaryServer                 freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerJSONOnly         freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerGobOnly          freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerTwoEncoders      freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerFailingEncoder   freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerStreaming        freighter.UnaryServer[testutil.Request, testutil.Response]
	unaryServerClosing          freighter.UnaryServer[testutil.Request, *closingResponse]
	closingResponses            = make(chan *closingResponse, 1)
	unaryClient                 freighter.UnaryClient[testutil.Request, testutil.Response]
	unaryAddr                   address.Address
	errFailingEncoderEncodeFail = errors.New("failing encoder: encode rejected by test")
	errTruncatingEncoderFail    = errors.New("truncating encoder: failed partway")
)

// gobCodec is a second codec for the content negotiation specs.
var gobCodec xhttp.Codec = gobHTTPCodec{Codec: gob.Codec}

type gobHTTPCodec struct{ encoding.Codec }

func (gobHTTPCodec) ContentType() string { return "application/x-gob" }

// failingEncoder is a unary-server response encoder whose EncodeStream always returns
// an error. It is used to drive the encodeAndWrite error path in unary_server.go
// without modifying production codecs.
type failingEncoder struct{}

func (failingEncoder) ContentType() string { return "application/x-fail" }

func (failingEncoder) EncodeStream(context.Context, io.Writer, any) error {
	return errFailingEncoderEncodeFail
}

// repeatingEncoder is a unary-server response encoder that writes the response message
// once per byte of its ID, in as many writes. It is used to drive the streaming
// response path in unary_server.go.
type repeatingEncoder struct{}

func (repeatingEncoder) ContentType() string { return "application/x-repeat" }

func (repeatingEncoder) EncodeStream(_ context.Context, w io.Writer, v any) error {
	res, ok := v.(testutil.Response)
	if !ok {
		return errors.Newf("repeating encoder cannot encode %T", v)
	}
	for range res.ID {
		if _, err := w.Write([]byte(res.Message)); err != nil {
			return err
		}
	}
	return nil
}

// truncatingEncoder is a unary-server response encoder that writes the response
// message once per byte of its ID, then fails.
type truncatingEncoder struct{}

func (truncatingEncoder) ContentType() string { return "application/x-truncate" }

func (truncatingEncoder) EncodeStream(ctx context.Context, w io.Writer, v any) error {
	if err := (repeatingEncoder{}).EncodeStream(ctx, w, v); err != nil {
		return err
	}
	return errTruncatingEncoderFail
}

// echoingEncoder is a unary-server response encoder that writes the response message
// once. The streaming route leaves it out of WithStreamingResponse, so it drives the
// uncompressed half of the streaming path.
type echoingEncoder struct{}

func (echoingEncoder) ContentType() string { return "application/x-echo" }

func (echoingEncoder) EncodeStream(_ context.Context, w io.Writer, v any) error {
	res, ok := v.(testutil.Response)
	if !ok {
		return errors.Newf("echoing encoder cannot encode %T", v)
	}
	_, err := w.Write([]byte(res.Message))
	return err
}

// encodeContexts receives the context that waitingEncoder gets.
var encodeContexts = make(chan context.Context, 1)

// waitingEncoder is a unary-server response encoder that sends its context on
// encodeContexts, then writes nothing until the context ends.
type waitingEncoder struct{}

func (waitingEncoder) ContentType() string { return "application/x-wait" }

func (waitingEncoder) EncodeStream(ctx context.Context, _ io.Writer, _ any) error {
	encodeContexts <- ctx
	<-ctx.Done()
	return ctx.Err()
}

// failAfterHandlerHeader asks the closing route to fail after its handler returns.
const failAfterHandlerHeader = "Fail-After-Handler"

// closingResponse is a unary-server response that records whether it was closed.
type closingResponse struct{ closed atomic.Bool }

var _ io.Closer = (*closingResponse)(nil)

// Close implements io.Closer.
func (r *closingResponse) Close() error {
	r.closed.Store(true)
	return nil
}

// closingEncoder is a unary-server response encoder that writes a fixed body for a
// closingResponse.
type closingEncoder struct{}

func (closingEncoder) ContentType() string { return "application/x-closing" }

func (closingEncoder) EncodeStream(_ context.Context, w io.Writer, v any) error {
	if _, ok := v.(*closingResponse); !ok {
		return errors.Newf("closing encoder cannot encode %T", v)
	}
	_, err := w.Write([]byte("ok"))
	return err
}

var _ = BeforeSuite(func() {
	ShouldNotLeakGoroutines()
	mux := http.NewServeMux()
	router := MustSucceed(
		fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}),
	)
	mux.Handle("/", router)
	unaryServer = router.NewUnaryServer[testutil.Request, testutil.Response]("/")
	unaryServerJSONOnly = router.NewUnaryServer[testutil.Request, testutil.Response](
		"/json-only",
		fhttp.WithRequestDecoders(json.Codec),
		fhttp.WithResponseEncoders(fhttp.NewEncoder(json.Codec)),
	)
	unaryServerGobOnly = router.NewUnaryServer[testutil.Request, testutil.Response](
		"/gob-only",
		fhttp.WithRequestDecoders(gobCodec),
		fhttp.WithResponseEncoders(fhttp.NewEncoder(gobCodec)),
	)
	unaryServerTwoEncoders = router.NewUnaryServer[testutil.Request, testutil.Response](
		"/two-encoders",
		fhttp.WithResponseEncoders(
			fhttp.NewEncoder(gobCodec),
			fhttp.NewEncoder(json.Codec),
		),
	)
	unaryServerFailingEncoder = router.NewUnaryServer[testutil.Request, testutil.Response](
		"/encode-failure",
		fhttp.WithRequestDecoders(json.Codec),
		fhttp.WithResponseEncoders(failingEncoder{}),
	)
	unaryServerStreaming = router.NewUnaryServer[testutil.Request, testutil.Response](
		"/streaming",
		fhttp.WithRequestDecoders(json.Codec),
		fhttp.WithResponseEncoders(
			repeatingEncoder{},
			echoingEncoder{},
			truncatingEncoder{},
			waitingEncoder{},
		),
		fhttp.WithStreamingResponse(repeatingEncoder{}, truncatingEncoder{}),
	)
	unaryServerStreaming.BindHandler(
		func(_ context.Context, req testutil.Request) (testutil.Response, error) {
			return testutil.Response(req), nil
		},
	)
	unaryServerClosing = router.NewUnaryServer[testutil.Request, *closingResponse](
		"/closing",
		fhttp.WithRequestDecoders(json.Codec),
		fhttp.WithResponseEncoders(closingEncoder{}),
		fhttp.WithStreamingResponse(),
	)
	unaryServerClosing.BindHandler(
		func(context.Context, testutil.Request) (*closingResponse, error) {
			res := &closingResponse{}
			closingResponses <- res
			return res, nil
		},
	)
	unaryServerClosing.Use(freighter.MiddlewareFunc(func(
		ctx freighter.Context,
		next freighter.Next,
	) (freighter.Context, error) {
		oCtx, err := next(ctx)
		if _, fail := ctx.Get(failAfterHandlerHeader); fail && err == nil {
			err = errors.New("failed after the handler")
		}
		return oCtx, err
	}))
	unaryClient = newUnaryClient(json.Codec)
	_, unaryAddr = serve(mux, false)
})

// writerEncoder is a response encoder that writes the body itself.
type writerEncoder func(w io.Writer) error

func (writerEncoder) ContentType() string { return "application/x-writer" }

func (e writerEncoder) EncodeStream(_ context.Context, w io.Writer, _ any) error {
	return e(w)
}

// slowReader takes what a slow client reads, with a pause after each 512 KiB.
type slowReader struct {
	pause time.Duration
	taken int
}

func (s *slowReader) Write(p []byte) (int, error) {
	if s.taken += len(p); s.taken >= 512<<10 {
		s.taken = 0
		time.Sleep(s.pause)
	}
	return len(p), nil
}

// stoppedReader takes what a client reads that stops after its first read until the
// function returns.
type stoppedReader struct {
	until func()
	once  sync.Once
}

func (s *stoppedReader) Write(p []byte) (int, error) {
	s.once.Do(s.until)
	return len(p), nil
}

// writeOnce returns an encoder that writes size bytes at once.
func writeOnce(size int) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := w.Write(make([]byte, size))
		return err
	}
}

// writeAndWait returns an encoder that waits after each of its three writes.
func writeAndWait(wait time.Duration) func(io.Writer) error {
	return func(w io.Writer) error {
		for range 3 {
			if _, err := w.Write(make([]byte, 8192)); err != nil {
				return err
			}
			time.Sleep(wait)
		}
		return nil
	}
}

var _ = Describe("Unary", func() {
	testutil.UnarySuite(func() (
		freighter.UnaryServer[testutil.Request, testutil.Response],
		freighter.UnaryClient[testutil.Request, testutil.Response],
		address.Address,
	) {
		return unaryServer, unaryClient, unaryAddr
	})

	Describe("Content Negotiation", func() {
		bindEcho := func() {
			unaryServer.BindHandler(
				func(_ context.Context, req testutil.Request) (testutil.Response, error) {
					return testutil.Response(req), nil
				},
			)
		}
		bindError := func() {
			unaryServer.BindHandler(
				func(_ context.Context, _ testutil.Request) (testutil.Response, error) {
					return testutil.Response{}, testutil.ErrCustom
				},
			)
		}
		roundTrip := func(
			ctx context.Context,
			contentType string,
			accept string,
			body []byte,
		) httptestutil.Response {
			GinkgoHelper()
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"http://"+unaryAddr.String()+"/",
				bytes.NewReader(body),
			))
			httpReq.Header.Set("Content-Type", contentType)
			if accept != "" {
				httpReq.Header.Set("Accept", accept)
			}
			return MustSucceed(httptestutil.Send(http.DefaultClient.Do, httpReq))
		}

		It(
			"should return 406 Not Acceptable when Accept asks only for gob",
			func(ctx context.Context) {
				bindEcho()
				req := testutil.Request{ID: 7, Message: "hello"}
				body := MustSucceed(json.Codec.Encode(req))
				httpRes := roundTrip(
					ctx,
					"application/json",
					"application/x-gob",
					body,
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusNotAcceptable))
			},
		)

		It(
			"should return 415 Unsupported Media Type for a gob request",
			func(ctx context.Context) {
				bindEcho()
				req := testutil.Request{ID: 8, Message: "world"}
				body := MustSucceed(gobCodec.Encode(req))
				httpRes := roundTrip(
					ctx,
					"application/x-gob",
					"application/json",
					body,
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusUnsupportedMediaType))
			},
		)

		It(
			"should honor q-values and pick the highest-quality offer",
			func(ctx context.Context) {
				unaryServerTwoEncoders.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				req := testutil.Request{ID: 1, Message: "q"}
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, "http://"+unaryAddr.String()+"/two-encoders",
					bytes.NewReader(MustSucceed(json.Codec.Encode(req))),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set(
					"Accept",
					"application/json, application/x-gob;q=0.5",
				)
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusOK))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var got testutil.Response
				Expect(json.Codec.Decode(httpRes.Body, &got)).To(Succeed())
				Expect(got).To(Equal(testutil.Response(req)))
			},
		)

		DescribeTable(
			"should pick the encoder that the highest weighted Accept entry covers",
			func(ctx context.Context, accept string, status int, contentType string) {
				unaryServerTwoEncoders.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, "http://"+unaryAddr.String()+"/two-encoders",
					bytes.NewReader(MustSucceed(json.Codec.Encode(testutil.Request{}))),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Accept", accept)
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(status))
				Expect(httpRes.Header.Get("Content-Type")).To(Equal(contentType))
			},
			Entry(
				"when a later entry weighs more",
				"application/x-gob;q=0.5, application/json",
				http.StatusOK,
				"application/json",
			),
			Entry(
				"when a subtype wildcard covers both",
				"application/*",
				http.StatusOK,
				"application/x-gob",
			),
			Entry(
				"when a zero weight refuses the first encoder",
				"application/x-gob;q=0, */*",
				http.StatusOK,
				"application/json",
			),
			Entry(
				"when a media type parameter follows the type",
				"application/json;charset=utf-8",
				http.StatusOK,
				"application/json",
			),
			Entry(
				"unless no entry covers any encoder",
				"text/html",
				http.StatusNotAcceptable,
				"",
			),
		)

		It(
			"should fall back to the first registered encoder when Accept is omitted",
			func(ctx context.Context) {
				bindEcho()
				req := testutil.Request{ID: 2, Message: "no-accept"}
				body := MustSucceed(json.Codec.Encode(req))
				httpRes := roundTrip(ctx, "application/json", "", body)
				Expect(httpRes.StatusCode).To(Equal(http.StatusOK))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var got testutil.Response
				Expect(json.Codec.Decode(httpRes.Body, &got)).To(Succeed())
				Expect(got).To(Equal(testutil.Response(req)))
			},
		)

		It(
			"should fall back to the first registered encoder when Accept is */*",
			func(ctx context.Context) {
				bindEcho()
				req := testutil.Request{ID: 3, Message: "wildcard"}
				body := MustSucceed(json.Codec.Encode(req))
				httpRes := roundTrip(ctx, "application/json", "*/*", body)
				Expect(httpRes.StatusCode).To(Equal(http.StatusOK))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var got testutil.Response
				Expect(json.Codec.Decode(httpRes.Body, &got)).To(Succeed())
				Expect(got).To(Equal(testutil.Response(req)))
			},
		)

		It(
			"should return 406 Not Acceptable when no registered encoder matches Accept",
			func(ctx context.Context) {
				bindEcho()
				req := testutil.Request{ID: 4, Message: "nope"}
				body := MustSucceed(json.Codec.Encode(req))
				httpRes := roundTrip(
					ctx,
					"application/json",
					"application/octet-stream",
					body,
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusNotAcceptable))
			},
		)

		It(
			"should encode handler errors via the response codec selected by Accept",
			func(ctx context.Context) {
				bindError()
				req := testutil.Request{ID: 5, Message: "err"}
				body := MustSucceed(json.Codec.Encode(req))
				httpRes := roundTrip(
					ctx,
					"application/json",
					"application/json",
					body,
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var pld errors.Payload
				Expect(json.Codec.Decode(httpRes.Body, &pld)).To(Succeed())
				Expect(errorCodec().Decode(pld)).To(MatchError(testutil.ErrCustom))
			},
		)

		It(
			"should return 415 Unsupported Media Type when the request Content-Type has no registered decoder",
			func(ctx context.Context) {
				unaryServer.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				httpRes := roundTrip(
					ctx,
					"application/x-not-a-real-codec",
					"application/json",
					[]byte("anything"),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusUnsupportedMediaType))
			},
		)

		It(
			"should return 400 Bad Request with an encoded error payload when the request body fails to decode",
			func(ctx context.Context) {
				unaryServer.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				httpRes := roundTrip(
					ctx,
					"application/json",
					"application/json",
					[]byte("not valid json"),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var pld errors.Payload
				Expect(json.Codec.Decode(httpRes.Body, &pld)).To(Succeed())
				Expect(pld.Type).ToNot(Equal(errors.TypeNil))
			},
		)

		It(
			"should return 400 Bad Request when the response encoder fails to encode the handler's result",
			func(ctx context.Context) {
				unaryServerFailingEncoder.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				body := MustSucceed(
					json.Codec.Encode(
						testutil.Request{ID: 9, Message: "encode-fail"},
					),
				)
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx,
					http.MethodPost,
					"http://"+unaryAddr.String()+"/encode-failure",
					bytes.NewReader(body),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Accept", "application/x-fail")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusBadRequest))
				var pld errors.Payload
				Expect(json.Codec.Decode(httpRes.Body, &pld)).To(Succeed())
				Expect(
					pld.Data,
				).To(ContainSubstring(errFailingEncoderEncodeFail.Error()))
			},
		)

		It(
			"should encode handler errors as JSON when the response encoder carries no error payload",
			func(ctx context.Context) {
				unaryServerFailingEncoder.BindHandler(
					func(_ context.Context, _ testutil.Request) (testutil.Response, error) {
						return testutil.Response{}, testutil.ErrCustom
					},
				)
				body := MustSucceed(
					json.Codec.Encode(testutil.Request{ID: 10, Message: "err"}),
				)
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx,
					http.MethodPost,
					"http://"+unaryAddr.String()+"/encode-failure",
					bytes.NewReader(body),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Accept", "application/x-fail")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/json"))
				var pld errors.Payload
				Expect(json.Codec.Decode(httpRes.Body, &pld)).To(Succeed())
				Expect(errorCodec().Decode(pld)).To(MatchError(testutil.ErrCustom))
			},
		)
	})

	Describe("Query Params", func() {
		// Binds a handler that echoes the named request params back in the response
		// message, joined by "|", so the test can observe what the server put in
		// freighter.Context.Params.
		bindParamEcho := func(keys ...string) {
			unaryServer.BindHandler(
				func(ctx context.Context, _ testutil.Request) (testutil.Response, error) {
					params := freighter.MDFromContext(ctx).Params
					values := make([]string, len(keys))
					for i, k := range keys {
						if v, ok := params.Get(k); ok {
							if s, ok := v.(string); ok {
								values[i] = s
							}
						}
					}
					return testutil.Response{Message: strings.Join(values, "|")}, nil
				},
			)
		}
		post := func(
			ctx context.Context,
			query string,
			headers http.Header,
		) testutil.Response {
			GinkgoHelper()
			body := MustSucceed(json.Codec.Encode(testutil.Request{}))
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost,
				"http://"+unaryAddr.String()+"/?"+query,
				bytes.NewReader(body),
			))
			maps.Copy(httpReq.Header, headers)
			httpReq.Header.Set("Content-Type", "application/json")
			httpRes := MustSucceed(httptestutil.Send(http.DefaultClient.Do, httpReq))
			var res testutil.Response
			Expect(json.Codec.Decode(httpRes.Body, &res)).To(Succeed())
			return res
		}

		It("should expose the Cookie header as a param", func(ctx context.Context) {
			bindParamEcho("Cookie")
			body := MustSucceed(json.Codec.Encode(testutil.Request{}))
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost,
				"http://"+unaryAddr.String()+"/",
				bytes.NewReader(body),
			))
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Header.Set("Cookie", "session=abc; theme=dark")
			httpRes := MustSucceed(httptestutil.Send(http.DefaultClient.Do, httpReq))
			var res testutil.Response
			Expect(json.Codec.Decode(httpRes.Body, &res)).To(Succeed())
			Expect(res.Message).To(Equal("session=abc; theme=dark"))
		})

		It(
			"should expose freighterctx-prefixed query params with the prefix stripped",
			func(ctx context.Context) {
				bindParamEcho("file_name", "project")
				res := post(
					ctx,
					"freighterctxfile_name=Metrics%20Log.json&freighterctxproject=project:abc",
					nil,
				)
				Expect(res.Message).To(Equal("Metrics Log.json|project:abc"))
			},
		)

		It(
			"should not expose unprefixed query params to the handler",
			func(ctx context.Context) {
				bindParamEcho("file_name", "project")
				res := post(
					ctx,
					"file_name=Metrics%20Log.json&project=project:abc",
					nil,
				)
				Expect(res.Message).To(Equal("|"))
			},
		)

		DescribeTable(
			"should not let a query param replace a header the request carries",
			func(ctx context.Context, header string) {
				bindParamEcho(header)
				res := post(
					ctx,
					"freighterctx"+strings.ToLower(
						header,
					)+"=b&freighterctx"+header+"=b",
					http.Header{header: {"a"}},
				)
				Expect(res.Message).To(Equal("a"))
			},
			Entry("Origin", "Origin"),
			Entry("an arbitrary header", "X-Forwarded-Host"),
		)

		DescribeTable(
			"should ignore a credential in the query",
			func(ctx context.Context, header string) {
				names := []string{header, strings.ToLower(header)}
				bindParamEcho(names...)
				query := "freighterctx" + names[0] + "=a&freighterctx" + names[1] + "=a"
				Expect(post(ctx, query, nil).Message).To(Equal("|"))
			},
			Entry("Authorization", "Authorization"),
			Entry("Cookie", "Cookie"),
			Entry("Proxy-Authorization", "Proxy-Authorization"),
		)

		It("should expose the Host header as a param", func(ctx context.Context) {
			bindParamEcho("Host")
			Expect(post(ctx, "", nil).Message).To(Equal(unaryAddr.String()))
		})

		DescribeTable(
			"should not let a query param replace the Host",
			func(ctx context.Context, query string) {
				bindParamEcho("Host")
				Expect(post(ctx, query, nil).Message).To(Equal(unaryAddr.String()))
			},
			Entry("named in canonical case", "freighterctxHost=evil"),
			Entry("named in lower case", "freighterctxhost=evil"),
		)

		It(
			"should join the Cookie fields of a request into one param",
			func(ctx context.Context) {
				bindParamEcho("Cookie")
				res := post(
					ctx,
					"",
					http.Header{"Cookie": {"session=abc", "theme=dark"}},
				)
				Expect(res.Message).To(Equal("session=abc; theme=dark"))
			},
		)

		It(
			"should let a query param set a header the request does not carry",
			func(ctx context.Context) {
				bindParamEcho("X-Forwarded-Host")
				res := post(ctx, "freighterctxX-Forwarded-Host=b", nil)
				Expect(res.Message).To(Equal("b"))
			},
		)
	})

	Describe("Codec Configuration", func() {
		It(
			"should restrict the request decoders to the codecs passed via WithRequestDecoders",
			func(ctx context.Context) {
				unaryServerGobOnly.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				req := testutil.Request{ID: 1, Message: "gob-only"}
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, "http://"+unaryAddr.String()+"/gob-only",
					bytes.NewReader(MustSucceed(json.Codec.Encode(req))),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Accept", "application/x-gob")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusUnsupportedMediaType))
			},
		)

		It(
			"should restrict the response encoders to the codecs passed via WithResponseEncoders",
			func(ctx context.Context) {
				unaryServerGobOnly.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				req := testutil.Request{ID: 2, Message: "gob-only"}
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, "http://"+unaryAddr.String()+"/gob-only",
					bytes.NewReader(MustSucceed(gobCodec.Encode(req))),
				))
				httpReq.Header.Set("Content-Type", "application/x-gob")
				httpReq.Header.Set("Accept", "application/json")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusNotAcceptable))
			},
		)

		It(
			"should round-trip end-to-end when the client and server agree on the restricted codec",
			func(ctx context.Context) {
				unaryServerGobOnly.BindHandler(
					func(_ context.Context, req testutil.Request) (testutil.Response, error) {
						return testutil.Response(req), nil
					},
				)
				req := testutil.Request{ID: 3, Message: "round-trip"}
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, "http://"+unaryAddr.String()+"/gob-only",
					bytes.NewReader(MustSucceed(gobCodec.Encode(req))),
				))
				httpReq.Header.Set("Content-Type", "application/x-gob")
				httpReq.Header.Set("Accept", "application/x-gob")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusOK))
				Expect(
					httpRes.Header.Get("Content-Type"),
				).To(Equal("application/x-gob"))
				var got testutil.Response
				Expect(gobCodec.Decode(httpRes.Body, &got)).To(Succeed())
				Expect(got).To(Equal(testutil.Response(req)))
			},
		)

		It(
			"should return handler errors as JSON on a route with no JSON encoder",
			func(ctx context.Context) {
				unaryServerGobOnly.BindHandler(
					func(context.Context, testutil.Request) (testutil.Response, error) {
						return testutil.Response{}, testutil.ErrCustom
					},
				)
				client := newUnaryClient(gobCodec, gobCodec, json.Codec)
				Expect(client.Send(
					ctx,
					unaryAddr+"/gob-only",
					testutil.Request{ID: 4, Message: "err"},
				)).Error().To(MatchError(testutil.ErrCustom))
			},
		)
	})

	Describe("Streaming Response", func() {
		const (
			repeat   = "application/x-repeat"
			echo     = "application/x-echo"
			truncate = "application/x-truncate"
		)
		// streamingPost sends req to the streaming route, asking for the given content
		// encoding, and returns the result.
		streamingPost := func(
			ctx context.Context,
			req testutil.Request,
			accept string,
			acceptEncoding string,
		) (httptestutil.Response, error) {
			GinkgoHelper()
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx, http.MethodPost, "http://"+unaryAddr.String()+"/streaming",
				bytes.NewReader(MustSucceed(json.Codec.Encode(req))),
			))
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Header.Set("Accept", accept)
			if acceptEncoding != "" {
				httpReq.Header.Set("Accept-Encoding", acceptEncoding)
			}
			httpReq.Close = true
			client := &http.Client{
				Transport: &http.Transport{DisableCompression: true},
			}
			return httptestutil.Send(client.Do, httpReq)
		}

		It("should write the encoder's output as the body", func(
			ctx context.Context,
		) {
			res := MustSucceed(streamingPost(
				ctx, testutil.Request{ID: 3, Message: "ab"}, repeat, "identity",
			))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.Header.Get("Content-Encoding")).To(BeEmpty())
			Expect(res.Body).To(Equal([]byte("ababab")))
		})

		DescribeTable(
			"should gzip a compressed encoder's body only when the request accepts gzip",
			func(ctx context.Context, acceptEncoding, contentEncoding string) {
				res := MustSucceed(streamingPost(
					ctx, testutil.Request{ID: 3, Message: "ab"}, repeat, acceptEncoding,
				))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Encoding")).
					To(Equal(contentEncoding))
				body := res.Body
				if contentEncoding == "gzip" {
					r := MustOpen(gzip.NewReader(bytes.NewReader(res.Body)))
					body = MustSucceed(io.ReadAll(r))
				}
				Expect(body).To(Equal([]byte("ababab")))
			},
			Entry("when it names gzip", "gzip", "gzip"),
			Entry("when it weighs gzip below another coding", "br, gzip;q=0.5", "gzip"),
			Entry("when it accepts any coding", "*", "gzip"),
			Entry("unless it gives gzip a zero weight", "gzip;q=0, identity", ""),
			Entry("unless it names only other codings", "br, deflate", ""),
			Entry("unless it has no Accept-Encoding", "", ""),
		)

		DescribeTable(
			"should send an empty body when the encoder writes nothing",
			func(ctx context.Context, acceptEncoding, contentEncoding string) {
				res := MustSucceed(streamingPost(
					ctx, testutil.Request{ID: 0, Message: "ab"}, repeat, acceptEncoding,
				))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(res.Header.Get("Content-Encoding")).
					To(Equal(contentEncoding))
				body := res.Body
				if contentEncoding == "gzip" {
					r := MustOpen(gzip.NewReader(bytes.NewReader(res.Body)))
					body = MustSucceed(io.ReadAll(r))
				}
				Expect(body).To(BeEmpty())
			},
			Entry("in an uncompressed body", "identity", ""),
			Entry("in a gzipped body", "gzip", "gzip"),
		)

		It("should leave an encoder the route did not name uncompressed", func(
			ctx context.Context,
		) {
			res := MustSucceed(streamingPost(
				ctx,
				testutil.Request{ID: 3, Message: "ab"},
				echo,
				"gzip",
			))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.Header.Get("Content-Encoding")).To(BeEmpty())
			Expect(res.Body).To(Equal([]byte("ab")))
		})

		DescribeTable(
			"should answer with a 400 when the encoder fails before the body leaves",
			func(ctx context.Context, writes int, acceptEncoding string) {
				res := MustSucceed(streamingPost(
					ctx,
					testutil.Request{ID: writes, Message: "ab"},
					truncate,
					acceptEncoding,
				))
				Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(res.Header.Get("Content-Encoding")).To(BeEmpty())
				Expect(res.Body).
					To(ContainSubstring(errTruncatingEncoderFail.Error()))
			},
			Entry("before it writes", 0, "identity"),
			Entry("before it writes a gzipped body", 0, "gzip"),
			Entry("after it buffers part of the body", 3, "identity"),
			Entry("after it buffers part of a gzipped body", 3, "gzip"),
		)

		It("should end the context of the encoder when the request ends", func(
			ctx context.Context,
		) {
			reqCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				httpReq := MustSucceed(http.NewRequestWithContext(
					reqCtx, http.MethodPost, "http://"+unaryAddr.String()+"/streaming",
					bytes.NewReader(MustSucceed(json.Codec.Encode(testutil.Request{}))),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpReq.Header.Set("Accept", "application/x-wait")
				Expect(httptestutil.Send(http.DefaultClient.Do, httpReq)).Error().
					To(MatchError(context.Canceled))
			}()
			var encodeCtx context.Context
			Eventually(encodeContexts).Should(Receive(&encodeCtx))
			Expect(encodeCtx.Err()).To(Succeed())
			cancel()
			Eventually(encodeCtx.Done()).Should(BeClosed())
			Eventually(done).Should(BeClosed())
		})

		Describe("Write deadline", func() {
			const deadline = 300 * time.Millisecond
			// stream serves a route whose encoder is encode, and copies the body of its
			// answer to client.
			stream := func(
				ctx context.Context,
				http2 bool,
				encode func(w io.Writer) error,
				client io.Writer,
			) (int64, error) {
				GinkgoHelper()
				router := MustSucceed(fhttp.NewRouter(fhttp.RouterConfig{
					Errors:                errorCodec(),
					ResponseWriteDeadline: deadline,
				}))
				router.NewUnaryServer[int, int](
					"/export",
					fhttp.WithResponseEncoders(writerEncoder(encode)),
					fhttp.WithStreamingResponse(),
				).BindHandler(
					func(_ context.Context, req int) (int, error) { return req, nil },
				)
				srv := httptest.NewUnstartedServer(router)
				srv.EnableHTTP2 = http2
				srv.StartTLS()
				DeferCleanup(srv.Close)
				req := MustSucceed(http.NewRequestWithContext(
					ctx, http.MethodPost, srv.URL+"/export", strings.NewReader("1"),
				))
				req.Header.Set("Content-Type", "application/json")
				res, err := srv.Client().Do(req)
				if err != nil {
					return 0, err
				}
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				n, err := io.Copy(client, res.Body)
				if err = errors.Combine(err, res.Body.Close()); err != nil {
					return 0, err
				}
				return n, nil
			}
			block := bytes.Repeat([]byte("a"), 1<<20)

			DescribeTable("should end the encoder of a client that stops reading",
				func(ctx SpecContext, http2 bool) {
					ended := make(chan error, 1)
					encode := func(w io.Writer) error {
						for {
							if _, err := w.Write(block); err != nil {
								ended <- err
								return err
							}
						}
					}
					client := &stoppedReader{until: func() {
						// Without a deadline, the write waits for ever.
						Eventually(ended).WithTimeout(20 * time.Second).
							Should(Receive(MatchError(Or(
								ContainSubstring("timeout"),
								ContainSubstring("stream closed"),
							))))
					}}
					Expect(stream(ctx, http2, encode, client)).Error().To(Or(
						MatchError(io.ErrUnexpectedEOF),
						MatchError(ContainSubstring("INTERNAL_ERROR")),
					))
				},
				Entry("over HTTP/1", false),
				Entry("over HTTP/2", true),
			)

			DescribeTable("should finish a long answer",
				func(
					ctx SpecContext,
					http2 bool,
					encode func(io.Writer) error,
					pause time.Duration,
					size int,
				) {
					Expect(stream(ctx, http2, encode, &slowReader{pause: pause})).
						To(BeEquivalentTo(size))
				},
				Entry("of one block that a slow HTTP/1 client reads",
					false, writeOnce(16<<20), deadline/10, 16<<20),
				Entry("of one block that a slow HTTP/2 client reads",
					true, writeOnce(16<<20), deadline/10, 16<<20),
				Entry("of an HTTP/1 encoder that waits between blocks",
					false, writeAndWait(2*deadline), time.Duration(0), 3*8192),
				Entry("of an HTTP/2 encoder that waits between blocks",
					true, writeAndWait(2*deadline), time.Duration(0), 3*8192),
			)
		})

		It("should cut the body short when the encoder fails after part of it leaves",
			func(ctx context.Context) {
				res, err := streamingPost(
					ctx,
					testutil.Request{ID: 8192, Message: "ab"},
					truncate,
					"identity",
				)
				Expect(err).To(MatchError(io.ErrUnexpectedEOF))
				Expect(res.StatusCode).To(Equal(http.StatusOK))
				Expect(len(res.Body)).To(BeNumerically("<", 2*8192))
			},
		)
	})

	Describe("Unencoded Response", func() {
		// closingPost sends a request to the closing route and returns the response
		// along with the value the handler produced.
		closingPost := func(
			ctx context.Context,
			failAfterHandler bool,
		) (httptestutil.Response, *closingResponse) {
			GinkgoHelper()
			httpReq := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"http://"+unaryAddr.String()+"/closing",
				bytes.NewReader(
					MustSucceed(json.Codec.Encode(testutil.Request{})),
				),
			))
			httpReq.Header.Set("Content-Type", "application/json")
			if failAfterHandler {
				httpReq.Header.Set(failAfterHandlerHeader, "true")
			}
			res := MustSucceed(httptestutil.Send(http.DefaultClient.Do, httpReq))
			var value *closingResponse
			Eventually(closingResponses).Should(Receive(&value))
			return res, value
		}

		It("should close a response that a failed middleware keeps from the encoder",
			func(ctx context.Context) {
				res, value := closingPost(ctx, true)
				Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(value.closed.Load()).To(BeTrue())
			},
		)

		It("should leave a response it encodes open", func(ctx context.Context) {
			res, value := closingPost(ctx, false)
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			Expect(res.Body).To(Equal([]byte("ok")))
			Expect(value.closed.Load()).To(BeFalse())
		})
	})

	Describe("Cancellation", func() {
		// serveCancelling serves a route whose handler waits for its context or for
		// release to fire, then returns context.Canceled. It sends on entered when the
		// handler starts.
		serveCancelling := func(
			entered chan<- struct{},
			release <-chan struct{},
		) (*http.Server, address.Address) {
			GinkgoHelper()
			router := MustSucceed(
				fhttp.NewRouter(fhttp.RouterConfig{Errors: errorCodec()}),
			)
			server := router.NewUnaryServer[testutil.Request, testutil.Response]("/")
			server.BindHandler(
				func(ctx context.Context, _ testutil.Request) (testutil.Response, error) {
					entered <- struct{}{}
					select {
					case <-ctx.Done():
					case <-release:
					}
					return testutil.Response{}, context.Canceled
				},
			)
			return serve(router, true)
		}
		// post sends a request to addr in the background and returns the decoded
		// error payload of the response on the returned channel.
		post := func(ctx context.Context, addr address.Address) <-chan errors.Payload {
			res := make(chan errors.Payload, 1)
			go func() {
				defer GinkgoRecover()
				httpReq := MustSucceed(http.NewRequestWithContext(
					ctx,
					http.MethodPost,
					"http://"+addr.String()+"/",
					bytes.NewReader(MustSucceed(json.Codec.Encode(testutil.Request{}))),
				))
				httpReq.Header.Set("Content-Type", "application/json")
				httpRes := MustSucceed(
					httptestutil.Send(http.DefaultClient.Do, httpReq),
				)
				Expect(httpRes.StatusCode).To(Equal(http.StatusBadRequest))
				var pld errors.Payload
				Expect(json.Codec.Decode(httpRes.Body, &pld)).To(Succeed())
				res <- pld
			}()
			return res
		}

		It("should encode a request that shutdown cancels as interrupted",
			func(ctx context.Context) {
				entered := make(chan struct{}, 1)
				srv, addr := serveCancelling(entered, nil)
				res := post(ctx, addr)
				Eventually(entered).Should(Receive())
				Expect(srv.Shutdown(ctx)).To(Succeed())
				var pld errors.Payload
				Eventually(res).Should(Receive(&pld))
				Expect(pld.Type).To(Equal("freighter.interrupted"))
				Expect(errorCodec().Decode(pld)).
					To(MatchError(freighter.ErrInterrupted))
			},
		)

		It("should leave a cancel that does not come from shutdown unchanged",
			func(ctx context.Context) {
				entered := make(chan struct{}, 1)
				release := make(chan struct{})
				_, addr := serveCancelling(entered, release)
				res := post(ctx, addr)
				Eventually(entered).Should(Receive())
				close(release)
				Eventually(res).Should(Receive(Equal(errors.Payload{
					Type: errors.TypeUnknown,
					Data: context.Canceled.Error(),
				})))
			},
		)

		It("should return the client's own cancel to the client",
			func(ctx context.Context) {
				entered := make(chan struct{}, 1)
				release := make(chan struct{})
				_, addr := serveCancelling(entered, release)
				DeferCleanup(func() { close(release) })
				reqCtx, cancel := context.WithCancel(ctx)
				go func() {
					defer GinkgoRecover()
					Eventually(entered).Should(Receive())
					cancel()
				}()
				Expect(unaryClient.Send(reqCtx, addr, testutil.Request{})).
					Error().To(MatchError(context.Canceled))
			},
		)
	})

	Describe("Report", func() {
		It(
			"should report the unary server's protocol and accepted/emitted content types",
			func() {
				report := unaryServer.Report()
				Expect(report["protocol"]).To(Equal("http"))
				Expect(
					report["acceptedContentTypes"],
				).To(Equal([]string{"application/json"}))
				Expect(
					report["emittedContentTypes"],
				).To(Equal([]string{"application/json"}))
			},
		)

		It(
			"should reflect WithRequestDecoders and WithResponseEncoders in the server report",
			func() {
				report := unaryServerJSONOnly.Report()
				Expect(
					report["acceptedContentTypes"],
				).To(Equal([]string{"application/json"}))
				Expect(
					report["emittedContentTypes"],
				).To(Equal([]string{"application/json"}))
			},
		)
	})
})
