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
	"os"
	"path/filepath"
	"strings"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"go.uber.org/zap"
)

// versionFile is the file in the data directory that holds the version of the last Core
// that opened it.
const versionFile = "VERSION"

// ErrRefused is returned when this Core version does not open the data directory: a
// newer Core opened or wrote it, a restore on it did not finish, or an update to this
// version failed. Each open fails the same way until a person acts.
var ErrRefused = errors.New("data refused")

// UnknownVersion is the Backup.Version of data that no Core recorded a version for.
// Cores before 0.61.0 did not record one.
const UnknownVersion = "before-0.61.0"

// checkVersion compares cfg.Version, the version of the Core that opens the data, with
// the recorded version. It refuses data that a newer Core opened, or whose time-series
// layout this Core cannot read, and changes nothing then. For data that an older Core
// opened, it records cfg.Version. Unless cfg.UpdateBackupDisabled, it first backs up
// the metadata, marks the update, and returns it. It returns the update also when it
// fails after the mark, so that the caller undoes it.
func (b *Backups) checkVersion(cfg LayerConfig) (*Update, error) {
	current := cfg.Version
	if version.IsDev(current) {
		return nil, nil
	}
	recorded, err := b.readVersion()
	if err != nil {
		return nil, err
	}
	// UnknownVersion is older than every version.
	order := version.Compare(current, recorded)
	if order < 0 {
		return nil, newerCoreError(recorded)
	}
	if !*cfg.PointerLogEnabled {
		if err = b.checkOldLayout(); err != nil {
			return nil, err
		}
	}
	if order == 0 {
		return nil, nil
	}
	// A Core before deleteIntentsVersion cannot read the deletes of the time-series
	// engine, so any that the data holds came from a run that an undo rolled back.
	if version.Compare(recorded, deleteIntentsVersion) < 0 {
		if err = b.clearDeletes(); err != nil {
			return nil, err
		}
	}
	hasMetadata, err := b.holdsKV()
	if err != nil {
		return nil, err
	}
	var update *Update
	if hasMetadata && *cfg.UpdateBackupDisabled {
		b.cfg.L.Warn(
			"skipping the backup before the first start of a new version, so a "+
				"failed update cannot be undone",
			zap.String("from", recorded),
			zap.String("to", current),
		)
	} else if hasMetadata {
		b.cfg.L.Info(
			"backing up metadata before the first start of a new version",
			zap.String("from", recorded),
			zap.String("to", current),
		)
		backup, err := b.create(recorded)
		if err != nil {
			return nil, errors.Wrap(err, "failed to back up metadata")
		}
		b.cfg.L.Info("backed up metadata", zap.String("backup", backup.Name))
		// UpdateState relies on the marker going before the version.
		if err = xfs.WriteFile(
			b.fs,
			updateMarkerFile,
			[]byte(backup.Name+"\n"+current),
		); err != nil {
			return nil, err
		}
		update = &Update{From: recorded, To: current, backup: backup.Name, backups: b}
	}
	return update, xfs.WriteFile(b.fs, versionFile, []byte(current))
}

// deleteIntentsVersion is the first release whose time-series engine keeps the deletes
// that have not finished. The "-0" pre-release orders it before each 0.63.0 candidate,
// whose engine keeps them too.
const deleteIntentsVersion = "0.63.0-0"

// checkOldLayout refuses time-series data that only a newer Core can read, which the
// undo of an update by a Core before 0.63.0 leaves behind.
func (b *Backups) checkOldLayout() error {
	ts, err := b.openStore(cesiumDir)
	if err != nil {
		return err
	}
	err = cesium.CheckOldLayout(ts)
	if errors.Is(err, errors.ErrUnsupported) {
		return errors.Mark(err, ErrRefused)
	}
	return err
}

// segmentsVersion is the first release whose time-series engine writes segments and
// the pointer log. An update from an older release converts the old files. The "-0"
// pre-release orders it before each 0.63.0 candidate.
const segmentsVersion = "0.63.0-0"

// converts reports whether an update from version from converts the old time-series
// files.
func converts(from string) bool { return version.Compare(from, segmentsVersion) < 0 }

