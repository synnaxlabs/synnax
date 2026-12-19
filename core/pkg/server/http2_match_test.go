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
	"net"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/server"
	"github.com/synnaxlabs/x/errors"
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
	// sent reports whether a write reached the connection. The Core may close the
	// connection while the write is still in flight, so a failed write is valid.
	sent := func(err error) bool {
		GinkgoHelper()
		if err == nil {
			return true
		}
		var opErr *net.OpError
		Expect(errors.As(err, &opErr)).To(BeTrue(), err.Error())
		Expect(opErr.Op).To(Equal("write"))
		return false
	}
	// drain reads conn until it fails or closes. The Core can answer client SETTINGS
	// before it closes, so the read can return bytes.
	drain := func(conn *tls.Conn) error {
		_, err := io.Copy(io.Discard, conn)
		return err
	}
	// expectClosed expects the Core to close conn before its deadline.
	expectClosed := func(conn *tls.Conn) {
		GinkgoHelper()
		Expect(drain(conn)).To(Or(Succeed(), Not(MatchError(os.ErrDeadlineExceeded))))
	}

	It("Should close a connection that sends a frame larger than 16 KiB", func() {
		conn, framer := open()
		sent(framer.WriteData(1, false, make([]byte, 16<<10+1)))
		expectClosed(conn)
	})

	It("Should close a connection that sends too many SETTINGS frames", func() {
		conn, framer := open()
		for range 4 {
			if !sent(framer.WriteSettings()) {
				break
			}
		}
		expectClosed(conn)
	})

	It("Should close a connection that sends too many frames", func() {
		conn, framer := open()
		for range 64 {
			if !sent(framer.WritePing(false, [8]byte{})) {
				break
			}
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
		ok := sent(framer.WriteHeaders(http2.HeadersFrameParam{
			StreamID:      1,
			BlockFragment: rest[:size],
		}))
		for rest = rest[size:]; ok && len(rest) > 0; {
			n := min(size, len(rest))
			ok = sent(framer.WriteContinuation(1, n == len(rest), rest[:n]))
			rest = rest[n:]
		}
		expectClosed(conn)
	})
})
