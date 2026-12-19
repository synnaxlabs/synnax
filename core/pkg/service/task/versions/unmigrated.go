// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"context"

	"github.com/synnaxlabs/gorp"
	v2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/types"
)

// Unmigrated returns the stored tasks while snapshots or inline configs can remain,
// that is until the migrations that NewMigrations returns delete the snapshots. After
// that it returns none. The migrations that NewInlineMigrations returns must have run.
func Unmigrated(ctx context.Context, tx gorp.Tx) ([]v2.Task, error) {
	ns := types.Name[v2.Task]()
	done, err := gorp.Applied(tx, ns, v4.SnapshotMigrationKey)
	if err != nil || done {
		return nil, err
	}
	ranged, err := gorp.Applied(tx, ns, v3.Migration.Key())
	if err != nil {
		return nil, err
	}
	if !ranged {
		var tasks []v2.Task
		err = gorp.BindValues(gorp.NewRetrieve[v2.Key, *v2.Task](), &tasks).
			Exec(ctx, tx)
		return tasks, err
	}
	var rows []v3.Task
	if err := gorp.BindValues(gorp.NewRetrieve[v3.Key, *v3.Task](), &rows).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	tasks := make([]v2.Task, len(rows))
	for i, r := range rows {
		tasks[i] = v2.Task{
			Key:      r.Key,
			Name:     r.Name,
			Type:     r.Type,
			Config:   r.Config,
			Snapshot: r.Snapshot,
		}
	}
	return tasks, nil
}