func (b *Backups) clearDeletes() error {
	ts, err := b.openStore(cesiumDir)
	if err != nil {
		return err
	}
	return cesium.ClearDeletes(ts)
}

// openStore returns the directory of a store, and makes it when there is none. It fails
// when name is a link to a directory that is missing, such as one on a disk that is not
// mounted.
func (b *Backups) openStore(name string) (xfs.FS, error) {
	dir, err := b.fs.Sub(name)
	if errors.Is(err, os.ErrExist) {
		return nil, errors.Combine(b.noDataError(name), err)
	}
	return dir, err
}

// errNoData marks the error for a store whose disk is not mounted. An open can get past
// it once the disk is back.
var errNoData = errors.New("no data")

func (b *Backups) noDataError(name string) error {
	return errors.Mark(errors.Newf(
		"no data at %s: mount its disk, or put the directory back",
		filepath.Join(b.cfg.Dirname, name),
	), errNoData)
}

// holdsKV reports whether the key-value store holds a database.
func (b *Backups) holdsKV() (bool, error) {
	fs := b.cfg.KVFS
	return pebblekv.Exists(fs.PathJoin(b.cfg.Dirname, kvDir), fs)
}

// checkMounted fails when the data directory has lost a store, such as while the disk
// of the store is not mounted. The store is then a link to nothing, or it is a
// key-value store that holds no database although the time-series engine holds a
// channel, which a Core makes only after the key-value store. It makes each store
// directory that is missing.
func (b *Backups) checkMounted() error {
	ts, err := b.openStore(cesiumDir)
	if err != nil {
		return err
	}
	if holdsKV, err := b.holdsKV(); err != nil || holdsKV {
		return err
	}
	holdsChannels, err := cesium.HoldsChannels(ts)
	if err != nil {
		return err
	}
	if holdsChannels {
		return b.noDataError(kvDir)
	}
	_, err = b.openStore(kvDir)
	return err
}

// readVersion returns the recorded version, or UnknownVersion when there is none.
func (b *Backups) readVersion() (string, error) {
	data, err := xfs.ReadFile(b.fs, versionFile)
	if errors.Is(err, os.ErrNotExist) {
		return UnknownVersion, nil
	}
	if err != nil {
		return "", err
	}
	recorded := strings.TrimSpace(string(data))
	if !version.Valid(recorded) {
		return "", errors.Newf("invalid version %q in %s", recorded, versionFile)
	}
	return recorded, nil
}

// newerCoreError returns the refusal of data that recorded, a newer Core, opened last.
func newerCoreError(recorded string) error {
	return errors.Mark(errors.Newf(
		"Data was last opened by Core %s. Run Core %s or newer, or undo the update "+
			"with `synnax update undo`.",
		recorded,
		recorded,
	), ErrRefused)
}

// checkCommitted refuses data that current did not commit, and changes nothing. A dev
// current opens any data. The caller holds the lock on the data directory.
func (b *Backups) checkCommitted(current string) error {
	if version.IsDev(current) {
		return nil
	}
	state, err := b.UpdateState(current)
	if err != nil || state == UpdateCommitted {
		return err
	}
	recorded, err := b.readVersion()
	if err != nil {
		return err
	}
	switch {
	case state == UpdateUndone:
		return failedUpdateError(current, recorded, nil)
	case state == UpdatePending:
		return errors.Mark(errors.New(
			"An update of the data did not finish. Start the Core on the data to undo "+
				"it, then try again.",
		), ErrRefused)
	case recorded != UnknownVersion && version.Compare(current, recorded) < 0:
		return newerCoreError(recorded)
	case recorded == UnknownVersion:
		return errors.Mark(errors.Newf(
			"Core %s has not opened the data. Start Core %s on the data, stop it, and "+
				"try again.",
			current,
			current,
		), ErrRefused)
	}
	return errors.Mark(errors.Newf(
		"Core %s has not updated the data from Core %s. Start Core %s on the data, "+
			"stop it, and try again.",
		current,
		recorded,
		current,
	), ErrRefused)
}
