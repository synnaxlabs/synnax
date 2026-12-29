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
	"bytes"
	"context"
	"io"
	"net"
	nethttp "net/http"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ClientConfig is the configuration of a Client.
type ClientConfig struct {
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Transport sends the requests.
	//
	// [REQUIRED]
	Transport nethttp.RoundTripper
	// Errors decodes the errors that the server returns.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// URL is the scheme and the host of the server.
	//
	// [REQUIRED]
	URL string
	// Dial opens the connection of each stream. Without it, a stream dials the host of
	// URL.
	//
	// [OPTIONAL]
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

var _ config.Config[ClientConfig] = ClientConfig{}

// Override implements config.Config.
func (c ClientConfig) Override(other ClientConfig) ClientConfig {
	if other.Transport != nil {
		c.Transport = other.Transport
	}
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Errors = override.Nil(c.Errors, other.Errors)
	if other.Dial != nil {
		c.Dial = other.Dial
	}
	c.URL = override.String(c.URL, other.URL)
	return c
}

// Validate implements config.Config.
func (c ClientConfig) Validate() error {
	v := validate.New()
	v.Ternary("transport", c.Transport == nil, "must be non-nil")
	v.NotNil("errors", c.Errors)
	v.NotEmptyString("url", c.URL)
	return v.Error()
}

// Client calls the unary routes of a Router with requests in JSON, and opens its
// streams.
type Client struct{ cfg ClientConfig }

// NewClient returns a Client. It returns a validation error when the configuration is
// invalid.
func NewClient(cfgs ...ClientConfig) (*Client, error) {
	cfg, err := config.New(ClientConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg}, nil
}

// Send calls the route at path with req and returns its response, or the error that the
// server returns. An empty token sends no login. Send never sends a request again, so
// it follows no redirect. It returns freighter.ErrRequiresTLS when the server redirects
// a request without TLS to HTTPS.
func (c *Client) Send[RQ, RS any](
	ctx context.Context,
	path, token string,
	req RQ,
) (res RS, err error) {
	body, err := c.Download(ctx, path, token, json.Codec.ContentType(), req)
	if err != nil {
		return res, err
	}
	defer func() { err = errors.Combine(err, body.Close()) }()
	return res, json.Codec.DecodeStream(body, &res)
}

// Download calls the route at path as Send does, and returns the bytes of its response
// in contentType. The caller must close them. Bytes that the server cut short end with
// an error that is not io.EOF.
func (c *Client) Download[RQ any](
	ctx context.Context,
	path, token, contentType string,
	req RQ,
) (io.ReadCloser, error) {
	body, err := json.Codec.Encode(req)
	if err != nil {
		return nil, err
	}
	r, err := nethttp.NewRequestWithContext(
		ctx, nethttp.MethodPost, c.cfg.URL+path, bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}
	r.Header.Set(headerContentType, json.Codec.ContentType())
	r.Header.Set(headerAccept, contentType)
	if token != "" {
		r.Header.Set(headerAuthorization, "Bearer "+token)
	}
	answer, err := c.cfg.Transport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	return c.open(answer)
}

// open returns the bytes of answer, or closes it and returns the error that it holds.
func (c *Client) open(answer *nethttp.Response) (io.ReadCloser, error) {
	if answer.StatusCode == nethttp.StatusOK {
		return answer.Body, nil
	}
	return nil, errors.Combine(c.readRefusal(answer), answer.Body.Close())
}

// readRefusal returns the error that answer holds.
func (c *Client) readRefusal(answer *nethttp.Response) error {
	if redirectsToTLS(answer) {
		return errors.Wrap(freighter.ErrRequiresTLS, c.cfg.URL)
	}
	if answer.StatusCode != nethttp.StatusBadRequest {
		return errors.Newf("the server answered %s", answer.Status)
	}
	var refusal errors.Payload
	if err := json.Codec.DecodeStream(answer.Body, &refusal); err != nil {
		return errors.Wrapf(err, "the server answered %s", answer.Status)
	}
	return c.cfg.Errors.Decode(refusal)
}

// redirectsToTLS reports whether answer sends a request without TLS to HTTPS.
func redirectsToTLS(answer *nethttp.Response) bool {
	if answer.TLS != nil || answer.StatusCode/100 != 3 {
		return false
	}
	target, err := answer.Location()
	return err == nil && target.Scheme == "https"
}
