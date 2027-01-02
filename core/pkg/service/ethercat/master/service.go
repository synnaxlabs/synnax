// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package master stores the EtherCAT masters, each one a network interface and the bus
// behind it, with their statuses. The EtherCAT scanner fills in the identity of each
// master.
package master

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/service"
)

// Service stores EtherCAT masters.
type Service struct {
	cfg     hardware.Config
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Master]
	indexes indexes
	state   *actions.State[Key, Action]
	// onProjectSet is nil until OnProjectSet sets it.
	onProjectSet func(ctx context.Context, tx gorp.Tx, key Key, proj project.Key) error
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Master]{
		DB:              cfg.DB,
		Name:            tableName,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_ethercat_master_action_set",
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

// OnProjectSet sets the hook that runs in the transaction of each update that moves a
// master into a project, after the update, with the key of the master and the project.
// An error from the hook fails the update. Set it before the service serves writes.
func (s *Service) OnProjectSet(
	hook func(ctx context.Context, tx gorp.Tx, key Key, proj project.Key) error,
) {
	s.onProjectSet = hook
}

// NewWriter opens a writer that runs its operations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:           tx,
		status:       s.cfg.Status.NewWriter(tx),
		statuses:     s.cfg.Status,
		table:        s.table,
		named:        s.indexes.named(s.table),
		handled:      s.handled(),
		dispatcher:   s.state.Dispatcher(),
		onProjectSet: s.onProjectSet,
	}
}

// handled returns the table of the records with the rule that gives them handles.
// On a clash, the name of the rack goes into the handle.
func (s *Service) handled() group.HandledTable[Key, *Master] {
	t := s.indexes.handled(s.table)
	t.SourceOf = func(
		ctx context.Context,
		snap gorp.Snapshot,
		m *Master,
	) (group.HandleSource, error) {
		return hardware.HandleSource(ctx, snap, m.Rack, hardware.ScannedName(m.Name))
	}
	t.OrderOf = func(m *Master) string {
		return hardware.HandleOrder(m.Rack, "")
	}
	return t
}

// FillHandles gives each stored master with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.handled().Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of EtherCAT masters.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query over the stored masters.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
