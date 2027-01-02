// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"time"
)

// caYears is how long a new CA is valid. Each person who trusts a Core trusts its CA,
// and a new one makes them do it again, so it lasts as long as the Core.
const caYears = 20

// nodeLifetime is how long a new node certificate is valid. Apple devices refuse one
// that is valid for more than 825 days.
const nodeLifetime = 365 * 24 * time.Hour

// RenewBefore is how long before its end the Core replaces a certificate that it signed
// for itself. It is longer than the time in which the Core warns that a certificate
// expires.
const RenewBefore = 60 * 24 * time.Hour

// nodeSubject marks a certificate that the Core signed for itself.
var nodeSubject = pkix.Name{CommonName: "Synnax Node"}

// newBasex509 returns the common fields of a certificate that is valid from the day
// before now, for a client whose clock is behind.
func newBasex509(now time.Time) (*x509.Certificate, error) {
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	return &x509.Certificate{
		SerialNumber: sn,
		Subject:      pkix.Name{CommonName: "Synnax CA"},
		NotBefore:    now.Add(-24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyAgreement | x509.KeyUsageDigitalSignature,
	}, nil
}

// signatureAlgorithm returns the algorithm to sign a certificate with, which depends on
// the signing key, not on the key of the certificate. CNSA 1.0 asks for SHA-384 with
// RSA, and Go defaults to SHA-256. For any other key it returns zero, since Go already
// picks the algorithm that matches the curve or parameter set.
func signatureAlgorithm(key crypto.PrivateKey) x509.SignatureAlgorithm {
	if _, ok := key.(*rsa.PrivateKey); ok {
		return x509.SHA384WithRSA
	}
	return x509.UnknownSignatureAlgorithm
}
