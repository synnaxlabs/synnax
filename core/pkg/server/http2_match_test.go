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
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

var _ = Describe("The gRPC matcher", func() {
	var (
		addr    string
		anchors *x509.CertPool
	)
	BeforeEach(func() {
		addr, anchors = serveSecure(&server.GRPCBranch{}, &server.SecureHTTPBranch{})
	})
	// open sends the preface and a SETTINGS frame and returns a framer on the
	// connection.
	open := func() (*tls.Conn, *http2.Framer) {
		GinkgoHelper()
		conn := dialSecure(addr, anchors, "h2")
		MustSucceed(io.WriteString(conn, http2.ClientPreface))
		framer := http2.NewFramer(conn, conn)
		Expect(framer.WriteSettings()).To(Succeed())
		return conn, framer
	}
	// expectClosed expects the Core to close conn before its deadline.
	expectClosed := func(conn *tls.Conn) {
		GinkgoHelper()
		Expect(io.Copy(io.Discard, conn)).Error().
			To(Or(Succeed(), Not(MatchError(os.ErrDeadlineExceeded))))
	}

	It("Should close a connection that sends a frame larger than 16 KiB", func() {
		conn, framer := open()
		Expect(framer.WriteData(1, false, make([]byte, 16<<10+1))).To(Succeed())
		expectClosed(conn)
	})

	It("Should close a connection that sends too many SETTINGS frames", func() {
		conn, framer := open()
		for range 4 {
			Expect(framer.WriteSettings()).To(Succeed())
		}
		expectClosed(conn)
	})

	It("Should close a connection that sends too many frames", func() {
		conn, framer := open()
		for range 64 {
			Expect(framer.WritePing(false, [8]byte{})).To(Succeed())
		}
		expectClosed(conn)
	})

	It("Should close a connection whose headers outgrow what it may read", func() {
		conn, framer := open()
		var block bytes.Buffer
		enc := hpack.NewEncoder(&block)
		for range 20 {
			Expect(enc.WriteField(hpack.HeaderField{
				Name:  "x-padding",
				Value: strings.Repeat("a", 8<<10),
			})).To(Succeed())
		}
		const size = 16 << 10
		rest := block.Bytes()
		Expect(framer.WriteHeaders(http2.HeadersFrameParam{
			StreamID:      1,
			BlockFragment: rest[:size],
		})).To(Succeed())
		for rest = rest[size:]; len(rest) > 0; {
			n := min(size, len(rest))
			// The Core may close the connection before the last frames.
			if framer.WriteContinuation(1, n == len(rest), rest[:n]) != nil {
				break
			}
			rest = rest[n:]
		}
		expectClosed(conn)
	})
})
