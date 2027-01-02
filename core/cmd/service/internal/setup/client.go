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
	"path/filepath"
	"strconv"
	"time"

	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
	xnet "github.com/synnaxlabs/x/net"
)

const (
	// callTimeout is far over the time of a password check on a slow computer.
	callTimeout = 30 * time.Second
	// maxResponse is far over the size of a session.
	maxResponse = 1 << 20
)

// keyExchangeGroups are the default groups of the Go runtime, and MLKEM1024, the only
// group that a Core with --key-exchange=cnsa2 accepts.
var keyExchangeGroups = []tls.CurveID{
	tls.X25519MLKEM768,
	tls.SecP256r1MLKEM768,
	tls.SecP384r1MLKEM1024,
	tls.X25519,
	tls.CurveP256,
	tls.CurveP384,
	tls.CurveP521,
	tls.MLKEM1024,
}

// client calls the API of the Core on this computer.
type client struct {
	http   *http.Client
	base   url.URL
	errors *errors.Codec
}

// connect returns a client of the Core that runs now. The client connects only to this
// computer, so no name, proxy, or redirect can lead a password to another one.
//
// Another program of this computer can hold the port. The client uses TLS whenever the
// Core does, also when the Core serves this computer without TLS, and trusts only the
// certificates on the disk of the Core, so it sends that program nothing. A Core with
// --insecure cannot prove itself.
func connect(ctx context.Context, cfg Config) (client, error) {
	address, err := serving(cfg.StateDir)
	if err != nil {
		return client{}, err
	}
	host := address.Host
	if host == "" || net.ParseIP(host).IsUnspecified() {
		host = "localhost"
	}
	ip, err := findLocal(ctx, host)
	if err != nil {
		return client{}, errors.Newf(
			"The address of the Core, %s, does not lead to this computer: %s. The "+
				"setup sends no password to another one. Log in to the Console with "+
				"the password in %s, and change it there.",
			host,
			err.Error(),
			filepath.Join(cfg.DataDir, start.RootPasswordFilename),
		)
	}
	c := client{
		base: url.URL{
			Scheme: "http",
			Host:   net.JoinHostPort(host, strconv.Itoa(int(address.Port))),
		},
		errors: api.NewErrorCodec(),
	}
	transport := &http.Transport{
		DialContext: dialLocal(netip.AddrPortFrom(ip, address.Port)),
	}
	if address.Secure {
		c.base.Scheme = "https"
		roots, err := trust(cfg)
		if err != nil {
			return client{}, err
		}
		transport.TLSClientConfig = &tls.Config{
			RootCAs:          roots,
			ServerName:       host,
			MinVersion:       tls.VersionTLS12,
			CurvePreferences: keyExchangeGroups,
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

// findLocal returns the address of host that belongs to this computer. A Core accepts
// connections at 127.0.0.1 too, but another program can hold the port there.
func findLocal(ctx context.Context, host string) (netip.Addr, error) {
	if host == "localhost" {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1}), nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	for _, ip := range ips {
		local, err := xnet.IsLocal(ip)
		if err != nil {
			return netip.Addr{}, err
		}
		if local {
			return ip, nil
		}
	}
	return netip.Addr{}, errors.New("no network interface has it")
}

// dialLocal returns a dial function that connects to address, whatever address its
// caller gives, from the same IP address. This computer can lose that IP address while
// a person types a password, and the system then refuses the connection.
func dialLocal(
	address netip.AddrPort,
) func(ctx context.Context, network, _ string) (net.Conn, error) {
	dialer := net.Dialer{
		LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(address.Addr(), 0)),
	}
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, address.String())
	}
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
	if err != nil {
		return explainReach(err)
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

// explainReach adds to err, the error of a request that got no answer, what the user
// can do about it.
func explainReach(err error) error {
	if invalid, ok := errors.AsType[x509.CertificateInvalidError](err); ok &&
		invalid.Reason == x509.Expired {
		return errors.Wrap(
			err,
			"A certificate of the program that answers at the port of the Core is not "+
				"valid at the time of this computer, so it got no password. Check the "+
				"date and time of this computer. If they are correct, replace the "+
				"certificate: see https://docs.synnaxlabs.com/reference/enterprise/tls"+
				"#replace-the-ca",
		)
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errors.Wrap(
			err,
			"The program that answers at the port of the Core has no certificate from "+
				"the certificate folder of the Core, so it got no password. If the Core "+
				"has a certificate of your own, log in to the Console with the password "+
				"in "+start.RootPasswordFilename+" and change it there",
		)
	}
	return errors.Wrap(err, "failed to reach the Core")
}
