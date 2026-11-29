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
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

type route struct {
	path      string
	handler   fiber.Handler
	transport freighter.Transport
	method    string
}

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
}

var _ config.Config[RouterConfig] = RouterConfig{}

// Validate implements config.Config.
func (r RouterConfig) Validate() error {
	v := validate.New("http.router")
	v.NotNil("errors", r.Errors)
	v.Positive("stream_part_size", r.StreamPartSize)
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
	return r
}

// NewRouter constructs a Router from the given configs. Servers registered through the
// returned Router will be bound to a fiber.App by calling Router.BindTo. Streams end
// when life ends. Returns an error if the merged config fails to validate.
func NewRouter(life context.Context, configs ...RouterConfig) (*Router, error) {
	cfg, err := config.New(
		RouterConfig{
			StreamWriteDeadline:    10 * time.Second,
			StreamMessageSizeLimit: 256 << 20,
			StreamPartSize:         1 << 20,
		},
		configs...,
	)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(life)
	return &Router{
		cfg:           cfg,
		streamCtx:     ctx,
		cancelStreams: cancel,
		streamWg:      &sync.WaitGroup{},
	}, nil
}

// Router collects unary and stream servers and binds them to a fiber.App as a single
// BindableTransport. It also owns the lifecycle of any WebSocket streams: BindTo
// installs a post-shutdown hook that cancels in-flight streams and waits for them to
// drain.
type Router struct {
	cfg RouterConfig
	// fiber doesn't manage the lifecycle of WebSocket connections (streams), so the
	// router cancels streamCtx when its lifetime ends or the app shuts down, and waits
	// for streams to close on streamWg.
	streamCtx context.Context
	// cancelStreams cancels the streamCtx.
	cancelStreams context.CancelFunc
	// streamWg is a WaitGroup that waits for all streams to close.
	streamWg *sync.WaitGroup
	// routes is a list of all routes that have been registered with the router.
	routes []route
}

var _ BindableTransport = (*Router)(nil)

// Context returns a context that ends when the router's lifetime ends, or after the app
// it is bound to shuts down and its in-flight requests drain. Work that outlives a
// request, such as a streamed response body, can run under it.
func (r *Router) Context() context.Context { return r.streamCtx }

// BindTo binds the router and all of its routes to the given fiber app.
func (r *Router) BindTo(app *fiber.App) {
	app.Hooks().OnPostShutdown(func(error) error {
		// Cancel all streams and wait for them to close.
		r.cancelStreams()
		r.streamWg.Wait()
		return nil
	})
	for _, route := range r.routes {
		if route.method == http.MethodGet {
			app.Get(route.path, route.handler)
		} else {
			app.Post(route.path, route.handler)
		}
	}
}

// Report implements freighter.Transport. The Router itself is a passive container for
// routes, so its report is empty.
func (*Router) Report() alamos.Report { return alamos.Report{} }

// StreamMessageSizeLimit returns the largest message in bytes that the router's stream
// servers read from a peer.
func (r *Router) StreamMessageSizeLimit() int64 { return r.cfg.StreamMessageSizeLimit }

// Use installs the given middleware on every server currently registered with the
// router. Middleware added before BindTo is called is applied to every request handled
// by the resulting fiber.App; middleware added after BindTo applies to subsequent
// requests against existing servers.
func (r *Router) Use(middleware ...freighter.Middleware) {
	for _, route := range r.routes {
		route.transport.Use(middleware...)
	}
}

func (r *Router) register(
	path string,
	method string,
	transport freighter.Transport,
	handler fiber.Handler,
) {
	r.routes = append(r.routes, route{
		method:    method,
		path:      path,
		handler:   handler,
		transport: transport,
	})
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
		serverCtx:           r.streamCtx,
		writeDeadline:       r.cfg.StreamWriteDeadline,
		messageSizeLimit:    r.cfg.StreamMessageSizeLimit,
		partSize:            r.cfg.StreamPartSize,
		wg:                  r.streamWg,
	}
	r.register(path, http.MethodGet, s, s.fiberHandler)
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
	us := &unaryServer[RQ, RS]{
		unaryServerOptions: newUnaryServerOptions(opts),
		path:               path,
		errs:               r.cfg.Errors,
		Instrumentation:    r.cfg.Instrumentation,
	}
	r.register(path, http.MethodPost, us, us.fiberHandler)
	return us
}
