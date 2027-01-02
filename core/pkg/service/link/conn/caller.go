// Copyright 2027 Synnax Labs, Inc.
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
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
)

// ErrDown is returned for a request that never left this Core, because no connection to
// the other one was up.
var ErrDown = errors.New("no connection to the other Core")

// maxIdleStreams is how many streams a Caller keeps open for the next requests.
const maxIdleStreams = 64

// Caller holds a connection over which this Core calls another one.
type Caller struct {
	ins   alamos.Instrumentation
	calls atomic.Pointer[Calls]
}

// NewCaller returns a Caller with no connection.
func NewCaller(ins alamos.Instrumentation) *Caller { return &Caller{ins: ins} }

// Calls returns what calls the other Core over the connection that Use holds now. It
// never changes to a later connection.
func (c *Caller) Calls() Calls {
	if calls := c.calls.Load(); calls != nil {
		return *calls
	}
	return Calls{}
}

// Calls sends HTTP requests to another Core over one connection. The scheme and the
// host of a request mean nothing to it. The zero value has no connection.
//
// A request fails with ErrDown when it never left this Core. It fails with an error
// that wraps freighter.ErrInterrupted when the connection ended after that, so the
// other Core may have acted on it.
type Calls struct {
	transport *http.Transport
	conn      *Conn
}

var _ http.RoundTripper = Calls{}

// Use sends requests over conn until it ends, and returns why it ended. The other Core
// must give its end of the connection to Listener.Serve. One Use can run at a time.
//
// Use first gives check calls of its own. Calls returns none before check returns nil,
// and Use then calls up. When check fails, Use ends conn and returns the error of
// check, unless that failed because conn ended.
func (c *Caller) Use(conn *Conn, check func(Calls) error, up func()) error {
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
		return closeFor(conn, err)
	}
	calls := &Calls{conn: conn, transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return c.openStream(session, conn)
		},
		DisableCompression:  true,
		MaxIdleConnsPerHost: maxIdleStreams,
	}}
	defer calls.transport.CloseIdleConnections()
	if err := check(*calls); err != nil {
		return closeFor(conn, err)
	}
	c.calls.Store(calls)
	defer c.calls.CompareAndSwap(calls, nil)
	up()
	return conn.wait()
}

// closeFor closes conn because of err. It returns err, unless conn ended before, which
// then is the cause of err.
func closeFor(conn *Conn, err error) error {
	err = errors.Combine(err, conn.Close())
	if cause := conn.wait(); !errors.Is(cause, net.ErrClosed) {
		return cause
	}
	return err
}

// Delay returns the shortest time that a message took to the other Core and back in the
// last one to two seconds, or false with no connection. On a line that stays full, it
// includes the wait behind other data. It is zero until the first message came back.
func (c Calls) Delay() (time.Duration, bool) {
	if c.conn == nil {
		return 0, false
	}
	return c.conn.trips.get(), true
}

// RoundTrip implements http.RoundTripper.
func (c Calls) RoundTrip(req *http.Request) (*http.Response, error) {
	if c.transport == nil {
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
	res, err := c.transport.RoundTrip(out)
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

// Dial opens a plain connection to the server of the other Core, for a protocol that
// needs more than requests. The network and the address mean nothing to it. It fails
// with ErrDown when the connection is not up.
func (c Calls) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	if c.transport == nil {
		return nil, ErrDown
	}
	stream, err := c.transport.DialContext(ctx, network, address)
	if err != nil {
		return nil, errors.Combine(ErrDown, err)
	}
	return stream, nil
}

// openStream opens a plain connection to the server of the other Core as one stream of
// session.
func (c *Caller) openStream(
	session *http.ClientConn,
	carrier *Conn,
) (net.Conn, error) {
	near, far := net.Pipe()
	opened := make(chan error, 1)
	go func() { logEnd(c.ins, carryStream(session, far, opened)) }()
	if err := <-opened; err != nil {
		return nil, err
	}
	return stream{Conn: near, carrier: carrier}, nil
}

// carryStream copies between pipe and a new stream of session, both ways, until one of
// them ends. Once the other Core answers, opened gets nil, or why it does not.
func carryStream(
	session *http.ClientConn,
	pipe net.Conn,
	opened chan<- error,
) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body, out := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://core/", body)
	if err != nil {
		opened <- err
		return pipe.Close()
	}
	res, err := session.RoundTrip(req)
	opened <- err
	if err != nil {
		return pipe.Close()
	}
	sent := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, pipe)
		sent <- errors.Combine(err, out.Close())
		// The other way ends too, whatever the other Core still sends.
		cancel()
	}()
	_, err = io.Copy(pipe, res.Body)
	return errors.Join(err, pipe.Close(), res.Body.Close(), <-sent)
}
