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
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/fasthttp/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	ihttp "github.com/synnaxlabs/freighter/integration/http"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// serveOne serves req on h and returns the response.
func serveOne(h http.Handler, req *http.Request) *http.Response {
	GinkgoHelper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result()
}

type message struct {
	Message string `json:"message"`
	ID      int    `json:"id"`
}

var _ = Describe("BindTo", func() {
	It("Should serve every integration endpoint", func() {
		handler := MustSucceed(ihttp.New(GinkgoT().Context()))
		routes := []string{
			"/stream/echo",
			"/stream/sendMessageAfterClientClose",
			"/stream/receiveAndExitWithErr",
			"/stream/immediatelyExitWithErr",
			"/stream/immediatelyExitNominally",
			"/stream/respondWithTenMessages",
			"/stream/middlewareCheck",
			"/stream/slamMessages",
			"/stream/eventuallyResponseWithMessage",
			"/unary/echo",
			"/unary/paramEcho",
			"/unary/middlewareCheck",
			"/unary/slamMessagesTimeoutCheck",
			"/unary/flakyUnavailable",
			"/unary/emptyResponse",
		}
		for _, path := range routes {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			Expect(rec.Code).ToNot(Equal(http.StatusNotFound), path)
		}
	})

	It(
		"Should respond to /unary/echo with the request payload and the ID incremented",
		func() {
			app := MustSucceed(ihttp.New(GinkgoT().Context()))

			body := MustSucceed(json.Marshal(message{Message: "hello", ID: 1}))
			req := MustSucceed(
				http.NewRequest(
					http.MethodPost,
					"http://localhost/unary/echo",
					bytes.NewReader(body),
				),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")

			resp := serveOne(app, req)
			DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
			Expect(resp.StatusCode).To(Equal(http.StatusOK))

			var msg message
			Expect(json.UnmarshalRead(resp.Body, &msg)).To(Succeed())
			Expect(msg).To(Equal(message{Message: "hello", ID: 2}))
		},
	)

	It("Should reject /unary/middlewareCheck when the Test header is missing", func() {
		app := MustSucceed(ihttp.New(GinkgoT().Context()))

		body := MustSucceed(json.Marshal(message{Message: "hello", ID: 1}))
		req := MustSucceed(
			http.NewRequest(
				http.MethodPost,
				"http://localhost/unary/middlewareCheck",
				bytes.NewReader(body),
			),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp := serveOne(app, req)
		DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
		Expect(resp.StatusCode).ToNot(Equal(http.StatusOK))
	})

	It(
		"Should pass /unary/middlewareCheck when the Test header is set to 'test'",
		func() {
			app := MustSucceed(ihttp.New(GinkgoT().Context()))

			body := MustSucceed(json.Marshal(message{Message: "hello", ID: 7}))
			req := MustSucceed(
				http.NewRequest(
					http.MethodPost,
					"http://localhost/unary/middlewareCheck",
					bytes.NewReader(body),
				),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Test", "test")

			resp := serveOne(app, req)
			DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
			Expect(resp.StatusCode).To(Equal(http.StatusOK))

			var msg message
			Expect(json.UnmarshalRead(resp.Body, &msg)).To(Succeed())
			Expect(msg.ID).To(Equal(8))
		},
	)
})

var _ = Describe("unaryParamEcho", func() {
	postParamEcho := func(query, text string) message {
		GinkgoHelper()
		app := MustSucceed(ihttp.New(GinkgoT().Context()))

		target := "http://localhost/unary/paramEcho"
		if query != "" {
			target += "?" + query
		}
		body := MustSucceed(json.Marshal(message{Message: text}))
		req := MustSucceed(
			http.NewRequest(http.MethodPost, target, bytes.NewReader(body)),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp := serveOne(app, req)
		DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
		Expect(resp.StatusCode).To(Equal(http.StatusOK))

		var msg message
		Expect(json.UnmarshalRead(resp.Body, &msg)).To(Succeed())
		return msg
	}

	DescribeTable("echoes the requested params sorted and joined by '|'",
		func(query, text, expected string) {
			Expect(postParamEcho(query, text).Message).To(Equal(expected))
		},
		Entry(
			"freighterctx-prefixed query params reach the handler with the prefix stripped",
			"freighterctxfile_name=Metrics%20Log.json&freighterctxproject=project:abc",
			"file_name,project",
			"Metrics Log.json|project:abc",
		),
		Entry(
			"values come back in the same sorted order regardless of the requested key order",
			"freighterctxfile_name=Metrics%20Log.json&freighterctxproject=project:abc",
			"project,file_name",
			"Metrics Log.json|project:abc",
		),
		Entry(
			"absent params echo as empty strings",
			"",
			"file_name,project",
			"|",
		),
		Entry(
			"unprefixed query params are not exposed to the handler",
			"file_name=Metrics%20Log.json&project=project:abc",
			"file_name,project",
			"|",
		),
	)
})

var _ = Describe("flakyUnavailable", func() {
	post := func(app http.Handler, msg message) *http.Response {
		GinkgoHelper()
		body := MustSucceed(json.Marshal(msg))
		req := MustSucceed(
			http.NewRequest(
				http.MethodPost,
				"http://localhost/unary/flakyUnavailable",
				bytes.NewReader(body),
			),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp := serveOne(app, req)
		DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
		return resp
	}

	It("Should respond with a retryable 503 the first time it sees a message", func() {
		app := MustSucceed(ihttp.New(GinkgoT().Context()))

		resp := post(app, message{Message: "flaky-first-503", ID: 1})
		Expect(resp.StatusCode).To(Equal(http.StatusServiceUnavailable))

		var pld errors.Payload
		Expect(json.UnmarshalRead(resp.Body, &pld)).To(Succeed())
		Expect(pld.Type).To(Equal("integration.error"))
	})

	It(
		"Should echo nominally with the ID incremented when the same message is retried",
		func() {
			app := MustSucceed(ihttp.New(GinkgoT().Context()))

			first := post(app, message{Message: "flaky-recovers", ID: 1})
			Expect(first.StatusCode).To(Equal(http.StatusServiceUnavailable))

			second := post(app, message{Message: "flaky-recovers", ID: 1})
			Expect(second.StatusCode).To(Equal(http.StatusOK))
			var msg message
			Expect(json.UnmarshalRead(second.Body, &msg)).To(Succeed())
			Expect(msg).To(Equal(message{Message: "flaky-recovers", ID: 2}))
		},
	)

	It("Should track the first-seen state of each message independently", func() {
		app := MustSucceed(ihttp.New(GinkgoT().Context()))

		Expect(post(app, message{Message: "flaky-a", ID: 1}).StatusCode).
			To(Equal(http.StatusServiceUnavailable))
		Expect(post(app, message{Message: "flaky-b", ID: 1}).StatusCode).
			To(Equal(http.StatusServiceUnavailable))
		Expect(post(app, message{Message: "flaky-a", ID: 1}).StatusCode).
			To(Equal(http.StatusOK))
	})

	It("Should keep the first-seen state of each server apart", func() {
		first := MustSucceed(ihttp.New(GinkgoT().Context()))
		second := MustSucceed(ihttp.New(GinkgoT().Context()))
		msg := message{Message: "flaky-per-server", ID: 1}
		Expect(post(first, msg).StatusCode).To(Equal(http.StatusServiceUnavailable))
		Expect(post(second, msg).StatusCode).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("emptyResponse", func() {
	It("Should respond with 200 OK and a genuinely empty body", func() {
		app := MustSucceed(ihttp.New(GinkgoT().Context()))

		body := MustSucceed(json.Marshal(message{Message: "x", ID: 1}))
		req := MustSucceed(
			http.NewRequest(
				http.MethodPost,
				"http://localhost/unary/emptyResponse",
				bytes.NewReader(body),
			),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp := serveOne(app, req)
		DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(MustSucceed(io.ReadAll(resp.Body))).To(BeEmpty())
	})
})

var _ = Describe("Test error", func() {
	It("Should encode a test error returned by a middleware", func() {
		app := MustSucceed(ihttp.New(GinkgoT().Context()))
		body := MustSucceed(json.Marshal(message{Message: "hello", ID: 1}))
		req := MustSucceed(http.NewRequest(
			http.MethodPost,
			"http://localhost/unary/middlewareCheck",
			bytes.NewReader(body),
		))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp := serveOne(app, req)
		DeferCleanup(func() { Expect(resp.Body.Close()).To(Succeed()) })
		var pld errors.Payload
		Expect(json.UnmarshalRead(resp.Body, &pld)).To(Succeed())
		Expect(pld).To(Equal(errors.Payload{
			Type: "integration.error",
			Data: "1,test param not found",
		}))
	})
})

type wsMessage struct {
	Payload message        `json:"payload"`
	Error   errors.Payload `json:"error"`
	Type    string         `json:"type"`
}

var _ = Describe("Test error over a stream", func() {
	It("Should decode the test error a client closes with", func(ctx SpecContext) {
		life, endStreams := context.WithCancel(ctx)
		srv := httptest.NewServer(MustSucceed(ihttp.New(life)))
		DeferCleanup(func() {
			endStreams()
			srv.Close()
		})
		conn, res := MustSucceed2(websocket.DefaultDialer.DialContext(
			ctx,
			"ws://"+srv.Listener.Addr().String()+"/stream/echo",
			http.Header{"Content-Type": {"application/json"}},
		))
		Expect(res.Body.Close()).To(Succeed())
		DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
		var open wsMessage
		Expect(conn.ReadJSON(&open)).To(Succeed())
		Expect(open.Type).To(Equal("open"))
		pld := errors.Payload{Type: "integration.error", Data: "7,boom"}
		Expect(conn.WriteJSON(wsMessage{Type: "close", Error: pld})).To(Succeed())
		var closed wsMessage
		Expect(conn.ReadJSON(&closed)).To(Succeed())
		Expect(closed).To(Equal(wsMessage{Type: "close", Error: pld}))
	})
})
