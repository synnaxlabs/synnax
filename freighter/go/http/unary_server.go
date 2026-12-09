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
	"bytes"
	"compress/gzip"
	"context"
	"io"
	nethttp "net/http"
	"strconv"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// unaryServerOptions configures a unary HTTP server. Unary handlers are stateless
// across requests, so the registered decoders and encoders are shared instances rather
// than per-request constructors.
type unaryServerOptions struct {
	// requestDecoders is the set of decoders the unary server will consider when
	// resolving the request body codec from the Content-Type header.
	requestDecoders []http.Decoder
	// responseEncoders is the set of encoders the unary server will consider when
	// resolving the response body codec from the Accept header.
	responseEncoders []http.Encoder
	// streaming writes the response through Encoder.EncodeStream as a chunked body
	// instead of buffering it. See WithStreamingResponse.
	streaming bool
	// compressed holds the content types whose bodies are worth gzipping. See
	// WithStreamingResponse.
	compressed set.Set[string]
}

// UnaryServerOption configures a unary HTTP server.
type UnaryServerOption func(*unaryServerOptions)

// WithRequestDecoders overrides the set of decoders the unary server matches against
// the request's Content-Type header.
func WithRequestDecoders(decoders ...http.Decoder) UnaryServerOption {
	return func(o *unaryServerOptions) { o.requestDecoders = decoders }
}

// WithResponseEncoders overrides the set of encoders the unary server matches against
// the request's Accept header. Errors are always JSON, whatever the encoders.
func WithResponseEncoders(encoders ...http.Encoder) UnaryServerOption {
	return func(o *unaryServerOptions) { o.responseEncoders = encoders }
}

// WithStreamingResponse writes the response body as a chunked stream driven by
// Encoder.EncodeStream. An encoder that fails before it writes is still an ordinary
// error response. Once it writes, the status is committed, so the encoder owns the
// in-band failure contract. Only use it for responses too large to buffer.
//
// Bodies from the given encoders are gzipped when the request accepts that encoding;
// every other body is written as is. Name only encoders whose output compression
// meaningfully shrinks, since a body that does not compress pays CPU on both ends for
// nothing.
func WithStreamingResponse(compressed ...http.Encoder) UnaryServerOption {
	return func(o *unaryServerOptions) {
		o.streaming = true
		o.compressed = set.New[string]()
		for _, e := range compressed {
			o.compressed.Add(e.ContentType())
		}
	}
}

func newUnaryServerOptions(opts []UnaryServerOption) unaryServerOptions {
	so := unaryServerOptions{
		requestDecoders:  []http.Decoder{json.Codec},
		responseEncoders: []http.Encoder{json.Codec},
	}
	for _, opt := range opts {
		opt(&so)
	}
	return so
}

type unaryServer[RQ, RS freighter.Payload] struct {
	alamos.Instrumentation
	unaryServerOptions
	errs   *errors.Codec
	handle freighter.UnaryHandler[RQ, RS]
	freighter.MiddlewareCollector
	bodyLimit int64
	// responseTypes holds the content type of each response encoder, in order.
	responseTypes []string
	// contentTypeHeaders holds the Content-Type header value of each response encoder,
	// in order. Every response shares them, so nothing may change one in place.
	contentTypeHeaders [][]string
}

// Report describes the unary server's protocol and the content types it accepts on
// requests vs emits on responses. Accept and emit lists may differ — e.g. an import
// endpoint that accepts JSON|YAML|TOML but emits only JSON.
func (s *unaryServer[RQ, RS]) Report() alamos.Report {
	return alamos.Report{
		"protocol": unaryProtocol,
		"acceptedContentTypes": lo.Map(
			s.requestDecoders,
			func(d http.Decoder, _ int) string {
				return d.ContentType()
			},
		),
		"emittedContentTypes": lo.Map(
			s.responseEncoders,
			func(e http.Encoder, _ int) string {
				return e.ContentType()
			},
		),
	}
}

func (s *unaryServer[RQ, RS]) BindHandler(handler freighter.UnaryHandler[RQ, RS]) {
	s.handle = handler
}

