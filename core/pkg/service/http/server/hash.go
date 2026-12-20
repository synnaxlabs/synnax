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
	"encoding/json/v2"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads: servers, and
// the certificates and secrets that they connect with.
func HashedTables() []string { return append(certificate.HashedTables(), tableName) }

// Hash writes to h how the Driver connects to the server with key, read through snap,
// with the certificates and secrets it connects with, so an edit to the connection
// changes the hash and any other edit, such as one to the health check, does not. It
// writes only that the server is absent when key is nil or no server has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	var stored []Server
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
	srv := stored[0]
	srv.Rack, srv.Name, srv.Status, srv.Group = 0, "", nil, nil
	srv.Reads, srv.Writes = nil, nil
	srv.HealthCheck = HealthCheck{}
	b, err := json.Marshal(srv, json.Deterministic(true))
	if err != nil {
		return err
	}
	h.Bytes(b)
	if err := s.cfg.Secret.Hash(ctx, snap, h, auth.Secrets(srv.Auth)...); err != nil {
		return err
	}
	return s.cfg.Certificate.Hash(ctx, snap, h, certificatesOf(&srv)...)
}
