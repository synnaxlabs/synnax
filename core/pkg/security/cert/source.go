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
	"crypto/tls"
	"crypto/x509"

	"github.com/synnaxlabs/x/errors"
)

// ErrInvalid is returned when a certificate that the Core needs is not usable: its
// files are missing or damaged, its key does not match, it does not cover the host, or
// no trusted CA signed it.
var ErrInvalid = errors.New("invalid certificate")

// Source resolves the certificate a listener presents during a TLS handshake. It
// matches the crypto/tls GetCertificate callback, so a Source plugs directly into a
// listener's tls.Config. Each source strategy lives in its own package and is
// constructed with only the inputs that strategy needs; there is no shared source
// configuration.
type Source interface {
	// GetCertificate returns the certificate for the given handshake.
	GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error)
}

// Reloader is a Source that keeps its last certificate while a changed one does not
// load.
type Reloader interface {
	Source
	// ReloadError returns why the last GetCertificate call did not load the changed
	// certificate, or nil when the Source presents the newest one.
	ReloadError() error
}

// Leaf returns the parsed leaf certificate of c. It returns an error if c holds no
// certificate.
func Leaf(c *tls.Certificate) (*x509.Certificate, error) {
	if c.Leaf != nil {
		return c.Leaf, nil
	}
	if len(c.Certificate) == 0 {
		return nil, errors.New("certificate chain is empty")
	}
	return x509.ParseCertificate(c.Certificate[0])
}
