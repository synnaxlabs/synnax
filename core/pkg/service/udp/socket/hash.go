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
	"encoding/json/v2"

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
	var stored []Socket
	if key != nil {
		if err := s.NewRetrieve().
			Where(MatchKeys(*key)).
			SkipMissingKeys().
			Entries(&stored).
			Exec(ctx, snap); err != nil {
			return err
		}
	}
	h.Bool(len(stored) != 0)
	if len(stored) == 0 {
		return nil
	}
	sock := stored[0]
	sock.Rack, sock.Name, sock.Status, sock.Group = 0, "", nil, nil
	sock.Reads, sock.Writes = nil, nil
	b, err := json.Marshal(sock, json.Deterministic(true))
	if err != nil {
		return err
	}
	h.Bytes(b)
	return nil
}
