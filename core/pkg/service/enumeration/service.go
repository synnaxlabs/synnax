// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package enumeration stores enumerations, which map exact values to named, colored
// states. A record that shows states refers to an enumeration by key.
package enumeration

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB stores the enumerations.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	return c
}

// Service stores enumerations.
type Service struct {
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Enumeration]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a Service and creates each built-in enumeration that is missing.
// When the error is nil, the caller must close the service.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Enumeration]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		Migrations: versions.Migrations,
		// A named color delete inlines the color into each entry that names it, which
		// no enumeration write does, so the service sends the enumeration as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, e *Enumeration) error {
			s.state.Dispatcher().
				Attach(tx, e.Key, NewCreateAction(CreatePayload{Enumeration: *e}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err := s.createBuiltins(ctx, cfg.DB); err != nil {
		return nil, err
	}
	return s, nil
}

// Close releases the resources of the service.
func (s *Service) Close() error { return s.closer.Close() }

// Changes returns the changes that c made to enumerations.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Enumeration] {
	return s.table.Changes(c)
}

// Actions returns the action batches that writers attach to their transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// Idempotency returns the idempotency index of enumerations.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query for enumerations.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a Writer that changes enumerations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		dispatcher: s.state.Dispatcher(),
	}
}

// NumberDuplicateNames gives a free name to each stored enumeration whose name another
// one holds at its place, and returns the renames. A built-in keeps its name.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx, builtinKeys()...)
}

// FillHandles gives each stored enumeration with no handle one from its name. A
// built-in chooses
// first.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, func(e *Enumeration) bool {
		return isBuiltin(e.Key)
	})
}

// DropDangling removes each reference of e whose target the Core does not hold, such as
// a named color of the Core that exported e.
func (s *Service) DropDangling(ctx context.Context, tx gorp.Tx, e *Enumeration) error {
	_, err := s.table.DropDangling(ctx, tx, e)
	return err
}

// Uses returns the ID of every record in snap that uses the enumeration with key, once
// each. Each one refuses the delete of the enumeration.
func (s *Service) Uses(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) ([]resource.ID, error) {
	return resource.Uses(ctx, snap, s.table, key)
}
