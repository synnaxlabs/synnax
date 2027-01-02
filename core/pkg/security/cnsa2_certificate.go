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
	"bytes"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"go.uber.org/zap"
)

// WarnCertificate implements Provider.
func (p *secureProvider) WarnCertificate(src cert.Source) {
	if p.KeyExchange != KeyExchangeCNSA2 {
		return
	}
	c, err := src.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		p.L.Warn(
			"failed to read the certificate of a listener, so the Core cannot check it "+
				"for CNSA 2.0 until a client connects",
			zap.Error(err),
		)
		return
	}
	p.warnNotMLDSA87(c)
}

// warnCertificates returns the GetCertificate of src, with a warning for each new chain
// that does not use only ML-DSA-87.
func (p *secureProvider) warnCertificates(
	src cert.Source,
) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	var last atomic.Pointer[tls.Certificate]
	return func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		c, err := src.GetCertificate(hello)
		if err == nil && !sameChain(last.Swap(c), c) {
			p.warnNotMLDSA87(c)
		}
		return c, err
	}
}

// sameChain reports whether a and b hold the same certificates. A source can return a
// new tls.Certificate for each handshake.
func sameChain(a, b *tls.Certificate) bool {
	return a == b ||
		a != nil && slices.EqualFunc(a.Certificate, b.Certificate, bytes.Equal)
}

// warnNotMLDSA87 logs a warning, once for each chain, when c does not use only
// ML-DSA-87.
func (p *secureProvider) warnNotMLDSA87(c *tls.Certificate) {
	chain := make([]*x509.Certificate, 0, len(c.Certificate))
	var unreadable []string
	for i, der := range c.Certificate {
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf(
				"the Core cannot read certificate %d of the chain (%s)", i+1, err,
			))
			continue
		}
		chain = append(chain, parsed)
	}
	problems := slices.Concat(notMLDSA87(chain), unreadable)
	if len(problems) == 0 {
		return
	}
	sum := sha256.Sum256(bytes.Join(c.Certificate, nil))
	if !p.certificates.add(string(sum[:])) {
		return
	}
	p.L.Warn(fmt.Sprintf(
		"CNSA 2.0 calls for ML-DSA-87 certificates, but %s. The Core still uses this "+
			"certificate. With --key-algorithm=%s, the Core can make a CA and a "+
			"certificate that use ML-DSA-87. Some clients, such as the Console on "+
			"macOS, refuse them, so check each client first. See "+
			"https://docs.synnaxlabs.com/reference/enterprise/tls#use-ml-dsa-certificates",
		strings.Join(problems, ", and "),
		cert.KeyAlgorithmMLDSA87,
	))
}

// notMLDSA87 returns a phrase for each certificate in chain whose key is not ML-DSA-87,
// and for each one that a CA outside chain signed with another algorithm.
func notMLDSA87(chain []*x509.Certificate) []string {
	var problems []string
	for _, c := range chain {
		if a := keyAlgorithmName(c); a != mldsa.MLDSA87().String() {
			problems = append(problems, certificateName(c)+" has the key algorithm "+a)
		}
		hasIssuer := slices.ContainsFunc(chain, func(ca *x509.Certificate) bool {
			return bytes.Equal(ca.RawSubject, c.RawIssuer)
		})
		if !hasIssuer && c.SignatureAlgorithm != x509.MLDSA87 {
			problems = append(problems, fmt.Sprintf(
				"the CA %q signed %s with %s",
				c.Issuer,
				certificateName(c),
				c.SignatureAlgorithm,
			))
		}
	}
	return problems
}

// certificateName names c by its subject and the first 8 digits of its fingerprint.
func certificateName(c *x509.Certificate) string {
	kind := "the certificate"
	if c.IsCA {
		kind = "the CA certificate"
	}
	return fmt.Sprintf("%s %q (%s)", kind, c.Subject, cert.Fingerprint(c)[:8])
}

func keyAlgorithmName(c *x509.Certificate) string {
	if k, ok := c.PublicKey.(*mldsa.PublicKey); ok {
		return k.Parameters().String()
	}
	if c.PublicKeyAlgorithm == x509.UnknownPublicKeyAlgorithm {
		return "unknown"
	}
	return c.PublicKeyAlgorithm.String()
}
