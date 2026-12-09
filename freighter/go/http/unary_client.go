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
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// UnaryClientConfig configures a unary HTTP client built by NewUnaryClient.
type UnaryClientConfig struct {
	// Encoder encodes outgoing requests. Sets the Content-Type header.
	//
	// [OPTIONAL] - Defaults to json.Codec.
	Encoder xhttp.Encoder
	// Decoders are the codecs the client can decode responses from. Drives the Accept
	// header for content negotiation; the response is decoded with whichever Decoder
	// matches the response Content-Type. Servers write errors as JSON, so a client must
	// include a JSON decoder to read them.
	//
	// [OPTIONAL] - Defaults to [json.Codec].
	Decoders []xhttp.Decoder
	// Errors decodes the errors that the server returns.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// Transport sends requests and keeps their connections alive for reuse.
	//
	// [OPTIONAL] - Defaults to a transport that keeps up to 100 idle connections per
	// host.
	Transport http.RoundTripper
}

// Validate implements config.Config.
func (c UnaryClientConfig) Validate() error {
	v := validate.New("http.unary_client")
	v.NotNil("encoder", c.Encoder)
	v.NotEmptySlice("decoders", c.Decoders)
	v.NotNil("errors", c.Errors)
	v.NotNil("transport", c.Transport)
	return v.Error()
}

// Override implements config.Config.
func (c UnaryClientConfig) Override(other UnaryClientConfig) UnaryClientConfig {
	c.Encoder = override.Nil(c.Encoder, other.Encoder)
	c.Decoders = override.Slice(c.Decoders, other.Decoders)
	c.Errors = override.Nil(c.Errors, other.Errors)
	c.Transport = override.Nil(c.Transport, other.Transport)
	return c
}

// The timeouts match those of http.DefaultTransport.
const (
	maxIdleConns        = 100
	idleConnTimeout     = 90 * time.Second
	dialTimeout         = 30 * time.Second
	tlsHandshakeTimeout = 10 * time.Second
)

// NewUnaryClient builds a freighter.UnaryClient using the merged config (left to right)
// layered on top of the defaults. Returns an error if the merged config fails to
// validate. The client encodes outgoing requests with Encoder, advertises Decoders via
// the Accept header, and dispatches the response on its Content-Type to pick a decoder.
func NewUnaryClient[RQ, RS freighter.Payload](
	configs ...UnaryClientConfig,
) (freighter.UnaryClient[RQ, RS], error) {
	cfg, err := config.New(UnaryClientConfig{
		Encoder:  json.Codec,
		Decoders: []xhttp.Decoder{json.Codec},
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: dialTimeout,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          maxIdleConns,
			MaxIdleConnsPerHost:   maxIdleConns,
			IdleConnTimeout:       idleConnTimeout,
			TLSHandshakeTimeout:   tlsHandshakeTimeout,
			ExpectContinueTimeout: time.Second,
		},
	}, configs...)
	if err != nil {
		return nil, err
	}
	return &unaryClient[RQ, RS]{
		encoder:      cfg.Encoder,
		decoders:     cfg.Decoders,
		acceptHeader: buildAcceptHeader(cfg.Decoders),
		errs:         cfg.Errors,
		client:       &http.Client{Transport: cfg.Transport},
	}, nil
}

type unaryClient[RQ, RS freighter.Payload] struct {
	encoder      xhttp.Encoder
	decoders     []xhttp.Decoder
	acceptHeader string
	errs         *errors.Codec
	client       *http.Client
	freighter.MiddlewareCollector
}

// Report describes the unary client's protocol, the content type it sends on requests,
// and the content types it can decode from responses.
func (u *unaryClient[RQ, RS]) Report() alamos.Report {
	return alamos.Report{
		"protocol":        unaryProtocol,
		"sentContentType": u.encoder.ContentType(),
		"acceptedContentTypes": lo.Map(u.decoders, func(d xhttp.Decoder, _ int) string {
			return d.ContentType()
		}),
	}
}

func (u *unaryClient[RQ, RS]) resolveResponseDecoder(
	contentType string,
) (xhttp.Decoder, error) {
	for _, d := range u.decoders {
		if d.ContentType() == contentType {
			return d, nil
		}
	}
	return nil, errors.Newf("no decoder for response content type %q", contentType)
}

func buildAcceptHeader(decoders []xhttp.Decoder) string {
	cts := lo.Map(decoders, func(d xhttp.Decoder, _ int) string {
		return d.ContentType()
	})
	return strings.Join(cts, ", ")
}

func (u *unaryClient[RQ, RS]) Send(
	ctx context.Context,
	target address.Address,
	req RQ,
) (RS, error) {
	var res RS
	_, err := u.Exec(
		freighter.Context{
			Context:  ctx,
			Protocol: unaryProtocol,
			Target:   target,
			Params:   make(freighter.Params),
			Role:     freighter.RoleClient,
			Variant:  freighter.VariantUnary,
		},
		freighter.FinalizerFunc(func(
			inCtx freighter.Context,
		) (_ freighter.Context, err error) {
			b, err := u.encoder.Encode(req)
			if err != nil {
				return freighter.Context{}, err
			}
			httpReq, err := http.NewRequestWithContext(
				inCtx,
				http.MethodPost,
				"http://"+target.String(),
				bytes.NewReader(b),
			)
			if err != nil {
				return freighter.Context{}, err
			}
			setRequestCtx(httpReq, inCtx)
			httpReq.Header.Set(fiber.HeaderContentType, u.encoder.ContentType())
			httpReq.Header.Set(fiber.HeaderAccept, u.acceptHeader)

			httpRes, err := u.client.Do(httpReq)
			if err != nil {
				return freighter.Context{Target: target}, err
			}
			defer func() { err = errors.Combine(err, httpRes.Body.Close()) }()
			outCtx := parseResponseCtx(httpRes, target, false)

			decoder, err := u.resolveResponseDecoder(
				httpRes.Header.Get(fiber.HeaderContentType),
			)
			if err != nil {
				return outCtx, err
			}

			if httpRes.StatusCode < 200 || httpRes.StatusCode >= 300 {
				var pld errors.Payload
				if err := decoder.DecodeStream(httpRes.Body, &pld); err != nil {
					return outCtx, err
				}
				return outCtx, u.errs.Decode(pld)
			}
			return outCtx, decoder.DecodeStream(httpRes.Body, &res)
		}),
	)
	return res, err
}
