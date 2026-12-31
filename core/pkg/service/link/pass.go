// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"maps"
	"net"
	nethttp "net/http"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	apiRoot = "/api/v1/"
	// maxPassedLinks is how many links one path can name. Each one opens a session.
	maxPassedLinks = 8
	// maxRefusalSize bounds the part of an answer that is read to find a refusal.
	maxRefusalSize = 4 << 10
	// bodyReadTimeout bounds the read of the body of a call. The API reads a large body
	// for as long when the person sends it to the other Core directly.
	bodyReadTimeout = time.Minute
	// streamWriteTimeout bounds each write to the stream of a person.
	streamWriteTimeout = 10 * time.Second
)

// PassedCall is a request of a person here to the API of another Core.
type PassedCall struct {
	// Link is the link to the other Core.
	Link Key
	// Path is the path below the root of the API of the other Core, escaped as the
	// person sent it.
	Path string
	// Session is the session of the person on this Core.
	Session auth.Session
}

// Pass sends r to the other Core of a link and writes its answer to w. The other Core
// sees a session of its own that can do what both the person here and the user of the
// link can. It never sees the token of the person. It takes the call for one with TLS
// only when each connection from the person to it has TLS.
//
// Pass returns an error only before it writes to w: a validation error for a path that
// it refuses, ErrDown when the call never left this Core, and an error that wraps
// freighter.ErrInterrupted when the other Core may have acted on it. Pass never sends a
// call with a body twice. The caller checks that the person may use the link.
func (s *Service) Pass(
	w nethttp.ResponseWriter,
	r *nethttp.Request,
	call PassedCall,
) error {
	target, err := passedURL(call.Path)
	if err != nil {
		return err
	}
	// A Core opens a link with another protocol. The other Core would take the person
	// for this Core, and log in to them with its own key.
	if isStream(r) && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return validate.PathedError(
			errors.Wrap(validate.ErrValidation, "must be websocket"), "Upgrade",
		)
	}
	p, err := s.passPeer(r.Context(), call.Link)
	if err != nil {
		return err
	}
	if err := p.refuse(target.EscapedPath()); err != nil {
		return err
	}
	ctl := nethttp.NewResponseController(w)
	if err := extendBodyRead(ctl, r); err != nil {
		return err
	}
	g, err := s.enterAsGuest(r.Context(), p, call.Session, isStream(r))
	if err != nil {
		return err
	}
	defer s.leaveAsGuest(r.Context(), p, call.Session.Key, g)
	// The browser of the person trusts what comes from the address of this Core.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	proxy := httputil.ReverseProxy{
		Transport: passTransport{
			peer:      p,
			ctx:       r.Context(),
			onRefusal: func() { p.guests.drop(call.Session.Key, g) },
		},
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Header = keepHeaders(pr.Out.Header, requestHeaders)
			http.DropCredentials(pr.Out)
			if !http.UsesTLS(pr.In) {
				http.MarkUnencrypted(pr.Out)
			}
			target.RawQuery = pr.Out.URL.RawQuery
			pr.Out.URL, pr.Out.Host = target, ""
			pr.Out.Header.Set("Authorization", "Bearer "+g.session.token)
		},
		ErrorHandler: func(_ nethttp.ResponseWriter, _ *nethttp.Request, e error) {
			err = e
		},
	}
	// The other Core can answer before the proxy has read the end of the body. An
	// HTTP/1 server closes the body once an answer begins, and the failed read would
	// then cut the answer off.
	if err := ctl.EnableFullDuplex(); err != nil {
		return err
	}
	proxy.ServeHTTP(personWriter{w}, r)
	return err
}

// passPeer returns the peer of the link with the given key. It returns an error that
// wraps ErrDown and names the link when the link has none.
func (s *Service) passPeer(ctx context.Context, key Key) (*peer, error) {
	if p, ok := s.peer(key); ok {
		return p, nil
	}
	var l Link
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&l).
		Exec(ctx, s.cfg.DB); err != nil {
		return nil, err
	}
	return nil, errors.Wrap(ErrDown, l.Name)
}

// extendBodyRead gives the body of r more time than the read timeout of the server,
// which suits small requests. A call with no body gets no deadline: net/http already
// waits for the end of its connection, and a deadline would end the call.
func extendBodyRead(ctl *nethttp.ResponseController, r *nethttp.Request) error {
	if r.ContentLength == 0 {
		return nil
	}
	return ctl.SetReadDeadline(time.Now().Add(bodyReadTimeout))
}

// personWriter ends the stream of a person who stops reading. ReverseProxy would wait
// for them without a limit, and hold up the stop of this Core.
type personWriter struct{ nethttp.ResponseWriter }

// Unwrap returns the writer below w to http.ResponseController.
func (w personWriter) Unwrap() nethttp.ResponseWriter { return w.ResponseWriter }

// Hijack implements http.Hijacker.
func (w personWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c, buffered, err := nethttp.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	return personConn{c}, buffered, nil
}

type personConn struct{ net.Conn }

