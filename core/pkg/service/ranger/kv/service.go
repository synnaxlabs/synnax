// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package kv implements a service for managing key-value pairs on ranges.
package kv

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/kv/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the kv.Service.
type ServiceConfig struct {
	// DB is the database that stores the key-value pairs.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals publishes changes to the key-value pairs.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Instrumentation is used for logging, tracing, and metrics.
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
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Service is the main entry point for managing key-value pairs on ranges.
type Service struct {
	closer  xio.MultiCloser
	cfg     ServiceConfig
	table   *gorp.Table[string, *Pair]
	indexes indexes
	state   *actions.State[string, Action]
}

// OpenService opens a new kv.Service with the provided configuration.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		indexes: newIndexes(),
		state:   actions.NewState[string, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[string, *Pair]{
		DB:              cfg.DB,
		References:      s.indexes.references(),
		Migrations:      versions.Migrations,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = cfg.Signals.PublishTable(ctx, signals.TableConfig[string, *Pair]{
			Changes:    s.table.Changes,
			Resource:   rangeOf,
			SetKey:     signals.UnmarshalEntryKey[string, *Pair],
			SetName:    "sy_range_kv_set",
			DeleteName: "sy_range_kv_delete",
		}); !ok(err, nil) {
			return nil, err
		}
		if err = cfg.Signals.PublishActions(ctx, signals.ActionConfig[string, Action]{
			Name:     "sy_range_kv_action_set",
			Actions:  s.state,
			Resource: rangeOf,
		}); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// Close closes the service and releases any resources.
func (s *Service) Close() error { return s.closer.Close() }

// rangeOf returns the range that owns the pair with the given Gorp key.
func rangeOf(key string) resource.ID {
	return resource.ID{Type: resource.TypeRange, Key: Pair{}.GorpKeyRange(key)}
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[string, Action] { return s.state }

// NewWriter opens a new Writer to create, change, and delete key-value pairs.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{tx: tx, table: s.table, dispatcher: s.state.Dispatcher()}
}

// NewReader opens a new Reader to retrieve key-value pairs.
func (s *Service) NewReader(snap gorp.Snapshot) Reader {
	return Reader{snap: snap, table: s.table}
}
