// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h the network interface of the master with key, and the position on
// its bus of each slave in positioned, read through snap. An edit to one of them
// changes the hash, and any other edit does not. It writes only that the master is
// absent when no master has key.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key Key,
	positioned ...uuid.UUID,
) error {
	var order []uuid.UUID
	if _, err := s.table.HashEntry(ctx, snap, h, &key, func(m *Master) {
		order = m.Slaves
		*m = Master{Interface: m.Interface}
	}); err != nil {
		return err
	}
	for _, slave := range positioned {
		h.Len(slices.Index(order, slave) + 1)
	}
	return nil
}
