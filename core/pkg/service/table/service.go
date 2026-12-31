// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package table stores the tables that the Console displays, and lets clients create,
// retrieve, and change them in the Core.
package table

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/table/versions"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a table service.
type ServiceConfig struct {
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB is the database that the table service will store tables in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals propagates table changes through the cluster. When nil, the service does
	// not broadcast action sequences and Gorp delete events are not published. Dispatch
	// still applies actions to local state.
	//
	// [OPTIONAL] - Defaults to nil, which disables signal broadcasting.
	Signals *signals.Provider
	// ImEx is the import/export registry the table service registers itself with as the
	// exporter for table resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Units returns the units of channels. An import of a file from before a unit on
	// a cell converted its number reads it, and so does Service.AdoptUnits.
	//
	// [OPTIONAL] - Defaults to no channel having a unit.
	Units vis.UnitsFunc
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Units = override.Nil(c.Units, other.Units)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("imex", c.ImEx)
	return v.Error()
}

// Service is the primary service for retrieving and modifying tables from Synnax.
type Service struct {
	cfg     ServiceConfig
	closer  io.MultiCloser
	table   *gorp.Table[Key, *Table]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService instantiates a new table service using the provided configurations. Each
// configuration will be used as an override for the previous configuration in the list.
// See ServiceConfig for the fields to set.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		state:   actions.NewState[Key, Action](cfg.DB),
		indexes: newIndexes(),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Table]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		Migrations: versions.Migrations,
		// A named color delete rewrites the table outside any table write, so the
		// service sends the table as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, t *Table) error {
			s.state.Dispatcher().
				Attach(tx, t.Key, NewCreateAction(CreatePayload{Table: *t}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.ImEx.RegisterImportExporter(s); !ok(err, nil) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
			Name:     "sy_table_set",
			Actions:  s.state,
			Resource: ResourceID,
			Table:    tableName,
		}); !ok(err, nil) {
			return nil, err
		}
		if err = cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Table]{
			Changes:     s.table.Changes,
			Resource:    ResourceID,
			SetDisabled: new(true),
		}); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// Close closes the table service and releases any resources.
func (s *Service) Close() error {
	return s.closer.Close()
}

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// NewWriter opens a new writer for creating, updating, and deleting tables in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		tbl:        s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		dispatcher: s.state.Dispatcher(),
	}
}

// NumberDuplicateNames gives a free name to each stored table whose name another one
// holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored table with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of tables.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new query build for retrieving tables from Synnax.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}

// MoveGroups moves the tables in groups into the project top, or makes them global when
// top is nil, in tx, after those groups move under top. It returns a validation error
// when one of the groups holds a table and top is neither.
func (s *Service) MoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	top *resource.ID,
) error {
	var moved []Table
	if err := s.NewRetrieve().
		Where(MatchGroups(groups...)).
		Entries(&moved).
		Exec(ctx, tx); err != nil || len(moved) == 0 {
		return err
	}
	p, err := project.TopParentProject(top, resource.TypeTable)
	if err != nil {
		return err
	}
	keys := lo.Map(moved, func(e Table, _ int) Key { return e.Key })
	return s.NewWriter(tx).setProject(ctx, p, keys...)
}
