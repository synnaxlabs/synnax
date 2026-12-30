// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// MigrateTask lifts a v4 task to v5. A rack of 0 marked a draft, and becomes an absent
// rack.
func MigrateTask(ctx context.Context, old v4.Task) (Task, error) {
	t, err := autoMigrateTask(ctx, old)
	if err != nil {
		return Task{}, err
	}
	if old.Rack != 0 {
		t.Rack = new(old.Rack)
	}
	return t, nil
}

// Migration lifts stored tasks from v4 to v5.
var Migration = migrate.NewEntry("v63_task_optional_rack", MigrateTask)

// NewNameMigration returns the migration that corrects the name of each stored task
// that
// breaks the rule of resource.Name. It gives the corrected name to the status that the
// task owns in statuses.
func NewNameMigration(statuses *status.Service) gorp.Migration {
	return resource.NewNameMigration[Key](
		"Task",
		func(t *Task) string { return t.Name },
		func(t *Task, name string) { t.Name = name },
		func(ctx context.Context, tx gorp.Tx, t *Task) error {
			// A user can delete the status of a task that still exists.
			return errors.Skip(statuses.NewWriter(tx).RenameOwned(
				ctx,
				resource.ID{Type: resource.TypeTask, Key: t.Key.String()},
				t.Name,
			), query.ErrNotFound)
		},
	)
}
