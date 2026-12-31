// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package grpc_test

import (
	"net"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/alamos"
	fgrpc "github.com/synnaxlabs/freighter/grpc"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
)

var _ = Describe("MuxCredentials", func() {
	// credentials returns the credentials of a build with the given logger options.
	credentials := func(opts ...zap.Option) *fgrpc.MuxCredentials {
		GinkgoHelper()
		return &fgrpc.MuxCredentials{Instrumentation: alamos.New(
			"test",
			alamos.WithLogger(MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.NewNop().WithOptions(opts...),
			}))),
		)}
	}
	// pipe returns the server side of a connection without TLS.
	pipe := func() net.Conn {
		server, client := net.Pipe()
		DeferCleanup(server.Close)
		DeferCleanup(client.Close)
		return server
	}
	const (
		nonMux = "MuxCredentials.ServerHandshake called with non-mux connection"
		nonTLS = "MuxCredentials.ServerHandshake called with non-TLS connection"
	)
	DescribeTable("Should refuse a connection that has no TLS",
		func(wrap func(net.Conn) net.Conn, message string) {
			conn := wrap(pipe())
			Expect(credentials().ServerHandshake(conn)).Error().
				To(MatchError(message))
			dev := credentials(zap.Development())
			Expect(func() {
				Expect(dev.ServerHandshake(conn)).Error().To(MatchError(message))
			}).To(PanicWith(message))
		},
		Entry(
			"when a multiplexer accepted it",
			func(c net.Conn) net.Conn { return &cmux.MuxConn{Conn: c} },
			nonTLS,
		),
		Entry(
			"when no multiplexer accepted it",
			func(c net.Conn) net.Conn { return c },
			nonMux,
		),
	)
})
