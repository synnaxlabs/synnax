// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h the alias of each device with keys, read through snap, so a rename
// in NI MAX changes the hash and any other edit does not. It writes a repeated key
// once.
// For a key that no device has, it writes only that the device is absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	keys ...Key,
) error {
	for _, key := range lo.Uniq(keys) {
		if _, err := s.table.HashEntry(ctx, snap, h, &key, func(d *Device) {
			*d = Device{Key: d.Key, Alias: d.Alias}
		}); err != nil {
			return err
		}
	}
	return nil
}