func (s *unaryServer[RQ, RS]) fiberHandler(fCtx fiber.Ctx) error {
	decoder, ok := s.resolveRequestDecoder(fCtx.Get(fiber.HeaderContentType))
	if !ok {
		return fCtx.SendStatus(fiber.StatusUnsupportedMediaType)
	}
	encoder, ok := s.resolveResponseEncoder(fCtx)
	if !ok {
		return fCtx.SendStatus(fiber.StatusNotAcceptable)
	}
	fCtx.Set(fiber.HeaderContentType, encoder.ContentType())
	var (
		res     RS
		handled bool
	)
	oMD, err := s.Exec(
		parseRequestCtx(fCtx.RequestCtx(), fCtx, address.Address(fCtx.Path()), false),
		freighter.FinalizerFunc(func(ctx freighter.Context) (freighter.Context, error) {
			var req RQ
			err := decoder.Decode(fCtx.BodyRaw(), &req)
			oCtx := freighter.Context{
				Protocol: ctx.Protocol,
				Params:   make(freighter.Params),
			}
			if err != nil {
				return oCtx, err
			}
			res, err = s.handle(ctx, req)
			handled = err == nil
			return oCtx, err
		}),
	)
	// fasthttp cancels a request's context only when the server shuts down.
	if errors.Is(err, context.Canceled) && fCtx.RequestCtx().Err() != nil {
		err = freighter.ErrInterrupted
	}
	// A middleware can fail after the handler succeeds. No encoder then receives res,
	// so nothing else releases what it holds.
	if closer, ok := any(res).(io.Closer); ok && handled && err != nil {
		err = errors.Combine(err, closer.Close())
	}
	fErr := s.errs.Encode(err, false)
	if fErr.Type == errors.TypeNil {
		setResponseCtx(fCtx, oMD)
		if s.streaming {
			return s.streamAndWrite(fCtx, encoder, res)
		}
		return encodeAndWrite(fCtx, encoder, res)
	}
	return s.writeError(fCtx, fErr)
}

// writeError answers the request with fErr as a 400 in JSON. Errors skip the route's
// response encoders, which may carry only one payload shape.
func (s *unaryServer[RQ, RS]) writeError(fCtx fiber.Ctx, fErr errors.Payload) error {
	fCtx.Set(fiber.HeaderContentType, json.Codec.ContentType())
	fCtx.Status(fiber.StatusBadRequest)
	return encodeAndWrite(fCtx, json.Codec, fErr)
}

func (s *unaryServer[RQ, RS]) resolveRequestDecoder(
	contentType string,
) (http.Decoder, bool) {
	for _, d := range s.requestDecoders {
		if d.ContentType() == contentType {
			return d, true
		}
	}
	return nil, false
}

func (s *unaryServer[RQ, RS]) resolveResponseEncoder(
	fCtx fiber.Ctx,
) (http.Encoder, bool) {
	offers := lo.Map(s.responseEncoders, func(e http.Encoder, _ int) string {
		return e.ContentType()
	})
	matched := fCtx.Accepts(offers...)
	if matched == "" {
		return nil, false
	}
	for _, e := range s.responseEncoders {
		if e.ContentType() == matched {
			return e, true
		}
	}
	return nil, false
}

// streamAndWrite writes v as a chunked body, gzipping it when the route names the
// resolved encoder as compressed and the request accepts that encoding. It commits the
// status when the first bytes reach the body, so an encoder that fails before then gets
// a 400. The writer can outlive the handler, which recycles c on return, so the closure
// only captures values read here.
func (s *unaryServer[RQ, RS]) streamAndWrite(
	c fiber.Ctx,
	encoder http.Encoder,
	v any,
) error {
	var gz *gzip.Writer
	if s.compressed.Contains(encoder.ContentType()) && acceptsGzip(c) {
		var err error
		// Compression competes with the encoder for CPU on a body large enough to need
		// streaming, so take the fastest level over the smallest output.
		if gz, err = gzip.NewWriterLevel(nil, gzip.BestSpeed); err != nil {
			return err
		}
	}
	var (
		pr, pw  = io.Pipe()
		started = make(chan struct{})
		done    = make(chan error, 1)
	)
	go func() {
		w := bufio.NewWriter(&startWriter{Writer: pw, started: started})
		var dst io.Writer = w
		if gz != nil {
			gz.Reset(w)
			dst = gz
		}
		err := encoder.EncodeStream(dst, v)
		if gz != nil && err == nil {
			err = gz.Close()
		}
		if err == nil {
			err = w.Flush()
		}
		if err != nil {
			select {
			case <-started:
				s.L.Error("failed to write streamed response", zap.Error(err))
			default:
				// The handler sends the failure to the client as a 400.
			}
		}
		done <- err
		// Once bytes reach the body, the status is committed. A pipe closed with an
		// error makes the server drop the connection before the chunk that ends the
		// body, so the client sees the body cut short instead of complete.
		if cErr := pw.CloseWithError(err); cErr != nil {
			s.L.Error("failed to close streamed response", zap.Error(cErr))
		}
	}()
	select {
	case <-started:
	case err := <-done:
		if err != nil {
			return s.writeError(c, s.errs.Encode(err, false))
		}
	}
	if gz != nil {
		c.Set(fiber.HeaderContentEncoding, gzipEncoding)
	}
	return c.SendStream(pr)
}

