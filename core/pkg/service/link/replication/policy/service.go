// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package policy holds what a person wants this Core to keep of the linked Cores, and
// brings it to each of them, which make the copies.
package policy

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

const goneTableName = "replication_policy_gone"

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	alamos.Instrumentation
	// DB stores the policies.
	//
	// [REQUIRED]
	DB *gorp.DB
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// Link reaches the linked Cores.
	//
	// [REQUIRED]
	Link *link.Service
	// Status shows how far the policies are on each linked Core.
	//
	// [REQUIRED]
	Status *status.Service
	// Clock tells the time of a save, and ends each wait.
	//
	// [OPTIONAL] - Defaults to the clock of this computer.
	Clock xtime.Clock
}

var (
	_ config.Config[ServiceConfig] = ServiceConfig{}

	defaultServiceConfig = ServiceConfig{Clock: xtime.Real}
)

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.Link = override.Nil(c.Link, other.Link)
	c.Status = override.Nil(c.Status, other.Status)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.NotNil("link", c.Link)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service stores the policies, and brings them to the linked Cores while it runs.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Policy]
	gone    *gorp.Table[Key, *Gone]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a policy service with the given configuration. If error is nil, the
// caller must close the service with Close.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(defaultServiceConfig, cfgs...)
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Policy]{
		DB:              cfg.DB,
		Name:            tableName,
		Indexes:         s.indexes.all(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if s.gone, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Gone]{
		DB:              cfg.DB,
		Name:            goneTableName,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.gone) {
		return nil, err
	}
	return s, nil
}

// Close releases the resources of the service.
func (s *Service) Close() error { return s.closer.Close() }

// Changes returns the changes that c made to policies.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Policy] {
	return s.table.Changes(c)
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// Idempotency returns the idempotency index of policies.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] {
	return s.table.Idempotency()
}

// NewRetrieve opens a query for policies.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a Writer that creates, changes, and deletes policies in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx, dispatcher: s.state.Dispatcher()}
}
