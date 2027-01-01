// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package chassis stores the NI chassis that hold NI device modules, with their
// statuses. The NI scanner fills in the hardware identity of each chassis.
package chassis

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/service"
)

// Service stores NI chassis.
type Service struct {
	cfg     hardware.Config
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Chassis]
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
	pending := cfg.Status.NewPendingMigration(
		"v63_ni_chassis_pending_status",
		resource.TypeNIChassis,
	)
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Chassis]{
		DB:   cfg.DB,
		Name: tableName,
		Migrations: []gorp.Migration{
			v1.Migration, pending, v1.NewNameMigration(cfg.Status),
		},
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_ni_chassis_action_set",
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
// chassis into a project, after the update, with the key of the chassis and the
// project. An error from the hook fails the update. Set it before the service serves
// writes.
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

// Idempotency returns the idempotency index of NI chassis.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NumberDuplicateNames gives a free name to each stored chassis whose name another
// device holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// handled returns the table of the records with the rule that gives them handles.
// On a clash, the name of the rack goes into the handle.
func (s *Service) handled() group.HandledTable[Key, *Chassis] {
	t := s.indexes.handled(s.table)
	t.SourceOf = HandleSource
	t.OrderOf = func(c *Chassis) string {
		return hardware.HandleOrder(c.Rack, c.Alias)
	}
	return t
}

// FillHandles gives each stored chassis with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.handled().Fill(ctx, tx, nil)
}

// NewRetrieve opens a query over the stored chassis.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
