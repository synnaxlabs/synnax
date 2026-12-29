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
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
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

// TasksOnBus returns the keys of the tasks that use a slave on the bus of the slave
// stored under key, as seen by snap. It returns query.ErrNotFound when no slave has
// key.
func (s *Service) TasksOnBus(
	ctx context.Context,
	snap gorp.Snapshot,
	key slave.Key,
) ([]task.Key, error) {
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
	var (
		holders = config.NewHolders()
		tasks   []resource.ID
	)
	for _, on := range slaves {
		users, err := s.Slaves.Uses(ctx, snap, on.Key)
		if err != nil {
			return nil, err
		}
		for _, id := range users {
			target := gorp.Target{Table: string(id.Type), Key: id.Key}
			if t, ok := holders.TaskOf(target); ok {
				tasks = append(tasks, t)
			}
		}
	}
	return task.KeysFromResourceIDs(lo.Uniq(tasks))
}
