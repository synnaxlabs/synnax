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

// dial connects to address over TCP.
func dial(
	ctx context.Context,
	silence time.Duration,
	address string,
) (*conn, error) {
	c, err := (&net.Dialer{Timeout: silence}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return &conn{Conn: c, silence: silence}, nil
}

// Read implements net.Conn.
func (c *conn) Read(b []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.silence)); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(b)
	if err != nil && !errors.Is(err, io.EOF) {
		c.failed.CompareAndSwap(nil, &err)
	}
	return n, err
}

// failure returns the error that ended the reads, or nil when the host ended them.
func (c *conn) failure() error {
	if err := c.failed.Load(); err != nil {
		return *err
	}
	return nil
}

// Write implements net.Conn.
func (c *conn) Write(b []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.silence)); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}
