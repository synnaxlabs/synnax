// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package folder stores the folders that organize Arcs below the Arcs root.
package folder

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// TableConfig is the configuration for opening the folder table.
type TableConfig struct {
	// DB is the database that stores folders.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[TableConfig] = TableConfig{}

// Override implements config.Config.
func (c TableConfig) Override(other TableConfig) TableConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c TableConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	return v.Error()
}

// Table stores Arc folders. Open it before the tables that reference folders.
type Table struct {
	table   *gorp.Table[Key, *Folder]
	indexes indexes
}

// OpenTable opens the folder table and migrates the stored folders.
func OpenTable(ctx context.Context, cfgs ...TableConfig) (*Table, error) {
	cfg, err := config.New(TableConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	t := &Table{indexes: newIndexes()}
	if t.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Folder]{
		DB:              cfg.DB,
		Name:            tableName,
		Indexes:         t.indexes.all(),
		References:      t.indexes.references(),
		Migrations:      versions.Migrations,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return t, nil
}

// NewRetrieve opens a query for folders.
func (t *Table) NewRetrieve() Retrieve {
	return Retrieve{gorp: t.table.NewRetrieve(), indexes: t.indexes}
}

// NewWriter opens a writer that runs on tx.
func (t *Table) NewWriter(tx gorp.Tx) Writer {
	return Writer{tx: tx, table: t.table}
}

// Changes returns the changes that c made to folders.
func (t *Table) Changes(c gorp.Commit) gorp.TxReader[Key, *Folder] {
	return t.table.Changes(c)
}

// Observe returns an observable of the changes to folders.
func (t *Table) Observe() observe.Observable[gorp.TxReader[Key, *Folder]] {
	return t.table.Observe()
}

// Resources returns the resource.Provider of folders.
func (t *Table) Resources() *resource.TableProvider[Key, *Folder] {
	return resource.NewTableProvider(resource.TableProviderConfig[Key, *Folder]{
		Table:  t.table,
		Search: t.indexes.search,
		ID:     ResourceID,
		Key:    KeyFromResourceID,
		Name:   func(d *Folder) string { return d.Name },
	})
}

// Close closes the table.
func (t *Table) Close() error { return t.table.Close() }

// Writer creates, changes, and deletes folders. It checks no rule that involves
// the Arcs in a folder.
type Writer struct {
	tx    gorp.Tx
	table *gorp.Table[Key, *Folder]
}

// Create creates d, giving d a key when it has none. It returns an error wrapping
// validate.ErrValidation when a folder with the key exists.
func (w Writer) Create(ctx context.Context, d *Folder) error {
	if d.Key == uuid.Nil() {
		d.Key = uuid.New()
	}
	if err := d.Validate(); err != nil {
		return err
	}
	return w.table.NewCreate().Exclusive().Entry(d).Exec(ctx, w.tx)
}

// Update replaces the folder with key with the result of change, which receives the
// stored folder. An invalid result is a validation error.
func (w Writer) Update(
	ctx context.Context,
	key Key,
	change func(Folder) (Folder, error),
) error {
	return w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Folder](key)).
		ChangeErr(func(_ gorp.Context, d *Folder) (*Folder, error) {
			next, err := change(*d)
			if err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			*d = next
			return d, nil
		}).
		Exec(ctx, w.tx)
}

// Delete deletes the folders with keys. A folder that holds an Arc or a
// folder is a validation error.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Folder](keys...)).
		Guard(func(ctx gorp.Context, d *Folder) error {
			deps, err := w.table.Dependents(ctx, ctx.Snapshot, d.Key)
			if err != nil {
				return err
			}
			if len(deps) > 0 {
				return errors.Wrapf(
					validate.ErrValidation, "folder %q is not empty", d.Name,
				)
			}
			return nil
		}).
		Exec(ctx, w.tx)
}
