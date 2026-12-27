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
)

// The ports that FreePort picks from. They are below the ephemeral range of Linux,
// macOS, and Windows, so no system gives one to a connection or a bind of port 0.
const (
	minFreePort = 10_000
	maxFreePort = 32_768
)

// FreePort returns a TCP port that no program binds on any interface. The system can
// give a freed port of a bind to port 0 to the next connection of a parallel process,
// so FreePort picks a port that only an explicit bind can take.
func FreePort() uint16 {
	ginkgo.GinkgoHelper()
	start := rand.IntN(maxFreePort - minFreePort)
	for i := range maxFreePort - minFreePort {
		port := minFreePort + (start+i)%(maxFreePort-minFreePort)
		l, err := net.ListenTCP("tcp", &net.TCPAddr{Port: port})
		if err != nil {
			continue
		}
		gomega.Expect(l.Close()).To(gomega.Succeed())
		return uint16(port)
	}
	ginkgo.Fail("found no free port")
	return 0
}
