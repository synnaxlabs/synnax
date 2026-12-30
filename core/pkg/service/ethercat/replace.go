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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Replace gives the slave stored under key the module of the slave stored under
// replacement and its place in the bus order of the master, then deletes the
// replacement. It fails as slave.Writer.Replace does.
func (s *Service) Replace(
	ctx context.Context,
	tx gorp.Tx,
	key, replacement slave.Key,
) error {
	if err := s.Slaves.NewWriter(tx).Replace(ctx, key, replacement); err != nil {
		return err
	}
	var sl slave.Slave
	if err := s.Slaves.NewRetrieve().
		Where(slave.MatchKeys(key)).
		Entry(&sl).
		Exec(ctx, tx); err != nil {
		return err
	}
	var m master.Master
	if err := s.Masters.NewRetrieve().
		Where(master.MatchKeys(sl.Master)).
		Entry(&m).
		Exec(ctx, tx); err != nil {
		return err
	}
	if !lo.Contains(m.Slaves, replacement) {
		return nil
	}
	order := lo.Replace(lo.Without(m.Slaves, key), replacement, key, 1)
	return s.Masters.NewWriter(tx).Apply(ctx, sl.Master, master.NewSetAction(
		master.SetPayload{Path: []string{"slaves"}, Value: order},
	))
}

// SlavesOnBus returns the IDs of the slaves on the bus of the slave stored under key,
// itself included, as seen by snap. It returns query.ErrNotFound when no slave has key.
func (s *Service) SlavesOnBus(
	ctx context.Context,
	snap gorp.Snapshot,
	key slave.Key,
) ([]resource.ID, error) {
	var sl slave.Slave
	if err := s.Slaves.NewRetrieve().
		Where(slave.MatchKeys(key)).
		Entry(&sl).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var slaves []slave.Slave
	if err := s.Slaves.NewRetrieve().
		Where(slave.MatchMasters(sl.Master)).
		Entries(&slaves).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(slaves, func(sl slave.Slave, _ int) resource.ID {
		return sl.ResourceID()
	}), nil
}
