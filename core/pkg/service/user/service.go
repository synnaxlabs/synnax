// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package user provides the user management for the Synnax cluster. user includes a
// service for managing users, a writer for creating and updating users, and a reader
// for reading users. Authentication is done separately by the method packages under
// package auth, and authorization by package access.
package user

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/user/versions"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a user.Service.
type ServiceConfig struct {
	// DB is the underlying database that the service will use to store Users.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals propagates user changes through Synnax signal channels.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Instrumentation for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements [config.Config].
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Validate implements [config.Config].
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	return v.Error()
}

// A Service is how [User]s are managed in the Synnax cluster.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *User]
	indexes indexes
	state   *actions.State[Key, Action]
}

// OpenService opens a new [Service] with the given context and configurations.
func OpenService(
	ctx context.Context,
	configs ...ServiceConfig,
) (_ *Service, err error) {
	cfg, err := config.New(ServiceConfig{}, configs...)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:     cfg,
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *User]{
		DB:              cfg.DB,
		Name:            tableName,
		Migrations:      versions.Migrations,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if cfg.Signals != nil {
		if err = cfg.Signals.PublishTable(
			ctx,
			signals.TableConfig[Key, *User]{
				Changes:  s.table.Changes,
				Resource: ResourceID,
			},
		); !ok(err, nil) {
			return nil, err
		}
	}
	return s, nil
}

// NewWriter opens a new [Writer] capable of creating, updating, and deleting [User]s.
// The [Writer] operates within the given transaction [gorp.Tx].
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		table:      s.table,
		dispatcher: s.state.Dispatcher(),
	}
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// Idempotency returns the idempotency index of users.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a new [Retrieve] query capable of retrieving [User]s.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
	}
}

// PlanDelete returns what a delete of the users with keys would do to the records that
// hold them, as gorp.Table.PlanDelete does. It reads snap and writes nothing. As
// [Writer.Delete] does, it returns a validation error when a key names a root user.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (gorp.DeleteEffects, error) {
	hasRoot, err := s.NewRetrieve().
		Where(And(MatchKeys(keys...), MatchRootUser(true))).
		SkipMissingKeys().
		Exists(ctx, snap)
	if err != nil {
		return gorp.DeleteEffects{}, err
	}
	if hasRoot {
		return gorp.DeleteEffects{}, errDeleteRoot
	}
	return s.table.PlanDelete(ctx, snap, keys)
}

// Disabled reports whether subject is a user that cannot log in. A subject that is not
// a user is not disabled. It returns an error wrapping query.ErrNotFound when no user
// has the key of subject.
func (s *Service) Disabled(
	ctx context.Context,
	tx gorp.Tx,
	subject resource.ID,
) (bool, error) {
	if subject.Type != resource.TypeUser {
		return false, nil
	}
	key, err := KeyFromResourceID(subject)
	if err != nil {
		return false, err
	}
	var u User
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&u).
		Exec(ctx, tx); err != nil {
		return false, err
	}
	return u.Disabled, nil
}

// Close closes the [Service] and stops any signal publishing.
func (s *Service) Close() error { return s.closer.Close() }
