// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"io"
	"strings"
	"time"

	"github.com/soheilhy/cmux"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// The bounds on what a matcher of HTTP/2 content types takes from a connection before
// the headers of its first request end.
const (
	// matchMaxBytes bounds the bytes that a matcher reads. The multiplexer keeps them
	// all to replay them to the Branch that matches.
	matchMaxBytes = maxHeaderBytes + 16<<10
	// matchMaxFrames bounds the frames that a matcher reads.
	matchMaxFrames = 64
	// matchMaxSettings bounds the client SETTINGS frames that a matcher answers.
	matchMaxSettings = 4
	// matchWriteTimeout bounds each SETTINGS write of a matcher.
	matchWriteTimeout = 5 * time.Second
)

var errMatchBounds = errors.New("http/2 connection exceeded the bounds of a match")

// matchHTTP2ContentType matches an HTTP/2 connection whose first request has a
// content-type that starts with prefix. A gRPC client sends no request until it gets
// the server's SETTINGS, so the matcher answers each client SETTINGS frame with
// SETTINGS of its own. Those declare that the server ignores RFC 7540 priorities, as
// net/http and gRPC servers do, because a client closes a connection on which that
// value changes (RFC 9218 §2.1).
//
// The matcher closes an HTTP/2 connection that it cannot read to the end of its first
// headers in time or within its bounds. The Branches after it would otherwise get a
// connection that had already sent its preface and SETTINGS to the matcher.
func matchHTTP2ContentType(prefix string, writeTimeout time.Duration) cmux.MatchWriter {
	return func(w io.Writer, r io.Reader) bool {
		matched, err := matchContentType(w, r, prefix, writeTimeout)
		if c, ok := w.(io.Closer); ok && err != nil {
			// The match already failed the connection, so no caller acts on a failed
			// close.
			_ = c.Close()
		}
		return matched
	}
}

func matchContentType(
	w io.Writer,
	r io.Reader,
	prefix string,
	writeTimeout time.Duration,
) (bool, error) {
	if isHTTP2, err := readHTTP2Preface(r); !isHTTP2 {
		return false, err
	}
	var matched, done bool
	dec := hpack.NewDecoder(4<<10, func(f hpack.HeaderField) {
		if f.Name == "content-type" {
			matched, done = strings.HasPrefix(f.Value, prefix), true
		}
	})
	dec.SetMaxStringLength(maxHeaderBytes)
	framer := http2.NewFramer(w, &boundedReader{r: r, n: matchMaxBytes})
	framer.SetMaxReadFrameSize(16 << 10)
	deadline, _ := w.(interface{ SetWriteDeadline(time.Time) error })
	settings := 0
	for frames := 0; !done; frames++ {
		if frames == matchMaxFrames {
			return false, errMatchBounds
		}
		frame, err := framer.ReadFrame()
		if err != nil {
			return false, err
		}
		var block []byte
		switch f := frame.(type) {
		case *http2.SettingsFrame:
			if f.IsAck() {
				continue
			}
			if settings++; settings > matchMaxSettings {
				return false, errMatchBounds
			}
			if err = writeSettings(framer, deadline, writeTimeout); err != nil {
				return false, err
			}
			continue
		case *http2.HeadersFrame:
			block = f.HeaderBlockFragment()
			done = f.HeadersEnded()
		case *http2.ContinuationFrame:
			block = f.HeaderBlockFragment()
			done = f.HeadersEnded()
		default:
			continue
		}
		if _, err = dec.Write(block); err != nil {
			return false, err
		}
	}
	return matched, nil
}

// writeSettings answers a client SETTINGS frame within timeout, when the connection
// takes write deadlines.
func writeSettings(
	framer *http2.Framer,
	conn interface{ SetWriteDeadline(time.Time) error },
	timeout time.Duration,
) error {
	if conn != nil {
		if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
	}
	err := framer.WriteSettings(http2.Setting{
		ID:  http2.SettingNoRFC7540Priorities,
		Val: 1,
	})
	if conn != nil {
		err = errors.Combine(err, conn.SetWriteDeadline(time.Time{}))
	}
	return err
}

// boundedReader fails with errMatchBounds once n bytes have been read from r.
type boundedReader struct {
	r io.Reader
	n int
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.n <= 0 {
		return 0, errMatchBounds
	}
	p = p[:min(len(p), b.n)]
	n, err := b.r.Read(p)
	b.n -= n
	return n, err
}

// readHTTP2Preface reads the client preface. It returns false as soon as a byte
// differs, so it never waits on an HTTP/1.1 request shorter than the preface. It
// returns an error only when the read fails.
func readHTTP2Preface(r io.Reader) (bool, error) {
	var b [len(http2.ClientPreface)]byte
	for n := 0; n < len(b); {
		m, err := r.Read(b[n:])
		n += m
		if string(b[:n]) != http2.ClientPreface[:n] {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	return true, nil
}
