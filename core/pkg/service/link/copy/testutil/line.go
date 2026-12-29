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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
)

// line is a listener that takes the bytes of each connection at one rate.
type line struct {
	net.Listener
	// rate is in bytes a second. Zero sets no limit.
	rate atomic.Int64
	trip time.Duration
}

func (l *line) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if l.trip > 0 {
		return newFarConn(conn, l.trip), nil
	}
	return &lineConn{Conn: conn, line: l}, nil
}

type lineConn struct {
	net.Conn
	line *line
}

func (c *lineConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b[:min(len(b), 4096)])
	if rate := c.line.rate.Load(); rate > 0 {
		time.Sleep(time.Duration(n) * time.Second / time.Duration(rate))
	}
	return n, err
}

// ServeOnLine opens a Core as Serve does, on a line that takes at most the bytes a
// second that setRate sets for each connection. Zero, as at the start, sets no limit.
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
