// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/content"
)

// HashedTables returns the tables of the records that Service.Hash reads: cameras, and
// the certificates and secrets that they connect with.
func HashedTables() []string { return append(certificate.HashedTables(), tableName) }

// Hash writes to h the settings that a task connects to the camera with key with, and
// the binding of the stream at path. A nil key or a missing camera hashes as absent.
func (s *Service) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	key *Key,
	path string,
) error {
	c, err := s.table.HashEntry(ctx, snap, h, key, func(c *Camera) {
		c.Name, c.Status, c.Group = "", nil, nil
		var bound []Read
		for _, r := range c.Reads {
			if r.Path == path {
				bound = append(bound, r)
			}
		}
		c.Reads = bound
	})
	if err != nil || c == nil {
		return err
	}
	if err := s.cfg.Secret.Hash(ctx, snap, h, secretsOf(c)...); err != nil {
		return err
	}
	return s.cfg.Certificate.Hash(ctx, snap, h, certificatesOf(c)...)
}

// secretsOf returns the password of c, if it has one.
func secretsOf(c *Camera) []secret.Key {
	auth, ok := c.Auth.Variant.(UsernameAuth)
	if !ok || auth.Password == nil {
		return nil
	}
	return []secret.Key{*auth.Password}
}

// certificatesOf returns the certificates of the TLS settings of c, if it uses TLS.
func certificatesOf(c *Camera) []certificate.Key {
	t, ok := c.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return tls.Certificates(t.TLS)
}
