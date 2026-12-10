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
	refused  refusedHosts
	ProviderConfig
}

// maxRefusedHosts bounds the memory that refusedHosts uses. When the set is full, it
// starts again empty, so a host can get a second warning.
const maxRefusedHosts = 1024

// refusedHosts holds the remote hosts that the provider warned about.
type refusedHosts struct {
	mu    sync.Mutex
	hosts set.Set[string]
}

// add adds host and reports whether the set did not hold it.
func (r *refusedHosts) add(host string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hosts.Contains(host) {
		return false
	}
	if r.hosts == nil || len(r.hosts) >= maxRefusedHosts {
		r.hosts = set.New[string]()
	}
	r.hosts.Add(host)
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

func (p *secureProvider) VerifyCertHost(src cert.Source, host string) error {
	leaf, _, err := chainOf(src)
	if err != nil {
		return err
	}
	return leaf.VerifyHostname(host)
}

func (p *secureProvider) VerifyCertTrustAnchors(src cert.Source) error {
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
		NextProtos:           []string{"http/1.1", "h2"},
	}
	if groups := p.KeyExchange.groups(); groups != nil {
		cfg.CurvePreferences = groups
		cfg.GetConfigForClient = p.warnRefused
	}
	return cfg
}

// warnRefused logs a warning, once for each remote host, when a client offers none of
// the key exchange groups that the mode accepts, or in cnsa2 does not offer the
// TLS_AES_256_GCM_SHA384 cipher suite. crypto/tls then fails the handshake. It returns
// a nil config, so the handshake uses the listener's config.
func (p *secureProvider) warnRefused(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	groups := p.KeyExchange.groups()
	if !slices.ContainsFunc(hello.SupportedCurves, func(c tls.CurveID) bool {
		return slices.Contains(groups, c)
	}) {
		p.warn(hello, fmt.Sprintf(
			"refused a TLS client that offers none of the key exchange groups "+
				"that --key-exchange=%s needs (%s). Update the client runtime, "+
				"or start the Core with a different --key-exchange (%s)",
			p.KeyExchange,
			groupNames(groups),
			KeyExchangeModes,
		))
	} else if p.KeyExchange == KeyExchangeCNSA2 &&
		!slices.Contains(hello.CipherSuites, cnsa2Suite) {
		p.warn(hello, fmt.Sprintf(
			"refused a TLS client that does not offer the %s cipher suite that "+
				"--key-exchange=%s needs. Update the cipher suites of the client, "+
				"or start the Core with a different --key-exchange (%s)",
			tls.CipherSuiteName(cnsa2Suite),
			p.KeyExchange,
			KeyExchangeModes,
		))
	}
	return nil, nil
}

// warn logs msg once for each remote host of hello.
func (p *secureProvider) warn(hello *tls.ClientHelloInfo, msg string) {
	host := "unknown"
	if hello.Conn != nil {
		host = hello.Conn.RemoteAddr().String()
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	if p.refused.add(host) {
		p.L.Warn(msg, zap.String("remote_host", host))
	}
}

func (p *secureProvider) getClientCert(
	*tls.CertificateRequestInfo,
) (*tls.Certificate, error) {
	return p.tls, nil
}
