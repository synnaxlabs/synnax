// Copyright 2027 Synnax Labs, Inc.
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
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http/testutil"
	ihttp "github.com/synnaxlabs/freighter/integration/http"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// serveOne serves req on h and returns the recorded response.
func serveOne(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	GinkgoHelper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type message struct {
	Message string `json:"message"`
	ID      int    `json:"id"`
}

var _ = Describe("BindTo", func() {
	It("Should serve every integration endpoint", func() {
		handler := MustSucceed(ihttp.New())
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
			req := httptest.NewRequest(http.MethodPost, path, http.NoBody)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			Expect(rec.Code).ToNot(Equal(http.StatusNotFound), path)
		}
	})

	It(
		"Should respond to /unary/echo with the request payload and the ID incremented",
		func() {
			app := MustSucceed(ihttp.New())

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
			Expect(resp.Code).To(Equal(http.StatusOK))

			var msg message
			Expect(json.UnmarshalRead(resp.Body, &msg)).To(Succeed())
			Expect(msg).To(Equal(message{Message: "hello", ID: 2}))
		},
	)

	It("Should reject /unary/middlewareCheck when the Test header is missing", func() {
		app := MustSucceed(ihttp.New())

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
		Expect(resp.Code).ToNot(Equal(http.StatusOK))
	})

	It(
		"Should pass /unary/middlewareCheck when the Test header is set to 'test'",
		func() {
			app := MustSucceed(ihttp.New())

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
			Expect(resp.Code).To(Equal(http.StatusOK))

			var msg message
			Expect(json.UnmarshalRead(resp.Body, &msg)).To(Succeed())
			Expect(msg.ID).To(Equal(8))
		},
	)
})

