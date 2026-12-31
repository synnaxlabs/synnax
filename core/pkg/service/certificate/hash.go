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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads: certificates,
// and the secrets that hold their private keys.
func HashedTables() []string { return append(secret.HashedTables(), tableName) }

// Hash writes to h the chain of each certificate with keys, read through snap, and when
// its private key last changed, so a new chain or private key changes the hash and a
// rename does not. A file certificate writes neither, because its paths never change
// and the Core learns of a change to its files only after a Driver reads them. For a
// key that no certificate has, it writes only that the certificate is absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	keys ...Key,
) error {
	for _, key := range keys {
		var certs []Certificate
		if err := s.NewRetrieve().
			Where(MatchKeys(key)).
			SkipMissingKeys().
			Entries(&certs).
			Exec(ctx, snap); err != nil {
			return err
		}
		h.Len(len(certs))
		for _, c := range certs {
			stored, ok := c.Variant.(StoredCertificate)
			if !ok {
				continue
			}
			h.String(stored.Pem)
			if stored.PrivateKey == nil {
				continue
			}
			if err := s.cfg.Secret.Hash(ctx, snap, h, *stored.PrivateKey); err != nil {
				return err
			}
		}
	}
	return nil
}
