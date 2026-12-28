// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// protocol is the value of the Upgrade header that opens a Conn.
const protocol = "synnax-link"

// DialConfig is the configuration of Dial.
type DialConfig struct {
	// Address is the host and port that serve the API of the other Core.
	//
	// [REQUIRED]
	Address string
	// URL is the path and query of the route that calls Accept.
	//
	// [REQUIRED]
	URL string
	// Header holds what the route needs to let this Core in.
	//
	// [OPTIONAL]
	Header http.Header
	// TLS is the configuration of the TLS connection. Without it, Dial uses no TLS.
	//
	// [OPTIONAL]
	TLS *tls.Config
	// Errors decodes the error with which the other Core refuses the connection.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// Uptime is the clock that measures the age of data. It must count the time that
	// the host sleeps.
	//
	// [OPTIONAL] Defaults to time.Uptime of x.
	Uptime func() time.Duration
}

// Dial opens a connection to the other Core. ctx bounds only the opening. When the
// other Core refuses, Dial returns its error.
func Dial(ctx context.Context, cfg DialConfig) (*Conn, error) {
	v := validate.New()
	v.NotEmptyString("address", cfg.Address)
	v.NotEmptyString("url", cfg.URL)
	v.NotNil("errors", cfg.Errors)
	if err := v.Error(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, "http://"+cfg.Address+cfg.URL, http.NoBody,
	)
	if err != nil {
		return nil, err
	}
	if cfg.Header != nil {
		req.Header = cfg.Header.Clone()
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol)
	carrier, err := dialCarrier(ctx, cfg)
	if err != nil {
		return nil, err
	}
	aborted := make(chan error, 1)
	release := context.AfterFunc(ctx, func() { aborted <- carrier.Close() })
	r, err := requestUpgrade(carrier, req, cfg.Errors)
	if !release() {
		err = errors.Combine(context.Cause(ctx), <-aborted)
	}
	if err != nil {
		return nil, errors.Combine(err, errors.Skip(carrier.Close(), net.ErrClosed))
	}
	return newConn(carrier, r, cfg.Uptime), nil
}

func dialCarrier(ctx context.Context, cfg DialConfig) (net.Conn, error) {
	if cfg.TLS == nil {
		return new(net.Dialer).DialContext(ctx, "tcp", cfg.Address)
	}
	tlsCfg := cfg.TLS.Clone()
	// A server cannot hand over one connection of HTTP/2.
	tlsCfg.NextProtos = []string{"http/1.1"}
	return (&tls.Dialer{Config: tlsCfg}).DialContext(ctx, "tcp", cfg.Address)
}

// requestUpgrade returns the reader of what follows the answer on carrier.
func requestUpgrade(
	carrier net.Conn,
	req *http.Request,
	codec *errors.Codec,
) (*bufio.Reader, error) {
	if err := req.Write(carrier); err != nil {
		return nil, err
	}
	r := bufio.NewReader(carrier)
	res, err := http.ReadResponse(r, req)
	if err != nil {
		return nil, err
	}
	// An answer that switches protocols has no body.
	body, err := io.ReadAll(res.Body)
	err = errors.Combine(err, res.Body.Close())
	if err == nil && res.StatusCode == http.StatusSwitchingProtocols {
		return r, nil
	}
	var refusal errors.Payload
	if err == nil {
		err = json.Unmarshal(body, &refusal)
	}
	if err != nil {
		return nil, errors.Wrapf(err, "the other Core answered %s", res.Status)
	}
	return nil, codec.Decode(refusal)
}

// Accept takes the connection of a request that Dial sent. The caller must check first
// that the other Core may connect. uptime measures the age of data, as the one of
// DialConfig does.
func Accept(
	w http.ResponseWriter,
	r *http.Request,
	uptime func() time.Duration,
) (*Conn, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), protocol) {
		return nil, validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "must be %s", protocol), "Upgrade",
		)
	}
	carrier, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	// The server can have set deadlines for the request.
	err = carrier.SetDeadline(time.Time{})
	if err == nil {
		_, err = carrier.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n" +
			"Connection: Upgrade\r\nUpgrade: " + protocol + "\r\n\r\n"))
	}
	if err != nil {
		return nil, errors.Combine(err, carrier.Close())
	}
	return newConn(carrier, buffered.Reader, uptime), nil
}
