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
	"context"
	"errors"
	nethttp "net/http"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// largeReadTimeout is the longest the server reads a large body. The clients of the
// Core wait as long for a response by default.
const largeReadTimeout = time.Minute

// LargeRequests lets unary servers take request bodies larger than the limit of their
// router. The servers that share one decode and handle one such request at a time, as
// each can need many times its size in memory. Smaller requests do not wait.
type LargeRequests struct {
	sizeLimit int64
	turn      chan struct{}
}

// NewLargeRequests returns a LargeRequests for bodies of at most sizeLimit bytes.
func NewLargeRequests(sizeLimit int64) *LargeRequests {
	return &LargeRequests{sizeLimit: sizeLimit, turn: make(chan struct{}, 1)}
}

// SizeLimit returns the size in bytes of the largest body that the servers take.
func (l *LargeRequests) SizeLimit() int64 { return l.sizeLimit }

// extendRead gives a large body more time than the read timeout of the net/http server,
// which suits small requests.
func (l *LargeRequests) extendRead(w nethttp.ResponseWriter) error {
	err := nethttp.NewResponseController(w).
		SetReadDeadline(time.Now().Add(largeReadTimeout))
	if errors.Is(err, nethttp.ErrNotSupported) {
		return nil
	}
	return err
}

// begin waits until no other large request runs. The caller must call the returned
// function when its request ends.
func (l *LargeRequests) begin(ctx context.Context) (func(), error) {
	select {
	case l.turn <- struct{}{}:
		return func() { <-l.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WithLargeRequests lets the server take the bodies that l allows.
func WithLargeRequests(l *LargeRequests) UnaryServerOption {
	return func(o *unaryServerOptions) { o.large = l }
}
