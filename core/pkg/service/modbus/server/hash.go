// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h the connection and the request policy of the server with key, read
// through snap, so an edit to either changes the hash and any other edit does not. It
// writes only that the server is absent when key is nil or no server has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	_, err := s.table.HashEntry(ctx, snap, h, key, func(srv *Server) {
		srv.Rack, srv.Name, srv.Status, srv.Group = 0, "", nil, nil
		srv.Reads, srv.Writes = nil, nil
	})
	return err
}
