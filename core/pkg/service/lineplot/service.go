// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package lineplot stores the line plots that the Console displays, and lets clients
// create, retrieve, and change them in the Core.
package lineplot

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a line plot service.
type ServiceConfig struct {
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB is the database that the line plot service will store line plots in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals is the cluster signals provider. When set, every successful
	// Writer.Apply broadcasts an actions.Scoped onto the sy_lineplot_set channel, and
	// deletes flow through sy_lineplot_delete.
	//
	// [OPTIONAL] - Defaults to nil, which disables signal broadcasting.
	Signals *signals.Provider
	// ImEx is the import/export registry the line plot service registers itself with as
	// the exporter for line plot resources during OpenService.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Color holds the series colors that a writer gives to lines and rules with no
	// color.
	//
	// [REQUIRED]
	Color *color.Service
	// Ranger holds the ranges whose own colors a writer gives to range references with
	// no color.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Channel holds the channels whose data types the x1 kind of each line plot
	// matches.
	//
	// [REQUIRED]
	Channel *channel.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Color = override.Nil(c.Color, other.Color)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Channel = override.Nil(c.Channel, other.Channel)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("imex", c.ImEx)
	v.NotNil("color", c.Color)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("channel", c.Channel)
	return v.Error()
}

// Service is the primary service for retrieving and modifying line plots from Synnax.
type Service struct {
	cfg     ServiceConfig
	closer  io.MultiCloser
	table   *gorp.Table[Key, *LinePlot]
	indexes indexes
	// channels finds the line plots that use a channel.
	channels *gorp.KeyReference[Key, *LinePlot, channel.Key]
	state    *actions.State[Key, Action]
}

// OpenService instantiates a new line plot service using the provided configurations.
// Each configuration will be used as an override for the previous configuration in the
// list. See ServiceConfig for the fields to set.
// The caller runs Writer.SyncAllKinds once after the service opens, so the x1 kind of
// each stored plot matches its channel.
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
	s.channels = s.channelsReference()
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *LinePlot]{
		DB:      cfg.DB,
		Name:    tableName,
		Indexes: s.indexes.all(),
		References: append(
			s.indexes.references(),
			s.channels,
		),
		Migrations: newMigrations(),
		// A named color delete, or a retarget, rewrites the line plot outside any line
		// plot write, so the service sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, p *LinePlot) error {
			s.state.Dispatcher().
				Attach(tx, p.Key, NewCreateAction(CreatePayload{LinePlot: *p}))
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
			Name:     "sy_lineplot_set",
			Actions:  s.state,
			Resource: ResourceID,
			Table:    tableName,
		}); !ok(err, nil) {
			return nil, err
		}
		if err = cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *LinePlot]{
			Changes:     s.table.Changes,
			Resource:    ResourceID,
			SetDisabled: new(true),
		}); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// Close closes the line plot service and releases any resources that it may
// have acquired.
func (s *Service) Close() error { return s.closer.Close() }

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// NewWriter opens a new writer for creating, updating, and deleting line plots in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		dispatcher: s.state.Dispatcher(),
		color:      s.cfg.Color,
		ranger:     s.cfg.Ranger,
		channel:    s.cfg.Channel,
	}
}

// NumberDuplicateNames gives a free name to each stored line plot whose name another
// one holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored line plot with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of line plots.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new query builder for retrieving line plots from Synnax.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}

// MoveGroups moves the line plots in groups into the project top, or makes them global
// when top is nil, in tx, after those groups move under top. It returns a validation
// error when one of the groups holds a line plot and top is neither.
func (s *Service) MoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	top *resource.ID,
) error {
	var moved []LinePlot
	if err := s.NewRetrieve().
		Where(MatchGroups(groups...)).
		Entries(&moved).
		Exec(ctx, tx); err != nil || len(moved) == 0 {
		return err
	}
	p, err := project.TopParentProject(top, resource.TypeLineplot)
	if err != nil {
		return err
	}
	keys := lo.Map(moved, func(e LinePlot, _ int) Key { return e.Key })
	return s.NewWriter(tx).setProject(ctx, p, keys...)
}
