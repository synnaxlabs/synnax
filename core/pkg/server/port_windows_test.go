// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package server_test

import (
	"fmt"
	"math/bits"
	"net"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("A port that Windows reserves", func() {
	It("Should keep the error of Windows, because no program holds the port", func(
		ctx SpecContext,
	) {
		port := reservePort()
		s, err := server.Open(ctx, server.Config{
			Security: server.SecurityConfig{Insecure: new(true)},
			Listeners: []server.Listener{{
				Address:  xnet.Address{Host: "localhost", Port: &port},
				Loopback: true,
			}},
		})
		Expect(s).To(BeNil())
		Expect(err).To(MatchError(windows.WSAEACCES))
		_, inUse := errors.AsType[*server.PortInUseError](err)
		Expect(inUse).To(BeFalse())
	})
})

// bindSilently binds port on ip until the spec ends and does not listen on it. It
// returns the bound port, which the system chooses when port is 0.
func bindSilently(ip net.IP, port uint16) (uint16, error) {
	GinkgoHelper()
	var (
		family                   = windows.AF_INET6
		address windows.Sockaddr = &windows.SockaddrInet6{
			Addr: [16]byte(ip.To16()),
			Port: int(port),
		}
	)
	if v4 := ip.To4(); v4 != nil {
		family, address = windows.AF_INET, &windows.SockaddrInet4{
			Addr: [4]byte(v4),
			Port: int(port),
		}
	}
	socket := MustSucceed(
		windows.Socket(family, windows.SOCK_STREAM, windows.IPPROTO_TCP),
	)
	DeferCleanup(windows.Closesocket, socket)
	if err := windows.Bind(socket, address); err != nil {
		return 0, err
	}
	switch bound := MustSucceed(windows.Getsockname(socket)).(type) {
	case *windows.SockaddrInet4:
		return uint16(bound.Port), nil
	case *windows.SockaddrInet6:
		return uint16(bound.Port), nil
	default:
		Fail(fmt.Sprintf("the socket has the address %T", bound))
		return 0, nil
	}
}

// portInUse reports whether err is the error of a bind that another socket prevents.
func portInUse(err error) bool { return errors.Is(err, windows.WSAEADDRINUSE) }

// reservePort reserves a TCP port in Windows until the spec ends, and returns it.
func reservePort() uint16 {
	GinkgoHelper()
	// sioAcquirePortReservation is SIO_ACQUIRE_PORT_RESERVATION in mstcpip.h.
	const sioAcquirePortReservation = 0x98000064
	// The start is in network byte order, and 0 lets Windows choose it.
	type portRange struct{ start, count uint16 }
	type reservation struct {
		ports portRange
		token uint64
	}
	socket := MustSucceed(windows.Socket(
		windows.AF_INET,
		windows.SOCK_STREAM,
		windows.IPPROTO_TCP,
	))
	DeferCleanup(windows.Closesocket, socket)
	var (
		in  = portRange{count: 1}
		out reservation
		n   uint32
	)
	Expect(windows.WSAIoctl(
		socket,
		sioAcquirePortReservation,
		(*byte)(unsafe.Pointer(&in)),
		uint32(unsafe.Sizeof(in)),
		(*byte)(unsafe.Pointer(&out)),
		uint32(unsafe.Sizeof(out)),
		&n,
		nil,
		0,
	)).To(Succeed())
	return bits.ReverseBytes16(out.ports.start)
}