// startWriter closes started on the first write that carries bytes.
type startWriter struct {
	io.Writer
	started chan struct{}
	once    sync.Once
}

// Write implements io.Writer.
func (w *startWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.once.Do(func() { close(w.started) })
	}
	return w.Writer.Write(p)
}

const gzipEncoding = "gzip"

// acceptsGzip reports whether the request's Accept-Encoding accepts gzip. Fiber weighs
// q-values and wildcards, but it accepts any coding when the header is missing, and a
// client that never asked for gzip may not decode it.
func acceptsGzip(c fiber.Ctx) bool {
	return c.Get(fiber.HeaderAcceptEncoding) != "" &&
		c.AcceptsEncodings(gzipEncoding) == gzipEncoding
}

// encodeAndWrite encodes v straight into the response rather than into a buffer the
// caller then copies, so a large response body is written once.
func encodeAndWrite(c fiber.Ctx, encoder http.Encoder, v any) error {
	return encoder.EncodeStream(c, v)
}

// ServeHTTP implements http.Handler. It reads the request body only after every
// middleware passes.
func (s *unaryServer[RQ, RS]) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	decoder, ok := s.resolveRequestDecoder(r.Header.Get(headerContentType))
	if !ok {
		w.WriteHeader(nethttp.StatusUnsupportedMediaType)
		return
	}
	i, ok := s.negotiateEncoder(r.Header.Values(headerAccept))
	if !ok {
		w.WriteHeader(nethttp.StatusNotAcceptable)
		return
	}
	call := &unaryCall[RQ, RS]{server: s, w: w, r: r, decoder: decoder}
	oCtx, err := s.Exec(parseRequest(r, address.Address(r.URL.Path), false), call)
	res := call.res
	if err != nil && s.writeCallError(w, r, err, res, call.handled) {
		return
	}
	h := w.Header()
	setResponseHeaders(h, oCtx)
	h[headerContentType] = s.contentTypeHeaders[i]
	encoder := s.responseEncoders[i]
	if s.streaming {
		s.stream(w, r, encoder, res)
		return
	}
	s.write(w, encoder, res)
}

// unaryCall is the finalizer of one unary request. One value holds what the request
// needs, so the call allocates it once.
type unaryCall[RQ, RS freighter.Payload] struct {
	server  *unaryServer[RQ, RS]
	w       nethttp.ResponseWriter
	r       *nethttp.Request
	decoder http.Decoder
	res     RS
	handled bool
}

// Finalize implements middleware.Finalizer.
func (c *unaryCall[RQ, RS]) Finalize(ctx freighter.Context) (freighter.Context, error) {
	oCtx := freighter.Context{Protocol: ctx.Protocol, Params: make(freighter.Params)}
	body, err := readBody(c.w, c.r, c.server.bodyLimit)
	if err != nil {
		return oCtx, err
	}
	var req RQ
	if err = c.decoder.Decode(body, &req); err != nil {
		return oCtx, err
	}
	c.res, err = c.server.handle(ctx, req)
	c.handled = err == nil
	return oCtx, err
}

// minDeclaredContentLength is the size of the buffer that net/http fills before it
// sends a response. net/http sets the Content-Length of a smaller body itself.
const minDeclaredContentLength = 2048

// initialBodyBuffer is the most that readBody allocates before bytes arrive, so a
// client cannot make the Core hold a large buffer with only a Content-Length header.
const initialBodyBuffer = 64 * 1024

// readBody reads the body of r up to limit bytes. A small body of known length is read
// into one buffer of that size. Reading goes on to the end of the body, so the body
// sees io.EOF.
func readBody(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	limit int64,
) ([]byte, error) {
	if r.ContentLength < 0 {
		return io.ReadAll(nethttp.MaxBytesReader(w, r.Body, limit))
	}
	if r.ContentLength > limit {
		return nil, &nethttp.MaxBytesError{Limit: limit}
	}
	size := int(r.ContentLength) + 1
	buf := make([]byte, min(size, initialBodyBuffer))
	n := 0
	for {
		m, err := r.Body.Read(buf[n:])
		n += m
		if errors.Is(err, io.EOF) {
			return buf[:n], nil
		}
		if err != nil {
			return nil, err
		}
		if n < len(buf) {
			continue
		}
		if n == size {
			return nil, errors.New("request body is longer than its Content-Length")
		}
		grown := make([]byte, len(buf)+min(len(buf), size-len(buf)))
		copy(grown, buf)
		buf = grown
	}
}

