// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads.
func HashedTables() []string { return []string{tableName} }

// Hash writes to h how the Driver connects to the socket with key, read through snap,
// so an edit to the connection changes the hash and any other edit does not. It writes
// only that the socket is absent when key is nil or no socket has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	_, err := s.table.HashEntry(ctx, snap, h, key, func(sock *Socket) {
		sock.Rack, sock.Name, sock.Status, sock.Group = 0, "", nil, nil
		sock.Reads, sock.Writes = nil, nil
	})
	return err
}
