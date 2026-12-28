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
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Listener", func() {
	Describe("CheckPort", func() {
		// hold binds a free port and returns it as a listener of the Core.
		hold := func() (net.Listener, server.Listener) {
			GinkgoHelper()
			held := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			return held, server.Listener{
				Address: xnet.Address{
					Host: "localhost",
					Port: new(uint16(addr.Port)),
				},
				Loopback: true,
			}
		}

		It("Should let go of a port that the Core can bind", func(ctx SpecContext) {
			held, listener := hold()
			Expect(held.Close()).To(Succeed())
			Expect(listener.CheckPort(ctx)).To(Succeed())
			Expect(listener.CheckPort(ctx)).To(Succeed())
		})

		It("Should name the program that holds the port", func(ctx SpecContext) {
			held, listener := hold()
			DeferClose(held)
			inUse := MustBeOK(
				errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
			)
			Expect(inUse.Port).To(Equal(*listener.Address.Port))
			Expect(inUse.Program).ToNot(BeEmpty())
		})

		DescribeTable(
			"Should check a listener with no host like one on every interface",
			func(ctx SpecContext, network, address string) {
				if network == "tcp6" {
					skipWithoutIPv6()
				}
				held := DeferClose(MustSucceed(net.Listen(network, address)))
				addr, ok := held.Addr().(*net.TCPAddr)
				Expect(ok).To(BeTrue())
				listener := server.Listener{
					Address: xnet.Address{Port: new(uint16(addr.Port))},
				}
				inUse := MustBeOK(
					errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
				)
				Expect(inUse.Port).To(Equal(*listener.Address.Port))
			},
			Entry("on the IPv4 loopback interface", "tcp4", "127.0.0.1:0"),
			Entry("on the IPv6 loopback interface", "tcp6", "[::1]:0"),
		)
	})

	DescribeTable(
		"Should refuse a port that a program holds",
		func(ctx SpecContext, host string, loopback bool, network, address string) {
			if network == "tcp6" {
				skipWithoutIPv6()
			}
			held := DeferClose(MustSucceed(net.Listen(network, address)))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			listener := server.Listener{
				Address:       xnet.Address{Host: host, Port: new(uint16(addr.Port))},
				Loopback:      loopback,
				PlainLoopback: loopback,
			}
			inUse := MustBeOK(
				errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
			)
			Expect(inUse.Port).To(Equal(*listener.Address.Port))
			Expect(inUse.Program).ToNot(BeEmpty())
			Expect(server.Open(ctx, server.Config{
				Security:  server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{listener},
			})).Error().To(MatchError(
				HavePrefix("port %d is in use by %s", inUse.Port, inUse.Program),
			))
		},
		Entry(
			"on the IPv4 loopback interface",
			"localhost", false, "tcp4", "127.0.0.1:0",
		),
		Entry(
			"on the IPv6 loopback interface",
			"localhost", false, "tcp6", "[::1]:0",
		),
		Entry(
			"on every IPv4 interface",
			"localhost", false, "tcp4", "0.0.0.0:0",
		),
		Entry(
			"on the IPv6 loopback interface, for a listener with Loopback set",
			"localhost", true, "tcp6", "[::1]:0",
		),
		Entry(
			"on the IPv4 loopback interface, for a listener on every IPv4 interface",
			"0.0.0.0", false, "tcp4", "127.0.0.1:0",
		),
		Entry(
			"on the IPv6 loopback interface, for a listener on every IPv4 interface",
			"0.0.0.0", false, "tcp6", "[::1]:0",
		),
		Entry(
			"on every IPv4 interface, for a listener on every IPv4 interface",
			"0.0.0.0", false, "tcp4", "0.0.0.0:0",
		),
		Entry(
			"on the IPv4 loopback interface, for a listener on every IPv6 interface",
			"::", false, "tcp4", "127.0.0.1:0",
		),
		Entry(
			"on every IPv4 interface, for a listener on every IPv6 interface",
			"::", false, "tcp4", "0.0.0.0:0",
		),
		Entry(
			"on every interface, for a listener with Loopback set",
			"localhost", true, "tcp", ":0",
		),
		Entry(
			"on every IPv4 interface, for a listener with Loopback set",
			"localhost", true, "tcp4", "0.0.0.0:0",
		),
		Entry(
			"on every IPv6 interface, for a listener with Loopback set",
			"localhost", true, "tcp6", "[::]:0",
		),
		Entry(
			"on every interface, for a listener on the IPv4 loopback interface only",
			"127.0.0.1", true, "tcp", ":0",
		),
	)

	It(
		"Should refuse a port that a program holds at the address of the listener",
		func(ctx SpecContext) {
			external := externalIPv4()
			if external == "" {
				Skip("no non-loopback IPv4 interface")
			}
			free := MustSucceed(net.Listen("tcp", external+":0"))
			addr, ok := free.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			Expect(free.Close()).To(Succeed())
			listener := server.Listener{
				Address: xnet.Address{Host: external, Port: new(uint16(addr.Port))},
			}
			Expect(listener.CheckPort(ctx)).To(Succeed())
			DeferClose(MustSucceed(net.Listen("tcp", addr.String())))
			inUse := MustBeOK(
				errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
			)
			Expect(inUse.Port).To(Equal(*listener.Address.Port))
			Expect(inUse.Program).ToNot(BeEmpty())
		},
	)

	expectSilentRefusal := func(ctx SpecContext, host string, ip net.IP) {
		GinkgoHelper()
		port := holdSilently(ip)
		listener := server.Listener{Address: xnet.Address{Host: host, Port: &port}}
		inUse := MustBeOK(
			errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
		)
		Expect(inUse.Port).To(Equal(port))
		Expect(MustBeOK(errors.AsType[*net.OpError](inUse.Unwrap())).Op).
			To(Equal("listen"))
		Expect(server.Open(ctx, server.Config{
			Security:  server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{listener},
		})).Error().To(MatchError(
			HavePrefix("port %d is in use by another program: ", port),
		))
	}

	It(
		"Should refuse a port that a silent program keeps at the address of the listener",
		func(ctx SpecContext) {
			external := externalIPv4()
			if external == "" {
				Skip("no non-loopback IPv4 interface")
			}
			expectSilentRefusal(ctx, external, net.ParseIP(external))
		},
	)

	DescribeTable(
		"Should refuse a port that a silent program keeps for itself",
		func(ctx SpecContext, host string, ip net.IP) {
			if ip.To4() == nil {
				skipWithoutIPv6()
			}
			expectSilentRefusal(ctx, host, ip)
		},
		Entry("on the IPv4 loopback interface", "localhost", net.IPv4(127, 0, 0, 1)),
		Entry("on the IPv6 loopback interface", "localhost", net.IPv6loopback),
		Entry(
			"on the IPv4 loopback interface, for a listener on every IPv4 interface",
			"0.0.0.0", net.IPv4(127, 0, 0, 1),
		),
	)

	DescribeTable(
		"Should keep the port on the loopback interfaces for itself",
		func(address string) {
			if strings.HasPrefix(address, "[") {
				skipWithoutIPv6()
			}
			s := run(server.Config{
				Security: server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{{Address: xnet.Address{
					Host: "localhost",
					Port: new(freePort()),
				}}},
			})
			target := net.JoinHostPort(address, port(s.Addresses()[0]))
			Expect(net.Listen("tcp", target)).Error().
				To(MatchError(portInUse, "in use"))
			Expect(MustSucceed(net.Dial("tcp", target)).Close()).To(Succeed())
		},
		Entry("over IPv4", "127.0.0.1"),
		Entry("over IPv6", "::1"),
	)

	DescribeTable(
		"Should serve again right after a stop",
		func(ctx SpecContext, host string, loopback bool) {
			serve := func(port uint16) (*server.Server, func(context.Context)) {
				GinkgoHelper()
				return start(server.Config{
					Security: server.SecurityConfig{Insecure: new(true)},
					Listeners: []server.Listener{{
						Address:       xnet.Address{Host: host, Port: &port},
						Loopback:      loopback,
						PlainLoopback: loopback,
					}},
				})
			}
			first, stop := serve(freePort())
			address := first.Addresses()[0]
			// The system keeps a connection that the server closes for some time.
			DeferClose(MustSucceed(net.Dial("tcp", onLoopback(address))))
			stop(ctx)
			serve(*address.Port)
		},
		Entry("on every IPv4 interface", "0.0.0.0", false),
		Entry("on every IPv6 interface", "::", false),
		Entry("on both loopback interfaces", "localhost", true),
		Entry("on the IPv4 loopback interface", "127.0.0.1", true),
	)

	DescribeTable(
		"Should serve on every interface beside its own loopback listener",
		func(everyFirst bool) {
			port := freePort()
			listeners := []server.Listener{
				{
					Address:  xnet.Address{Host: "127.0.0.1", Port: &port},
					Loopback: true,
				},
				{Address: xnet.Address{Host: "0.0.0.0", Port: &port}},
			}
			if everyFirst {
				slices.Reverse(listeners)
			}
			run(server.Config{
				Security:  server.SecurityConfig{Insecure: new(true)},
				Listeners: listeners,
				// Linux refuses the second bind of the port.
				Listen: func(
					ctx context.Context,
					network, address string,
				) (net.Listener, error) {
					if strings.HasPrefix(address, ":") {
						address = "127.0.0.1:0"
					}
					return (&net.ListenConfig{}).Listen(ctx, network, address)
				},
			})
		},
		Entry("when the loopback listener is first", false),
		Entry("when the loopback listener is last", true),
	)

	It("Should serve on every interface of a computer with no IPv6", func() {
		s := run(server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address: xnet.Address{Host: "localhost", Port: new(freePort())},
			}},
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				if strings.HasPrefix(address, "[::1]:") {
					return nil, syscall.EADDRNOTAVAIL
				}
				return (&net.ListenConfig{}).Listen(ctx, network, address)
			},
		})
		conn := MustSucceed(net.Dial("tcp", onLoopback(s.Addresses()[0])))
		Expect(conn.Close()).To(Succeed())
	})

	It("Should serve IPv4 on a fixed port of a computer with no IPv6", func() {
		port := freePort()
		run(server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address:  xnet.Address{Host: "localhost", Port: &port},
				Loopback: true,
			}},
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				if strings.HasPrefix(address, "[::1]:") {
					return nil, syscall.EADDRNOTAVAIL
				}
				return (&net.ListenConfig{}).Listen(ctx, network, address)
			},
		})
	})

	DescribeTable(
		"Should serve on a network while a program holds the port on the loopback "+
			"interface",
		func(host string) {
			held := DeferClose(MustSucceed(net.Listen("tcp", "127.0.0.1:0")))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			run(server.Config{
				Security: server.SecurityConfig{Insecure: new(true)},
				Listeners: []server.Listener{{Address: xnet.Address{
					Host: host,
					Port: new(uint16(addr.Port)),
				}}},
				// Linux refuses the port that the spec holds.
				Listen: func(
					ctx context.Context,
					network, _ string,
				) (net.Listener, error) {
					return (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
				},
			})
		},
		Entry("at the name of this computer", "core.example.com"),
		// RFC 5737 keeps this address for documents.
		Entry("at an address that a router has for this computer", "192.0.2.1"),
	)
})

