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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
)

// frame builds an HTTP/2 frame on stream 1.
func frame(kind, flags byte, payload string) string {
	n := len(payload)
	return string([]byte{
		byte(n >> 16), byte(n >> 8), byte(n), kind, flags, 0, 0, 0, 1,
	}) + payload
}

// pipeListener accepts one end of a pipe once.
type pipeListener struct {
	net.Listener
	conn net.Conn
}

func (l pipeListener) Accept() (net.Conn, error) { return l.conn, nil }

// filter sends in through a settingsAckConn and returns what the reader gets. The
// client writes in one write, or in writes of chunk bytes when chunk is set.
func filter(in string, chunk ...int) string {
	GinkgoHelper()
	client, server := net.Pipe()
	size := len(in)
	if len(chunk) > 0 {
		size = chunk[0]
	}
	go func() {
		defer GinkgoRecover()
		for rest := in; len(rest) > 0; {
			n := min(size, len(rest))
			Expect(MustSucceed(io.WriteString(client, rest[:n]))).To(Equal(n))
			rest = rest[n:]
		}
		Expect(client.Close()).To(Succeed())
	}()
	conn := MustSucceed(settingsAckListener{
		Listener: pipeListener{conn: server},
	}.Accept())
	Expect(conn.(*settingsAckConn).NetConn()).To(BeIdenticalTo(server))
	var out bytes.Buffer
	buf := make([]byte, 5)
	for {
		n, err := conn.Read(buf)
		out.Write(buf[:n])
		if err != nil {
			Expect(err).To(MatchError(io.EOF))
			return out.String()
		}
	}
}

var _ = Describe("settingsAckConn", func() {
	var (
		settings = frame(http2FrameSettings, 0, "\x00\x03\x00\x00\x00\x64")
		ack      = frame(http2FrameSettings, http2FlagAck, "")
		window   = frame(0x8, 0, "\x00\x00\x10\x00")
		headers  = frame(http2FrameHeaders, 0x4, "\x82\x84\x86")
		data     = frame(0x0, 0x1, "hello")
	)

	It("Should pass an HTTP/1.1 request shorter than the preface", func() {
		Expect(filter("GET / HTTP/1.1\r\n\r\n")).To(Equal("GET / HTTP/1.1\r\n\r\n"))
	})

	It("Should pass a connection that ends inside the preface", func() {
		Expect(filter(http2Preface[:10])).To(Equal(http2Preface[:10]))
	})

	It("Should drop an acknowledgement in one read with other frames", func() {
		Expect(filter(
			http2Preface + settings + window + headers + ack + ack + data,
		)).To(Equal(http2Preface + settings + window + headers + ack + data))
	})

	It("Should drop an acknowledgement that comes before the headers", func() {
		Expect(filter(
			http2Preface + settings + ack + headers + ack + data,
		)).To(Equal(http2Preface + settings + headers + ack + data))
	})

	It("Should drop an acknowledgement that arrives one byte at a time", func() {
		Expect(filter(
			http2Preface+settings+headers+ack+ack+data,
			1,
		)).To(Equal(http2Preface + settings + headers + ack + data))
	})

	It("Should drop an acknowledgement that a read splits", func() {
		in := http2Preface + settings + headers + ack + ack + data
		split := len(http2Preface+settings+headers) + 4
		Expect(filter(in, split)).
			To(Equal(http2Preface + settings + headers + ack + data))
	})

	It("Should pass every frame of a client that never acknowledges", func() {
		Expect(filter(
			http2Preface + settings + headers + data + data,
		)).To(Equal(http2Preface + settings + headers + data + data))
	})

	It("Should drop one acknowledgement for each SETTINGS before the headers", func() {
		Expect(filter(
			http2Preface + settings + settings + headers + settings + ack + ack + ack,
		)).To(Equal(http2Preface + settings + settings + headers + settings + ack))
	})
})
