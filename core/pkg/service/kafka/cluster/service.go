// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cluster stores the Kafka clusters that Kafka tasks connect to.
package cluster

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/service"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig = hardware.EndpointConfig

// Service stores Kafka clusters.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Cluster]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a Service. The service must be closed by calling Close.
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Cluster]{
		DB:         cfg.DB,
		Name:       tableName,
		Indexes:    s.indexes.all(),
		References: s.indexes.references(),
		// The delete of a folder rewrites the cluster outside any cluster write, so the
		// service sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, c *Cluster) error {
			s.state.Dispatcher().
				Attach(tx, c.Key, NewCreateAction(CreatePayload{Cluster: *c}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_kafka_cluster_action_set",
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

// NewWriter opens a writer that runs its operations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		status:     s.cfg.Status.NewWriter(tx),
		statuses:   s.cfg.Status,
		certs:      s.cfg.Certificate,
		racks:      s.cfg.Rack,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.handled(),
		dispatcher: s.state.Dispatcher(),
	}
}

// handled returns the table of the records with the rule that gives them handles.
// An upgrade fills them in the order of what each one connects to.
func (s *Service) handled() group.HandledTable[Key, *Cluster] {
	t := s.indexes.handled(s.table)
	t.OrderOf = func(c *Cluster) string {
		var place string
		if len(c.Brokers) > 0 {
			place = hardware.AddressText(c.Brokers[0])
		}
		return hardware.HandleOrder(c.Rack, place)
	}
	return t
}

// FillHandles gives each stored cluster with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.handled().Fill(ctx, tx, nil)
}

// Observe returns an observable that notifies callers of changes to clusters.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Cluster]] {
	return s.table.Observe()
}

// Idempotency returns the idempotency index of Kafka clusters.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query over the stored clusters.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
