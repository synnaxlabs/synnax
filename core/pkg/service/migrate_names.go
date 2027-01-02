// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// namedService is a service that keeps the names of its records unique.
type namedService interface {
	NumberDuplicateNames(ctx context.Context, tx gorp.Tx) ([]group.Rename, error)
}

// newDuplicateNameMigration returns a migration that gives a free name, such as
// "Overview (1)", to each stored record of services whose name another record holds at
// its place, and to the status of the record. It logs each rename, and one warning
// status lists them. Of the services that share their names, the last one keeps a name.
// The migration runs after every migration that makes a record or trims a name.
func newDuplicateNameMigration(
	statuses *status.Service,
	services ...namedService,
) gorp.Migration {
	return migrate.New(
		"v63_number_trimmed_names",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var renames device.Renames
			for _, s := range services {
				renamed, err := s.NumberDuplicateNames(ctx, tx)
				if err != nil {
					return err
				}
				renames = append(renames, renamed...)
			}
			w := statuses.NewWriter(tx)
			for _, r := range renames {
				// Many records own no status, and a user can delete the one of a task.
				if err := errors.Skip(
					w.RenameOwned(ctx, r.ID, r.To),
					query.ErrNotFound,
				); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, statuses)
		},
	)
}

// handledService is a service whose records have handles.
type handledService interface {
	FillHandles(ctx context.Context, tx gorp.Tx) error
}

// newHandleMigration returns a migration that gives a handle, such as daq_read, to each
// stored record of services that has none. It runs after every migration that makes or
// renames a record.
func newHandleMigration(services ...handledService) gorp.Migration {
	return migrate.New(
		"v63_fill_handles",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			for _, s := range services {
				if err := s.FillHandles(ctx, tx); err != nil {
					return err
				}
			}
			return nil
		},
	)
}
