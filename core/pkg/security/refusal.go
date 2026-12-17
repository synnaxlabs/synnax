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
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"slices"
)

// MinRSABits is the smallest RSA key that the next release accepts in both modes.
const MinRSABits = 2048

// fipsCurves are the ECDSA curves that the Go Cryptographic Module accepts in FIPS
// mode.
var fipsCurves = []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()}

// CertificateRefusal returns why the next release refuses c, or "" when it accepts c.
// Both modes refuse an RSA key under MinRSABits. With fips, it also refuses an ECDSA
// key on a curve other than P-256, P-384, or P-521, and a key that is not RSA, ECDSA,
// Ed25519, or ML-DSA.
func CertificateRefusal(c *x509.Certificate, fips bool) string {
	switch k := c.PublicKey.(type) {
	case *rsa.PublicKey:
		if bits := k.N.BitLen(); bits < MinRSABits {
			return fmt.Sprintf("its RSA key has %d bits, under %d", bits, MinRSABits)
		}
	case *ecdsa.PublicKey:
		if fips && !slices.Contains(fipsCurves, k.Curve) {
			return fmt.Sprintf(
				"FIPS mode does not accept its ECDSA curve %s",
				k.Curve.Params().Name,
			)
		}
	case ed25519.PublicKey, *mldsa.PublicKey:
	default:
		if fips {
			return fmt.Sprintf(
				"FIPS mode does not accept its %s key",
				c.PublicKeyAlgorithm,
			)
		}
	}
	return ""
}

// fipsGroups are the key exchange groups that the next release accepts in both modes.
var fipsGroups = []tls.CurveID{
	tls.X25519MLKEM768,
	tls.SecP256r1MLKEM768,
	tls.SecP384r1MLKEM1024,
	tls.MLKEM1024,
	tls.CurveP256,
	tls.CurveP384,
	tls.CurveP521,
}

// aesSuites are the TLS 1.3 cipher suites that the next release accepts in both modes.
var aesSuites = []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_AES_256_GCM_SHA384}

// helloRefusal returns why the next release refuses a client that sends hello, or ""
// when it accepts the client.
func helloRefusal(hello *tls.ClientHelloInfo) string {
	if slices.Contains(hello.SupportedCurves, tls.X25519) &&
		!slices.ContainsFunc(hello.SupportedCurves, func(c tls.CurveID) bool {
			return slices.Contains(fipsGroups, c)
		}) {
		return "the client offers X25519 as its only key exchange group"
	}
	if slices.Contains(hello.CipherSuites, tls.TLS_CHACHA20_POLY1305_SHA256) &&
		!slices.ContainsFunc(hello.CipherSuites, func(s uint16) bool {
			return slices.Contains(aesSuites, s)
		}) {
		return "the client offers ChaCha20 as its only TLS 1.3 cipher suite"
	}
	return ""
}
