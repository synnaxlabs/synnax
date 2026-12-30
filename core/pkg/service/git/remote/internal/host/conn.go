// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package host

import (
	"context"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// conn is a connection that fails when the host sends or takes nothing for the time
// of silence. So a stopped host holds up neither a handshake nor a long download,
// while a slow download has no limit.
type conn struct {
	net.Conn
	silence time.Duration
	failed  atomic.Pointer[error]
}

// Dialer connects to a host.
type Dialer struct {
	// Silence is how long the host can send or take nothing before the connection
	// fails.
	Silence time.Duration
	// Dial connects to an address. Nil connects as net.Dialer does, for the time of
	// Silence at most.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// dial connects to address over TCP.
func (d Dialer) dial(ctx context.Context, address string) (*conn, error) {
	dial := d.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: d.Silence}).DialContext
	}
	c, err := dial(ctx, "tcp", address)
	if err != nil {
		return nil, stable(err)
	}
	return &conn{Conn: c, silence: d.Silence}, nil
}

// stable takes the port of the Core out of the text of a network error. Each connection
// has another port, so the same failure would read as a new one each time.
func stable(err error) error {
	op, ok := errors.AsType[*net.OpError](err)
	if !ok {
		return err
	}
	op.Source = nil
	if dns, ok := errors.AsType[*net.DNSError](op.Err); ok {
		// Its text starts with the connection to the DNS server and ends with the
		// cause. Other lookups can hold the same error, so change a copy.
		next := *dns
		causes := strings.Split(dns.Err, ": ")
		next.Err = causes[len(causes)-1]
		op.Err = &next
	}
	return err
}

// Read implements net.Conn.
func (c *conn) Read(b []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.silence)); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(b)
	if err != nil && !errors.Is(err, io.EOF) {
		err = stable(err)
		c.failed.CompareAndSwap(nil, &err)
	}
	return n, err
}

// cause returns the error that ended the reads, or err when none did. The SSH library
// gives an EOF for each connection that ends, a failed one too.
func (c *conn) cause(err error) error {
	if failed := c.failed.Load(); failed != nil {
		return *failed
	}
	return err
}

// Write implements net.Conn.
func (c *conn) Write(b []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.silence)); err != nil {
		return 0, err
	}
	n, err := c.Conn.Write(b)
	return n, stable(err)
}
