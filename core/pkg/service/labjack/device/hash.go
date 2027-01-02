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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h the serial number and model of the device with key, read through
// snap, so a replaced device changes the hash and a rename does not. When no device has
// key, it writes only that the device is absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key Key,
) error {
	_, err := s.table.HashEntry(ctx, snap, h, &key, func(d *Device) {
		*d = Device{Key: d.Key, Serial: d.Serial, Model: d.Model}
	})
	return err
}
