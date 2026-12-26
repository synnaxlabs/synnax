// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/x/content"
)

// hashedTables returns the tables of the records that hashSlaves reads.
func hashedTables() []string {
	return slices.Concat(slave.HashedTables(), master.HashedTables())
}

// hashSlaves writes to h what a task reads from each slave with keys and from its
// master. The position of a slave counts only when the slave has no serial number,
// because the Driver finds any other slave wherever it is on the bus.
func (s *Service) hashSlaves(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	keys []slave.Key,
) error {
	for _, key := range lo.Uniq(keys) {
		sl, err := s.Slaves.Hash(ctx, snap, h, key)
		if err != nil {
			return err
		}
		var positioned []uuid.UUID
		if sl.Serial == 0 {
			positioned = []uuid.UUID{key}
		}
		if err := s.Masters.Hash(ctx, snap, h, sl.Master, positioned...); err != nil {
			return err
		}
	}
	return nil
}

// hashRead writes to h what the task of c reads from each slave that an enabled channel
// or a startup parameter of c names.
func (s *Service) hashRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
	h *content.Hash,
) error {
	keys := make([]slave.Key, 0, len(c.Channels)+len(c.StartupParameters))
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled && base.Device != nil {
			keys = append(keys, *base.Device)
		}
	}
	for _, p := range c.StartupParameters {
		if p.Device != nil {
			keys = append(keys, *p.Device)
		}
	}
	return s.hashSlaves(ctx, snap, h, keys)
}

// hashWrite writes to h what the task of c reads from each slave that an enabled
// channel of c names.
func (s *Service) hashWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
	h *content.Hash,
) error {
	keys := make([]slave.Key, 0, len(c.Channels))
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled && base.Device != nil {
			keys = append(keys, *base.Device)
		}
	}
	return s.hashSlaves(ctx, snap, h, keys)
}
