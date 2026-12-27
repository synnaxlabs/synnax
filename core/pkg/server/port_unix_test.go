// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package server_test

import (
	"fmt"
	"net"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/unix"
)

// bindSilently binds a TCP port on ip until the spec ends, does not listen on it, and
// returns it.
func bindSilently(ip net.IP) uint16 {
	GinkgoHelper()
	var (
		family                = unix.AF_INET6
		address unix.Sockaddr = &unix.SockaddrInet6{Addr: [16]byte(ip.To16())}
	)
	if v4 := ip.To4(); v4 != nil {
		family, address = unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte(v4)}
	}
	socket := MustSucceed(unix.Socket(family, unix.SOCK_STREAM, 0))
	DeferCleanup(unix.Close, socket)
	Expect(unix.Bind(socket, address)).To(Succeed())
	switch bound := MustSucceed(unix.Getsockname(socket)).(type) {
	case *unix.SockaddrInet4:
		return uint16(bound.Port)
	case *unix.SockaddrInet6:
		return uint16(bound.Port)
	default:
		Fail(fmt.Sprintf("the socket has the address %T", bound))
		return 0
	}
}

// portInUse reports whether err is the error of a bind that another socket prevents.
func portInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
