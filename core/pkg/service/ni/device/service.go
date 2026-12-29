// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package device stores the NI devices, such as chassis modules and standalone USB or
// PCIe devices, with their statuses and port channels. The Driver reads them to run
// NI-DAQmx tasks.
package device

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/service"
)

// Service stores NI devices.
type Service struct {
	cfg     hardware.Config
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Device]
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
	migrations := append(
		slices.Clone(versions.Migrations),
		newSerialMigration(cfg.Status),
		gorp.DanglingMigration("v63_ni_device_dangling_channels"),
		cfg.Status.NewPendingMigration(
			"v63_ni_device_pending_status",
			resource.TypeNIDevice,
		),
	)
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Device]{
		DB:         cfg.DB,
		Name:       tableName,
		Migrations: migrations,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		// A channel delete rewrites the device outside any device write, so the service
		// sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, d *Device) error {
			s.state.Dispatcher().
				Attach(tx, d.Key, NewCreateAction(CreatePayload{Device: *d}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_ni_device_action_set",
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

// DropDangling removes from d each channel that does not exist in tx. It reports
// whether it removed one.
func (s *Service) DropDangling(
	ctx context.Context,
	tx gorp.Tx,
	d *Device,
) (bool, error) {
	return s.table.DropDangling(ctx, tx, d)
}

// FollowChassis moves each device in the chassis with key into the project proj in tx.
// Give it to the OnProjectSet of the chassis service. It returns a validation error
// when the chassis is in another project.
func (s *Service) FollowChassis(
	ctx context.Context,
	tx gorp.Tx,
	key chassis.Key,
	proj project.Key,
) error {
	var devices []Device
	if err := s.NewRetrieve().
		Where(And(MatchChassisList(key), Not(MatchProjects(proj)))).
		Entries(&devices).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.NewWriter(tx)
	return gorp.Derive(tx, func() error {
		for _, d := range devices {
			if err := w.Apply(ctx, d.Key, newSetAction("project", proj)); err != nil {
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

// Idempotency returns the idempotency index of NI devices.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NumberDuplicateNames gives a free name to each stored device whose name another
// device holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// handled returns the table of the records with the rule that gives them handles.
// On a clash, the name of the rack goes into the handle.
func (s *Service) handled() group.HandledTable[Key, *Device] {
	t := s.indexes.handled(s.table)
	t.SourceOf = handleSource
	t.OrderOf = func(d *Device) string {
		return hardware.HandleOrder(d.Rack, d.Alias)
	}
	return t
}

// FillHandles gives each stored device with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.handled().Fill(ctx, tx, nil)
}

// NewRetrieve opens a query over the stored devices.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
