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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/freighter/grpc/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
)

var _ = Describe("Pool", func() {
	var pool *Pool
	BeforeEach(func() {
		StartServer(func(_ grpc.ServiceRegistrar, p *Pool) { pool = p })
	})

	It("Should dial the address through the passthrough resolver", func() {
		conn := MustSucceed(pool.Acquire("localhost:12345"))
		Expect(conn.CanonicalTarget()).To(Equal("passthrough:///localhost:12345"))
	})

	It("Should return the same connection for the same address", func() {
		first := MustSucceed(pool.Acquire("localhost:12345"))
		Expect(pool.Acquire("localhost:12345")).To(BeIdenticalTo(first))
	})

	It("Should close every connection", func() {
		conn := MustSucceed(pool.Acquire("localhost:12345"))
		Expect(pool.Close()).To(Succeed())
		Expect(conn.GetState()).To(Equal(connectivity.Shutdown))
	})
})
