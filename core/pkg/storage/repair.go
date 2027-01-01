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
	"fmt"
	"io"
	"path"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Adopt makes the metadata store of the data directory of cfgs record the database
// that the time-series files belong to, so the next open takes the files of the pointer
// log as they are. Samples that an older Core wrote to the old files after an undo of
// the conversion are not in the database after that. It is one of the two ways on after
// an open refuses with cesium.ErrIdentity, and MoveAside is the other. It calls confirm
// before it writes, and writes nothing when confirm returns false. It holds the lock of
// the directory and refuses data that this Core version did not commit, but it accepts
// data whose update to that version failed, since the refusal fails an update. It
// returns an error that wraps validate.ErrValidation, and changes nothing, when the
// metadata store records the database of the files already, when the files name no
// database, or when a MoveAside stopped before its end.
func Adopt(
	ctx context.Context,
	confirm func() bool,
	cfgs ...LayerConfig,
) (err error) {
	d, err := lockStopped(cfgs)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.lock.Close()) }()
	m, err := d.mismatch()
	if err != nil {
		return err
	}
	if m.cut {
		return errors.Wrap(
			validate.ErrValidation,
			"a `synnax repair --convert` stopped before it moved every file aside. "+
				"Run it again to finish it",
		)
	}
	if !confirm() {
		return nil
	}
	return d.storeIdentity(ctx, m.id)
}

// RepairedError is a warning of the error handler: this start found damage in the
// time-series files and repaired them, so the database can lack samples. Report lists
// them.
type RepairedError struct{ Report cesium.Report }

// Error implements error.
func (e RepairedError) Error() string {
	return fmt.Sprintf(
		"repaired damaged time-series files, and wrote storage log %d",
		e.Report.Generation,
	)
}

// damageRefusal is the text of an open with updates disabled that found damage.
const damageRefusal = "the telemetry files are damaged. Run `synnax repair` to repair " +
	"them, or start the Core, which repairs them"

// headsLostRefusal is the text of an open that found no head or log of the database
// of the time-series files, which a start does not repair.
const headsLostRefusal = "the heads and logs of the telemetry files are lost. Put " +
	"the lost `.head` and `.log` files back in the cesium directory, or run " +
	"`synnax repair`, which sets aside every segment file and starts an empty database"

// recordRefusal is the text of an open that found a record that breaks a rule, which a
// start does not repair.
const recordRefusal = "the storage log of the telemetry files holds a record that " +
	"breaks a rule. Run `synnax repair`. If it can skip the record and lose no " +
	"sample, it lists the record, then asks"

// repairAndOpen repairs the time-series data of cfg on fs, which an open refused with
// damage, an error that wraps cesium.ErrCorrupt, then opens it again, once. held is the
// database identity that db stores. A read fault can pass, so it opens again also when
// the repair found nothing. It repairs nothing when a record with no damage before it
// breaks a rule, since only a person can skip it. After a bad frame or a part that does
// not read, or with no head that passes its checks, the state before such a record is
// lost and the record can be right, so the repair skips it and reports it. It sends the
// error handler of cfg a RepairedError once the repair commits. The caller holds the
// lock of the directory.
func repairAndOpen(
	ctx context.Context,
	cfg LayerConfig,
	fs xfs.FS,
	db kv.DB,
	backups *Backups,
	held uint64,
	damage error,
) (*cesium.DB, error) {
	cfg.L.Warn(
		"the time-series files are damaged. repairing them, which can take a while",
		zap.Error(damage),
	)
	opts := tsOptions(cfg, fs, held, func(id uint64) error {
		return writeIdentity(ctx, db, id)
	})
	rep, err := cesium.Repair(
		ctx,
		path.Join(cfg.Dirname, cesiumDir),
		func(rep cesium.Report) bool {
			// A crash after the repair commits would lose the list for good.
			cfg.L.Warn(
				"found this damage in the time-series files",
				zap.Any("report", rep),
			)
			return !rep.Refused
		},
		opts...,
	)
	if committed, ok := errors.AsType[cesium.CommittedError](err); ok {
		rep = committed.Report
	}
	if rep.Refused {
		return nil, errors.Mark(damage, cesium.ErrRecordRefused)
	}
	if err != nil && !rep.Repaired {
		return nil, errors.Join(
			damage,
			errors.Wrap(err, "failed to repair the time-series files"),
		)
	}
	if rep.Repaired {
		cfg.report(RepairedError{Report: rep})
	}
	if err != nil {
		// Only the new names of the damaged files are missing, and no open reads them.
		cfg.report(errors.Wrap(
			err,
			"repaired the time-series files, and failed to set their damaged files aside",
		))
	}
	return openTS(ctx, cfg, fs, db, backups)
}

