// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"context"
	"os"
	"strings"
	"sync"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

const (
	// updateMarkerFile marks an update that did not commit. Its first line names the
	// backup that undoes the update, and its second line is the version of the update.
	// A third line, stoppedLine, says that the start stopped on request.
	updateMarkerFile = "UPDATING"
	// failedUpdateFile holds the version of the last update that failed.
	failedUpdateFile = "UPDATE_FAILED"
	stoppedLine      = "stopped"
)

// Update is an update of the data to a newer Core version that did not commit yet.
type Update struct {
	// From is the version of the data before the update, or UnknownVersion.
	From string
	// To is the version of the Core that updates the data.
	To      string
	backup  string
	backups *Backups
	// cancelWatch ends the watch of a stop. It returns false when the stop came first.
	cancelWatch func() bool
	mu          struct {
		sync.Mutex
		// ended is true once the update committed or its Layer closed, so another Core
		// can own the marker file.
		ended bool
		// stopped is true once the marker file says that the start stopped on request.
		stopped bool
	}
}

// watch records a stop in the marker file as soon as ctx ends, before the start itself
// ends. A service manager can kill the Core before it closes, and only a start that
// stopped with no request counts as a failure.
func (u *Update) watch(ctx context.Context) {
	u.cancelWatch = context.AfterFunc(ctx, u.stop)
}

// stop records in the marker file that the start stopped on request, unless the update
// ended.
func (u *Update) stop() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.mu.ended || u.mu.stopped {
		return
	}
	if err := u.backups.markStopped(u.backup, u.To); err != nil {
		u.backups.cfg.L.Error(
			"failed to record that the Core stopped during the update",
			zap.Error(err),
		)
		return
	}
	u.mu.stopped = true
}

// endWatch ends the watch, and records a stop that came before. The caller holds the
// lock on the data directory.
func (u *Update) endWatch() {
	if !u.cancelWatch() {
		u.stop()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.mu.ended = true
}

// converts reports whether u is an update that converts the old time-series files. It
// is false for a nil Update.
func (u *Update) converts() bool { return u != nil && converts(u.From) }

// Commit keeps the updated data, so that a later failure no longer undoes the update.
// The commit stays after a power loss once Commit returns.
func (u *Update) Commit() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := xfs.Remove(u.backups.fs, updateMarkerFile); err != nil {
		return err
	}
	if err := u.backups.fs.SyncDir(""); err != nil {
		return err
	}
	u.mu.ended = true
	return nil
}

// Undo puts back the backup taken before the update and records the update as failed. A
// Core of version To then refuses the data until Backups.Retry. Undo returns an error
// that names cause and the Core version to run. Undo removes the time-series files that
// the update converted, since the old files hold each of their samples. Call Undo only
// after the Layer that started the update closes.
//
// When ctx is done, the start stopped on request, and what stops a Core can kill it
// after a few seconds. Undo then leaves the data as it is, records no failure, and
// returns cause. The next start puts the data back, and a start of version To then
// updates it again.
func (u *Update) Undo(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		if err := u.recordStop(); err != nil {
			return errors.Combine(
				errors.Wrapf(
					err,
					"failed to record that the update to Core %s stopped",
					u.To,
				),
				cause,
			)
		}
		u.backups.cfg.L.Warn(
			"the Core stopped before it committed the update. Its next start puts "+
				"the data back and updates it again.",
			zap.String("to", u.To),
		)
		return cause
	}
	if err := u.backups.undo(u.backup, u.To, u.backups.Restore); err != nil {
		return errors.Newf(
			"Update to Core %s failed: %s. The undo of the update also failed: %s",
			u.To,
			cause.Error(),
			err.Error(),
		)
	}
	return failedUpdateError(u.To, u.From, cause)
}

// recordStop records a stop in the marker file after the Layer closed, when the watch
// did not.
func (u *Update) recordStop() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.mu.stopped {
		return nil
	}
	_, err := u.backups.locked(func() (Restored, error) {
		return Restored{}, u.backups.markStopped(u.backup, u.To)
	})
	u.mu.stopped = err == nil
	return err
}

// markStopped records in the marker file that the start that updates the data to
// version stopped on request. It changes nothing when the file no longer names backup.
// The caller holds the lock on the data directory.
func (b *Backups) markStopped(backup, version string) error {
	pending, err := b.pendingUpdate()
	if err != nil || pending == nil || pending.backup != backup {
		return err
	}
	return xfs.WriteFile(
		b.fs,
		updateMarkerFile,
		[]byte(backup+"\n"+version+"\n"+stoppedLine),
	)
}

// undo records the update to version as failed, then puts back the backup with restore.
func (b *Backups) undo(
	backup, version string,
	restore func(string) (Restored, error),
) error {
	if err := xfs.WriteFile(b.fs, failedUpdateFile, []byte(version)); err != nil {
		return err
	}
	res, err := restore(backup)
	if err != nil {
		return err
	}
	b.cfg.L.Warn(
		"undid the update",
		zap.String("to", version),
		zap.String("backup", backup),
		zap.String("orphaned_dir", res.OrphanedDir),
	)
	return nil
}

// AdviceMark starts the part of the error of a failed update that tells a person at a
// terminal where the data is and which command to run.
const AdviceMark = ". The data is back at "