var _ = Describe("unaryParamEcho", func() {
	postParamEcho := func(query, text string) message {
		GinkgoHelper()
		app := MustSucceed(ihttp.New())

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
		Expect(resp.Code).To(Equal(http.StatusOK))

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
	post := func(app http.Handler, msg message) *httptest.ResponseRecorder {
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
		return serveOne(app, req)
	}

	It("Should respond with a retryable 503 the first time it sees a message", func() {
		app := MustSucceed(ihttp.New())

		resp := post(app, message{Message: "flaky-first-503", ID: 1})
		Expect(resp.Code).To(Equal(http.StatusServiceUnavailable))

		var pld errors.Payload
		Expect(json.UnmarshalRead(resp.Body, &pld)).To(Succeed())
		Expect(pld.Type).To(Equal("integration.error"))
	})

	It(
		"Should echo nominally with the ID incremented when the same message is retried",
		func() {
			app := MustSucceed(ihttp.New())

			first := post(app, message{Message: "flaky-recovers", ID: 1})
			Expect(first.Code).To(Equal(http.StatusServiceUnavailable))

			second := post(app, message{Message: "flaky-recovers", ID: 1})
			Expect(second.Code).To(Equal(http.StatusOK))
			var msg message
			Expect(json.UnmarshalRead(second.Body, &msg)).To(Succeed())
			Expect(msg).To(Equal(message{Message: "flaky-recovers", ID: 2}))
		},
	)

	It("Should track the first-seen state of each message independently", func() {
		app := MustSucceed(ihttp.New())

		Expect(post(app, message{Message: "flaky-a", ID: 1}).Code).
			To(Equal(http.StatusServiceUnavailable))
		Expect(post(app, message{Message: "flaky-b", ID: 1}).Code).
			To(Equal(http.StatusServiceUnavailable))
		Expect(post(app, message{Message: "flaky-a", ID: 1}).Code).
			To(Equal(http.StatusOK))
	})

	It("Should keep the first-seen state of each server apart", func() {
		first := MustSucceed(ihttp.New())
		second := MustSucceed(ihttp.New())
		msg := message{Message: "flaky-per-server", ID: 1}
		Expect(post(first, msg).Code).To(Equal(http.StatusServiceUnavailable))
		Expect(post(second, msg).Code).To(Equal(http.StatusServiceUnavailable))
	})
})

var _ = Describe("emptyResponse", func() {
	It("Should respond with 200 OK and a genuinely empty body", func() {
		app := MustSucceed(ihttp.New())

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
		Expect(resp.Code).To(Equal(http.StatusOK))
		Expect(resp.Body.Bytes()).To(BeEmpty())
	})
})

var _ = Describe("Test error", func() {
	It("Should encode a test error returned by a middleware", func() {
		app := MustSucceed(ihttp.New())
		body := MustSucceed(json.Marshal(message{Message: "hello", ID: 1}))
		req := MustSucceed(http.NewRequest(
			http.MethodPost,
			"http://localhost/unary/middlewareCheck",
			bytes.NewReader(body),
		))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp := serveOne(app, req)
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

// dial serves a new integration server and opens the stream at path. It returns the
// connection after the open message, and the server.
func dial(ctx SpecContext, path string) (*websocket.Conn, *ihttp.Server) {
	GinkgoHelper()
	app := MustSucceed(ihttp.New())
	StartRun(app.Run)
	srv := httptest.NewServer(app)
	DeferCleanup(srv.Close)
	conn, _ := MustSucceed2(testutil.Dial(
		ctx,
		websocket.DefaultDialer,
		"ws://"+srv.Listener.Addr().String()+path,
		http.Header{"Content-Type": {"application/json"}},
	))
	Expect(read(conn).Type).To(Equal("open"))
	return conn, app
}

func read(conn *websocket.Conn) wsMessage {
	GinkgoHelper()
	var msg wsMessage
	Expect(conn.ReadJSON(&msg)).To(Succeed())
	return msg
}

var _ = Describe("Streams", func() {
	var (
		data = func(text string, id int) wsMessage {
			return wsMessage{Type: "data", Payload: message{Message: text, ID: id}}
		}
		hellos = func(n int) []wsMessage {
			out := make([]wsMessage, n)
			for i := range out {
				out[i] = data("hello", i)
			}
			return out
		}
		boom       = errors.Payload{Type: "integration.error", Data: "7,boom"}
		unexpected = errors.Payload{
			Type: "integration.error",
			Data: "1,unexpected error",
		}
	)
	DescribeTable("Should answer the messages of a client",
		func(ctx SpecContext, path string, sent, received []wsMessage) {
			conn, _ := dial(ctx, path)
			DeferCleanup(func() { Expect(conn.Close()).To(Succeed()) })
			for _, msg := range sent {
				Expect(conn.WriteJSON(msg)).To(Succeed())
			}
			for _, msg := range received {
				Expect(read(conn)).To(Equal(msg))
			}
		},
		Entry("echo",
			"/stream/echo",
			[]wsMessage{data("a", 1), data("b", 5)},
			[]wsMessage{data("a", 2), data("b", 6)},
		),
		Entry("echo of a client that closes with a test error",
			"/stream/echo",
			[]wsMessage{{Type: "close", Error: boom}},
			[]wsMessage{{Type: "close", Error: boom}},
		),
		Entry("ten messages", "/stream/respondWithTenMessages", nil, hellos(10)),
		Entry("an answer to the second message",
			"/stream/eventuallyResponseWithMessage",
			[]wsMessage{data("a", 1), data("b", 2)},
			[]wsMessage{data("hello", 1)},
		),
		Entry("an answer after the client closes its side",
			"/stream/sendMessageAfterClientClose",
			[]wsMessage{{Type: "close"}},
			[]wsMessage{data("Close Acknowledged", 0)},
		),
		Entry("an error after the first message",
			"/stream/receiveAndExitWithErr",
			[]wsMessage{data("a", 1)},
			[]wsMessage{{Type: "close", Error: unexpected}},
		),
	)

	It("Should record a slammed client that leaves", func(ctx SpecContext) {
		conn, app := dial(ctx, "/stream/slamMessages")
		Expect(conn.WriteJSON(data("leaver", 0))).To(Succeed())
		Expect(read(conn)).To(Equal(data("hello", 0)))
		Expect(conn.Close()).To(Succeed())
		body := MustSucceed(json.Marshal(message{Message: "leaver"}))
		Eventually(func() message {
			req := httptest.NewRequest(
				http.MethodPost,
				"/unary/slamMessagesTimeoutCheck",
				bytes.NewReader(body),
			)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			var msg message
			Expect(json.UnmarshalRead(serveOne(app, req).Body, &msg)).To(Succeed())
			return msg
		}).WithTimeout(5 * time.Second).Should(HaveField("Message", "timeout"))
	})
})
