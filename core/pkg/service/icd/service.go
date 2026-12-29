// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening an ICD Service.
type ServiceConfig struct {
	// DB is the database the service stores ICDs in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// ImEx is the import/export registry the service registers itself with.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Enumeration holds the enumerations that ICD fields link. An enumeration cannot be
	// deleted while an ICD links it.
	//
	// [REQUIRED]
	Enumeration *enumeration.Service
	// Scale holds the scales that the read bindings of tasks use.
	//
	// [REQUIRED]
	Scale *scale.Service
	// Signals publishes the actions that edit ICDs on sy_icd_action_set and ICD deletes
	// on sy_icd_delete.
	//
	// [OPTIONAL] - Defaults to nil.
	Signals *signals.Provider
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Enumeration = override.Nil(c.Enumeration, other.Enumeration)
	c.Scale = override.Nil(c.Scale, other.Scale)
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("imex", c.ImEx)
	v.NotNil("enumeration", c.Enumeration)
	v.NotNil("scale", c.Scale)
	return v.Error()
}

// Service creates, edits, retrieves, and deletes ICDs.
type Service struct {
	table        *gorp.Table[Key, *ICD]
	indexes      indexes
	state        *actions.State[Key, Action]
	enumerations *enumeration.Service
	scales       *scale.Service
	ins          alamos.Instrumentation
	closer       xio.MultiCloser
}

// OpenService opens a Service with the provided configuration. The service must be
// closed by calling Close.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		indexes:      newIndexes(),
		state:        actions.NewState[Key, Action](cfg.DB),
		enumerations: cfg.Enumeration,
		scales:       cfg.Scale,
		ins:          cfg.Instrumentation,
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *ICD]{
		DB:      cfg.DB,
		Name:    tableName,
		Indexes: s.indexes.all(),
		References: append(
			s.indexes.references(),
			newEnumerationReference(cfg.Enumeration),
		),
		OnTargetSet: map[string]func(context.Context, gorp.Tx, *ICD) error{
			"enumeration": s.dropRemovedWords(cfg.Enumeration),
		},
		// An enumeration replace rewrites the ICD outside any ICD write, so the service
		// sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, ic *ICD) error {
			s.state.Dispatcher().
				Attach(tx, ic.Key, NewCreateAction(CreatePayload{ICD: *ic}))
			return nil
		},
		Migrations: versions.NewMigrations(versions.MigrationsConfig{
			Intern: func(tx gorp.Tx) v1.Intern {
				return cfg.Enumeration.NewWriter(tx).NewInterner().Intern
			},
		}),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.ImEx.RegisterImportExporter(s); !ok(err, nil) {
		return nil, err
	}
	if cfg.Signals == nil {
		return s, nil
	}
	if err = cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
		Name:     "sy_icd_action_set",
		Actions:  s.state,
		Resource: ResourceID,
		Table:    tableName,
	}); !ok(err, nil) {
		return nil, err
	}
	if err = cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *ICD]{
		Changes:     s.table.Changes,
		Resource:    ResourceID,
		SetDisabled: new(true),
	}); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// Close releases the resources held by the service. Close is not safe to call
// concurrently with any other service method.
func (s *Service) Close() error { return s.closer.Close() }

// Scales returns the service of the scales that the read bindings of tasks use.
func (s *Service) Scales() *scale.Service { return s.scales }

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// NewWriter opens a Writer that creates, edits, and deletes ICDs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		dispatcher: s.state.Dispatcher(),
	}
}

// NumberDuplicateNames gives a free name to each stored ICD whose name another one
// holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored ICD with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of ICDs.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query for ICDs.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}
