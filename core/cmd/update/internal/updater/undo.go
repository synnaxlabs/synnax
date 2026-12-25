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
	"fmt"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Undo is what an undo goes back to.
type Undo struct {
	// Backup is the name of the backup, or is empty for the last update.
	Backup string
	// Open gives the function the backups of the data directory.
	Open func(func(*storage.Backups) error) error
	// Confirm asks whether to go on when the undo loses telemetry. It returns an error
	// to stop the undo.
	Confirm func() error
}

// Undo puts back the data and the binary from before an update.
//
// With a service, it stops the Core and starts it again. When the binary of the older
// version is not on this computer, the Core stays stopped, and Undo prints which
// version to run on the data. With no service, the Core must not run.
func (u Updater) Undo(ctx context.Context, undo Undo) (err error) {
	lock, err := u.lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, lock.Close()) }()
	inst := u.cfg.Installation
	if err = u.begin(installation.Update{}).checkUndo(ctx, undo); err != nil {
		return err
	}
	if inst.Data == "" {
		c := u.begin(installation.Update{})
		back, _, err := c.goBack(ctx, undo)
		if back != "" {
			c.say(fmt.Sprintf(
				"Put back Core %s at %s. Start the Core.",
				back,
				inst.Binary,
			))
		}
		return c.errors(err)
	}
	c := u.begin(installation.Update{Undo: true})
	// An undo can replace a binary that does not run, so it needs neither version.
	if c.update.From, err = version.OfBinary(ctx, inst.Binary); err != nil {
		c.say("Warning: " + err.Error())
	}
	if old, err := oldVersion(ctx, inst); err == nil && old != "" {
		c.update.To = &old
	}
	// An undo replaces an update that waits, as a new update does.
	if err = removeBinary(inst.Waiting()); err != nil {
		return err
	}
	return c.finish(ctx, c.undoService(ctx, undo))
}

// undoService is Undo with a service.
func (c *change) undoService(ctx context.Context, undo Undo) error {
	c.step(installation.UpdateStepStop)
	c.say("Stopping the Core service.")
	if err := c.Stop(); err != nil {
		return c.startAgain(ctx, err)
	}
	c.step(installation.UpdateStepInstall)
	back, restored, err := c.goBack(ctx, undo)
	switch {
	case back != "":
		c.back, c.update.To = back, &back
		c.say(
			fmt.Sprintf("Put back Core %s at %s.", back, c.Installation.Binary),
			"Starting the Core service.",
		)
	case restored:
		// The installed Core would update the data again, so it stays stopped.
		c.update.To = nil
		return err
	default:
		return c.startAgain(ctx, err)
	}
	// The service can have started the newer Core again during the undo, when that Core
	// stopped with an error before.
	startErr := c.Stop()
	if startErr == nil {
		c.step(installation.UpdateStepStart)
		startErr = c.Start(ctx, c.out)
	}
	if startErr != nil {
		return after(err, errors.Wrapf(
			startErr,
			"Core %s is back, but did not start",
			back,
		))
	}
	c.say(fmt.Sprintf("Went back to Core %s.", back))
	return err
}

// checkUndo returns an error when undo has nothing to do, so that the Core does not
// stop for nothing. It then asks whether to go on when undo loses telemetry.
func (c *change) checkUndo(ctx context.Context, undo Undo) error {
	var (
		all    []storage.Backup
		undone error
		loses  bool
	)
	if err := undo.Open(func(b *storage.Backups) (err error) {
		if all, err = b.List(); err != nil {
			return err
		}
		name := undo.Backup
		if name == "" {
			if name, err = b.NextUndo(); errors.Is(err, storage.ErrUndone) {
				undone = err
				return nil
			} else if err != nil {
				return err
			}
		} else if !slices.ContainsFunc(all, func(b storage.Backup) bool {
			return b.Name == name
		}) {
			return errors.Wrapf(
				query.ErrNotFound,
				"failed to restore backup %s: the data has no such backup",
				name,
			)
		}
		loses, err = b.LosesTelemetry(name)
		return err
	}); err != nil {
		return err
	}
	if undone != nil {
		// The data is back, but the binary of the update can still be in place.
		old, err := c.oldFor(ctx, all[len(all)-1].Version)
		if err != nil || old == "" {
			return errors.Combine(undone, err)
		}
	}
	if !loses {
		return nil
	}
	return undo.Confirm()
}

