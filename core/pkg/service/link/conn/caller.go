// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
)

// ErrDown is returned for a request that never left this Core, because no connection to
// the other one was up.
var ErrDown = errors.New("no connection to the other Core")

// maxIdleStreams is how many streams a Caller keeps open for the next requests.
const maxIdleStreams = 64

// Caller sends HTTP requests to another Core over the connection that Use holds. The
// scheme and the host of a request mean nothing to it.
//
// A request fails with ErrDown when it never left this Core. It fails with an error
// that wraps freighter.ErrInterrupted when the connection ended after that, so the
// other Core may have acted on it.
type Caller struct {
	ins   alamos.Instrumentation
	calls atomic.Pointer[http.Transport]
}

var _ http.RoundTripper = (*Caller)(nil)

// NewCaller returns a Caller with no connection.
func NewCaller(ins alamos.Instrumentation) *Caller { return &Caller{ins: ins} }

// Use sends requests over conn until it ends, and returns why it ended. The other Core
// must give its end of the connection to Listener.Serve. One Use can run at a time. Use
// calls up once requests can go out, and ends conn when up fails.
func (c *Caller) Use(conn *Conn, up func() error) error {
	carrier := &http.Transport{
		Protocols: onlyHTTP2(),
		HTTP2:     http2Config(),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return conn, nil
		},
	}
	defer carrier.CloseIdleConnections()
	session, err := carrier.NewClientConn(context.Background(), "http", "core:80")
	if err != nil {
		return errors.Combine(err, conn.Close())
	}
	calls := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return c.openStream(session, conn)
		},
		DisableCompression:  true,
		MaxIdleConnsPerHost: maxIdleStreams,
	}
	defer calls.CloseIdleConnections()
	c.calls.Store(calls)
	defer c.calls.CompareAndSwap(calls, nil)
	if err := up(); err != nil {
		return errors.Combine(err, conn.Close())
	}
	return conn.Wait()
}

// RoundTrip implements http.RoundTripper.
func (c *Caller) RoundTrip(req *http.Request) (*http.Response, error) {
	calls := c.calls.Load()
	if calls == nil {
		if req.Body != nil {
			return nil, errors.Combine(ErrDown, req.Body.Close())
		}
		return nil, ErrDown
	}
	var isSent atomic.Bool
	out := req.Clone(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { isSent.Store(true) },
	}))
	out.URL.Scheme, out.URL.Host = "http", "core"
	res, err := calls.RoundTrip(out)
	switch {
	case err == nil:
		res.Request = req
		return res, nil
	case req.Context().Err() != nil:
		return nil, err
	case isSent.Load():
		return nil, errors.Combine(
			errors.Wrap(freighter.ErrInterrupted, "the connection ended"), err,
		)
	default:
		return nil, errors.Combine(ErrDown, err)
	}
}

// openStream opens a plain connection to the server of the other Core as one stream of
// session.
func (c *Caller) openStream(
	session *http.ClientConn,
	carrier *Conn,
) (net.Conn, error) {
	body, sent := io.Pipe()
	req, err := http.NewRequest(http.MethodPost, "http://core/", body)
	if err != nil {
		return nil, err
	}
	res, err := session.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	near, far := net.Pipe()
	go func() { logEnd(c.ins, join(far, res.Body, sent)) }()
	return stream{Conn: near, carrier: carrier}, nil
}
