// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// secureProvider implements the Provider interface for a Core that serves TLS.
type secureProvider struct {
	loader   *cert.Loader
	tls      *tls.Certificate
	certPool *x509.CertPool
	// refused holds the remote hosts that the provider refused.
	refused onceSet
	// classical holds each remote host and classical group that connected.
	classical onceSet
	// future holds each remote host and reason that the next release will refuse.
	future onceSet
	ProviderConfig
}

// maxOnceKeys bounds the memory of an onceSet. When the set is full, it starts again
// empty, so a key can get a second warning.
const maxOnceKeys = 1024

// onceSet holds the keys that the provider logged a warning for.
type onceSet struct {
	mu   sync.Mutex
	keys set.Set[string]
}

// add adds key and reports whether the set did not hold it.
func (o *onceSet) add(key string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.keys.Contains(key) {
		return false
	}
	if o.keys == nil || len(o.keys) >= maxOnceKeys {
		o.keys = set.New[string]()
	}
	o.keys.Add(key)
	return true
}

func newSecureProvider(cfg ProviderConfig) (Provider, error) {
	if cfg.KeyExchange == KeyExchangeCNSA2 {
		if err := restrictCipherSuites(); err != nil {
			return nil, err
		}
	}
	l, err := cert.NewLoader(cfg.LoaderConfig)
	if err != nil {
		return nil, err
	}
	p := &secureProvider{ProviderConfig: cfg, loader: l, certPool: x509.NewCertPool()}
	cas, err := l.LoadCAs()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, ca := range cas {
		p.certPool.AddCert(ca)
	}
	p.tls, err = l.LoadNodeTLS()
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (p *secureProvider) TLSConfigFor(src cert.Source) *tls.Config {
	return p.baseTLSConfig(src.GetCertificate)
}

func (p *secureProvider) VerifyCertHost(src cert.Source, host string) (err error) {
	defer func() { err = errors.Mark(err, cert.ErrInvalid) }()
	leaf, _, err := chainOf(src)
	if err != nil {
		return err
	}
	return leaf.VerifyHostname(host)
}

func (p *secureProvider) VerifyCertTrustAnchors(src cert.Source) (err error) {
	defer func() { err = errors.Mark(err, cert.ErrInvalid) }()
	leaf, intermediates, err := chainOf(src)
	if err != nil {
		return err
	}
	anchors, err := p.loader.TrustAnchorsPEM()
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(anchors) {
		return errors.New("no trust anchors could be parsed")
	}
	_, err = leaf.Verify(x509.VerifyOptions{Roots: pool, Intermediates: intermediates})
	return err
}

// chainOf returns src's leaf certificate and the intermediates it presents alongside.
func chainOf(src cert.Source) (*x509.Certificate, *x509.CertPool, error) {
	c, err := src.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		return nil, nil, err
	}
	leaf, err := cert.Leaf(c)
	if err != nil {
		return nil, nil, err
	}
	intermediates := x509.NewCertPool()
	for _, der := range c.Certificate[1:] {
		ic, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, nil, err
		}
		intermediates.AddCert(ic)
	}
	return leaf, intermediates, nil
}

func (p *secureProvider) baseTLSConfig(
	getCert func(*tls.ClientHelloInfo) (*tls.Certificate, error),
) *tls.Config {
	cfg := &tls.Config{
		GetCertificate:       getCert,
		RootCAs:              p.certPool,
		ClientAuth:           tls.NoClientCert,
		ClientCAs:            p.certPool,
		GetClientCertificate: p.getClientCert,
		MinVersion:           tls.VersionTLS13,
		NextProtos:           []string{"h2", "http/1.1"},
		CurvePreferences:     p.KeyExchange.groups(),
	}
	cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if !p.warnRefused(hello) {
			p.warnFutureRefusal(hello)
		}
		connCfg := cfg.Clone()
		connCfg.VerifyConnection = func(state tls.ConnectionState) error {
			p.logHandshake(hello.Conn, state)
			return nil
		}
		return connCfg, nil
	}
	return cfg
}

