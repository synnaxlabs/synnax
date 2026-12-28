// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup

import (
	"context"
	"fmt"
	"time"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// lookInterval is the wait between two looks at the backups of a link. The wait
	// after each failed backup doubles from there to maxInterval.
	lookInterval = time.Minute
	maxInterval  = time.Hour
	// backupPath is the route of a Core that sends its backup in archiveType.
	backupPath  = "/api/v1/core/backup"
	archiveType = "application/x-tar"
)

// errCut marks the error of a download that began and did not end.
var errCut = errors.New("the download was cut short")

// backupTask keeps the newest backups of one linked Core.
type backupTask struct {
	*driver.Runner
	factoryCfg FactoryConfig
	cfg        TaskConfig
}

var _ driver.Task = (*backupTask)(nil)

func newBackupTask(
	factoryCfg FactoryConfig,
	t task.Task,
	cfg TaskConfig,
) (*backupTask, error) {
	bt := &backupTask{factoryCfg: factoryCfg, cfg: cfg}
	var err error
	bt.Runner, err = driver.NewRunner(driver.RunnerConfig{
		DB:              factoryCfg.DB,
		Status:          factoryCfg.Status,
		Channel:         factoryCfg.Channel,
		Instrumentation: factoryCfg.Instrumentation,
		Task:            t,
		Open:            bt.open,
	})
	return bt, err
}

func (t *backupTask) open(context.Context) (func(context.Context) error, error) {
	if err := t.factoryCfg.Backup.removePartial(t.cfg.Link); err != nil {
		return nil, err
	}
	waits, err := breaker.NewBreaker(breaker.Config{
		BaseInterval: lookInterval,
		MaxInterval:  maxInterval,
		Scale:        2,
		MaxRetries:   breaker.InfiniteRetries,
		Clock:        t.factoryCfg.Clock,
	})
	if err != nil {
		return nil, err
	}
	return (&backupRun{backupTask: t, waits: waits}).run, nil
}

// backupRun is one stretch of a backupTask between a start and a stop.
type backupRun struct {
	*backupTask
	waits breaker.Breaker
	// since is when the run began, or made its last backup.
	since telem.TimeStamp
	// shown is true while the status tells of the newest backup.
	shown bool
}

// run looks at the backups that this Core holds until ctx ends, and makes one when it
// is due. It keeps no record of its own, so a deleted file or a new start of this Core
// changes only what the next look finds.
func (r *backupRun) run(ctx context.Context) error {
	r.since = telem.NewTimeStamp(r.factoryCfg.Clock.Now())
	for {
		// A link that comes back gets its backup at once, not after an hour.
		if err := r.look(ctx); err == nil || errors.Is(err, link.ErrDown) {
			r.waits.Reset()
		}
		if !r.waits.Wait(ctx) {
			return nil
		}
	}
}

