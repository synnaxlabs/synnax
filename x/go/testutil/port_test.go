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
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FreePort", func() {
	It("Should return a port below the ephemeral ranges that a bind can take", func() {
		port := FreePort()
		Expect(port).To(BeNumerically(">=", 10_000))
		Expect(port).To(BeNumerically("<", 32_768))
		l := MustSucceed(net.ListenTCP("tcp", &net.TCPAddr{Port: int(port)}))
		Expect(l.Close()).To(Succeed())
	})

	It("Should not return a port that a program binds", func() {
		held := make([]uint16, 0, 20)
		for range 20 {
			port := FreePort()
			Expect(held).ToNot(ContainElement(port))
			l := MustSucceed(net.ListenTCP("tcp", &net.TCPAddr{Port: int(port)}))
			DeferCleanup(l.Close)
			held = append(held, port)
		}
	})

	It("Should not return a port that a program binds on a loopback address", func() {
		held := make([]uint16, 0, 200)
		for range 200 {
			port := FreePort()
			Expect(held).ToNot(ContainElement(port))
			l := MustSucceed(net.ListenTCP("tcp", &net.TCPAddr{
				IP:   net.IPv4(127, 0, 0, 1),
				Port: int(port),
			}))
			DeferCleanup(l.Close)
			held = append(held, port)
		}
	})
})
