// Copyright 2027 Synnax Labs, Inc.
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

// Hash writes to h which Driver connects to the server with key, how it connects, and
// its request policy, read through snap, so an edit to one of them changes the hash and
// any other edit does not. It writes only that the server is absent when key is nil or
// no server has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	_, err := s.table.HashEntry(ctx, snap, h, key, func(srv *Server) {
		srv.Name, srv.Handle, srv.Status = "", "", nil
		srv.Group, srv.Project = nil, nil
	})
	return err
}
