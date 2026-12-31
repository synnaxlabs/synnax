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
	nethttp "net/http"
	"time"

	"github.com/synnaxlabs/x/errors"
)

// largeReadTimeout is the longest the server reads a large body. The clients of the
// Core wait as long for a response by default.
const largeReadTimeout = time.Minute

// largeRequestBodies is the most large bodies that a LargeRequests holds in memory.
const largeRequestBodies = 4

// LargeRequests lets unary servers take request bodies larger than the limit of their
// router. A large body must declare its Content-Length. The servers that share one
// LargeRequests decode and handle one large request at a time, as each can need many
// times its size in memory, and hold at most four large bodies. The others wait unread.
// Smaller requests do not wait, except one whose http.SizedDecoder gives a decoded size
// over the limit of the router.
type LargeRequests struct {
	sizeLimit int64
	bodies    chan struct{}
	turn      chan struct{}
}

// NewLargeRequests returns a LargeRequests for bodies of at most sizeLimit bytes.
func NewLargeRequests(sizeLimit int64) *LargeRequests {
	return &LargeRequests{
		sizeLimit: sizeLimit,
		bodies:    make(chan struct{}, largeRequestBodies),
		turn:      make(chan struct{}, 1),
	}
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

// acquire takes a place in places, and waits while they are all taken. The caller must
// call the returned function to give the place back.
func acquire(ctx context.Context, places chan struct{}) (func(), error) {
	select {
	case places <- struct{}{}:
		return func() { <-places }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WithLargeRequests lets the server take the bodies that l allows.
func WithLargeRequests(l *LargeRequests) UnaryServerOption {
	return func(o *unaryServerOptions) { o.large, o.turns = l, l }
}

// WithLargeDecodes makes a request take its turn in l when its decoded size is over the
// limit of the router. The limit of the body stays that of the router.
func WithLargeDecodes(l *LargeRequests) UnaryServerOption {
	return func(o *unaryServerOptions) { o.turns = l }
}
