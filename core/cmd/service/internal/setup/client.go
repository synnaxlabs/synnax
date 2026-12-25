// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package setup

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
)

const (
	// loopback is an interface that each listener of a Core binds.
	loopback = "127.0.0.1"
	// callTimeout is far over the time of a password check on a slow computer.
	callTimeout = 30 * time.Second
	// maxResponse is far over the size of a session.
	maxResponse = 1 << 20
)

// client calls the API of the Core on this computer.
type client struct {
	http   *http.Client
	base   url.URL
	errors *errors.Codec
}

// connect returns a client of the Core that runs now. The client connects only to this
// computer, whatever the host of the Core is, so no name lookup, proxy, or redirect can
// lead a password to another one.
//
// Another program of this computer can hold the port. The client uses TLS whenever the
// Core does, also when the Core serves this computer without TLS, and trusts only the
// certificates on the disk of the Core, so it sends that program nothing. A Core with
// --insecure cannot prove itself.
func connect(cfg Config) (client, error) {
	address, err := serving(cfg.StateDir)
	if err != nil {
		return client{}, err
	}
	port := strconv.Itoa(int(address.Port))
	host := address.Host
	if ip, err := netip.ParseAddr(host); host == "" ||
		(err == nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	c := client{
		base:   url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)},
		errors: api.NewErrorCodec(),
	}
	transport := &http.Transport{DialContext: func(
		ctx context.Context,
		network, _ string,
	) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(
			ctx,
			network,
			net.JoinHostPort(loopback, port),
		)
	}}
	if address.Secure {
		c.base.Scheme = "https"
		roots, err := trust(cfg)
		if err != nil {
			return client{}, err
		}
		transport.TLSClientConfig = &tls.Config{
			RootCAs:    roots,
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		}
	}
	c.http = &http.Client{
		Transport: transport,
		Timeout:   callTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return c, nil
}

func trust(cfg Config) (*x509.CertPool, error) {
	anchors, err := cfg.TrustAnchorsPEM()
	if err != nil {
		return nil, errors.Wrap(err, "failed to read the certificates of the Core")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(anchors) {
		return nil, errors.New(
			"the certificate folder of the Core holds no certificate",
		)
	}
	return roots, nil
}

// login is an open session.
type login struct {
	token string
	key   auth.SessionKey
}

func (c client) logIn(ctx context.Context, username, plaintext string) (login, error) {
	var res session.CreateResponse
	if err := c.call(ctx, "/api/v1/auth/session/create", "", session.CreateRequest{
		Proof: auth.Proof{Variant: auth.PasswordProof{Credentials: auth.Credentials{
			Username: username,
			Password: plaintext,
		}}},
	}, &res); err != nil {
		return login{}, err
	}
	return login{token: res.Token, key: res.Session.Key}, nil
}

// replace sets the password of username from old to chosen, and logs in with it.
func (c client) replace(
	ctx context.Context,
	username, old, chosen string,
) (login, error) {
	open, err := c.logIn(ctx, username, old)
	if err != nil {
		return login{}, err
	}
	var res password.SetResponse
	if err = c.call(ctx, "/api/v1/auth/password/set", open.token, password.SetRequest{
		Password:        chosen,
		CurrentPassword: old,
	}, &res); err != nil {
		return login{}, err
	}
	if res.Session == nil {
		return open, nil
	}
	return login{token: res.Token, key: res.Session.Key}, nil
}

func (c client) logOut(ctx context.Context, l login) error {
	return c.call(ctx, "/api/v1/auth/session/delete", l.token, session.DeleteRequest{
		Keys: []auth.SessionKey{l.key},
	}, &struct{}{})
}

// call sends req to path and reads the answer into res. It returns the error of the
// Core when the Core refuses.
func (c client) call(
	ctx context.Context,
	path, token string,
	req, res any,
) (err error) {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	c.base.Path = path
	r, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.base.String(),
		bytes.NewReader(body),
	)
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	answer, err := c.http.Do(r)
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errors.Wrap(
			err,
			"The program that answers at the port of the Core has no certificate from "+
				"the certificate folder of the Core, so it got no password. If the Core "+
				"has a certificate of your own, log in to the Console with the password "+
				"in "+start.RootPasswordFilename+" and change it there",
		)
	}
	if err != nil {
		return errors.Wrap(err, "failed to reach the Core")
	}
	defer func() { err = errors.Combine(err, answer.Body.Close()) }()
	if body, err = io.ReadAll(io.LimitReader(answer.Body, maxResponse)); err != nil {
		return errors.Wrap(err, "failed to read the answer of the Core")
	}
	if answer.StatusCode == http.StatusOK {
		return errors.Wrap(
			json.Unmarshal(body, res),
			"failed to read the answer of the Core",
		)
	}
	var refusal errors.Payload
	if json.Unmarshal(body, &refusal) != nil || refusal.Type == "" {
		return errors.Newf("the Core answered with status %s", answer.Status)
	}
	return c.errors.Decode(refusal)
}
