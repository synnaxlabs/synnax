// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds the shared helpers for specs that open WebSocket connections.
package testutil

import (
	"context"
	"io"
	"net/http"

	ws "github.com/gorilla/websocket"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http/testutil"
)

// Dial opens a WebSocket connection to url with dialer, then reads and closes the body
// of the handshake response. The caller closes the connection. When the server answers
// the handshake with another response, Dial returns that response and
// ws.ErrBadHandshake. When no response arrives, it returns a zero Response and the
// error.
func Dial(
	ctx context.Context,
	dialer *ws.Dialer,
	url string,
	header http.Header,
) (*ws.Conn, testutil.Response, error) {
	conn, res, err := dialer.DialContext(ctx, url, header)
	if res == nil {
		return conn, testutil.Response{}, err
	}
	body, readErr := io.ReadAll(res.Body)
	err = errors.Combine(err, errors.Combine(readErr, res.Body.Close()))
	return conn, testutil.Response{Response: res, Body: body}, err
}
