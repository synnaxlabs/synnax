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
	"fmt"
	"net"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/server"
	servertestutil "github.com/synnaxlabs/synnax/pkg/server/testutil"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("HttpRedirect", func() {
	It("Should redirect HTTP requests to HTTPS", func(ctx SpecContext) {
		fs := xfs.NewMem()
		testutil.GenerateCerts(fs)
		prov := MustSucceed(security.NewProvider(security.ProviderConfig{
			FS:       fs,
			Insecure: new(false),
		}))
		src := MustSucceed(file.NewSource(fs,
			"/usr/local/synnax/certs/node.crt",
			"/usr/local/synnax/certs/node.key",
		))
		received := false
		b := MustSucceed(server.Serve(server.Config{
			Listeners: []server.Listener{{
				Address:  localhost,
				TLS:      prov.TLSConfigFor(src),
				Loopback: true,
			}},
			Security: server.SecurityConfig{Insecure: new(false)},
			Branches: []server.Branch{
				server.NewHTTPRedirectBranch(),
				&servertestutil.Branch{
					Handler: http.HandlerFunc(
						func(w http.ResponseWriter, r *http.Request) {
							received = true
							w.WriteHeader(http.StatusOK)
						},
					),
					Policy: server.RoutingPolicyServeAlwaysPreferSecure,
				},
			},
		}))

		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs: certPool(MustSucceed(l.TrustAnchorsPEM())),
			},
			// The Core may not hold [::1] on its port: see loopbackAddress.
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
			},
		}
		client := &http.Client{Transport: tr}
		DeferCleanup(client.CloseIdleConnections)
		resp := MustSucceed(httptestutil.Send(
			client.Do,
			MustSucceed(http.NewRequestWithContext(
				ctx,
				http.MethodGet,
				"http://"+xnet.HostPort(b.Addresses()[0], 0),
				nil,
			)),
		))
		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(received).To(BeTrue())
		Expect(b.Close()).To(Succeed())
	})

	Describe("Redirect target", func() {
		var b *server.Server
		BeforeEach(func() {
			fs := xfs.NewMem()
			testutil.GenerateCerts(fs)
			prov := MustSucceed(security.NewProvider(security.ProviderConfig{
				FS:       fs,
				Insecure: new(false),
			}))
			src := MustSucceed(file.NewSource(fs,
				"/usr/local/synnax/certs/node.crt",
				"/usr/local/synnax/certs/node.key",
			))
			b = MustOpen(server.Serve(server.Config{
				Listeners: []server.Listener{
					{
						Address:  localhost,
						TLS:      prov.TLSConfigFor(src),
						Loopback: true,
					},
					{
						Address: xnet.Address{
							Host: "synnax.test",
							Port: new(uint16(0)),
						},
						TLS:      prov.TLSConfigFor(src),
						Loopback: true,
					},
				},
				Security: server.SecurityConfig{Insecure: new(false)},
				Branches: []server.Branch{server.NewHTTPRedirectBranch()},
			}))
		})
		const (
			loopback = 0
			named    = 1
		)
		respond := func(listener int, host string) httptestutil.Response {
			GinkgoHelper()
			addr := b.Addresses()[listener]
			conn := MustOpen(net.Dial("tcp", onLoopback(addr)))
			MustSucceed(fmt.Fprintf(
				conn, "GET /a/b?c=d HTTP/1.1\r\nHost: %s\r\n\r\n", host,
			))
			res := receive(conn)
			Expect(res.StatusCode).To(Equal(http.StatusMovedPermanently))
			return res
		}
		redirect := func(listener int, host string) string {
			GinkgoHelper()
			return respond(listener, host).Header.Get("Location")
		}
		It("Should let a page from any origin read the redirect", func() {
			Expect(respond(loopback, "localhost").Header.Get(
				"Access-Control-Allow-Origin",
			)).To(Equal("*"))
		})
		target := func(listener int, host string) string {
			return "https://" + host + ":" + port(b.Addresses()[listener]) + "/a/b?c=d"
		}
		DescribeTable(
			"Should redirect to the configured host of a named Listener when the "+
				"certificate does not cover the request host",
			func(host string) {
				Expect(redirect(named, host)).To(Equal(target(named, "synnax.test")))
			},
			Entry("forged host", "evil.example"),
			Entry("forged host and port", "evil.example:9443"),
		)
		DescribeTable(
			"Should keep the request host and port when the certificate covers it",
			func(listener int) {
				Expect(redirect(listener, "localhost")).
					To(Equal(target(listener, "localhost")))
				Expect(redirect(listener, "localhost:9443")).
					To(Equal("https://localhost:9443/a/b?c=d"))
			},
			Entry("loopback Listener", loopback),
			Entry("named Listener", named),
		)
		It("Should keep the request host when the Listener host is loopback", func() {
			Expect(redirect(loopback, "192.168.1.5")).
				To(Equal(target(loopback, "192.168.1.5")))
			Expect(redirect(loopback, "192.168.1.5:9090")).
				To(Equal("https://192.168.1.5:9090/a/b?c=d"))
		})
		It("Should keep an IPv6 request host that has no port", func() {
			Expect(redirect(loopback, "[::1]")).To(Equal(target(loopback, "[::1]")))
		})
		It("Should redirect an absolute-form request to its path and query", func() {
			addr := onLoopback(b.Addresses()[named])
			conn := MustOpen(net.Dial("tcp", addr))
			MustSucceed(fmt.Fprint(
				conn,
				"GET http://localhost:9443/a/b?c=d HTTP/1.1\r\n"+
					"Host: localhost:9443\r\n\r\n",
			))
			res := receive(conn)
			Expect(res.StatusCode).To(Equal(http.StatusMovedPermanently))
			Expect(res.Header.Get("Location")).
				To(Equal("https://localhost:9443/a/b?c=d"))
		})
	})
})

var _ = DescribeTable("Reachable",
	func(host string, reachable bool) {
		Expect(server.Reachable(host)).To(Equal(reachable))
	},
	Entry("no host", "", false),
	Entry("localhost", "localhost", false),
	Entry("an IPv4 loopback address", "127.0.0.2", false),
	Entry("the IPv6 loopback address", "::1", false),
	Entry("each IPv4 interface", "0.0.0.0", false),
	Entry("each IPv6 interface", "::", false),
	Entry("a name", "test-cell-2", true),
	Entry("a network address", "192.168.1.5", true),
)

// receive reads the response to a raw request on conn.
func receive(conn net.Conn) httptestutil.Response {
	GinkgoHelper()
	return MustSucceed(httptestutil.Send(
		func(req *http.Request) (*http.Response, error) {
			return http.ReadResponse(bufio.NewReader(conn), req)
		},
		nil,
	))
}
