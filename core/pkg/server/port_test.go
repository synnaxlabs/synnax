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
				Address:  xnet.Address{Host: host, Port: new(uint16(addr.Port))},
				Loopback: loopback,
			}
			inUse := MustBeOK(
				errors.AsType[*server.PortInUseError](listener.CheckPort(ctx)),
			)
			Expect(inUse.Port).To(Equal(*listener.Address.Port))
			Expect(inUse.Program).ToNot(BeEmpty())
			Expect(server.Serve(server.Config{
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

	DescribeTable(
		"Should serve on every interface again right after a stop",
		func(host string) {
			serve := func(port uint16) *server.Server {
				GinkgoHelper()
				return MustSucceed(server.Serve(server.Config{
					Security: server.SecurityConfig{Insecure: new(true)},
					Listeners: []server.Listener{
						{Address: xnet.Address{Host: host, Port: &port}},
					},
				}))
			}
			first := serve(0)
			address := first.Addresses()[0]
			// The system keeps a connection that the server closes for some time.
			DeferClose(MustSucceed(net.Dial("tcp", onLoopback(address))))
			Expect(first.Close()).To(Succeed())
			Expect(serve(*address.Port).Close()).To(Succeed())
		},
		Entry("on every IPv4 interface", "0.0.0.0"),
		Entry("on every IPv6 interface", "::"),
	)

	It("Should serve on every interface beside its own loopback listener", func() {
		held := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
		addr, ok := held.Addr().(*net.TCPAddr)
		Expect(ok).To(BeTrue())
		Expect(held.Close()).To(Succeed())
		port := uint16(addr.Port)
		MustOpen(server.Serve(server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{
				{
					Address:  xnet.Address{Host: "127.0.0.1", Port: &port},
					Loopback: true,
				},
				{Address: xnet.Address{Host: "0.0.0.0", Port: &port}},
			},
			// Linux refuses the second bind of the port.
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				if !strings.HasPrefix(address, "127.0.0.1:") {
					address = "127.0.0.1:0"
				}
				return (&net.ListenConfig{}).Listen(ctx, network, address)
			},
		}))
	})

	It("Should serve IPv4 on a fixed port of a computer with no IPv6", func() {
		MustOpen(server.Serve(server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address:  xnet.Address{Host: "localhost", Port: new(uint16(9090))},
				Loopback: true,
			}},
			Listen: func(
				ctx context.Context,
				network, address string,
			) (net.Listener, error) {
				if address == "[::1]:9090" {
					return nil, syscall.EADDRNOTAVAIL
				}
				// Another program can hold port 9090.
				return (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
			},
		}))
	})

	DescribeTable(
		"Should serve on a network while a program holds the port on the loopback "+
			"interface",
		func(host string) {
			held := DeferClose(MustSucceed(net.Listen("tcp", "127.0.0.1:0")))
			addr, ok := held.Addr().(*net.TCPAddr)
			Expect(ok).To(BeTrue())
			MustOpen(server.Serve(server.Config{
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
			}))
		},
		Entry("at the name of this computer", "core.example.com"),
		// RFC 5737 keeps this address for documents.
		Entry("at an address that a router has for this computer", "192.0.2.1"),
	)
})

var _ = Describe("PortInUseError", func() {
	It("Should name the port and the program that holds it", func() {
		held := DeferClose(MustSucceed(net.Listen("tcp", "127.0.0.1:0")))
		addr, ok := held.Addr().(*net.TCPAddr)
		Expect(ok).To(BeTrue())
		port := uint16(addr.Port)
		s, err := server.Serve(server.Config{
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
		Expect(err).To(MatchError(And(
			ContainSubstring("port %d is in use by %s: ", port, inUse.Program),
			ContainSubstring("bind"),
		)))
		Expect(MustBeOK(errors.AsType[*net.OpError](inUse.Unwrap())).Op).
			To(Equal("listen"))
	})

	It("Should say that the program is not known when it has no name", func() {
		Expect(&server.PortInUseError{Port: 9090}).
			To(MatchError("port 9090 is in use by another program"))
	})
})
