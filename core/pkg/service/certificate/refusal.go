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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security"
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
// certificate that it cannot read, which the expiry check logs.
func (s *Service) Refused(
	ctx context.Context,
	snap gorp.Snapshot,
	fips bool,
) ([]Refusal, error) {
	var refused []Refusal
	add := func(name string, c *x509.Certificate) {
		if reason := security.CertificateRefusal(c, fips); reason != "" {
			refused = append(refused, Refusal{Name: name, Reason: reason})
		}
	}
	if s.cfg.CA != nil {
		cas, _ := s.cfg.CA.LoadCAs()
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
		return nil, err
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
	return refused, nil
}