// goBack restores the backup of undo, and puts back the binary that belongs to it. It
// returns the version that it put back, or an empty string when it put back none.
// restored is whether the data changed.
func (c *change) goBack(
	ctx context.Context,
	undo Undo,
) (back string, restored bool, err error) {
	var (
		res storage.Restored
		// undone holds ErrUndone when an earlier undo put the data back.
		undone error
	)
	if err = undo.Open(func(b *storage.Backups) (err error) {
		if res, err = undo.restore(b); errors.Is(err, storage.ErrUndone) {
			undone, err = err, nil
		}
		restored = err == nil && undone == nil
		return err
	}); err != nil {
		if restored {
			err = errors.Wrapf(
				err,
				"restored backup %s, but did not put back its Core. %s Cause",
				res.Backup.Name,
				coreToRun(res.Backup),
			)
		}
		return "", restored, err
	}
	if undone != nil {
		// The data is back, but the binary of the update may still be in place.
		if back, err = c.putBack(ctx, res.Backup.Version); err != nil || back == "" {
			return "", false, errors.Combine(undone, err)
		}
		c.say("The Core already undid the update.")
		return back, false, nil
	}
	c.say(fmt.Sprintf("Restored backup %s.", res.Backup.Name))
	c.sayMoved(res)
	if back, err = c.putBack(ctx, res.Backup.Version); err != nil {
		err = errors.Wrapf(
			err,
			"failed to put back the binary at %s",
			c.Installation.Binary,
		)
	}
	if back == "" {
		c.say(coreToRun(res.Backup))
	}
	return back, true, err
}

// sayMoved prints where res put telemetry that the older data does not hold.
func (c *change) sayMoved(res storage.Restored) {
	if res.OrphanedDir != "" {
		c.say(fmt.Sprintf(
			"Moved the telemetry of channels created after the backup to %s.",
			res.OrphanedDir,
		))
	}
}

// restore restores the backup, or undoes the last update.
func (u Undo) restore(b *storage.Backups) (storage.Restored, error) {
	if u.Backup == "" {
		return b.Undo()
	}
	res, err := b.Restore(u.Backup)
	return res, errors.Wrapf(err, "failed to restore backup %s", u.Backup)
}

// coreToRun tells which Core opens the data after a restore of b.
func coreToRun(b storage.Backup) string {
	if b.Version == storage.UnknownVersion {
		return "The backup does not record its Core version. Run the Core version " +
			"that ran on the data before the update."
	}
	return fmt.Sprintf("Run Core %s on the data.", b.Version)
}

// putBack swaps the binary with the one of oldFor, and returns the version of that one,
// or an empty string when it is not in place.
func (c *change) putBack(ctx context.Context, v string) (string, error) {
	old, err := c.oldFor(ctx, v)
	if err != nil || old == "" {
		return "", err
	}
	swapped, err := swapOld(c.Installation)
	if !swapped {
		return "", err
	}
	return old, err
}

// oldFor returns the version of the binary that an update replaced, when that one is
// Core version v of a backup. For a backup with no version, that one must be older than
// the installed binary. oldFor returns an empty string when there is no such binary.
func (c *change) oldFor(ctx context.Context, v string) (string, error) {
	inst := c.Installation
	if inst.Binary == "" {
		return "", nil
	}
	old, err := oldVersion(ctx, inst)
	if err != nil || old == "" {
		return "", err
	}
	if v != storage.UnknownVersion {
		if old != v {
			return "", nil
		}
		return old, nil
	}
	current, err := version.OfBinary(ctx, inst.Binary)
	if err != nil || version.Compare(old, current) >= 0 {
		return "", err
	}
	return old, nil
}
