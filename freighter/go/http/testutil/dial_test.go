// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	ws "github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Dial", func() {
	// serve starts a server for handler and returns its WebSocket URL.
	serve := func(handler http.HandlerFunc) string {
		srv := httptest.NewServer(handler)
		DeferCleanup(srv.Close)
		return "ws" + strings.TrimPrefix(srv.URL, "http")
	}

	It("Should return an open connection and the handshake response", func(
		ctx SpecContext,
	) {
		url := serve(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			upgrader := ws.Upgrader{Subprotocols: []string{"v1"}}
			conn := MustSucceed(upgrader.Upgrade(w, r, nil))
			Expect(conn.WriteMessage(
				ws.TextMessage, []byte(r.Header.Get("X-Greeting")),
			)).To(Succeed())
			Expect(conn.Close()).To(Succeed())
		})
		conn, res := MustSucceed2(testutil.Dial(
			ctx,
			&ws.Dialer{Subprotocols: []string{"v1"}},
			url,
			http.Header{"X-Greeting": {"hello"}},
		))
		DeferClose(conn)
		Expect(res.StatusCode).To(Equal(http.StatusSwitchingProtocols))
		Expect(res.Header.Get("Sec-WebSocket-Protocol")).To(Equal("v1"))
		_, msg := MustSucceed2(conn.ReadMessage())
		Expect(string(msg)).To(Equal("hello"))
	})

	It("Should return the response of a server that refuses the handshake", func(
		ctx SpecContext,
	) {
		url := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
			MustSucceed(io.WriteString(w, "no"))
		})
		conn, res, err := testutil.Dial(ctx, &ws.Dialer{}, url, nil)
		Expect(err).To(MatchError(ws.ErrBadHandshake))
		Expect(conn).To(BeNil())
		Expect(res.StatusCode).To(Equal(http.StatusTeapot))
		Expect(string(res.Body)).To(Equal("no"))
	})

	It("Should return the error of a request that fails", func(ctx SpecContext) {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(testutil.Dial(canceled, &ws.Dialer{}, "ws://localhost", nil)).Error().
			To(MatchError(context.Canceled))
	})
})