// oldLayoutMsg says why a data directory on the old storage layout has nothing to
// repair.
const oldLayoutMsg = "nothing to repair: the data directory uses the old storage layout"

// Repair repairs the time-series data of the data directory of cfgs, as cesium.Repair
// does, and returns the report. It calls confirm with the report before it writes, and
// writes nothing when confirm returns false. It holds the lock of the directory. It
// refuses data that a Restore did not finish or that LayerConfig.Version did not
// commit, as an open with updates disabled does, but it accepts data on the pointer log
// layout whose update to that version failed, so that it repairs the data that the undo
// put back. It returns a zero Report with each error: one that wraps ErrRefused while
// an update of the data has not committed, one that wraps ErrLocked while another
// process holds the directory, one that wraps cesium.ErrIdentity when the telemetry
// files belong to a database other than the one that the metadata store records, and
// one that wraps errors.ErrUnsupported when the directory uses the old storage layout.
func Repair(
	ctx context.Context,
	confirm func(cesium.Report) bool,
	cfgs ...LayerConfig,
) (rep cesium.Report, err error) {
	d, err := lockStopped(cfgs)
	if err != nil {
		return cesium.Report{}, err
	}
	defer func() {
		if err = errors.Join(err, d.lock.Close()); err != nil {
			rep = cesium.Report{}
		}
	}()
	if err = d.checkRepair(); err != nil {
		return cesium.Report{}, err
	}
	held, err := storedIdentity(d.kvFS, d.kvDir(), d.cfg.Child("kv"))
	if err != nil {
		return cesium.Report{}, err
	}
	opts := tsOptions(d.cfg, d.tsFS, held, func(id uint64) error {
		return d.storeIdentity(ctx, id)
	})
	rep, err = cesium.Repair(ctx, d.tsDir(), confirm, opts...)
	switch {
	case errors.Is(err, errors.ErrUnsupported):
		err = errors.Wrap(err, oldLayoutMsg)
	case errors.Is(err, cesium.ErrIdentity):
		err = errors.Wrap(err, identityRefusal)
	}
	return rep, err
}

// MoveAside moves aside the files of the pointer log in the data directory of cfgs, as
// cesium.UndoPointerLog does, so the next open converts the old time-series files
// again, and returns the suffix that it gave the files. Samples that only the moved
// files hold are not in the database after that. It is one of the two ways on after an
// open refuses with cesium.ErrIdentity, and Adopt is the other. It calls confirm and
// refuses data as Adopt does, but it finishes a MoveAside that stopped before its end,
// and it also refuses a directory with no old files to convert.
func MoveAside(
	confirm func() bool,
	cfgs ...LayerConfig,
) (suffix string, err error) {
	d, err := lockStopped(cfgs)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, d.lock.Close()) }()
	m, err := d.mismatch()
	if err != nil {
		return "", err
	}
	old, err := cesium.MetaFiles(m.fs)
	if err != nil {
		return "", err
	}
	if len(old) == 0 {
		return "", errors.Wrap(
			validate.ErrValidation,
			"the directory holds no telemetry files of the old storage layout to "+
				"convert",
		)
	}
	if !confirm() {
		return "", nil
	}
	return cesium.UndoPointerLog(m.fs)
}

// stoppedData is the data directory of a stopped Core, whose lock it holds.
type stoppedData struct {
	cfg  LayerConfig
	kvFS vfs.FS
	tsFS xfs.FS
	lock io.Closer
}

// lockStopped locks the data directory of cfgs. It refuses a Core that keeps its data
// in memory, and a directory that no Core started on.
func lockStopped(cfgs []LayerConfig) (stoppedData, error) {
	cfg, err := config.New(defaultLayerConfig(), cfgs...)
	if err != nil {
		return stoppedData{}, err
	}
	if *cfg.InMemory {
		return stoppedData{}, errors.Wrap(
			validate.ErrValidation,
			"nothing to repair: the storage is in memory",
		)
	}
	d := stoppedData{cfg: cfg}
	d.kvFS, d.tsFS = openFileSystems(cfg)
	if err = checkHoldsData(d.kvFS, cfg.Dirname); err != nil {
		return stoppedData{}, err
	}
	if d.lock, err = acquireLock(cfg.Dirname, d.kvFS); err != nil {
		return stoppedData{}, err
	}
	return d, nil
}

// tsDir returns the path of the Cesium directory.
func (d stoppedData) tsDir() string { return path.Join(d.cfg.Dirname, cesiumDir) }

