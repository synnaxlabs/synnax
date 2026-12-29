// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	"go.uber.org/zap"
)

// Migration lifts each stored task from v3 to v4, which drops the snapshot flag and the
// range.
var Migration = migrate.NewEntry("v62_task_drop_snapshot", autoMigrateTask)

// SnapshotMigrationKey is the key of the migration that NewSnapshotMigration returns.
const SnapshotMigrationKey = "v62_task_delete_snapshots"

// NewSnapshotMigration returns a migration that deletes each stored v3 snapshot task
// with the statuses it owns and its config record, when its type has a config store. It
// logs a warning for each deleted task.
func NewSnapshotMigration(cfg v3.MigrationConfig) gorp.Migration {
	return migrate.New(
		SnapshotMigrationKey,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var tasks []v3.Task
			if err := gorp.BindValues(gorp.NewRetrieve[v3.Key, *v3.Task](), &tasks).
				Exec(ctx, tx); err != nil {
				return err
			}
			rows := gorp.WrapWriter[v3.Key, *v3.Task](tx)
			statuses := cfg.Status.NewWriter(tx)
			for _, t := range tasks {
				if !t.Snapshot {
					continue
				}
				if store, ok := cfg.Configs.Store(t.Type); ok {
					if err := store.Delete(ctx, tx, t.Key); err != nil {
						return err
					}
				}
				if err := rows.Delete(ctx, t.Key); err != nil {
					return err
				}
				if err := statuses.DeleteOwned(
					ctx,
					resource.ID{Type: resource.TypeTask, Key: t.Key.String()},
				); err != nil {
					return err
				}
				ins.L.Warn(
					"deleted a task",
					zap.String("key", t.Key.String()),
					zap.String("name", t.Name),
					zap.String("type", t.Type),
					zap.String("reason", "snapshot"),
				)
			}
			return nil
		},
	)
}
