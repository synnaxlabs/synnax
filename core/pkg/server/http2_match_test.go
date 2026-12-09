// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"bytes"
	"io"
	"net"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// headerBlock encodes fields as one HPACK block.
func headerBlock(fields ...hpack.HeaderField) []byte {
	var buf bytes.Buffer
	enc := hpack.NewEncoder(&buf)
	for _, f := range fields {
		Expect(enc.WriteField(f)).To(Succeed())
	}
	return buf.Bytes()
}

var _ = Describe("matchHTTP2ContentType", func() {
	var (
		srv, cli net.Conn
		client   *http2.Framer
	)
	BeforeEach(func() {
		srv, cli = net.Pipe()
		DeferCleanup(func() {
			_ = srv.Close()
			_ = cli.Close()
		})
		client = http2.NewFramer(cli, cli)
	})
	// send writes the client's bytes from a goroutine, because a pipe write waits for
	// the matcher to read.
	send := func(write func() error) {
		go func() { _ = write() }()
	}
	// drain reads what the matcher writes to the client.
	drain := func() { go func() { _, _ = io.Copy(io.Discard, cli) }() }
	match := func() bool {
		GinkgoHelper()
		res := make(chan bool, 1)
		go func() {
			res <- matchHTTP2ContentType("application/grpc", 50*time.Millisecond)(srv, srv)
		}()
		var matched bool
		Eventually(res).Should(Receive(&matched))
		return matched
	}
	closed := func() bool { return srv.SetReadDeadline(time.Time{}) != nil }
	request := func(contentType string) func() error {
		return func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			if err := client.WriteSettings(); err != nil {
				return err
			}
			return client.WriteHeaders(http2.HeadersFrameParam{
				StreamID: 1,
				BlockFragment: headerBlock(
					hpack.HeaderField{Name: ":method", Value: "POST"},
					hpack.HeaderField{Name: "content-type", Value: contentType},
				),
				EndHeaders: true,
			})
		}
	}

	It("Should match a request with the content type", func() {
		drain()
		send(request("application/grpc+proto"))
		Expect(match()).To(BeTrue())
		Expect(closed()).To(BeFalse())
	})

	It("Should pass on a request with another content type", func() {
		drain()
		send(request("application/json"))
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeFalse())
	})

	It("Should pass on an HTTP/1.1 request", func() {
		send(func() error {
			_, err := io.WriteString(cli, "GET / HTTP/1.1\r\nHost: core\r\n\r\n")
			return err
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeFalse())
	})

	It("Should close a connection whose preface does not arrive in time", func() {
		Expect(srv.SetReadDeadline(time.Now().Add(50 * time.Millisecond))).To(Succeed())
		send(func() error {
			_, err := io.WriteString(cli, http2.ClientPreface[:4])
			return err
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection whose headers do not arrive in time", func() {
		Expect(srv.SetReadDeadline(time.Now().Add(50 * time.Millisecond))).To(Succeed())
		drain()
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			return client.WriteSettings()
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection that sends a frame larger than 16 KiB", func() {
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			return client.WriteData(1, false, make([]byte, 16<<10+1))
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection that sends too many SETTINGS frames", func() {
		drain()
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			for range matchMaxSettings + 1 {
				if err := client.WriteSettings(); err != nil {
					return err
				}
			}
			return nil
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection that sends too many frames", func() {
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			for range matchMaxFrames {
				if err := client.WritePing(false, [8]byte{}); err != nil {
					return err
				}
			}
			return nil
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection whose headers outgrow the bytes it may read", func() {
		block := headerBlock(hpack.HeaderField{
			Name:  "x-padding",
			Value: strings.Repeat("a", matchMaxBytes),
		})
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			const size = 16 << 10
			if err := client.WriteHeaders(http2.HeadersFrameParam{
				StreamID:      1,
				BlockFragment: block[:size],
			}); err != nil {
				return err
			}
			for block = block[size:]; len(block) > 0; {
				n := min(size, len(block))
				if err := client.WriteContinuation(
					1,
					n == len(block),
					block[:n],
				); err != nil {
					return err
				}
				block = block[n:]
			}
			return nil
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})

	It("Should close a connection that does not read the matcher's SETTINGS", func() {
		send(func() error {
			if _, err := io.WriteString(cli, http2.ClientPreface); err != nil {
				return err
			}
			return client.WriteSettings()
		})
		Expect(match()).To(BeFalse())
		Expect(closed()).To(BeTrue())
	})
})
