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
	"time"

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
	responseEncoders []Encoder
	// streaming writes the response through Encoder.EncodeStream as a chunked body
	// instead of buffering it. See WithStreamingResponse.
	streaming bool
	// compressed holds the content types whose bodies are worth gzipping. See
	// WithStreamingResponse.
	compressed set.Set[string]
	// large takes the bodies over the limit of the router. Nil refuses them.
	large *LargeRequests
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
func WithResponseEncoders(encoders ...Encoder) UnaryServerOption {
	return func(o *unaryServerOptions) { o.responseEncoders = encoders }
}

// WithStreamingResponse writes the response body as a chunked stream driven by
// Encoder.EncodeStream. An encoder that fails before it writes is still an ordinary
// error response. Once it writes, the status is committed, so the encoder owns the
// in-band failure contract. Only use it for responses too large to buffer.
//
// The ResponseWriteDeadline of the router bounds each write, so a client that stops
// reading fails the encoder. The response as a whole has no limit.
//
// Bodies from the given encoders are gzipped when the request accepts that encoding;
// every other body is written as is. Name only encoders whose output compression
// meaningfully shrinks, since a body that does not compress pays CPU on both ends for
// nothing.
func WithStreamingResponse(compressed ...Encoder) UnaryServerOption {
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
		responseEncoders: []Encoder{jsonEncoder},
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
	// writeDeadline bounds each write of a streamed response.
	writeDeadline time.Duration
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
			func(e Encoder, _ int) string {
				return e.ContentType()
			},
		),
	}
}

func (s *unaryServer[RQ, RS]) BindHandler(handler freighter.UnaryHandler[RQ, RS]) {
	s.handle = handler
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

// ServeHTTP implements http.Handler. It decodes the request body only after every
// middleware passes, and discards the body of a request that it refuses.
func (s *unaryServer[RQ, RS]) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	decoder, ok := s.resolveRequestDecoder(r.Header.Get(headerContentType))
	if !ok {
		discardBody(s.Instrumentation, r, false)
		w.WriteHeader(nethttp.StatusUnsupportedMediaType)
		return
	}
	i, ok := s.negotiateEncoder(r.Header.Values(headerAccept))
	if !ok {
		discardBody(s.Instrumentation, r, false)
		w.WriteHeader(nethttp.StatusNotAcceptable)
		return
	}
	call := &unaryCall[RQ, RS]{server: s, w: w, r: r, decoder: decoder}
	fCtx := parseRequest(r, address.Address(r.URL.Path), false)
	fCtx.Context = r.Context()
	oCtx, err := s.Exec(fCtx, call)
	res := call.res
	if err != nil {
		discardBody(s.Instrumentation, r, call.reading)
		if s.writeCallError(w, r, err, res, call.handled) {
			return
		}
	}
	h := w.Header()
	setResponseHeaders(h, oCtx)
	h[headerContentType] = s.contentTypeHeaders[i]
	encoder := s.responseEncoders[i]
	if s.streaming {
		s.stream(w, r, encoder, res)
		return
	}
	s.write(w, r, encoder, res)
}

// unaryCall is the finalizer of one unary request. One value holds what the request
// needs, so the call allocates it once.
type unaryCall[RQ, RS freighter.Payload] struct {
	server  *unaryServer[RQ, RS]
	w       nethttp.ResponseWriter
	r       *nethttp.Request
	decoder http.Decoder
	res     RS
	// reading is true once the server starts to read the body.
	reading bool
	handled bool
}

