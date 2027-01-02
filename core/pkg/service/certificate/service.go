// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package certificate stores the certificates that devices use to secure connections,
// with their private keys. It reads certificate details and reports expiry as statuses.
package certificate

import (
	"context"
	"runtime/pprof"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Listener is a listener of the Core and the source of the certificate it presents.
type Listener struct {
	// Address is the address that the listener binds.
	Address address.Address
	// Source gives the certificate that the listener presents.
	Source cert.Source
}

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB stores certificates.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Secret stores the private key of each certificate that has one.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Status holds the expiry status of each certificate.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes changes to certificates.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// HostKey is the key of the node that runs the Service. It keys the statuses of the
	// certificates that the node presents, which stay out of the store.
	//
	// [REQUIRED]
	HostKey node.Key
	// CA reads the CA certificates of the Core. The Service reports the expiry of each
	// one, and of none when the Core has no CA file.
	//
	// [OPTIONAL] - Nil in insecure mode.
	CA *cert.Loader
	// Listeners are the listeners of the Core that serve TLS. The Service reports the
	// expiry of the certificate that each one presents.
	//
	// [OPTIONAL] - Empty in insecure mode.
	Listeners []Listener
	// Now returns the current time.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// ExpiryCheckInterval is how often the Service updates the expiry status of every
	// certificate.
	//
	// [OPTIONAL] - Defaults to one hour.
	ExpiryCheckInterval telem.TimeSpan
	// Rack is the Core's own rack. Each file certificate stored before file
	// certificates named a rack moves to it.
	//
	// [REQUIRED]
	Rack rack.Key
}

var (
	_ config.Config[ServiceConfig] = ServiceConfig{}
	// DefaultServiceConfig is the default configuration for opening a Service.
	DefaultServiceConfig = ServiceConfig{
		ExpiryCheckInterval: telem.Hour,
		Now:                 telem.Now,
	}
)

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Status = override.Nil(c.Status, other.Status)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.HostKey = override.Numeric(c.HostKey, other.HostKey)
	c.CA = override.Nil(c.CA, other.CA)
	c.Listeners = override.Slice(c.Listeners, other.Listeners)
	c.Now = override.Nil(c.Now, other.Now)
	c.ExpiryCheckInterval = override.Numeric(
		c.ExpiryCheckInterval,
		other.ExpiryCheckInterval,
	)
	c.Rack = override.Numeric(c.Rack, other.Rack)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("secret", c.Secret)
	v.NotNil("status", c.Status)
	v.NonZero("host_key", c.HostKey)
	v.NotNil("now", c.Now)
	v.Positive("expiry_check_interval", c.ExpiryCheckInterval)
	v.NonZero("rack", c.Rack)
	return v.Error()
}

// Service stores certificates, reads their details, and reports their expiry as
// statuses.
type Service struct {
	table   *gorp.Table[Key, *Certificate]
	state   *actions.State[Key, Action]
	indexes indexes
	closer  xio.MultiCloser
	cfg     ServiceConfig
	// failures keeps a certificate that stays unreadable from filling the log.
	failures readFailures
	// guard orders Run against Close.
	guard lifetime.Guard
}

// OpenService opens a Service with the given configuration. While Run runs, the Service
// updates the expiry status of every certificate, and of each certificate that the node
// presents. If the error is nil, the Service must be closed with Close after use.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	s = &Service{
		indexes:  newIndexes(),
		failures: readFailures{last: make(map[Key]readFailure)},
	}
	if s.cfg, err = config.New(DefaultServiceConfig, cfgs...); err != nil {
		return nil, err
	}
	s.state = actions.NewState[Key, Action](s.cfg.DB)
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Certificate]{
		DB:              s.cfg.DB,
		Name:            tableName,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Migrations:      versions.NewMigrations(s.cfg.Rack),
		Instrumentation: s.cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	ok(nil, xio.NoFailCloserFunc(s.cfg.DB.Observe().OnChange(s.followCommit)))
	if s.cfg.Signals != nil {
		if err = s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Certificate]{
			Changes:  s.table.Changes,
			Resource: ResourceID,
		}); !ok(err, nil) {
			return nil, err
		}
		if err = s.cfg.Signals.PublishActions(ctx, signals.ActionConfig[Key, Action]{
			Name:     "sy_certificate_action_set",
			Actions:  s.state,
			Resource: ResourceID,
		}); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// Run updates the expiry statuses when it starts and on each ExpiryCheckInterval until
// ctx ends, then returns nil. A second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	pprof.Do(ctx, pprof.Labels("routine", "expiry"), s.checkExpiry)
	return nil
}

func (s *Service) checkExpiry(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.ExpiryCheckInterval.Duration())
	defer ticker.Stop()
	for {
		// An error from a stop in the middle of a check is not a failure.
		if err := s.writeExpiry(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error("failed to update certificate expiry", zap.Error(err))
		}
		if err := s.writeOwnExpiry(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error(
				"failed to update the expiry of the Core's certificates",
				zap.Error(err),
			)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Close releases the resources of the Service. Call it after Run returns: while Run
// runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	return s.closer.Close()
}

// Changes returns the changes that the commit c made to certificates.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Certificate] {
	return s.table.Changes(c)
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// NewWriter opens a Writer that creates, changes, and deletes certificates in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		named:      s.indexes.named(s.table),
		handled:    s.indexes.handled(s.table),
		secrets:    s.cfg.Secret,
		keys:       s.cfg.Secret.NewWriter(tx).WithRenameIfTaken(true),
		statuses:   s.cfg.Status.NewWriter(tx),
		now:        s.cfg.Now,
		dispatcher: s.state.Dispatcher(),
	}
}

// NumberDuplicateNames gives a free name to each stored certificate whose name another
// one holds at its place, and returns the renames.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	return s.indexes.named(s.table).NumberDuplicates(ctx, tx)
}

// FillHandles gives each stored certificate with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	return s.indexes.handled(s.table).Fill(ctx, tx, nil)
}

// Idempotency returns the idempotency index of certificates.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// Observe returns an observable that notifies on each committed change to the stored
// certificates.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Certificate]] {
	return s.table.Observe()
}

// NewRetrieve opens a query that retrieves certificates.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}
