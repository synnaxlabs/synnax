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

	"github.com/soheilhy/cmux"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// matchHTTP2ContentType matches an HTTP/2 connection whose first request has a
// content-type that starts with prefix. A gRPC client sends no request until it gets
// the server's SETTINGS, so the matcher answers each client SETTINGS frame with
// SETTINGS of its own. Those declare that the server ignores RFC 7540 priorities, as
// net/http and gRPC servers do, because a client closes a connection on which that
// value changes (RFC 9218 §2.1).
func matchHTTP2ContentType(prefix string) cmux.MatchWriter {
	return func(w io.Writer, r io.Reader) bool {
		if !readHTTP2Preface(r) {
			return false
		}
		var matched, done bool
		dec := hpack.NewDecoder(4<<10, func(f hpack.HeaderField) {
			if f.Name == "content-type" {
				matched, done = strings.HasPrefix(f.Value, prefix), true
			}
		})
		framer := http2.NewFramer(w, r)
		for !done {
			frame, err := framer.ReadFrame()
			if err != nil {
				return false
			}
			var block []byte
			switch f := frame.(type) {
			case *http2.SettingsFrame:
				if f.IsAck() {
					continue
				}
				if err = framer.WriteSettings(http2.Setting{
					ID:  http2.SettingNoRFC7540Priorities,
					Val: 1,
				}); err != nil {
					return false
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
				return false
			}
		}
		return matched
	}
}

// readHTTP2Preface reads the client preface. It returns false as soon as a byte
// differs, so it never waits on an HTTP/1.1 request shorter than the preface.
func readHTTP2Preface(r io.Reader) bool {
	var b [len(http2.ClientPreface)]byte
	for n := 0; n < len(b); {
		m, err := r.Read(b[n:])
		if err != nil {
			return false
		}
		n += m
		if string(b[:n]) != http2.ClientPreface[:n] {
			return false
		}
	}
	return true
}
