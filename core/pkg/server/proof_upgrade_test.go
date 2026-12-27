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
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	. "github.com/synnaxlabs/x/testutil"
)

// upgradedConn reads what a bufio.Reader took from the connection before the upgrade.
type upgradedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c upgradedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

var _ = Describe("Proof 2: an upgraded connection of a Core that serves TLS", func() {
	// carry opens HTTP/2 on caller, serves it on home, and sends calls through it.
	carry := func(caller, home net.Conn) {
		GinkgoHelper()
		var protocols http.Protocols
		protocols.SetUnencryptedHTTP2(true)
		conns := make(chan net.Conn, 1)
		conns <- home
		lis := &oneListener{conns: conns, done: make(chan struct{})}
		srv := &http.Server{
			Protocols: &protocols,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err == nil {
					_, _ = io.WriteString(w, r.Proto+" "+strings.ToUpper(string(b)))
				}
			}),
		}
		served := make(chan error, 1)
		go func() { served <- srv.Serve(lis) }()
		tr := &http.Transport{
			Protocols: &protocols,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return caller, nil
			},
		}
		for range 3 {
			res := MustSucceed((&http.Client{Transport: tr}).
				Post("http://link/", "text/plain", strings.NewReader("open valve")))
			Expect(io.ReadAll(res.Body)).To(BeEquivalentTo("HTTP/2.0 OPEN VALVE"))
			Expect(res.Body.Close()).To(Succeed())
		}
		tr.CloseIdleConnections()
		Expect(srv.Close()).To(Succeed())
		Eventually(served).Should(Receive(MatchError(http.ErrServerClosed)))
	}

	DescribeTable("carries HTTP/2 streams beside the gRPC branch",
		func(dialerCalls bool) {
			upgraded := make(chan net.Conn, 1)
			mux := http.NewServeMux()
			mux.HandleFunc("/connect", func(w http.ResponseWriter, _ *http.Request) {
				conn, rw, err := http.NewResponseController(w).Hijack()
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				_ = conn.SetDeadline(time.Time{})
				_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\n"+
					"Connection: Upgrade\r\nUpgrade: synnax-link\r\n\r\n")
				upgraded <- upgradedConn{Conn: conn, r: rw.Reader}
			})
			addr, anchors := serveSecure(
				&server.GRPCBranch{}, &server.SecureHTTPBranch{Fallback: mux},
			)
			host, _ := MustSucceed2(net.SplitHostPort(addr))
			// An HTTP/2 connection cannot be upgraded, so the dialer offers HTTP/1.1.
			conn := MustSucceed(tls.Dial("tcp", addr, &tls.Config{
				RootCAs: anchors, ServerName: host, NextProtos: []string{"http/1.1"},
			}))
			req := MustSucceed(http.NewRequest(
				http.MethodGet, "https://"+addr+"/connect", nil,
			))
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "synnax-link")
			Expect(req.Write(conn)).To(Succeed())
			r := bufio.NewReader(conn)
			res := MustSucceed(http.ReadResponse(r, req))
			Expect(res.StatusCode).To(Equal(http.StatusSwitchingProtocols))
			dialed := upgradedConn{Conn: conn, r: r}
			var accepted net.Conn
			Eventually(upgraded).Should(Receive(&accepted))
			if dialerCalls {
				carry(dialed, accepted)
			} else {
				carry(accepted, dialed)
			}
			GinkgoWriter.Printf(
				"RESULT over TLS, dialer calls %v: 3 calls over HTTP/2 streams\n",
				dialerCalls,
			)
		},
		Entry("the Core that dialed calls", true),
		Entry("the Core that answered calls", false),
	)
})

// oneListener accepts the connections of a channel.
type oneListener struct {
	conns <-chan net.Conn
	done  chan struct{}
}

func (l *oneListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *oneListener) Close() error {
	close(l.done)
	return nil
}

func (*oneListener) Addr() net.Addr { return &net.TCPAddr{} }