// Finalize implements middleware.Finalizer.
func (c *unaryCall[RQ, RS]) Finalize(ctx freighter.Context) (freighter.Context, error) {
	oCtx := freighter.Context{Protocol: ctx.Protocol, Params: make(freighter.Params)}
	limit := c.server.bodyLimit
	large := c.server.large
	isLarge := large != nil && c.r.ContentLength > limit
	if isLarge {
		limit = max(limit, large.sizeLimit)
	}
	if c.r.ContentLength > limit {
		return oCtx, &nethttp.MaxBytesError{Limit: limit}
	}
	if isLarge {
		drop, err := acquire(ctx, large.bodies)
		if err != nil {
			return oCtx, err
		}
		defer drop()
		if err = large.extendRead(c.w); err != nil {
			return oCtx, err
		}
	}
	c.reading = true
	body, err := readBody(c.w, c.r, limit)
	if err != nil {
		return oCtx, err
	}
	// The body is read first, so a slow client does not hold the turn of the others.
	if isLarge {
		end, err := acquire(ctx, large.turn)
		if err != nil {
			return oCtx, err
		}
		defer end()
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

// readBody reads the body of r up to limit bytes. The caller refuses a declared length
// past limit. A small body of known length is read into one buffer of that size.
// Reading goes on to the end of the body, so the body sees io.EOF.
func readBody(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	limit int64,
) ([]byte, error) {
	if r.ContentLength < 0 {
		return io.ReadAll(nethttp.MaxBytesReader(w, r.Body, limit))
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

// maxDiscardedBody is the most bytes of a refused body that discardBody reads.
const maxDiscardedBody = 64 << 20

// discardBody reads what is left of the body of a request that the server refuses.
// net/http closes an HTTP/1 connection that has much of its body unread, which resets
// it while the client still sends. Windows then drops the response before the client
// reads it. The read deadline of the net/http server bounds the time this takes.
// reading reports whether the server already read from the body.
func discardBody(ins alamos.Instrumentation, r *nethttp.Request, reading bool) {
	// HTTP/2 ends only the stream. A client that expects a 100 Continue holds its body
	// back until the first read, which sends the 100 Continue.
	if r.ProtoMajor != 1 ||
		r.ContentLength > maxDiscardedBody ||
		(!reading && r.Header.Get("Expect") != "") {
		return
	}
	_, err := io.CopyN(io.Discard, r.Body, maxDiscardedBody)
	if err != nil && !errors.Is(err, io.EOF) {
		ins.L.Debug("failed to discard request body", zap.Error(err))
	}
}

// write buffers the encoded body so that an encoder that fails still gets a 400, and
// so that the response carries its length.
func (s *unaryServer[RQ, RS]) write(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	encoder Encoder,
	v any,
) {
	buf := takeBuffer()
	defer releaseBuffer(buf)
	if err := encoder.EncodeStream(r.Context(), buf, v); err != nil {
		writeHTTPError(s.Instrumentation, w, s.errs.Encode(err, false))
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

// jsonEncoder is the response encoder of a route that names none.
var jsonEncoder = NewEncoder(json.Codec)

var bufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// takeBuffer returns an empty buffer, which releaseBuffer takes back.
func takeBuffer() *bytes.Buffer {
	buf, ok := bufferPool.Get().(*bytes.Buffer)
	if !ok {
		panic("buffer pool holds a value that is not a *bytes.Buffer")
	}
	return buf
}

func releaseBuffer(buf *bytes.Buffer) {
	buf.Reset()
	bufferPool.Put(buf)
}

// stream writes v as a chunked body, gzipping it when the route names encoder as
// compressed and the request accepts gzip. An encoder that fails before it writes gets
// a 400. One that fails after aborts the response, so the client sees the body cut
// short instead of complete. So does a client that stops reading, which ends the
// encoder.
func (s *unaryServer[RQ, RS]) stream(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	encoder Encoder,
	v any,
) {
	bounded := &boundedWriter{ResponseWriter: w, deadline: s.writeDeadline}
	bw := bufio.NewWriter(bounded)
	var (
		dst io.Writer = bw
		gz  *gzip.Writer
	)
	if s.compressed.Contains(encoder.ContentType()) && requestAcceptsGzip(r) {
		// Compression competes with the encoder for CPU on a body large enough to need
		// streaming, so take the fastest level over the smallest output.
		var err error
		if gz, err = gzip.NewWriterLevel(bw, gzip.BestSpeed); err != nil {
			writeHTTPError(s.Instrumentation, w, s.errs.Encode(err, false))
			return
		}
		w.Header().Set(headerContentEncoding, gzipEncoding)
		dst = gz
	}
	err := encoder.EncodeStream(r.Context(), dst, v)
	if gz != nil && err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = bounded.finish()
	}
	if err == nil {
		return
	}
	if !bounded.started {
		writeHTTPError(s.Instrumentation, w, s.errs.Encode(err, false))
		return
	}
	s.L.Error("failed to write streamed response", zap.Error(err))
	panic(nethttp.ErrAbortHandler)
}

// writeHTTPError answers the request with fErr as a 400 in JSON. Errors skip the
// route's response encoders, which may carry only one payload shape.
func writeHTTPError(
	ins alamos.Instrumentation,
	w nethttp.ResponseWriter,
	fErr errors.Payload,
) {
	w.Header().Set(headerContentType, json.Codec.ContentType())
	w.Header().Del(headerContentLength)
	w.Header().Del(headerContentEncoding)
	w.WriteHeader(nethttp.StatusBadRequest)
	if err := json.Codec.EncodeStream(w, fErr); err != nil {
		ins.L.Debug("failed to write error response", zap.Error(err))
	}
}

// writeError writes the response to the call of r that failed with err. It returns
// false when err encodes as no error, so the call succeeds.
func writeError(
	ins alamos.Instrumentation,
	errs *errors.Codec,
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	err error,
) bool {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		err = freighter.ErrInterrupted
	}
	if _, ok := errors.AsType[*nethttp.MaxBytesError](err); ok {
		w.WriteHeader(nethttp.StatusRequestEntityTooLarge)
		return true
	}
	fErr := errs.Encode(err, false)
	if fErr.Type == errors.TypeNil {
		return false
	}
	writeHTTPError(ins, w, fErr)
	return true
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
	// A middleware can fail after the handler succeeds. No encoder then receives res,
	// so nothing else releases what it holds.
	if closer, ok := any(res).(io.Closer); ok && handled {
		err = errors.Combine(err, closer.Close())
	}
	return writeError(s.Instrumentation, s.errs, w, r, err)
}

const gzipEncoding = "gzip"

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
