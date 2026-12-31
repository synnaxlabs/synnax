// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package replication stores what this Core keeps a copy of on the Cores that it is
// linked to: the rules that name the channels, and what holds for each other Core as a
// whole.
package replication

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	alamos.Instrumentation
	// DB stores the rules and the destinations.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel holds the channels to copy.
	//
	// [REQUIRED]
	Channel *channel.Service
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// MetricsFolder returns the key of the folder of the metrics of this Core, which no
	// rule copies. The service first calls it when a rule is saved or resolved.
	//
	// [REQUIRED]
	MetricsFolder func() group.Key
	// IsMetric reports whether a channel of this Core, in any folder, holds one of its
	// metrics. The service first calls it when it calls MetricsFolder.
	//
	// [REQUIRED]
	IsMetric func(channel.Channel) bool
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.MetricsFolder = override.Nil(c.MetricsFolder, other.MetricsFolder)
	c.IsMetric = override.Nil(c.IsMetric, other.IsMetric)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.NotNil("metrics_folder", c.MetricsFolder)
	v.NotNil("is_metric", c.IsMetric)
	return v.Error()
}

// Service stores replication rules and destinations. Both go with their link, and a
// rule also goes with its target. Open the service after the project, group, channel,
// and link services.
type Service struct {
	cfg          ServiceConfig
	closer       xio.MultiCloser
	table        *gorp.Table[Key, *Rule]
	indexes      indexes
	destinations *gorp.Table[link.Key, *Destination]
	state        *actions.State[Key, Action]
}

// OpenService opens a replication service with the given configuration. If error is
// nil,
// the caller must close the service with Close.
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Rule]{
		DB:              cfg.DB,
		Name:            tableName,
		LinksAnyOwner:   true,
		Indexes:         append(s.indexes.all(), newPlaceIndex()),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if s.destinations, err = openDestinations(
		ctx, cfg.DB, cfg.Instrumentation,
	); !ok(err, s.destinations) {
		return nil, err
	}
	return s, nil
}

// place is what a rule covers. The zero target stands for the whole Core.
type place struct {
	link   link.Key
	target resource.ID
}

// newPlaceIndex returns the index that keeps at most one rule for each target of a
// link.
func newPlaceIndex() *gorp.UniqueIndex[Key, *Rule, place] {
	return gorp.NewUniqueIndex(
		"place",
		tableName+".place",
		func(r *Rule) (place, bool) {
			p := place{link: r.Link}
			if r.Target != nil {
				p.target = *r.Target
			}
			return p, true
		},
	)
}

// Close releases the resources of the service.
func (s *Service) Close() error { return s.closer.Close() }

// Changes returns the changes that c made to rules.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Rule] {
	return s.table.Changes(c)
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// Idempotency returns the idempotency index of rules.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] {
	return s.table.Idempotency()
}

// NewRetrieve opens a query for rules.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a Writer that creates, changes, and deletes rules, and sets
// destinations, in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx, dispatcher: s.state.Dispatcher()}
}