// kvDir returns the path of the metadata store.
func (d stoppedData) kvDir() string { return d.kvFS.PathJoin(d.cfg.Dirname, kvDir) }

// mismatch is a Cesium directory whose files belong to a database other than the one
// that the metadata store records.
type mismatch struct {
	// fs is the directory, and id the identity of the database of its files.
	fs xfs.FS
	id uint64
	// cut is true when a MoveAside stopped before it renamed each file.
	cut bool
}

// mismatch returns the mismatch of d, and refuses d when it has none. It changes
// nothing.
func (d stoppedData) mismatch() (mismatch, error) {
	if err := d.checkUpdate(); err != nil {
		return mismatch{}, err
	}
	held, err := storedIdentity(d.kvFS, d.kvDir(), d.cfg.Child("kv"))
	if err != nil {
		return mismatch{}, err
	}
	var m mismatch
	exists, err := d.tsFS.Exists(d.tsDir())
	if err != nil {
		return mismatch{}, err
	}
	if exists {
		if m.fs, err = d.tsFS.Sub(d.tsDir()); err != nil {
			return mismatch{}, err
		}
		if m.id, m.cut, err = cesium.RootIdentity(m.fs); err != nil {
			return mismatch{}, err
		}
	}
	switch m.id {
	case 0:
		return mismatch{}, errors.Wrap(
			validate.ErrValidation,
			"the telemetry files name no database, so the metadata store and the "+
				"files do not disagree",
		)
	case held:
		return mismatch{}, errors.Wrap(
			validate.ErrValidation,
			"the metadata store records the database of the telemetry files already",
		)
	}
	return m, nil
}

// storeIdentity makes the metadata store of d record id as the identity of the
// database of the telemetry files.
func (d stoppedData) storeIdentity(ctx context.Context, id uint64) error {
	logger := pebblekv.NewLogger(d.cfg.Child("kv"))
	db, err := pebble.Open(d.kvDir(), &pebble.Options{
		FS:               d.kvFS,
		Logger:           logger,
		ErrorIfNotExists: true,
	})
	if err != nil {
		return errors.Wrapf(err, "failed to open the metadata store in %s", d.kvDir())
	}
	store := pebblekv.Wrap(db, pebblekv.Config{Logger: logger})
	return errors.Join(writeIdentity(ctx, store, id), store.Close())
}

// backups returns the backups of d, with a check that a Restore on d finished.
func (d stoppedData) backups() (*Backups, error) {
	backups, err := NewBackups(BackupsConfig{
		Instrumentation: d.cfg.Child("backups"),
		Dirname:         d.cfg.Dirname,
		FS:              d.tsFS,
		KVFS:            d.kvFS,
	})
	if err != nil {
		return nil, err
	}
	if err = backups.checkRestore(); err != nil {
		return nil, err
	}
	return backups, nil
}

// checkRepair refuses data that a Restore did not finish, whose update did not commit,
// or that the version of d did not commit. An undo of an update that did not commit
// puts back the data of the version before it, so a repair before the undo would change
// data that the undo then replaces. The check of the update does not depend on the
// version of d, since a development Core can start an update too. checkRepair accepts
// data on the pointer log layout that is back at an older version after the update to
// the version of d failed, as a damaged log fails that update. The time-series engine
// reads only the format that it writes, so the repair writes the format of the data,
// and the older version opens the repaired data.
func (d stoppedData) checkRepair() error {
	backups, err := d.backups()
	if err != nil {
		return err
	}
	pending, err := backups.pendingUpdate()
	if err != nil {
		return err
	}
	if pending != nil {
		return errors.Mark(errors.Newf(
			"An update of the data to Core %s did not commit. Start the Core on the "+
				"data to undo it, then run `synnax repair` again.",
			pending.version,
		), ErrRefused)
	}
	state, err := backups.UpdateState(d.cfg.Version)
	if err != nil {
		return err
	}
	if state == UpdateUndone {
		recorded, err := backups.readVersion()
		if err != nil || !converts(recorded) {
			return err
		}
	}
	return backups.checkCommitted(d.cfg.Version)
}

// checkUpdate refuses data that a Restore did not finish, or that the version of d did
// not commit. It accepts data that is back at an older version after the update to the
// version of d failed.
func (d stoppedData) checkUpdate() error {
	backups, err := d.backups()
	if err != nil {
		return err
	}
	state, err := backups.UpdateState(d.cfg.Version)
	if err != nil || state == UpdateUndone {
		return err
	}
	return backups.checkCommitted(d.cfg.Version)
}