// look makes a backup when one is due, and shows the result in the status of the task.
func (r *backupRun) look(ctx context.Context) error {
	newest, err := r.factoryCfg.Backup.newest(r.cfg.Link)
	due := err == nil && r.due(newest)
	if err == nil && !due && r.shown {
		return nil
	}
	var l link.Link
	err = markHere(errors.Combine(err, r.factoryCfg.Link.NewRetrieve().
		Where(link.MatchKeys(r.cfg.Link)).
		Entry(&l).
		Exec(ctx, r.factoryCfg.DB)))
	if err == nil && due {
		var made Backup
		if made, err = r.backUp(ctx, l); err == nil {
			newest = &made
			r.since = made.Time
			err = r.prune(made)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.show(ctx, l.Name, newest, err)
	return err
}

// due reports whether the next backup is due, with newest as the newest one. The clock
// of this Core can be set back, and a backup from the future then counts from since.
func (r *backupRun) due(newest *Backup) bool {
	if newest == nil {
		return true
	}
	now := telem.NewTimeStamp(r.factoryCfg.Clock.Now())
	last := newest.Time
	if last.After(now) {
		last = r.since
	}
	return !now.Before(last.Add(r.cfg.Interval))
}

// backUp downloads a backup of the Core of l and keeps it.
func (r *backupRun) backUp(ctx context.Context, l link.Link) (Backup, error) {
	if err := r.factoryCfg.Backup.checkRoom(l.Key); err != nil {
		return Backup{}, err
	}
	session, err := r.factoryCfg.Link.Session(ctx, l.Key)
	if err != nil {
		return Backup{}, err
	}
	defer session.Close()
	at := telem.NewTimeStamp(r.factoryCfg.Clock.Now().Truncate(time.Second))
	body, err := session.Download(ctx, backupPath, archiveType, struct{}{})
	if errors.Is(err, access.ErrDenied) {
		return Backup{}, driver.Failure{
			Message: "Not allowed to back up " + l.Name,
			Description: fmt.Sprintf(
				"The user %[1]s of %[2]s may not create backups. Ask an admin of "+
					"%[2]s to give this user a role with `create` on backups.",
				session.User().Name, l.Name,
			),
		}
	}
	if err != nil {
		return Backup{}, err
	}
	made, err := r.factoryCfg.Backup.store(l, at, body)
	if err != nil && !errors.IsAny(err, errHere, storage.ErrInvalidBackup) {
		err = errors.Mark(err, errCut)
	}
	if closeErr := body.Close(); closeErr != nil {
		r.factoryCfg.L.Warn("failed to close a download", zap.Error(closeErr))
	}
	return made, err
}

// prune removes the oldest backups over the number to keep, now that this Core holds
// made. After an error, the prune that follows the next backup removes them.
func (r *backupRun) prune(made Backup) error {
	err := r.factoryCfg.Backup.prune(made, r.cfg.Keep)
	if err == nil {
		return nil
	}
	return driver.Failure{
		Message: "Failed to delete an old backup of " + made.Name,
		Description: "This Core made a new backup, but it cannot delete an older one: " +
			err.Error() + ". It tries again after the next backup.",
	}
}

// show writes the status of the task: newest is the newest backup that this Core holds
// of the Core with the given name, and err is why the next one failed, if it did.
func (r *backupRun) show(
	ctx context.Context,
	name string,
	newest *Backup,
	err error,
) {
	var state StatusData
	if newest != nil {
		state.Last = &newest.Time
	}
	data, encodeErr := msgpack.NewEncodedJSON(state)
	if encodeErr != nil {
		r.factoryCfg.L.Error("failed to encode a task status", zap.Error(encodeErr))
	}
	variant, message, description := describe(name, err)
	r.ReportState(ctx, variant, message, description, data)
	r.shown = newest != nil
}

// describe returns the status of a task whose last backup of the Core with the given
// name ended with err.
func describe(name string, err error) (_ status.Variant, message, description string) {
	failed := "Failed to back up " + name
	if err == nil {
		return status.VariantSuccess, "Backed up " + name, ""
	}
	if f, ok := errors.AsType[driver.Failure](err); ok {
		return status.VariantError, f.Message, f.Description
	}
	switch {
	case errors.Is(err, link.ErrDown):
		return status.VariantWarning, "Not backed up", "The link to " + name +
			" is down. Its own status says why. This Core tries again each minute."
	case errors.IsAny(err, errCut, freighter.ErrInterrupted):
		return status.VariantWarning, "Not backed up", "The download from " + name +
			" was cut short. This Core tries again soon."
	case errors.Is(err, storage.ErrInvalidBackup):
		return status.VariantError, failed, name +
			" sent a backup that is not whole. This Core did not keep it: " +
			err.Error() + "."
	case errors.Is(err, errHere) && errors.Is(err, storage.ErrDiskFull):
		return status.VariantError, failed, "This Core has no room: " + err.Error() +
			". Free space on this Core, or delete old backups."
	case errors.Is(err, errHere):
		return status.VariantError, failed, "This Core cannot keep the backup: " +
			err.Error() + "."
	default:
		return status.VariantError, failed, name + " did not send a backup: " +
			err.Error() + "."
	}
}
