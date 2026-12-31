// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h when the value or the filename of each secret with keys, read
// through snap, last changed, so a new value changes the hash and a rename does not. It
// never writes a value. For a key that no secret has, it writes only that the secret is
// absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	keys ...Key,
) error {
	for _, key := range keys {
		var secrets []Secret
		if err := s.NewRetrieve().
			Where(MatchKeys(key)).
			SkipMissingKeys().
			Entries(&secrets).
			Exec(ctx, snap); err != nil {
			return err
		}
		h.Len(len(secrets))
		for _, sec := range secrets {
			h.Uint(uint64(sec.Base().Updated))
		}
	}
	return nil
}
