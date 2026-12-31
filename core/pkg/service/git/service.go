// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package git keeps the Git repository of the Core, which holds the history of its
// configuration tree. The repository is bare. Its objects and refs are Gorp entries, so
// a backup, a restore, and the undo of an update cover the history too.
package git

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB stores the repository.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Clock gives the time of each commit.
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

// tables are the tables of the repository.
type tables struct {
	objects *gorp.Table[Hash, *Object]
	refs    *gorp.Table[string, *Ref]
}

// Service keeps one repository. It never deletes an object, so a stored hash stays
// readable after its branch moves.
type Service struct {
	tables
	clock  xtime.Clock
	closer xio.MultiCloser
}

// OpenService opens the repository in the configured DB. Close it after use.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{clock: cfg.Clock}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.objects, err = gorp.OpenTable(ctx, gorp.TableConfig[Hash, *Object]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.objects) {
		return nil, err
	}
	if s.refs, err = gorp.OpenTable(ctx, gorp.TableConfig[string, *Ref]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.refs) {
		return nil, err
	}
	return s, nil
}

// Close closes the service.
func (s *Service) Close() error { return s.closer.Close() }

// Observe returns an observable that notifies callers when a branch moves.
func (s *Service) Observe() observe.Observable[gorp.TxReader[string, *Ref]] {
	return s.refs.Observe()
}

// NewReader returns a Reader of the repository as snap holds it. For reads by hash
// alone, pass the DB: an object never changes, and a snapshot stops each write to the
// DB until it ends.
func (s *Service) NewReader(snap gorp.Snapshot) Reader {
	return Reader{snap: snap, tables: s.tables}
}

// NewWriter returns a Writer that runs on tx. Transactions run one at a time, so no
// other writer moves a branch until tx ends. Never pass the DB: each write would then
// be a transaction of its own, and two commits at once could lose one.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{Reader: s.NewReader(tx), tx: tx, clock: s.clock}
}