// failedUpdateError returns the error for the failed update to version, with the data
// back at recorded. cause is the reason, or nil when it is not known.
func failedUpdateError(version, recorded string, cause error) error {
	failed := "Update to Core " + version + " failed"
	if cause != nil {
		failed += ": " + cause.Error()
	}
	run := "Run Core " + recorded
	back := "Core " + recorded
	if recorded == UnknownVersion {
		run, back = "Run that version", "the version before the update"
	}
	return errors.Mark(errors.Newf(
		"%s%s%s. %s, or fix the cause and run `synnax update retry`.",
		failed,
		AdviceMark,
		back,
		run,
	), ErrRefused)
}

// finishUndo finishes an undo that did not finish, when it undoes an update that did
// not commit. No client wrote to that data, so no person needs to choose. It leaves any
// other Restore that did not finish to checkRestore. The caller holds the lock on the
// data directory.
func (b *Backups) finishUndo() error {
	name, err := xfs.ReadFile(b.fs, restoreMarkerFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	pending, err := b.pendingUpdate()
	if err != nil || pending == nil || pending.backup != string(name) {
		return err
	}
	b.cfg.L.Warn(
		"the undo of an update did not finish, so this start finishes it",
		zap.String("to", pending.version),
	)
	_, err = b.restore(pending.backup)
	return errors.Wrapf(
		err,
		"failed to finish the undo of the update to Core %s",
		pending.version,
	)
}

// checkUpdate undoes an update that an earlier start did not commit. When that start
// stopped on request, it records no failure. It then refuses the data when current is
// the version of a failed update. The caller holds the lock on the data directory.
func (b *Backups) checkUpdate(current string) error {
	pending, err := b.pendingUpdate()
	if err != nil {
		return err
	}
	if pending != nil {
		if pending.stopped {
			b.cfg.L.Info(
				"the last start stopped on request before it committed the update, so "+
					"this start puts the data back",
				zap.String("to", pending.version),
			)
			_, err = b.restore(pending.backup)
		} else {
			b.cfg.L.Warn(
				"the last start stopped before it committed the update, so this start "+
					"undoes it",
				zap.String("to", pending.version),
			)
			err = b.undo(pending.backup, pending.version, b.restore)
		}
		if err != nil {
			return errors.Wrapf(
				err,
				"failed to undo the update to Core %s",
				pending.version,
			)
		}
	}
	failed, err := b.FailedVersion()
	if err != nil || failed != current {
		return err
	}
	recorded, err := b.readVersion()
	if err != nil {
		return err
	}
	return failedUpdateError(current, recorded, nil)
}

// pendingUpdate is what the marker file holds of an update that did not commit yet.
type pendingUpdate struct {
	// backup is the name of the backup before the update.
	backup string
	// version is the version of the update.
	version string
	// stopped is true when the start of the update stopped on request.
	stopped bool
}

// pendingUpdate returns the update that did not commit yet, or nil when there is none.
func (b *Backups) pendingUpdate() (*pendingUpdate, error) {
	marker, err := xfs.ReadFile(b.fs, updateMarkerFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	backup, rest, _ := strings.Cut(string(marker), "\n")
	version, line, _ := strings.Cut(rest, "\n")
	return &pendingUpdate{
		backup:  backup,
		version: version,
		stopped: line == stoppedLine,
	}, nil
}

// FailedVersion returns the version of the last failed update, or an empty string when
// none failed. That Core does not open the data until Retry. FailedVersion takes no
// lock.
func (b *Backups) FailedVersion() (string, error) {
	data, err := xfs.ReadFile(b.fs, failedUpdateFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(data), err
}

// Retry removes the record of the failed update, so that its Core version can update
// the data again. It returns the version of the update, and an error when no update
// failed. The retry stays after a power loss once Retry returns.
func (b *Backups) Retry() (string, error) {
	failed, err := b.FailedVersion()
	if err != nil {
		return "", err
	}
	if failed == "" {
		return "", errors.New("there is no failed update to retry")
	}
	if err = xfs.Remove(b.fs, failedUpdateFile); err != nil {
		return "", err
	}
	if err = b.fs.SyncDir(""); err != nil {
		return "", err
	}
	return failed, nil
}

// UpdateState is the progress of an update of the data to a Core version.
type UpdateState uint8

const (
	// UpdateNotStarted is an update that no Core started on the data.
	UpdateNotStarted UpdateState = iota
	// UpdatePending is an update that started and did not commit or undo yet.
	UpdatePending
	// UpdateCommitted is an update that the Core committed.
	UpdateCommitted
	// UpdateUndone is an update that failed. The data is back at the version before it.
	UpdateUndone
)

// UpdateState returns the state of the update of the data to version. It takes no lock,
// so it can watch a Core that runs on the data.
func (b *Backups) UpdateState(version string) (UpdateState, error) {
	// The Core writes the marker before the version, and a restore writes the version
	// before it removes the markers. A version that changed during the reads is part of
	// one of these steps.
	recorded, err := b.readVersion()
	if err != nil {
		return 0, err
	}
	updating, err := b.fs.Exists(updateMarkerFile)
	if err != nil {
		return 0, err
	}
	restoring, err := b.fs.Exists(restoreMarkerFile)
	if err != nil {
		return 0, err
	}
	failed, err := b.FailedVersion()
	if err != nil {
		return 0, err
	}
	again, err := b.readVersion()
	if err != nil {
		return 0, err
	}
	switch {
	case updating || restoring || again != recorded:
		return UpdatePending, nil
	case failed == version:
		return UpdateUndone, nil
	case recorded == version:
		return UpdateCommitted, nil
	}
	return UpdateNotStarted, nil
}
