// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h which Driver connects to the controller with key, at which address
// and path, read through snap, so an edit to one of them changes the hash and any other
// edit does not. It writes only that the controller is absent when key is nil or no
// controller has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	_, err := s.table.HashEntry(ctx, snap, h, key, func(c *Controller) {
		c.Name, c.Handle, c.Status = "", "", nil
		c.Group, c.Project = nil, nil
	})
	return err
}
