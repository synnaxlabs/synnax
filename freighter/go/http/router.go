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
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// RouterConfig configures a Router.
type RouterConfig struct {
	alamos.Instrumentation
	// Errors encodes the errors that handlers return.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// StreamWriteDeadline sets the default duration for the write deadline of a stream
	// transport. After the duration has been exceeded, the transport will be closed.
	//
	// [OPTIONAL] - Defaults to 10 seconds.
	StreamWriteDeadline time.Duration
	// StreamMessageSizeLimit is the largest message in bytes that a stream server reads
	// from a peer. A larger message fails the stream.
	//
	// [OPTIONAL] - Defaults to 256 MiB.
	StreamMessageSizeLimit int64
	// StreamPartSize is the largest WebSocket message in bytes that a stream server
	// sends to a peer that asks for keep-alives. A larger message goes out in parts, so
	// that a keep-alive waits behind at most one part. The write deadline applies to
	// each part.
	//
	// [OPTIONAL] - Defaults to 1 MiB.
	StreamPartSize int
	// RequestSizeLimit is the largest unary request body in bytes that the router
	// reads. A larger body gets a 413.
	//
	// [OPTIONAL] - Defaults to 4 MiB.
	RequestSizeLimit int64
}

var _ config.Config[RouterConfig] = RouterConfig{}

// Validate implements config.Config.
func (r RouterConfig) Validate() error {
	v := validate.New()
	v.NotNil("errors", r.Errors)
	v.Positive("stream_part_size", r.StreamPartSize)
	v.Positive("request_size_limit", r.RequestSizeLimit)
	return v.Error()
}

// Override implements config.Config.
func (r RouterConfig) Override(other RouterConfig) RouterConfig {
	r.Instrumentation = override.Zero(r.Instrumentation, other.Instrumentation)
	r.Errors = override.Nil(r.Errors, other.Errors)
	r.StreamWriteDeadline = override.Numeric(
		r.StreamWriteDeadline, other.StreamWriteDeadline,
	)
	r.StreamMessageSizeLimit = override.Numeric(
		r.StreamMessageSizeLimit, other.StreamMessageSizeLimit,
	)
	r.StreamPartSize = override.Numeric(r.StreamPartSize, other.StreamPartSize)
	r.RequestSizeLimit = override.Numeric(r.RequestSizeLimit, other.RequestSizeLimit)
	return r
}

// NewRouter constructs a Router from the given configs. The context that Context
// returns ends when life ends or Stop runs. Returns an error if the merged config fails
// to validate.
func NewRouter(life context.Context, configs ...RouterConfig) (*Router, error) {
	cfg, err := config.New(
		RouterConfig{
			StreamWriteDeadline:    10 * time.Second,
			StreamMessageSizeLimit: 256 << 20,
			StreamPartSize:         1 << 20,
			RequestSizeLimit:       4 << 20,
		},
		configs...,
	)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(life)
	return &Router{
		cfg:     cfg,
		bodyCtx: ctx,
		stop:    cancel,
		streams: make(chan *stream),
		ended:   make(chan struct{}),
		mux:     http.NewServeMux(),
	}, nil
}

// Router collects unary and stream servers and serves them as one http.Handler. Run
// owns the WebSocket streams, which net/http does not track.
type Router struct {
	cfg RouterConfig
	// bodyCtx ends when the lifetime of the router ends or Stop runs.
	bodyCtx context.Context
	stop    context.CancelFunc
	guard   lifetime.Guard
	// streams hands each stream that a stream server opens to Run.
	streams chan *stream
	// ended closes when Run returns, so that a stream that opens after it fails.
	ended chan struct{}
	// transports holds every server registered with the router, and patterns the
	// method and path of each.
	transports []freighter.Transport
	patterns   []string
	mux        *http.ServeMux
}

var (
	_ freighter.Transport = (*Router)(nil)
	_ http.Handler        = (*Router)(nil)
)

// stream is a stream that a stream server hands to Run.
type stream struct {
	// run serves the stream until ctx ends or the peer closes it.
	run func(ctx context.Context)
	// started receives the func that ends the ctx of run.
	started chan context.CancelFunc
	// done closes when run returns.
	done chan struct{}
}

var (
	errRunEnded = errors.Wrap(
		freighter.ErrStreamClosed,
		"the router stopped running streams",
	)
	errRunNotStarted = errors.Wrap(
		freighter.ErrStreamClosed,
		"the request ended before the router ran its stream",
	)
)

// ServeHTTP implements http.Handler. It answers a path that no route matches with a
// 404, and a method that the route does not take with a 405.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mux.ServeHTTP(w, req)
}

