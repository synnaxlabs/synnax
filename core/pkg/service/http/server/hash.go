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
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads: servers, and
// the certificates and secrets that they connect with.
func HashedTables() []string { return append(certificate.HashedTables(), tableName) }

// Hash writes to h which Driver connects to the server with key, and how, read through
// snap, with the certificates and secrets it connects with, so an edit to the
// connection changes the hash and any other edit, such as one to the health check, does
// not. It writes only that the server is absent when key is nil or no server has it.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
) error {
	srv, err := s.table.HashEntry(ctx, snap, h, key, func(srv *Server) {
		srv.Name, srv.Handle, srv.Status = "", "", nil
		srv.Group, srv.Project = nil, nil
		srv.HealthCheck = HealthCheck{}
	})
	if err != nil || srv == nil {
		return err
	}
	if err := s.cfg.Secret.Hash(ctx, snap, h, auth.Secrets(srv.Auth)...); err != nil {
		return err
	}
	return s.cfg.Certificate.Hash(ctx, snap, h, certificatesOf(srv)...)
}

// certificatesOf returns the keys of the certificates that s connects with.
func certificatesOf(s *Server) []certificate.Key {
	t, ok := s.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return tls.Certificates(t.TLS)
}
