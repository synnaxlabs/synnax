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

// undoData puts back the data from before the last update of the data in dir.
func undoData(dir string) (res storage.Restored, err error) {
	err = withBackups(dir, func(b *storage.Backups) (err error) {
		res, err = b.Undo()
		return err
	})
	return res, err
}
