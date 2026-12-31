// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package retention stores retention rules, which tell the Core how long to keep the
// telemetry of a project, a channel folder, a channel, or the whole Core.
package retention

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB stores the rules.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals publishes changes to the rules.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Clock gives the time that the start of a rule counts from.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service stores retention rules. A rule goes when its target is deleted. Open the
// service after the project, group, channel, and label services.
type Service struct {
	closer    xio.MultiCloser
	clock     xtime.Clock
	table     *gorp.Table[Key, *Rule]
	indexes   indexes
	coverages *gorp.Table[Key, *Coverage]
	state     *actions.State[Key, Action]
}

// OpenService opens a retention service with the given configuration. If error is nil,
// the caller must close the service with Close.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		clock:   cfg.Clock,
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Rule]{
		DB:              cfg.DB,
		Name:            tableName,
		Indexes:         append(s.indexes.all(), newCoreIndex()),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if s.coverages, err = openCoverages(
		ctx, cfg.DB, cfg.Instrumentation,
	); !ok(err, s.coverages) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_retention_rule_action_set",
		s.table.Changes,
		s.state,
		ResourceID,
	); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// newCoreIndex returns the index that keeps at most one rule for the whole Core. The
// reference of a target compares only the rules that have one.
func newCoreIndex() *gorp.UniqueIndex[Key, *Rule, bool] {
	return gorp.NewUniqueIndex(
		"core",
		tableName+".core",
		func(r *Rule) (bool, bool) { return true, r.Target == nil },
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
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query for rules.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a Writer that creates, changes, and deletes rules in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx, dispatcher: s.state.Dispatcher()}
}
