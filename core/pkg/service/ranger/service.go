// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ranger stores ranges: user-defined regions of time that label and categorize
// data.
package ranger

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the ranger.Service.
type ServiceConfig struct {
	// DB is the underlying database that the service will use to store Ranges.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Group is used by a migration that folds legacy range groups into parent ranges.
	//
	// [REQUIRED]
	Group *group.Service
	// Signals publishes a signal when a range is created, updated, or deleted.
	//
	// [OPTIONAL] - Defaults to nil.
	Signals *signals.Provider
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("group", c.Group)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Group = override.Nil(c.Group, other.Group)
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Service creates, retrieves, edits, and deletes ranges, and reports their changes.
type Service struct {
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Range]
	indexes indexes
	state   *actions.State[Key, Action]
	cfg     ServiceConfig
}

// OpenService opens a new ranger.Service with the provided configuration. If error is
// nil, the service is ready for use and must be closed by calling Close to prevent
// resource leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Range]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		// A range is not part of the configuration, so it can use the color of any
		// project and record the commit of each one.
		LinksAnyOwner: true,
		Migrations: versions.NewMigrations(versions.MigrationsConfig{
			Group:           cfg.Group,
			Instrumentation: cfg.Instrumentation,
		}),
		// Range keys are random, so no later range takes the key of a deleted one.
		Issued: func(k Key) bool { return k != uuid.Nil() },
		// A label or named color delete, or a retarget, rewrites the range outside any
		// range write, so the service sends it as a create. Clients keep their own
		// labels and configuration on a create, so the labels follow as a set. A client
		// that did not hold the range now holds it with no configuration, so the last
		// action makes it read the range again.
		OnRewrite: func(_ context.Context, tx gorp.Tx, r *Range) error {
			acts := []Action{
				NewCreateAction(CreatePayload{Range: announced(*r)}),
				labelsAction(r.Labels),
			}
			if r.Configuration != nil {
				acts = append(
					acts,
					NewConfigurationAttachedAction(ConfigurationAttachedPayload{}),
				)
			}
			s.state.Dispatcher().Attach(tx, r.Key, acts...)
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if cfg.Signals == nil {
		return s, nil
	}
	if err = cfg.Signals.PublishTable(
		ctx,
		signals.TableConfig[Key, *Range]{
			Changes:  s.table.Changes,
			Resource: ResourceID,
			MarshalSet: func(r *Range) ([]byte, error) {
				a := announced(*r)
				return signals.MarshalJSON[Key, *Range](&a)
			},
		},
	); !ok(err, nil) {
		return nil, err
	}
	if err = cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
		Name:     "sy_range_action_set",
		Actions:  s.state,
		Resource: ResourceID,
	}); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// announced returns r without its configuration. A broadcast reaches each subject that
// can retrieve the range, but the configuration names the folders of projects that a
// subject may not see. A client gets the configuration from a read.
func announced(r Range) Range {
	r.Configuration = nil
	return r
}

// OnAction calls handler with each action batch that a transaction attaches, after the
// transaction commits. handler runs as a reader of gorp.DB.Observe does, so it must not
// commit on its own goroutine. The returned Disconnect removes the handler.
func (s *Service) OnAction(
	handler func(context.Context, actions.Scoped[Key, Action]),
) observe.Disconnect {
	return s.state.OnChange(handler)
}

// Changes returns the changes that c made to ranges.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Range] {
	return s.table.Changes(c)
}

// Close releases the resources held by the service. Close is not safe to call
// concurrently with any other Service method, Writers and Retrieves included.
func (s *Service) Close() error { return s.closer.Close() }

// NewWriter opens a new Writer to create, update, and delete ranges in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		dispatcher: s.state.Dispatcher(),
	}
}

// Idempotency returns the idempotency index of ranges.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new Retrieve query to fetch ranges from the database.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
		now:     telem.Now(),
	}
}

// Derive fills the fields of ranges that the Core derives on read and does not store,
// reading the ranges nested in each one through snap. A range has children when visible
// accepts the key of a range nested in it. visible must not read ranges.
func (s *Service) Derive(
	ctx context.Context,
	snap gorp.Snapshot,
	ranges []Range,
	visible func(Key) bool,
) error {
	keys := make([]Key, len(ranges))
	for i, r := range ranges {
		keys[i] = r.Key
	}
	parents, err := s.indexes.parent.Referenced(ctx, snap, visible, keys...)
	if err != nil {
		return err
	}
	for i := range ranges {
		ranges[i].HasChildren = parents.Contains(ranges[i].Key)
	}
	return nil
}
