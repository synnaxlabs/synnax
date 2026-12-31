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
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	servertestutil "github.com/synnaxlabs/synnax/pkg/server/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// routedConn is a connection that came from the address remote to the address local.
type routedConn struct {
	net.Conn
	local, remote net.Addr
}

func (c routedConn) LocalAddr() net.Addr { return c.local }

func (c routedConn) RemoteAddr() net.Addr { return c.remote }

// route is the two addresses of a connection.
type route struct{ local, remote net.Addr }

// routedListener gives each connection the addresses of route.
type routedListener struct {
	net.Listener
	route *atomic.Pointer[route]
}

func (l routedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	r := l.route.Load()
	return routedConn{Conn: conn, local: r.local, remote: r.remote}, nil
}

var _ = Describe("Networks", func() {
	var current atomic.Pointer[route]
	// setRoute sets the addresses of each connection from now on.
	setRoute := func(local, remote string) {
		GinkgoHelper()
		current.Store(&route{
			local:  MustSucceed(net.ResolveTCPAddr("tcp", local)),
			remote: MustSucceed(net.ResolveTCPAddr("tcp", remote)),
		})
	}
	// serve starts a Core that serves only networks, and returns its address.
	serve := func(networks ...string) string {
		GinkgoHelper()
		prefixes := make([]netip.Prefix, len(networks))
		for i, network := range networks {
			prefixes[i] = netip.MustParsePrefix(network)
		}
		s := run(server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address:  loopbackAddress,
				Networks: prefixes,
			}},
			Branches: []server.Branch{&servertestutil.Branch{
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusTeapot)
				}),
				Policy: server.RoutingPolicyServeAlwaysPreferInsecure,
			}},
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				lis, err := (&net.ListenConfig{}).Listen(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return routedListener{Listener: lis, route: &current}, nil
			},
		})
		return onLoopback(s.Addresses()[0])
	}
	// connect reports whether the Core at address answers a client.
	connect := func(address string) bool {
		GinkgoHelper()
		conn := MustSucceed(net.Dial("tcp", address))
		defer func() { Expect(conn.Close()).To(Succeed()) }()
		Expect(conn.SetDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		if _, err := io.WriteString(
			conn,
			"GET / HTTP/1.1\r\nHost: core\r\nConnection: close\r\n\r\n",
		); err != nil {
			return false
		}
		// An OS resets a connection that closes with unread data, each with its own
		// error, so only a timeout says that the Core kept it.
		answer, err := io.ReadAll(conn)
		Expect(errors.Is(err, os.ErrDeadlineExceeded)).To(BeFalse())
		return len(answer) > 0
	}

	// RFC 5737 and RFC 3849 keep the addresses of the entries for documents.
	DescribeTable("A client that connects",
		func(to, from string, want bool) {
			setRoute(to, from)
			Expect(connect(serve("192.0.2.0/24", "2001:db8::/64"))).To(Equal(want))
		},
		Entry("to the network", "192.0.2.1:9090", "192.0.2.10:50000", true),
		Entry("to the network through a router",
			"192.0.2.1:9090", "203.0.113.10:50000", true),
		Entry("to the network with IPv6",
			"[2001:db8::1]:9090", "[2001:db8::2]:50000", true),
		Entry("to an address of the network in the form of IPv6",
			"[::ffff:192.0.2.1]:9090", "192.0.2.10:50000", true),
		Entry("to another network", "198.51.100.1:9090", "198.51.100.10:50000", false),
		Entry("to another network, from an address of the network",
			"198.51.100.1:9090", "192.0.2.10:50000", false),
		Entry("from the loopback address of this computer",
			"198.51.100.1:9090", "127.0.0.1:50000", true),
		Entry("from the address that it connects to",
			"198.51.100.1:9090", "198.51.100.1:50000", true),
	)

	It(
		"Should serve a client on another address of an interface of the network",
		func() {
			skipWithoutIPv6()
			setRoute("127.0.0.1:9090", "198.51.100.10:50000")
			Expect(connect(serve("::1/128"))).To(BeTrue())
		},
	)

	It(
		"Should serve a client on this computer that uses another of its addresses",
		func() {
			external := externalIPv4()
			if external == "" {
				Skip("no non-loopback IPv4 interface")
			}
			setRoute("198.51.100.1:9090", net.JoinHostPort(external, "50000"))
			Expect(connect(serve("192.0.2.0/24"))).To(BeTrue())
		},
	)

	Describe("A client on another network of this computer", func() {
		var neighbor string
		BeforeEach(func() {
			for _, a := range MustSucceed(net.InterfaceAddrs()) {
				own, ok := a.(*net.IPNet)
				if !ok || own.IP.To4() == nil || own.IP.IsLoopback() {
					continue
				}
				if ones, bits := own.Mask.Size(); bits-ones < 2 {
					continue
				}
				// The first address of a network belongs to no computer.
				neighbor = net.JoinHostPort(own.IP.Mask(own.Mask).String(), "50000")
				return
			}
			Skip("no IPv4 network")
		})

		It("Should refuse it on an address of a network that it serves", func() {
			setRoute("192.0.2.1:9090", neighbor)
			Expect(connect(serve("192.0.2.0/24"))).To(BeFalse())
		})

		It("Should serve it when the listener serves its network too", func() {
			setRoute("192.0.2.1:9090", neighbor)
			Expect(connect(serve("192.0.2.0/24", "0.0.0.0/0"))).To(BeTrue())
		})
	})

	It("Should go on after it refused a client", func() {
		setRoute("198.51.100.1:9090", "198.51.100.10:50000")
		address := serve("192.0.2.0/24")
		Expect(connect(address)).To(BeFalse())
		setRoute("198.51.100.1:9090", "127.0.0.1:50000")
		Expect(connect(address)).To(BeTrue())
	})

	It("Should serve each client without networks", func() {
		setRoute("198.51.100.1:9090", "198.51.100.10:50000")
		Expect(connect(serve())).To(BeTrue())
	})
})
