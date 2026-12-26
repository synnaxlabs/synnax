// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"context"
	"crypto/x509"
	"io/fs"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/x/errors"
)

// Refusal is a certificate that the next release refuses.
type Refusal struct {
	// Name names the certificate.
	Name string
	// Reason is why the next release refuses it.
	Reason string
}

// Refused returns each certificate that the next release refuses, with fips or
// without: each CA and listener certificate of the Core, and the leaf of each stored
// certificate. It skips file certificates, which only their rack can read, and each
// listener or stored certificate that it cannot read, which the expiry check logs. A
// CA file that it cannot read does not stop the other checks: Refused returns what it
// found and the error.
func (s *Service) Refused(
	ctx context.Context,
	snap gorp.Snapshot,
	fips bool,
) ([]Refusal, error) {
	var (
		refused []Refusal
		caErr   error
	)
	add := func(name string, c *x509.Certificate) {
		if reason := security.CertificateRefusal(c, fips); reason != "" {
			refused = append(refused, Refusal{Name: name, Reason: reason})
		}
	}
	if s.cfg.CA != nil {
		cas, err := s.cfg.CA.LoadCAs()
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			caErr = errors.Wrap(err, "read the CA certificates")
		}
		for _, ca := range cas {
			add("CA certificate "+newDetails(ca).Sha256[:8], ca)
		}
	}
	for _, l := range s.cfg.Listeners {
		if chain, err := readChain(l.Source); err == nil {
			add("certificate of "+string(l.Address), chain[0])
		}
	}
	var certs []Certificate
	if err := s.NewRetrieve().Entries(&certs).Exec(ctx, snap); err != nil {
		return refused, errors.Join(caErr, err)
	}
	for _, c := range certs {
		stored, ok := c.Variant.(StoredCertificate)
		if !ok {
			continue
		}
		if _, leaf, err := parseChain(stored.Pem); err == nil {
			add("stored certificate "+stored.Name, leaf)
		}
	}
	return refused, caErr
}
