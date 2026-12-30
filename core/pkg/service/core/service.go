// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package core holds what concerns this Core as a whole: the name that an administrator
// gives it, the key of the store that holds its samples, and a backup of its metadata.
package core

import (
	"context"
	"fmt"
	"io"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// BackupResourceKey is the key of the built-in resource that access control checks for
// each backup that this Core makes or keeps.
const BackupResourceKey = "backup"

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores the name.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Storage makes the backups.
	//
	// [REQUIRED]
	Storage *storage.Layer
	// Key is the key of the cluster of this Core.
	//
	// [REQUIRED]
	Key Key
	// Instrumentation is for logging, tracing, metrics, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Storage = override.Nil(c.Storage, other.Storage)
	c.Key = override.UUID(c.Key, other.Key)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("storage", c.Storage)
	v.Ternary("key", c.Key == uuid.Nil(), "must be set")
	return v.Error()
}

// Service names this Core, tells which store it has, and backs it up.
type Service struct {
	key     Key
	table   *gorp.Table[Key, *Core]
	storage *storage.Layer
}

// OpenService opens a [Service] with the given configurations. If the error is nil, the
// Service must be closed with Close after use.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	table, err := gorp.OpenTable(ctx, gorp.TableConfig[Key, *Core]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
	})
	if err != nil {
		return nil, err
	}
	return &Service{key: cfg.Key, table: table, storage: cfg.Storage}, nil
}

// Close closes the service and releases its resources.
func (s *Service) Close() error { return s.table.Close() }

// Name returns the name of this Core as snap reads it, and false when nobody has given
// it one.
func (s *Service) Name(ctx context.Context, snap gorp.Snapshot) (string, bool, error) {
	var c Core
	err := gorp.BindValue(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Core](s.key)), &c).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return c.Name, true, nil
}

// StoreKey returns the key of the store that holds the samples of this Core. The store
// keeps its key for its life. A Core that starts without its samples, such as one that
// was rebuilt from a backup, makes a new store.
func (s *Service) StoreKey() string {
	return fmt.Sprintf("%016x", s.storage.TS.Identity().DB)
}

// WriteBackup writes a new backup of the metadata of this Core to w, as
// storage.Layer.WriteBackup does. The backup holds every credential of the Core, and
// WriteBackup makes no access check: the caller authorizes it.
func (s *Service) WriteBackup(ctx context.Context, w io.Writer) error {
	return s.storage.WriteBackup(ctx, w)
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer { return Writer{svc: s, tx: tx} }

// Writer names this Core in one transaction. It makes no access check: the caller
// authorizes the change.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Rename gives this Core a name, in place of any that it holds. The connectivity check
// shows the name before a login, so it must hold no secret. Rename returns a validation
// error for a name that is empty or too long.
func (w Writer) Rename(ctx context.Context, name string) error {
	c := Core{Key: w.svc.key, Name: name}
	if err := c.Validate(); err != nil {
		return err
	}
	return w.svc.table.NewCreate().Entry(&c).Exec(ctx, w.tx)
}