// Run runs each stream that the stream servers of the router open, in its own goroutine
// on a child of ctx, until ctx ends. A stream that opens before Run starts waits for
// it. When ctx ends, Run ends every stream, waits for its handler to return, and
// returns nil. A stream that opens after that fails. Run returns an error when it runs
// a second time, or after Stop or the end of the lifetime of the router.
func (r *Router) Run(ctx context.Context) error {
	if err := r.guard.Begin(); err != nil {
		return err
	}
	defer r.guard.End()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(r.ended)
	if r.bodyCtx.Err() != nil {
		return errors.New("run called after the router stopped")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case s := <-r.streams:
			sCtx, cancel := context.WithCancel(ctx)
			s.started <- cancel
			wg.Go(func() {
				defer close(s.done)
				defer cancel()
				s.run(sCtx)
			})
		}
	}
}

// serveStream hands run to Run and returns after run returns. When requestEnded closes
// first, it ends the ctx of run. It returns an error when Run does not take the stream.
func (r *Router) serveStream(
	requestEnded <-chan struct{},
	run func(ctx context.Context),
) error {
	s := &stream{
		run:     run,
		started: make(chan context.CancelFunc, 1),
		done:    make(chan struct{}),
	}
	select {
	case r.streams <- s:
	case <-r.ended:
		return errRunEnded
	case <-requestEnded:
		return errRunNotStarted
	}
	cancel := <-s.started
	select {
	case <-s.done:
	case <-requestEnded:
		cancel()
		<-s.done
	}
	return nil
}

// Stop ends the context that Context returns. A Run that starts after Stop fails. Stop
// does not end the streams that Run runs.
func (r *Router) Stop() { r.stop() }

// Context returns a context that ends when the router's lifetime ends or Stop runs.
// Work that outlives a request can run under it.
func (r *Router) Context() context.Context { return r.bodyCtx }

// Report implements freighter.Transport. Its "routes" entry lists the method and path
// of each route, in registration order.
func (r *Router) Report() alamos.Report {
	return alamos.Report{"routes": slices.Clone(r.patterns)}
}

// StreamMessageSizeLimit returns the largest message in bytes that the router's stream
// servers read from a peer.
func (r *Router) StreamMessageSizeLimit() int64 { return r.cfg.StreamMessageSizeLimit }

// Use installs the given middleware on every server currently registered with the
// router. A server registered after the call does not get it.
func (r *Router) Use(middleware ...freighter.Middleware) {
	for _, t := range r.transports {
		t.Use(middleware...)
	}
}

func (r *Router) register(method, path string, transport interface {
	freighter.Transport
	http.Handler
},
) {
	pattern := method + " " + path
	r.mux.Handle(pattern, transport)
	// The Python client ends every path with a slash.
	r.mux.Handle(method+" "+strings.TrimSuffix(path, "/")+"/{$}", transport)
	r.transports = append(r.transports, transport)
	r.patterns = append(r.patterns, pattern)
}

// NewStreamServer registers a streaming (WebSocket) server at the given path on the
// router and returns a freighter.StreamServer the caller can attach a handler to via
// BindHandler. The route is bound on the GET method to support the WebSocket upgrade
// handshake.
func (r *Router) NewStreamServer[RQ, RS freighter.Payload](
	path string,
	opts ...StreamServerOption,
) freighter.StreamServer[RQ, RS] {
	s := &streamServer[RQ, RS]{
		streamServerOptions: newStreamServerOptions(opts),
		path:                path,
		errs:                r.cfg.Errors,
		Instrumentation:     r.cfg.Instrumentation,
		router:              r,
		writeDeadline:       r.cfg.StreamWriteDeadline,
		messageSizeLimit:    r.cfg.StreamMessageSizeLimit,
		partSize:            r.cfg.StreamPartSize,
	}
	r.register(http.MethodGet, path, s)
	return s
}

// NewUnaryServer registers a unary HTTP server at the given path on the router and
// returns a freighter.UnaryServer the caller can attach a handler to via BindHandler.
// The route is bound on the POST method. When a middleware fails after the handler
// succeeds, the server closes a response that implements io.Closer.
func (r *Router) NewUnaryServer[RQ, RS freighter.Payload](
	path string,
	opts ...UnaryServerOption,
) freighter.UnaryServer[RQ, RS] {
	options := newUnaryServerOptions(opts)
	us := &unaryServer[RQ, RS]{
		unaryServerOptions: options,
		errs:               r.cfg.Errors,
		Instrumentation:    r.cfg.Instrumentation,
		bodyLimit:          r.cfg.RequestSizeLimit,
		responseTypes: lo.Map(
			options.responseEncoders,
			func(e xhttp.Encoder, _ int) string { return e.ContentType() },
		),
		contentTypeHeaders: lo.Map(
			options.responseEncoders,
			func(e xhttp.Encoder, _ int) []string { return []string{e.ContentType()} },
		),
	}
	r.register(http.MethodPost, path, us)
	return us
}
