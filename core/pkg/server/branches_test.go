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
	"crypto/tls"
	"encoding/json/v2"
	"io"
	"net/http"
	"time"

	ws "github.com/fasthttp/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	fhttp "github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A Core with the gRPC and HTTP branches", func() {
	// branches returns the branches of a Core in the order that it serves them, with a
	// running router that adds one to a unary request and to each message of a stream.
	branches := func() []server.Branch {
		GinkgoHelper()
		router := MustSucceed(fhttp.NewRouter(
			fhttp.RouterConfig{Errors: errors.NewCodec(freighter.ErrorProvider())},
		))
		router.NewUnaryServer[int, int]("/api/basic").BindHandler(
			func(_ context.Context, req int) (int, error) { return req + 1, nil },
		)
		router.NewStreamServer[int, int]("/api/echo").BindHandler(func(
			_ context.Context,
			stream freighter.ServerStream[int, int],
		) error {
			for {
				req, err := stream.Receive()
				if errors.Is(err, io.EOF) {
					return nil
				}
				if err != nil {
					return err
				}
				if err = stream.Send(req + 1); err != nil {
					return err
				}
			}
		})
		StartRun(router.Run)
		return []server.Branch{
			&server.GRPCBranch{},
			&server.SecureHTTPBranch{Router: router},
		}
	}
	// echo opens a stream at url, sends 1, and expects 2 back.
	echo := func(ctx context.Context, dialer *ws.Dialer, url string) {
		GinkgoHelper()
		conn, res := MustSucceed2(dialer.DialContext(
			ctx,
			url,
			http.Header{"Content-Type": {"application/json"}},
		))
		MustSucceed(io.Copy(io.Discard, res.Body))
		Expect(res.Body.Close()).To(Succeed())
		DeferCleanup(conn.Close)
		Expect(conn.SetReadDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		var open fhttp.WSMessage[int]
		Expect(conn.ReadJSON(&open)).To(Succeed())
		Expect(open.Type).To(Equal(fhttp.WSMessageTypeOpen))
		Expect(conn.WriteJSON(fhttp.WSMessage[int]{
			Type:    fhttp.WSMessageTypeData,
			Payload: 1,
		})).To(Succeed())
		var got fhttp.WSMessage[int]
		Expect(conn.ReadJSON(&got)).To(Succeed())
		Expect(got.Type).To(Equal(fhttp.WSMessageTypeData))
		Expect(got.Payload).To(Equal(2))
	}

	Describe("Insecure", func() {
		// serve serves the branches on an insecure Core and returns its address.
		serve := func() string {
			GinkgoHelper()
			srv := MustSucceed(server.Serve(server.Config{
				Listeners: []server.Listener{{Address: localhost}},
				Security:  server.SecurityConfig{Insecure: new(true)},
				Branches:  branches(),
			}))
			DeferCleanup(srv.Close)
			return xnet.HostPort(srv.Addresses()[0], 0)
		}

		It("Should serve a unary call over HTTP/1.1", func(ctx SpecContext) {
			addr := serve()
			req := MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodPost,
				"http://"+addr+"/api/basic",
				bytes.NewReader(MustSucceed(json.Marshal(1))),
			))
			req.Header.Set("Content-Type", "application/json")
			res := MustSucceed(http.DefaultClient.Do(req))
			body := MustSucceed(io.ReadAll(res.Body))
			Expect(res.Body.Close()).To(Succeed())
			Expect(res.ProtoMajor).To(Equal(1))
			Expect(res.StatusCode).To(Equal(http.StatusOK))
			var got int
			Expect(json.Unmarshal(body, &got)).To(Succeed())
			Expect(got).To(Equal(2))
		})

		It("Should serve a stream over HTTP/1.1", func(ctx SpecContext) {
			echo(ctx, &ws.Dialer{}, "ws://"+serve()+"/api/echo")
		})
	})

	It("Should serve a stream over TLS", func(ctx SpecContext) {
		addr, anchors := serveSecure(branches()...)
		echo(
			ctx,
			&ws.Dialer{TLSClientConfig: &tls.Config{RootCAs: anchors}},
			"wss://"+addr+"/api/echo",
		)
	})
})
