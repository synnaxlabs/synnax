// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package remote keeps which Git repository the Core follows, and fetches it.
package remote

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/pack"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	alamos.Instrumentation
	// DB stores the remote.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Git is the repository that a fetch writes to.
	//
	// [REQUIRED]
	Git *git.Service
	// Status stores whether the last fetch worked.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the credential of the remote.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of the remote.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack is the rack of the Core, whose secrets folder the Core reads.
	//
	// [REQUIRED]
	Rack rack.Key
	// Signals publishes the changes of the remote.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Interval is the time between two fetches.
	//
	// [OPTIONAL] - Defaults to 1 minute.
	Interval time.Duration
	// Silence is how long a fetch waits for the next byte of the host.
	//
	// [OPTIONAL] - Defaults to 30 seconds.
	Silence time.Duration
	// MaxDownload is the largest download that a fetch accepts.
	//
	// [OPTIONAL] - Defaults to 256 MB.
	MaxDownload telem.Size
	// MaxFile is the largest file of the repository that a fetch accepts.
	//
	// [OPTIONAL] - Defaults to 32 MB.
	MaxFile telem.Size
	// Now returns the current time.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// NewTicker returns a channel that delivers a tick on each interval and a function
	// that stops it.
	//
	// [OPTIONAL] - Defaults to a wrapper of time.NewTicker.
	NewTicker func(interval time.Duration) (ticks <-chan time.Time, stop func())
}

var (
	_                    config.Config[ServiceConfig] = ServiceConfig{}
	defaultServiceConfig                              = ServiceConfig{
		Interval:    time.Minute,
		Silence:     30 * time.Second,
		MaxDownload: 256 * telem.Megabyte,
		MaxFile:     32 * telem.Megabyte,
		Now:         telem.Now,
		NewTicker:   newTicker,
	}
)

func newTicker(interval time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(interval)
	return t.C, t.Stop
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Git = override.Nil(c.Git, other.Git)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Rack = override.Numeric(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Interval = override.Numeric(c.Interval, other.Interval)
	c.Silence = override.Numeric(c.Silence, other.Silence)
	c.MaxDownload = override.Numeric(c.MaxDownload, other.MaxDownload)
	c.MaxFile = override.Numeric(c.MaxFile, other.MaxFile)
	c.Now = override.Nil(c.Now, other.Now)
	c.NewTicker = override.Nil(c.NewTicker, other.NewTicker)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("git", c.Git)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NonZero("rack", c.Rack)
	v.Positive("interval", c.Interval)
	v.Positive("silence", c.Silence)
	v.Positive("max_download", c.MaxDownload)
	v.Positive("max_file", c.MaxFile)
	v.NotNil("now", c.Now)
	v.NotNil("new_ticker", c.NewTicker)
	return v.Error()
}

func (c ServiceConfig) limits() pack.Limits {
	return pack.Limits{Pack: c.MaxDownload, Object: c.MaxFile}
}

// Service stores the remote of the Core and fetches it.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Remote]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a Service. Close it after use. It fetches nothing until Run.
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
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Remote]{
		DB:      cfg.DB,
		Indexes: s.indexes.all(),
		References: append(
			s.indexes.references(),
			certificateReference(cfg.Certificate, cfg.Rack),
		),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_git_remote_action_set",
		s.table.Changes,
		s.state,
		ResourceID,
	); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// Close closes the service. Close is not safe to call concurrently with any other
// service methods.
func (s *Service) Close() error { return s.closer.Close() }

// NewWriter opens a writer that runs its operations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		git:        s.cfg.Git.NewWriter(tx),
		certs:      s.cfg.Certificate,
		table:      s.table,
		dispatcher: s.state.Dispatcher(),
	}
}

// Observe returns an observable that notifies callers of changes to the remote.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Remote]] {
	return s.table.Observe()
}

// Idempotency returns the idempotency index of Git remotes.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query over the stored remotes.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}
