// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"math/rand/v2"
	"net"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/samber/lo"
)

// The ports that FreePort picks from. They are below the ephemeral range of Linux,
// macOS, and Windows, so no system gives one to a connection or a bind of port 0. They
// are above 10080, which web browsers block.
const (
	minFreePort = 10_081
	maxFreePort = 32_768
)

// FreePort returns a TCP port that no program binds on any interface. The system can
// give a freed port of a bind to port 0 to the next connection of a parallel process,
// so FreePort picks a port that only an explicit bind can take.
func FreePort() uint16 {
	ginkgo.GinkgoHelper()
	// macOS and Windows let a bind on every interface succeed while another program
	// holds the port on a loopback address, so FreePort also binds each of them.
	ips := []net.IP{nil, net.IPv4(127, 0, 0, 1)}
	if bindable(net.IPv6loopback, 0) {
		ips = append(ips, net.IPv6loopback)
	}
	start := rand.IntN(maxFreePort - minFreePort)
	for i := range maxFreePort - minFreePort {
		port := minFreePort + (start+i)%(maxFreePort-minFreePort)
		if lo.EveryBy(ips, func(ip net.IP) bool { return bindable(ip, port) }) {
			return uint16(port)
		}
	}
	ginkgo.Fail("found no free port")
	return 0
}

func bindable(ip net.IP, port int) bool {
	ginkgo.GinkgoHelper()
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: ip, Port: port})
	if err != nil {
		return false
	}
	gomega.Expect(l.Close()).To(gomega.Succeed())
	return true
}