// write buffers the encoded body so that an encoder that fails still gets a 400, and
// so that the response carries its length.
func (s *unaryServer[RQ, RS]) write(
	w nethttp.ResponseWriter,
	encoder http.Encoder,
	v any,
) {
	buf, ok := bufferPool.Get().(*bytes.Buffer)
	if !ok {
		panic("buffer pool holds a value that is not a *bytes.Buffer")
	}
	defer func() {
		buf.Reset()
		bufferPool.Put(buf)
	}()
	if err := encoder.EncodeStream(buf, v); err != nil {
		s.writeHTTPError(w, s.errs.Encode(err, false))
		return
	}
	// net/http sets the length of a body that fits its write buffer.
	if buf.Len() >= minDeclaredContentLength {
		w.Header().Set(headerContentLength, strconv.Itoa(buf.Len()))
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		s.L.Debug("failed to write response", zap.Error(err))
	}
}

var bufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// stream writes v as a chunked body, gzipping it when the route names encoder as
// compressed and the request accepts gzip. An encoder that fails before it writes gets
// a 400. One that fails after aborts the response, so the client sees the body cut
// short instead of complete.
func (s *unaryServer[RQ, RS]) stream(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	encoder http.Encoder,
	v any,
) {
	sw := &firstWriteWriter{Writer: w}
	bw := bufio.NewWriter(sw)
	var (
		dst io.Writer = bw
		gz  *gzip.Writer
	)
	if s.compressed.Contains(encoder.ContentType()) && requestAcceptsGzip(r) {
		// Compression competes with the encoder for CPU on a body large enough to need
		// streaming, so take the fastest level over the smallest output.
		var err error
		if gz, err = gzip.NewWriterLevel(bw, gzip.BestSpeed); err != nil {
			s.writeHTTPError(w, s.errs.Encode(err, false))
			return
		}
		w.Header().Set(headerContentEncoding, gzipEncoding)
		dst = gz
	}
	err := encoder.EncodeStream(dst, v)
	if gz != nil && err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		return
	}
	if !sw.written {
		w.Header().Del(headerContentEncoding)
		s.writeHTTPError(w, s.errs.Encode(err, false))
		return
	}
	s.L.Error("failed to write streamed response", zap.Error(err))
	panic(nethttp.ErrAbortHandler)
}

// firstWriteWriter records whether a write carried bytes, after which net/http has
// sent the status.
type firstWriteWriter struct {
	io.Writer
	written bool
}

// Write implements io.Writer.
func (w *firstWriteWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.written = true
	}
	return w.Writer.Write(p)
}

// writeHTTPError answers the request with fErr as a 400 in JSON. Errors skip the
// route's response encoders, which may carry only one payload shape.
func (s *unaryServer[RQ, RS]) writeHTTPError(
	w nethttp.ResponseWriter,
	fErr errors.Payload,
) {
	w.Header().Set(headerContentType, json.Codec.ContentType())
	w.Header().Del(headerContentLength)
	w.WriteHeader(nethttp.StatusBadRequest)
	if err := json.Codec.EncodeStream(w, fErr); err != nil {
		s.L.Debug("failed to write error response", zap.Error(err))
	}
}

// negotiateEncoder returns the index of the response encoder that accept picks.
func (s *unaryServer[RQ, RS]) negotiateEncoder(accept []string) (int, bool) {
	matched := http.Negotiate(accept, s.responseTypes, http.AcceptsMediaType)
	for i, t := range s.responseTypes {
		if t == matched {
			return i, true
		}
	}
	return 0, false
}

// writeCallError writes the response to a call that failed with err. It returns false
// when err encodes as no error, so the call succeeds.
func (s *unaryServer[RQ, RS]) writeCallError(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	err error,
	res RS,
	handled bool,
) bool {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		err = freighter.ErrInterrupted
	}
	// A middleware can fail after the handler succeeds. No encoder then receives res,
	// so nothing else releases what it holds.
	if closer, ok := any(res).(io.Closer); ok && handled {
		err = errors.Combine(err, closer.Close())
	}
	if _, ok := errors.AsType[*nethttp.MaxBytesError](err); ok {
		w.WriteHeader(nethttp.StatusRequestEntityTooLarge)
		return true
	}
	fErr := s.errs.Encode(err, false)
	if fErr.Type == errors.TypeNil {
		return false
	}
	s.writeHTTPError(w, fErr)
	return true
}

// requestAcceptsGzip reports whether the Accept-Encoding of r accepts gzip. A request
// without the header may come from a client that cannot decode gzip.
func requestAcceptsGzip(r *nethttp.Request) bool {
	header := r.Header.Values(headerAcceptEncoding)
	return len(header) > 0 &&
		http.Negotiate(
			header,
			[]string{gzipEncoding},
			http.AcceptsCoding,
		) == gzipEncoding
}
