// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds the shared helpers for specs that send HTTP requests.
package testutil

import (
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/synnaxlabs/x/errors"
)

// Response is an HTTP response whose body is already read and closed, so a spec has
// nothing to clean up.
type Response struct {
	*http.Response
	// Body is the content that Send or Serve read.
	Body []byte
}

// Send sends req with do, then reads and closes the body of the response. do is a
// method such as Do of a client or RoundTrip of a transport. When the request fails,
// Send returns a zero Response and the error. When the body does not read or close, it
// returns the response with the part of the body that it read, and the error.
func Send(
	do func(*http.Request) (*http.Response, error),
	req *http.Request,
) (Response, error) {
	res, err := do(req)
	if err != nil {
		return Response{}, err
	}
	body, err := io.ReadAll(res.Body)
	return Response{Response: res, Body: body}, errors.Combine(err, res.Body.Close())
}

// Serve calls h with req, with no network between them, and returns the response that h
// wrote.
func Serve(h http.Handler, req *http.Request) Response {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return Response{Response: rec.Result(), Body: rec.Body.Bytes()}
}
