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
	"os"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// PEM is a certificate chain and its private key, as PEM.
type PEM struct {
	// Chain is the certificate chain, leaf first.
	Chain []byte
	// PrivateKey is the private key, or nil when the certificate has none.
	PrivateKey []byte
}

// Reveal returns the PEM of each certificate with the given keys, with no access check.
// It is for Core code that connects with a certificate itself, which must never send
// the private keys to a client. Reveal reads a file certificate of the Core's rack from
// its path, and its private key from the Core's secrets folder. It returns
// query.ErrNotFound when a certificate or the secret of its private key does not exist,
// and a validation error for a file certificate of another rack.
func (s *Service) Reveal(ctx context.Context, snap gorp.Snapshot, keys ...Key) (
	map[Key]PEM,
	error,
) {
	var certs []Certificate
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&certs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var privateKeys []secret.Key
	for _, c := range certs {
		if stored, ok := c.Variant.(StoredCertificate); ok && stored.PrivateKey != nil {
			privateKeys = append(privateKeys, *stored.PrivateKey)
		}
	}
	values, err := s.cfg.Secret.Reveal(ctx, snap, privateKeys...)
	if err != nil {
		return nil, err
	}
	pems := make(map[Key]PEM, len(certs))
	for _, c := range certs {
		p, err := s.reveal(c, values)
		if err != nil {
			return nil, errors.Wrapf(err, "read certificate %q", c.Base().Name)
		}
		pems[c.Base().Key] = p
	}
	return pems, nil
}

// reveal returns the PEM of c. values holds the private key of a stored certificate.
func (s *Service) reveal(c Certificate, values map[secret.Key][]byte) (PEM, error) {
	switch v := c.Variant.(type) {
	case StoredCertificate:
		p := PEM{Chain: []byte(v.Pem)}
		if v.PrivateKey != nil {
			p.PrivateKey = values[*v.PrivateKey]
		}
		return p, nil
	case FileCertificate:
		if v.Rack != s.cfg.Rack {
			return PEM{}, errors.Wrapf(
				validate.ErrValidation,
				"certificate is a file of rack %d, which the Core cannot read",
				v.Rack,
			)
		}
		chain, err := os.ReadFile(v.CertificatePath)
		if err != nil {
			return PEM{}, err
		}
		p := PEM{Chain: chain}
		if v.PrivateKeyFile != nil {
			if p.PrivateKey, err = s.cfg.Secret.ReadFile(*v.PrivateKeyFile); err != nil {
				return PEM{}, err
			}
		}
		return p, nil
	default:
		return PEM{}, errors.Newf("unknown certificate variant %T", v)
	}
}
