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
	"bufio"
	"net"
)

const (
	http2Preface        = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	http2FrameHeaderLen = 9
	http2FrameHeaders   = 0x1
	http2FrameSettings  = 0x4
	http2FlagAck        = 0x1
)

// settingsAckListener hands out connections that a SettingsMatcher read first. The
// matcher sent one SETTINGS frame for each SETTINGS frame that the client sent before
// its first HEADERS frame, and net/http closes a connection that acknowledges SETTINGS
// it did not send. So each connection drops that many acknowledgements, the first ones
// the client sends.
type settingsAckListener struct{ net.Listener }

// Accept implements net.Listener.
func (l settingsAckListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &settingsAckConn{Conn: conn, r: bufio.NewReader(conn)}, nil
}

type settingsAckConn struct {
	net.Conn
	r *bufio.Reader
	// pending holds a frame header to hand to the reader.
	pending []byte
	header  [http2FrameHeaderLen]byte
	// payload counts the bytes of the current frame that are not read yet.
	payload int
	// settings counts the SETTINGS frames the client sent before its first HEADERS.
	settings int
	acked    int
	prefaced bool
	headers  bool
	// passthrough is set once no acknowledgement is left to drop.
	passthrough bool
}

// NetConn returns the connection the filter reads.
func (c *settingsAckConn) NetConn() net.Conn { return c.Conn }

// Read implements net.Conn.
func (c *settingsAckConn) Read(p []byte) (int, error) {
	for len(c.pending) == 0 && c.payload == 0 && !c.passthrough {
		if err := c.next(); err != nil {
			return 0, err
		}
	}
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	if c.payload > 0 && !c.passthrough {
		n, err := c.r.Read(p[:min(len(p), c.payload)])
		c.payload -= n
		return n, err
	}
	return c.r.Read(p)
}

// next reads the client preface or the header of the next frame.
func (c *settingsAckConn) next() error {
	if !c.prefaced {
		return c.readPreface()
	}
	h, err := c.r.Peek(http2FrameHeaderLen)
	if err != nil {
		return err
	}
	length := int(h[0])<<16 | int(h[1])<<8 | int(h[2])
	kind, ack := h[3], h[4]&http2FlagAck != 0
	switch {
	case kind == http2FrameSettings && ack && c.acked < c.settings:
		c.acked++
		_, err = c.r.Discard(http2FrameHeaderLen + length)
		c.passthrough = c.headers && c.acked == c.settings
		return err
	case kind == http2FrameSettings && !ack && !c.headers:
		c.settings++
	case kind == http2FrameHeaders:
		c.headers = true
	}
	c.pending = c.header[:copy(c.header[:], h)]
	c.payload = length
	_, err = c.r.Discard(http2FrameHeaderLen)
	c.passthrough = c.headers && c.acked == c.settings
	return err
}

// readPreface passes the client preface through, or the whole connection if it does
// not start with one. It never waits for more bytes than the preface needs, so an
// HTTP/1.1 request shorter than the preface still reaches the reader.
func (c *settingsAckConn) readPreface() error {
	for n := 1; ; n = c.r.Buffered() + 1 {
		b, err := c.r.Peek(min(n, len(http2Preface)))
		if err != nil {
			c.prefaced, c.passthrough = true, true
			return nil
		}
		if string(b) != http2Preface[:len(b)] {
			c.prefaced, c.passthrough = true, true
			return nil
		}
		if len(b) == len(http2Preface) {
			c.prefaced = true
			c.pending = []byte(http2Preface)
			_, err = c.r.Discard(len(http2Preface))
			return err
		}
	}
}
