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
	"crypto/tls"
	"crypto/x509"
	"io"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/net/http2"
)

// The gRPC matcher answers the client's SETTINGS before net/http sees the connection,
// so the client acknowledges SETTINGS that net/http never sent. net/http closes a
// connection with such an acknowledgement unless the Core drops it.
var _ = Describe("SETTINGS acknowledgements after the gRPC matcher", func() {
	var (
		addr     string
		anchors  *x509.CertPool
		settings = frame(http2.FrameSettings, 0, 0, "\x00\x03\x00\x00\x00\x64")
		ack      = frame(http2.FrameSettings, http2.FlagSettingsAck, 0, "")
		window   = frame(http2.FrameWindowUpdate, 0, 0, "\x00\x00\x10\x00")
		headers  string
	)
	BeforeEach(func() {
		addr, anchors = serveSecure(&server.GRPCBranch{}, &server.SecureHTTPBranch{})
		headers = getHeaders()
	})

	// write sends in, in writes of chunk bytes when chunk is set. A pause after each
	// write makes the Core read each chunk on its own.
	write := func(conn *tls.Conn, in string, chunk ...int) {
		GinkgoHelper()
		size := len(in)
		if len(chunk) > 0 {
			size = chunk[0]
		}
		for rest := in; len(rest) > 0; {
			n := min(size, len(rest))
			MustSucceed(io.WriteString(conn, rest[:n]))
			rest = rest[n:]
			time.Sleep(time.Millisecond)
		}
	}
	// expectResponse sends in and expects the Core to answer the request on stream 1
	// without closing the connection.
	expectResponse := func(in string, chunk ...int) {
		GinkgoHelper()
		conn := dialSecure(addr, anchors, "h2")
		write(conn, in, chunk...)
		framer := http2.NewFramer(io.Discard, conn)
		for {
			switch f := MustSucceed(framer.ReadFrame()).(type) {
			case *http2.GoAwayFrame:
				Fail("the Core sent GOAWAY: " + f.ErrCode.String())
			case *http2.HeadersFrame:
				Expect(f.StreamID).To(Equal(uint32(1)))
				return
			}
		}
	}

	It("Should drop an acknowledgement in one read with other frames", func() {
		expectResponse(http2.ClientPreface + settings + window + headers + ack + ack)
	})

	It("Should drop an acknowledgement that comes before the headers", func() {
		expectResponse(http2.ClientPreface + settings + ack + headers + ack)
	})

	It("Should drop an acknowledgement that arrives one byte at a time", func() {
		expectResponse(http2.ClientPreface+settings+headers+ack+ack, 1)
	})

	It("Should drop an acknowledgement that a read splits", func() {
		in := http2.ClientPreface + settings + headers + ack + ack
		expectResponse(in, len(http2.ClientPreface+settings+headers)+4)
	})

	It("Should answer a client that never acknowledges", func() {
		expectResponse(http2.ClientPreface + settings + headers)
	})

	It("Should drop one acknowledgement for each SETTINGS before the headers", func() {
		expectResponse(
			http2.ClientPreface + settings + settings + headers + settings +
				ack + ack + ack,
		)
	})

	It("Should pass an HTTP/1.1 request shorter than the preface", func() {
		conn := dialSecure(addr, anchors, "http/1.1")
		write(conn, "GET /x HTTP/1.1\r\nHost: a\r\n\r\n")
		Expect(MustSucceed(io.ReadAll(io.LimitReader(conn, 12)))).
			To(Equal([]byte("HTTP/1.1 404")))
	})

	It("Should close a connection that ends inside the preface", func() {
		conn := dialSecure(addr, anchors, "h2")
		write(conn, http2.ClientPreface[:10])
		Expect(conn.CloseWrite()).To(Succeed())
		Expect(io.Copy(io.Discard, conn)).Error().
			To(Or(Succeed(), Not(MatchError(ContainSubstring("timeout")))))
	})
})
