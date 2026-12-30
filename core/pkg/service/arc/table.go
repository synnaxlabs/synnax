// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"slices"
	"sync"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	driftv1 "github.com/synnaxlabs/synnax/pkg/service/arc/drift/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// rootName is the name of the directory that holds every Arc.
const rootName = "Arcs"

// DriftTable is the name of the table of drift records. A record holds the channels of
// its task's deployed program, so a reference it holds stands for the task.
const DriftTable = "arc_drift"

// TableConfig is the configuration for opening the Arc table.
type TableConfig struct {
	// DB is the database that stores Arcs.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status holds the status of each module, which a migration renames with its
	// module.
	//
	// [REQUIRED]
	Status *status.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[TableConfig] = TableConfig{}

// Override implements config.Config.
func (c TableConfig) Override(other TableConfig) TableConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c TableConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Table stores Arcs, their directories, and their drift records. Open it before the
// tables that reference Arcs, so their migrations can check that an Arc exists.
type Table struct {
	table       *gorp.Table[Key, *Arc]
	indexes     indexes
	directories *directory.Table
	root        directory.Key
	drifts      *gorp.Table[drift.Key, *drift.Record]
	state       *actions.State[Key, Action]
	resyncs     *gorp.Attachment[Key]
	// params returns the channel params of each standard flow function, built at its
	// first call, since only a graph Arc reads them.
	params func() channelParams
}

// OpenTable opens the Arc table and migrates the stored Arcs. Close the table after the
// Service that uses it.
func OpenTable(ctx context.Context, cfgs ...TableConfig) (*Table, error) {
	cfg, err := config.New(TableConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	t := &Table{
		indexes: newIndexes(),
		state:   actions.NewState[Key, Action](cfg.DB),
		resyncs: gorp.NewAttachment[Key](),
		params: sync.OnceValue(func() channelParams {
			return newChannelParams(standardSymbols())
		}),
	}
	if t.directories, err = directory.OpenTable(ctx, directory.TableConfig{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	if t.root, err = openRoot(ctx, cfg.DB, t.directories); err != nil {
		return nil, errors.Combine(err, t.directories.Close())
	}
	if t.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Arc]{
		DB:      cfg.DB,
		Name:    tableName,
		Indexes: t.indexes.all(),
		References: slices.Concat(
			[]gorp.Reference[Key, *Arc]{newDirectoryReference()},
			t.indexes.references(),
			newChannelReferences(t.params),
		),
		Migrations:      versions.NewMigrations(t.root, cfg.Status),
		Instrumentation: cfg.Instrumentation,
		// A heal rewrites an Arc outside any Arc write, so the table sends the Arc as a
		// create and resyncs it, as a write does.
		OnRewrite: func(_ context.Context, tx gorp.Tx, a *Arc) error {
			key := a.Base().Key
			t.state.Dispatcher().
				Attach(tx, key, NewCreateAction(CreatePayload{Arc: *a}))
			t.resyncs.Add(tx, key)
			return nil
		},
		// The program of an Arc holds the data type of each channel that it uses.
		OnTargetSet: map[string]func(context.Context, gorp.Tx, *Arc) error{
			string(resource.TypeChannel): func(
				_ context.Context,
				tx gorp.Tx,
				a *Arc,
			) error {
				t.resyncs.Add(tx, a.Base().Key)
				return nil
			},
		},
	}); err != nil {
		return nil, errors.Combine(err, t.directories.Close())
	}
	if t.drifts, err = openDrifts(ctx, cfg); err != nil {
		return nil, errors.Combine(
			err,
			errors.Combine(t.table.Close(), t.directories.Close()),
		)
	}
	return t, nil
}

// openDrifts opens the table of the drift records of the stored Arcs.
func openDrifts(
	ctx context.Context,
	cfg TableConfig,
) (*gorp.Table[drift.Key, *drift.Record], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[drift.Key, *drift.Record]{
		DB:   cfg.DB,
		Name: DriftTable,
		References: append(
			[]gorp.Reference[drift.Key, *drift.Record]{newTaskReference()},
			newDeployedReferences()...,
		),
		// A record holds what the Driver last took, which is no configuration, so it
		// keeps its channels when its task or one of them moves to another project.
		LinksAnyOwner:   true,
		Migrations:      []gorp.Migration{driftv1.Migration},
		Instrumentation: cfg.Instrumentation,
	})
}

// newTaskReference returns the reference from each drift record to its task. Deleting
// the task deletes the record.
func newTaskReference() *gorp.KeyReference[drift.Key, *drift.Record, drift.Key] {
	return gorp.NewKeyReference(
		gorp.KeyReferenceConfig[drift.Key, *drift.Record, drift.Key]{
			Name:     "task",
			Table:    string(resource.TypeTask),
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Targets:  func(r *drift.Record) []drift.Key { return []drift.Key{r.Task} },
		},
	)
}

// openRoot returns the key of the directory that no directory holds, creating it when
// it does not exist.
func openRoot(
	ctx context.Context,
	db *gorp.DB,
	dirs *directory.Table,
) (directory.Key, error) {
	var roots []directory.Directory
	if err := db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return dirs.NewRetrieve().
			Where(directory.MatchNested(false)).
			Entries(&roots).
			Exec(ctx, snap)
	}); err != nil {
		return uuid.Nil(), err
	}
	if len(roots) > 0 {
		return roots[0].Key, nil
	}
	root := directory.Directory{Name: rootName}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return dirs.NewWriter(tx).Create(ctx, &root)
	}); err != nil {
		return uuid.Nil(), err
	}
	return root.Key, nil
}

// newDirectoryReference returns the reference from each Arc to the directory that
// holds it.
func newDirectoryReference() *gorp.KeyReference[Key, *Arc, directory.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Arc, directory.Key]{
		Name:     "directory",
		Table:    string(resource.TypeArcDirectory),
		OnDelete: gorp.Restrict,
		Kind:     gorp.Place,
		Targets: func(a *Arc) []directory.Key {
			if d := a.Base().Directory; d != nil {
				return []directory.Key{*d}
			}
			return nil
		},
	})
}

// Close closes the table.
func (t *Table) Close() error {
	return errors.Combine(
		t.drifts.Close(),
		errors.Combine(t.table.Close(), t.directories.Close()),
	)
}
