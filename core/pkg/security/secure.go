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
	"os"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/errors"
)

// secureProvider implements the Provider interface for a Core that serves TLS.
type secureProvider struct {
	loader   *cert.Loader
	tls      *tls.Certificate
	certPool *x509.CertPool
	ProviderConfig
}

func newSecureProvider(cfg ProviderConfig) (Provider, error) {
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

func (p *secureProvider) VerifyCertForDriver(src cert.Source) error {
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
	chains, err := leaf.Verify(
		x509.VerifyOptions{Roots: pool, Intermediates: intermediates},
	)
	if err != nil {
		return err
	}
	for _, c := range chains[0] {
		if usesMLDSA(c) {
			return errors.Newf(
				"certificate %q uses ML-DSA, which the embedded Driver cannot verify",
				c.Subject.CommonName,
			)
		}
	}
	return nil
}

func usesMLDSA(c *x509.Certificate) bool {
	return c.PublicKeyAlgorithm == x509.MLDSA ||
		c.SignatureAlgorithm == x509.MLDSA44 ||
		c.SignatureAlgorithm == x509.MLDSA65 ||
		c.SignatureAlgorithm == x509.MLDSA87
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
	return &tls.Config{
		GetCertificate:       getCert,
		RootCAs:              p.certPool,
		ClientAuth:           tls.NoClientCert,
		ClientCAs:            p.certPool,
		GetClientCertificate: p.getClientCert,
		MinVersion:           tls.VersionTLS13,
		NextProtos:           []string{"http/1.1", "h2"},
	}
}

func (p *secureProvider) getClientCert(
	*tls.CertificateRequestInfo,
) (*tls.Certificate, error) {
	return p.tls, nil
}
