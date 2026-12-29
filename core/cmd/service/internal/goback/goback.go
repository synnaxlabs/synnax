// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

// Package goback finds how `synnax update undo` can undo the last update.
package goback

import (
	"context"
	"os"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Find returns how an undo can go back to the binary that the last update of inst
// replaced. It returns nil when it cannot: with no such binary, no backup, or a binary
// that is not the Core of the backup. removesTool tells whether an undo to a version
// removes the management tool. A Core can use the data at the same time.
func Find(
	ctx context.Context,
	inst installation.Installation,
	removesTool func(version string) bool,
) (*installation.GoBack, error) {
	if _, err := os.Stat(inst.Old()); err != nil {
		return nil, errors.Skip(err, os.ErrNotExist)
	}
	backups, err := storage.NewBackups(storage.BackupsConfig{Dirname: inst.Data})
	if err != nil {
		return nil, err
	}
	all, err := backups.List()
	if err != nil || len(all) == 0 {
		return nil, err
	}
	backup, loses := all[len(all)-1], false
	name, err := backups.NextUndo()
	// When the data is back already, only the binary goes back, and that loses nothing.
	if !errors.Is(err, storage.ErrUndone) {
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(
			all,
			func(b storage.Backup) bool { return b.Name == name },
		)
		if i == -1 {
			return nil, nil
		}
		backup = all[i]
		if loses, err = backups.LosesTelemetry(name); err != nil {
			return nil, err
		}
	}
	old, err := inst.OldFor(ctx, backup.Version)
	if err != nil || old == "" {
		return nil, err
	}
	return &installation.GoBack{
		Version:        old,
		Created:        telem.NewTimeStamp(backup.Time),
		LosesTelemetry: loses,
		RemovesTool:    removesTool(old),
	}, nil
}
