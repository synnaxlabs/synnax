// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package slave stores the EtherCAT slaves on each master, with their statuses,
// synchronization modes, and PDO entries. EtherCAT tasks read and write the PDO entries
// of these slaves.
package slave

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/service"
)

// Service stores EtherCAT slaves.
type Service struct {
	cfg     hardware.Config
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Slave]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a Service. The service must be closed by calling Close.
func OpenService(ctx context.Context, cfgs ...hardware.Config) (s *Service, err error) {
	cfg, err := config.New(hardware.Config{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Slave]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		// A channel delete rewrites the slave outside any slave write, so the service
		// sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, sl *Slave) error {
			s.state.Dispatcher().
				Attach(tx, sl.Key, NewCreateAction(CreatePayload{Slave: *sl}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_ethercat_slave_action_set",
		s.table.Changes,
		s.state,
		ResourceID,
	); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// FollowMaster moves each slave of the master with key into the project proj in tx.
// Give it to the OnProjectSet of the master service. It returns a validation error when
// the master is in another project.
func (s *Service) FollowMaster(
	ctx context.Context,
	tx gorp.Tx,
	key master.Key,
	proj project.Key,
) error {
	var slaves []Slave
	if err := s.NewRetrieve().
		Where(And(MatchMasters(key), Not(MatchProjects(proj)))).
		Entries(&slaves).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	return gorp.Derive(tx, func() error {
		for _, sl := range slaves {
			if err := w.Apply(ctx, sl.Key, newSetProjectAction(proj)); err != nil {
				return err
			}
		}
		return nil
	})
}

// NewWriter opens a writer that runs its operations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		status:     s.cfg.Status.NewWriter(tx),
		statuses:   s.cfg.Status,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.handled(),
		dispatcher: s.state.Dispatcher(),
	}
}

// handled returns the table of the records with the rule that gives them handles.
// The handle of a slave starts with that of its master.
func (s *Service) handled() group.HandledTable[Key, *Slave] {
	t := s.indexes.handled(s.table)
	t.SourceOf = handleSource
	return t
}

// FillHandles gives each stored slave with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	places, err := busPlaces(ctx, tx)
	if err != nil {
		return err
	}
	t := s.handled()
	t.OrderOf = func(sl *Slave) string { return places[sl.Key] }
	return t.Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of EtherCAT slaves.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query over the stored slaves.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
