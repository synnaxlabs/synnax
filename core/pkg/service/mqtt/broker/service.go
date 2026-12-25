// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package broker stores the MQTT brokers that MQTT tasks connect to.
package broker

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database brokers are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores each broker's status.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the password of each broker.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each broker.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack holds the racks that connect to brokers.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Signals publishes sy_mqtt_broker_set, sy_mqtt_broker_delete, and
	// sy_mqtt_broker_action_set.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("rack", c.Rack)
	return v.Error()
}

// Service stores MQTT brokers.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Broker]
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Broker]{
		DB:      cfg.DB,
		Name:    tableName,
		Indexes: s.indexes.all(),
		References: append(
			s.indexes.references(),
			passwordReference(cfg.Secret),
			certificateReference(cfg.Certificate),
		),
		// A channel delete rewrites the broker outside any broker write, so the service
		// sends it as a create.
		OnRewrite: func(_ context.Context, tx gorp.Tx, b *Broker) error {
			s.state.Dispatcher().
				Attach(tx, b.Key, NewCreateAction(CreatePayload{Broker: *b}))
			return nil
		},
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = cfg.Signals.PublishTable(
			ctx,
			signals.TableConfig[Key, *Broker]{
				Changes:  s.table.Changes,
				Resource: ResourceID,
			},
		); !ok(err, nil) {
			return nil, err
		}
		if err = cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
			Name:     "sy_mqtt_broker_action_set",
			Actions:  s.state,
			Resource: ResourceID,
		}); !ok(err, nil) {
			return nil, err
		}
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
		dispatcher: s.state.Dispatcher(),
	}
}

// Idempotency returns the idempotency index of MQTT brokers.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// Observe returns an observable that publishes each committed change to the stored
// brokers.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Broker]] {
	return s.table.Observe()
}

// NewRetrieve opens a query over the stored brokers.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}
