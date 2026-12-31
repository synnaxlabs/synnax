// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package schematic stores the schematics that the Console draws, and lets clients
// create, retrieve, and change them in the Core.
package schematic

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	symbolv5 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/vis"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a schematic service.
type ServiceConfig struct {
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB is the database that the schematic service will store schematics in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Group creates and manages symbol groups.
	//
	// [REQUIRED]
	Group *group.Service
	// Signals propagates schematic and symbol changes through the cluster.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// ImEx is the import/export registry the schematic service registers itself with as
	// the exporter for schematic resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Enumeration holds the enumerations that symbol states show.
	//
	// [REQUIRED]
	Enumeration *enumeration.Service
	// Units returns the units of channels. An import of a file from before a unit on
	// a symbol converted its number reads it, and so does Service.AdoptUnits.
	//
	// [OPTIONAL] - Defaults to no channel having a unit.
	Units vis.UnitsFunc
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Group = override.Nil(c.Group, other.Group)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Enumeration = override.Nil(c.Enumeration, other.Enumeration)
	c.Units = override.Nil(c.Units, other.Units)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("group", c.Group)
	v.NotNil("imex", c.ImEx)
	v.NotNil("enumeration", c.Enumeration)
	return v.Error()
}

// Service is the primary service for retrieving and modifying schematics from Synnax.
type Service struct {
	cfg      ServiceConfig
	Symbol   *symbol.Service
	builtins map[string]symbol.Builtin
	lines    map[EdgeConfigType]symbol.Builtin
	outlines set.Set[string]
	closer   io.MultiCloser
	table    *gorp.Table[Key, *Schematic]
	indexes  indexes
	state    *actions.State[Key, Action]
}

// OpenService instantiates a new schematic service using the provided configurations.
// Each configuration will be used as an override for the previous configuration in the
// list. See ServiceConfig for the fields to set.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		state:   actions.NewState[Key, Action](cfg.DB),
		indexes: newIndexes(),
		builtins: lo.KeyBy(
			symbol.Builtins(),
			func(b symbol.Builtin) string { return b.Name },
		),
		lines: lo.KeyBy(
			Lines(),
			func(b symbol.Builtin) EdgeConfigType { return EdgeConfigType(b.Name) },
		),
		outlines: set.New(symbol.Outlines()...),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	// The schematic upgrade reads and writes symbols, so their chain runs first.
	if s.Symbol, err = symbol.OpenService(ctx, symbol.ServiceConfig{
		Instrumentation: cfg.Child("symbol"),
		DB:              cfg.DB,
		Group:           cfg.Group,
		Signals:         cfg.Signals,
		ImEx:            cfg.ImEx,
		Enumeration:     cfg.Enumeration,
		RemoveOrphans:   s.removeOrphans,
	}); !ok(err, s.Symbol) {
		return nil, err
	}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Schematic]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		Migrations: versions.NewMigrations(versions.MigrationsConfig{
			Intern: func(tx gorp.Tx) symbolv5.Intern {
				return cfg.Enumeration.NewWriter(tx).NewInterner().Intern
			},
		}),
		Instrumentation: cfg.Instrumentation,
		// An enumeration retarget or a named color delete rewrites the schematic
		// outside any schematic write, so the service sends the schematic as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, sch *Schematic) error {
			s.state.Dispatcher().
				Attach(tx, sch.Key, NewCreateAction(CreatePayload{Schematic: *sch}))
			return nil
		},
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.ImEx.RegisterImportExporter(s); !ok(err, nil) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = s.publish(ctx); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// publish publishes the actions and the deletes of the schematics.
func (s *Service) publish(ctx context.Context) error {
	if err := s.cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
		Name:     "sy_schematic_set",
		Actions:  s.state,
		Resource: ResourceID,
		Table:    tableName,
	}); err != nil {
		return err
	}
	return s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Schematic]{
		Changes:     s.table.Changes,
		Resource:    ResourceID,
		SetDisabled: new(true),
	})
}

// Close closes the schematic service and releases any resources that it may have
// acquired.
func (s *Service) Close() error { return s.closer.Close() }

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// NewWriter opens a new writer for creating, updating, and deleting schematics in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		symbols:    s.Symbol,
		builtins:   s.builtins,
		lines:      s.lines,
		outlines:   s.outlines,
		dispatcher: s.state.Dispatcher(),
	}
}

// NumberDuplicateNames gives a free name to each stored schematic whose name another
// one holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored schematic with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of schematics.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new query build for retrieving schematics from Synnax.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}

// MoveGroups moves the schematics in groups into the project top, or makes them global
// when top is nil, in tx, after those groups move under top. It returns a validation
// error when one of the groups holds a schematic and top is neither.
func (s *Service) MoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	top *resource.ID,
) error {
	var moved []Schematic
	if err := s.NewRetrieve().
		Where(MatchGroups(groups...)).
		Entries(&moved).
		Exec(ctx, tx); err != nil || len(moved) == 0 {
		return err
	}
	p, err := project.TopParentProject(top, resource.TypeSchematic)
	if err != nil {
		return err
	}
	keys := lo.Map(moved, func(e Schematic, _ int) Key { return e.Key })
	return s.NewWriter(tx).setProject(ctx, p, keys...)
}