var _ = Describe("PortInUseError", func() {
	It("Should name the port and the program that holds it", func(ctx SpecContext) {
		held := DeferClose(MustSucceed(net.Listen("tcp", "127.0.0.1:0")))
		addr, ok := held.Addr().(*net.TCPAddr)
		Expect(ok).To(BeTrue())
		port := uint16(addr.Port)
		s, err := server.Open(ctx, server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address:  xnet.Address{Host: "localhost", Port: &port},
				Loopback: true,
			}},
		})
		Expect(s).To(BeNil())
		inUse := MustBeOK(errors.AsType[*server.PortInUseError](err))
		Expect(inUse.Port).To(Equal(port))
		Expect(inUse.Program).ToNot(BeEmpty())
		self := filepath.Base(MustSucceed(os.Executable()))
		Expect(self).To(HavePrefix(inUse.Program))
		Expect(err).To(MatchError(
			HavePrefix("port %d is in use by %s", port, inUse.Program),
		))
	})

	It("Should say that the program is not known when it has no name", func() {
		Expect(&server.PortInUseError{Port: 9090}).
			To(MatchError("port 9090 is in use by another program"))
	})
})

// holdSilently binds a port on ip until the spec ends and does not listen on it. For a
// loopback ip, it binds the port on the other loopback interface too, so that no other
// spec or program can answer the Core there.
func holdSilently(ip net.IP) uint16 {
	GinkgoHelper()
	if !ip.IsLoopback() {
		return MustSucceed(bindSilently(ip, 0))
	}
	other := net.IPv6loopback
	if ip.To4() == nil {
		other = net.IPv4(127, 0, 0, 1)
	}
	for range 100 {
		port := MustSucceed(bindSilently(ip, 0))
		// A computer with no IPv6 has no other loopback interface to bind.
		if _, err := bindSilently(other, port); err == nil || !portInUse(err) {
			return port
		}
	}
	Fail("no port is free on both loopback interfaces")
	return 0
}

// freePort returns a port that no program holds.
func freePort() uint16 {
	GinkgoHelper()
	held := MustSucceed(net.ListenTCP("tcp", nil))
	addr, ok := held.Addr().(*net.TCPAddr)
	Expect(ok).To(BeTrue())
	Expect(held.Close()).To(Succeed())
	return uint16(addr.Port)
}
