// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"bufio"
	"net"
	nethttp "net/http"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// maxBoundedWrite is the most bytes that boundedWriter writes under one deadline, so a
// large write over a slow line does not fail while the client still reads.
const maxBoundedWrite = 32 << 10

// boundedWriter gives each write of a response its own deadline, one minute by default,
// so a client that stops reading fails the write, and the response as a whole has no
// limit. The caller calls finish once it has written the response.
type boundedWriter struct {
	nethttp.ResponseWriter
	deadline time.Duration
	// started is true once the response can have reached the client in part.
	started bool
	// hijacked is true once the connection belongs to the handler.
	hijacked bool
}

// Unwrap returns the writer under w, for http.ResponseController.
func (w *boundedWriter) Unwrap() nethttp.ResponseWriter { return w.ResponseWriter }

// WriteHeader implements http.ResponseWriter.
func (w *boundedWriter) WriteHeader(code int) {
	// Every other 1xx code comes before the header of the response.
	if code >= nethttp.StatusOK || code == nethttp.StatusSwitchingProtocols {
		w.started = true
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write implements http.ResponseWriter.
func (w *boundedWriter) Write(p []byte) (int, error) {
	written := 0
	for {
		part := p[written:min(len(p), written+maxBoundedWrite)]
		var n int
		err := w.bound(func() (err error) {
			n, err = w.ResponseWriter.Write(part)
			return err
		})
		written += n
		if err != nil || written == len(p) {
			return written, err
		}
	}
}

// FlushError sends what the caller wrote, for http.ResponseController.
func (w *boundedWriter) FlushError() error {
	return w.bound(nethttp.NewResponseController(w.ResponseWriter).Flush)
}

// Hijack implements http.Hijacker.
func (w *boundedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := nethttp.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.started, w.hijacked = true, true
	}
	return conn, rw, err
}

// bound runs write under a deadline. It clears the deadline after, because HTTP/2 ends
// a stream when its deadline passes, also while nothing writes to it.
func (w *boundedWriter) bound(write func() error) error {
	w.started = true
	if err := w.setDeadline(time.Now().Add(w.deadline)); err != nil {
		return err
	}
	if err := write(); err != nil {
		return err
	}
	return w.setDeadline(time.Time{})
}

// finish bounds the last write of net/http, which sends what it still buffers after the
// handler returns. net/http clears the deadline before the next request. A hijacked
// connection belongs to the handler, so finish leaves it alone.
func (w *boundedWriter) finish() error {
	if w.hijacked {
		return nil
	}
	return w.setDeadline(time.Now().Add(w.deadline))
}

func (w *boundedWriter) setDeadline(t time.Time) error {
	return errors.Skip(
		nethttp.NewResponseController(w.ResponseWriter).SetWriteDeadline(t),
		nethttp.ErrNotSupported,
	)
}