// warnRefused logs a warning, once for each remote host, when a client offers none of
// the key exchange groups that the mode accepts, or in cnsa2 does not offer the
// TLS_AES_256_GCM_SHA384 cipher suite. crypto/tls then fails the handshake. It reports
// whether the mode refuses the client.
func (p *secureProvider) warnRefused(hello *tls.ClientHelloInfo) bool {
	groups := p.KeyExchange.groups()
	if groups == nil {
		return false
	}
	if !slices.ContainsFunc(hello.SupportedCurves, func(c tls.CurveID) bool {
		return slices.Contains(groups, c)
	}) {
		p.warnRefusedOnce(hello.Conn, fmt.Sprintf(
			"refused a TLS client that offers none of the key exchange groups "+
				"that --key-exchange=%s needs (%s). Update the client runtime, "+
				"or start the Core with a different --key-exchange (%s)",
			p.KeyExchange,
			groupNames(groups),
			KeyExchangeModes,
		))
		return true
	}
	if p.KeyExchange == KeyExchangeCNSA2 &&
		!slices.Contains(hello.CipherSuites, cnsa2Suite) {
		p.warnRefusedOnce(hello.Conn, fmt.Sprintf(
			"refused a TLS client that does not offer the %s cipher suite that "+
				"--key-exchange=%s needs. Update the cipher suites of the client, "+
				"or start the Core with a different --key-exchange (%s)",
			tls.CipherSuiteName(cnsa2Suite),
			p.KeyExchange,
			KeyExchangeModes,
		))
		return true
	}
	return false
}

// warnFutureRefusal logs a warning, once for each remote host and reason, when the
// next release will refuse a client that this release accepts.
func (p *secureProvider) warnFutureRefusal(hello *tls.ClientHelloInfo) {
	reason := helloRefusal(hello)
	if reason == "" {
		return
	}
	host := remoteHost(hello.Conn)
	if p.future.add(host + " " + reason) {
		p.L.Warn(
			"the next release will refuse this TLS client, because "+reason+
				". Update the client runtime to one that offers P-256 or an "+
				"ML-KEM group, and AES-GCM",
			zap.String("remote_host", host),
		)
	}
}

// warnRefusedOnce logs msg once for each remote host of conn.
func (p *secureProvider) warnRefusedOnce(conn net.Conn, msg string) {
	host := remoteHost(conn)
	if p.refused.add(host) {
		p.L.Warn(msg, zap.String("remote_host", host))
	}
}

// classicalMsg is the warning for a client that connects with a classical key exchange
// group.
const classicalMsg = "a TLS client connected with a classical key exchange group, " +
	"which a quantum computer can break. Update the client runtime to one that " +
	"offers an ML-KEM group. To refuse classical clients, start the Core with " +
	"--key-exchange=hybrid"

// logHandshake logs the key exchange group and the cipher suite of a finished
// handshake. It logs a classical group as a warning, once for each remote host and
// group, and an ML-KEM group at the debug level.
func (p *secureProvider) logHandshake(conn net.Conn, state tls.ConnectionState) {
	if !isClassical(state.CurveID) {
		if p.L == nil || !p.L.Zap().Core().Enabled(zap.DebugLevel) {
			return
		}
		p.L.Debug(
			"a TLS client connected",
			zap.String("remote_host", remoteHost(conn)),
			zap.String("group", state.CurveID.String()),
			zap.String("cipher_suite", tls.CipherSuiteName(state.CipherSuite)),
		)
		return
	}
	host := remoteHost(conn)
	group := state.CurveID.String()
	if p.classical.add(host + " " + group) {
		p.L.Warn(
			classicalMsg,
			zap.String("remote_host", host),
			zap.String("group", group),
			zap.String("cipher_suite", tls.CipherSuiteName(state.CipherSuite)),
		)
	}
}

// remoteHost returns the host of the remote address of conn, or "unknown".
func remoteHost(conn net.Conn) string {
	if conn == nil {
		return "unknown"
	}
	host := conn.RemoteAddr().String()
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return host
}

func (p *secureProvider) getClientCert(
	*tls.CertificateRequestInfo,
) (*tls.Certificate, error) {
	return p.tls, nil
}
