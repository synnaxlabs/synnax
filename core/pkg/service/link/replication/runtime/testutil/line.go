// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
)

// line is a listener that takes and gives the bytes of each connection at one rate.
type line struct {
	net.Listener
	// rate is in bytes a second. Zero sets no limit, and one below zero holds all
	// bytes.
	rate atomic.Int64
}

func (l *line) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &lineConn{Conn: conn, line: l}, nil
}

type lineConn struct {
	net.Conn
	line *line
}

// linePart is the most bytes that go over a line at a time.
const linePart = 4096

func (c *lineConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b[:min(len(b), linePart)])
	c.wait(n)
	return n, err
}

func (c *lineConn) Write(b []byte) (n int, err error) {
	for part := range slices.Chunk(b, linePart) {
		w, err := c.Conn.Write(part)
		n += w
		if err != nil {
			return n, err
		}
		c.wait(w)
	}
	return n, nil
}

// wait waits as long as the line takes for n bytes.
func (c *lineConn) wait(n int) {
	for c.line.rate.Load() < 0 {
		time.Sleep(time.Millisecond)
	}
	if rate := c.line.rate.Load(); rate > 0 {
		time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
	}
}

// ServeOnLine opens a Core as Serve does, on a line that carries at most the bytes
// a second that setRate sets, for each connection and each way. Zero, as at the start,
// sets no limit. One below zero holds all bytes until the next setRate, which a spec
// must call.
func ServeOnLine(
	ctx context.Context,
	name string,
) (c Core, setRate func(bytesPerSecond int64)) {
	GinkgoHelper()
	l := &line{}
	return serve(ctx, testutil.NewNode(ctx), name, l), l.rate.Store
}

// serveLinked serves handler on the connections of l until the end of the spec or of
// the suite.
func serveLinked(l net.Listener, handler http.Handler) {
	GinkgoHelper()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Minute}
	served := make(chan error, 1)
	go func() { served <- server.Serve(l) }()
	DeferCleanup(func() {
		Expect(server.Close()).To(Succeed())
		Eventually(served).Should(Receive(Or(
			MatchError(http.ErrServerClosed), MatchError(net.ErrClosed),
		)))
	})
}
