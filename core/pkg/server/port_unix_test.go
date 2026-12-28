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
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/unix"
)

// bindSilently binds port on ip until the spec ends and does not listen on it. It
// returns the bound port, which the system chooses when port is 0.
func bindSilently(ip net.IP, port uint16) (uint16, error) {
	GinkgoHelper()
	var (
		family                = unix.AF_INET6
		address unix.Sockaddr = &unix.SockaddrInet6{
			Addr: [16]byte(ip.To16()),
			Port: int(port),
		}
	)
	if v4 := ip.To4(); v4 != nil {
		family, address = unix.AF_INET, &unix.SockaddrInet4{
			Addr: [4]byte(v4),
			Port: int(port),
		}
	}
	socket := MustSucceed(unix.Socket(family, unix.SOCK_STREAM, 0))
	DeferCleanup(unix.Close, socket)
	if err := unix.Bind(socket, address); err != nil {
		return 0, err
	}
	switch bound := MustSucceed(unix.Getsockname(socket)).(type) {
	case *unix.SockaddrInet4:
		return uint16(bound.Port), nil
	case *unix.SockaddrInet6:
		return uint16(bound.Port), nil
	default:
		Fail(fmt.Sprintf("the socket has the address %T", bound))
		return 0, nil
	}
}

// portInUse reports whether err is the error of a bind that another socket prevents.
func portInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
