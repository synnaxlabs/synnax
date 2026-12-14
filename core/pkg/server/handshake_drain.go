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
	"io"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/x/errors"
)

const (
	// tlsRecordHandshake is the first byte of a TLS handshake.
	tlsRecordHandshake = 0x16
	// handshakeDrainTimeout bounds how long a connection that starts with a TLS
	// handshake waits on close for the client to close first.
	handshakeDrainTimeout = time.Second
	// handshakeDrainMaxBytes bounds the bytes that such a connection discards on close.
	handshakeDrainMaxBytes = 64 << 10
)

// handshakeDrainListener hands out connections that close gently when they start with
// a TLS handshake. gRPC answers such a connection and closes it with most of the
// handshake unread, and an OS resets a connection that closes with unread data. A
// Windows client then drops the answer before it reads it, so it cannot tell that the
// Core has no TLS.
type handshakeDrainListener struct{ net.Listener }

// Accept implements net.Listener.
func (l handshakeDrainListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &handshakeDrainConn{Conn: conn}, nil
}

type handshakeDrainConn struct {
	net.Conn
	// read is set after the first read that returns bytes. Only the reader uses it.
	read bool
	// handshake is set when the first byte starts a TLS handshake.
	handshake atomic.Bool
}

// Read implements net.Conn.
func (c *handshakeDrainConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if !c.read && n > 0 {
		c.read = true
		c.handshake.Store(p[0] == tlsRecordHandshake)
	}
	return n, err
}

// Close implements net.Conn. For a TLS handshake, it sends a FIN, discards what the
// client sends until the client closes or the drain bounds end, and then closes.
func (c *handshakeDrainConn) Close() error {
	if !c.handshake.Load() {
		return c.Conn.Close()
	}
	return errors.Combine(c.drain(), c.Conn.Close())
}

func (c *handshakeDrainConn) drain() error {
	raw := c.Conn
	if m, ok := raw.(*cmux.MuxConn); ok {
		raw = m.Conn
	}
	if hc, ok := raw.(interface{ CloseWrite() error }); ok {
		if err := hc.CloseWrite(); err != nil {
			return err
		}
	}
	if err := c.SetReadDeadline(time.Now().Add(handshakeDrainTimeout)); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, io.LimitReader(c.Conn, handshakeDrainMaxBytes))
	return errors.Skip(err, os.ErrDeadlineExceeded)
}