// Write implements net.Conn.
func (c personConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

func isStream(r *nethttp.Request) bool { return r.Header.Get("Upgrade") != "" }

// passedURL returns the URL of a call to path below the root of the API.
func passedURL(path string) (*url.URL, error) {
	refuse := func(reason string) (*url.URL, error) {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, reason), "path",
		)
	}
	links, segments := 1, strings.Split(path, "/")
	for i, segment := range segments {
		name, err := url.PathUnescape(segment)
		if err != nil {
			return refuse("the path is not escaped as a URL")
		}
		// The other Core could read an escaped slash or backslash as a separator.
		for part := range strings.FieldsFuncSeq(name, func(r rune) bool {
			return r == '/' || r == '\\'
		}) {
			if part == "." || part == ".." {
				return refuse("the path must not contain dot segments")
			}
		}
		// A link route is link/{key}/{path...}, so a name that is a link never ends the
		// path.
		if name == "link" && i+2 < len(segments) {
			links++
		}
	}
	if links > maxPassedLinks {
		return refuse("the path names more than 8 links")
	}
	target, err := url.Parse("http://core" + apiRoot + path)
	if err != nil {
		return refuse("the path is not escaped as a URL")
	}
	return target, nil
}

// requestHeaders are the headers of a request that reach the other Core. Another one
// could hold a secret of the person, such as the token that a login proxy adds.
var requestHeaders = []string{
	"Accept",
	"Accept-Encoding",
	"Content-Encoding",
	"Content-Length",
	"Content-Type",
	"Idempotency-Key",
	"Connection",
	"Upgrade",
	"Sec-Websocket-Extensions",
	"Sec-Websocket-Key",
	"Sec-Websocket-Protocol",
	"Sec-Websocket-Version",
}

// passedHeaders are the headers of an answer that reach the person. The others could
// act on the address of this Core, as Set-Cookie and Location do.
var passedHeaders = []string{
	"Content-Disposition", "Content-Encoding", "Content-Length", "Content-Type",
}

// upgradeHeaders are the headers that also reach the person when a stream opens.
var upgradeHeaders = []string{
	"Connection",
	"Upgrade",
	"Sec-Websocket-Accept",
	"Sec-Websocket-Extensions",
	"Sec-Websocket-Protocol",
}

// passTransport sends passed calls and takes from each answer what must not reach the
// person.
type passTransport struct {
	peer *peer
	// ctx is the context of the request of the person. ReverseProxy adds a trace to it
	// that would pass on interim answers with each of their headers.
	ctx       context.Context
	onRefusal func()
}

// RoundTrip implements http.RoundTripper.
func (t passTransport) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) {
	res, err := t.peer.RoundTrip(r.WithContext(t.ctx))
	if err != nil {
		return nil, err
	}
	// The body adds trailers to res, so they never reach the copy.
	passed := *res
	passed.Request, passed.Trailer = r, nil
	passed.Header = keepHeaders(res.Header, passedHeaders)
	switch res.StatusCode {
	case nethttp.StatusSwitchingProtocols:
		maps.Copy(passed.Header, keepHeaders(res.Header, upgradeHeaders))
	case nethttp.StatusBadRequest:
		var refused bool
		if refused, passed.Body = readRefusal(res.Body); refused {
			t.onRefusal()
			if err := hideRefusal(&passed); err != nil {
				return nil, errors.Combine(err, passed.Body.Close())
			}
		}
	}
	return &passed, nil
}

// hideRefusal makes res say only that the token is not valid. Why the other Core ended
// its session is no news about the session of the person here, and a client that reads
// that its session was revoked does not log in again.
func hideRefusal(res *nethttp.Response) error {
	body, err := json.Codec.Encode(
		errors.NewCodec(auth.ErrorProvider()).Encode(auth.ErrInvalidToken, false),
	)
	if err != nil {
		return err
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{bytes.NewReader(body), res.Body}
	res.ContentLength = int64(len(body))
	res.Header = nethttp.Header{
		"Content-Length": {strconv.Itoa(len(body))},
		"Content-Type":   {json.Codec.ContentType()},
	}
	return nil
}

// keepHeaders returns the headers of h that names holds.
func keepHeaders(h nethttp.Header, names []string) nethttp.Header {
	kept := make(nethttp.Header, len(names))
	for _, name := range names {
		if values := h.Values(name); len(values) > 0 {
			kept[textproto.CanonicalMIMEHeaderKey(name)] = slices.Clone(values)
		}
	}
	return kept
}

// readRefusal reports whether body holds an error that refuses the token of a call. It
// returns a body with the same bytes.
func readRefusal(body io.ReadCloser) (bool, io.ReadCloser) {
	// The copy to the person returns the error of a read that fails here.
	head, err := io.ReadAll(io.LimitReader(body, maxRefusalSize))
	rest := io.Reader(body)
	if err != nil {
		rest = failedReader{err}
	}
	whole := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), rest), body}
	var refusal errors.Payload
	if json.Codec.Decode(head, &refusal) != nil {
		return false, whole
	}
	codec := errors.NewCodec(auth.ErrorProvider())
	return isRefusedToken(codec.Decode(refusal)), whole
}

type failedReader struct{ err error }

// Read implements io.Reader.
func (r failedReader) Read([]byte) (int, error) { return 0, r.err }

func isRefusedToken(err error) bool {
	return errors.IsAny(err, auth.ErrInvalidToken, auth.ErrExpiredToken)
}
