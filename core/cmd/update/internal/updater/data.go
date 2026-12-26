// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater

import (
	"context"
	"time"

	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
)

const pollInterval = 250 * time.Millisecond

// withBackups runs f on the backups of the data directory dir, as the owner of dir.
func withBackups(dir string, f func(*storage.Backups) error) error {
	return service.AsOwner(dir, func() error {
		backups, err := storage.NewBackups(storage.BackupsConfig{Dirname: dir})
		if err != nil {
			return err
		}
		return f(backups)
	})
}

// updateState returns the state of the update of the data in dir to version. It looks
// until the Core committed or undid the update, or until the timeout.
func updateState(
	ctx context.Context,
	dir, version string,
	timeout time.Duration,
) (state storage.UpdateState, err error) {
	err = withBackups(dir, func(b *storage.Backups) error {
		deadline := time.Now().Add(timeout)
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			if state, err = b.UpdateState(version); err != nil {
				return err
			}
			if state == storage.UpdateCommitted || state == storage.UpdateUndone ||
				!time.Now().Before(deadline) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Until(deadline)):
			case <-ticker.C:
			}
		}
	})
	if err != nil {
		return 0, err
	}
	return state, nil
}

// newestBackup returns the name of the newest backup of the data in dir, or an empty
// string when there is none.
func newestBackup(dir string) (name string, err error) {
	err = withBackups(dir, func(b *storage.Backups) error {
		all, err := b.List()
		if len(all) > 0 {
			name = all[len(all)-1].Name
		}
		return err
	})
	return name, err
}

// errNoBackup is the error of undoData after an update that made no backup.
var errNoBackup = errors.New("the update made no backup")

// undoData puts back the data in dir from before its last update. before is the newest
// backup from before that update. When it is still the newest, undoData returns
// errNoBackup, because an undo would go back to an earlier update.
func undoData(dir, before string) (res storage.Restored, err error) {
	newest, err := newestBackup(dir)
	if err != nil {
		return storage.Restored{}, err
	}
	if newest == before {
		return storage.Restored{}, errNoBackup
	}
	err = withBackups(dir, func(b *storage.Backups) (err error) {
		res, err = b.Undo()
		return err
	})
	return res, err
}
