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
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/query"
)

const (
	// restoreMarkerFile is the file in the data directory that marks a Restore that did
	// not finish. It holds the name of the backup.
	restoreMarkerFile = "RESTORING"
	// oldStagedDir is where a Restore of a Core before 0.63.0 stages the key-value
	// store of a backup.
	oldStagedDir = kvDir + ".restore"
	// oldRetiredDir is where a Restore of a Core before 0.63.0 keeps the replaced
	// key-value store.
	oldRetiredDir = kvDir + ".old"
	// stagedDir is the directory in the key-value store that holds the store of a
	// backup while a Restore moves it in. The store can be at the top of a disk, so the
	// name must be one that no person uses there.
	stagedDir = "synnax-kv.restore"
)

// Restored describes a backup that Restore put back.
type Restored struct {
	// Backup is the backup that Restore put back.
	Backup Backup
	// OrphanedDir holds the Cesium directories of the channels that the backup has no
	// metadata for. It is empty when there were none.
	OrphanedDir string
}

// Restore puts the named backup back in the data directory and records the backup's
// version, which is the version of the Core to run on the data. It moves the Cesium
// directory of each channel that the backup has no metadata for to
// Restored.OrphanedDir, and keeps the telemetry of every other channel. It also ends an
// update that did not commit.
//
// Restore holds the lock on the data directory, so it fails while a Core runs on it. It
// returns query.ErrNotFound when there is no complete backup with the name, and an
// error without changing the data when the backup lacks a part, or while the disk of a
// store is not mounted. A failed Restore can run again, and OpenLayer does not open the
// data until one finishes. The same holds after a power loss, and a Restore that
// returned stays whole. With an error, Restore returns a zero Restored.
func (b *Backups) Restore(name string) (Restored, error) {
	return b.locked(func() (Restored, error) { return b.restore(name) })
}

// locked runs f while it holds the lock on the data directory.
func (b *Backups) locked(f func() (Restored, error)) (res Restored, err error) {
	lock, err := acquireLock(b.cfg.Dirname, b.cfg.KVFS)
	if err != nil {
		return Restored{}, err
	}
	defer func() {
		if closeErr := lock.Close(); closeErr != nil {
			// The caller can put back the binary on ErrUndone only after the lock
			// closes.
			if errors.Is(err, ErrUndone) {
				err, closeErr = closeErr, err
			}
			res, err = Restored{}, errors.Combine(err, closeErr)
		}
	}()
	return f()
}

// restore is Restore for a caller that holds the lock on the data directory.
func (b *Backups) restore(name string) (res Restored, err error) {
	backups, err := b.List()
	if err != nil {
		return Restored{}, err
	}
	backup, ok := lo.Find(backups, func(bk Backup) bool { return bk.Name == name })
	if !ok {
		return Restored{}, errors.Wrapf(query.ErrNotFound, "backup %s", name)
	}
	if err = b.recoverRetiredKV(); err != nil {
		return Restored{}, err
	}
	if err = b.checkStores(); err != nil {
		return Restored{}, err
	}
	src, err := b.extract(name)
	defer func() {
		if rmErr := b.fs.Remove(extractedDir(name)); rmErr != nil {
			res, err = Restored{}, errors.Combine(err, rmErr)
		}
	}()
	if err != nil {
		return Restored{}, err
	}
	if exists, err := src.Exists(kvDir); err != nil {
		return Restored{}, err
	} else if !exists {
		return Restored{}, errors.Newf("backup %s has no %s directory", name, kvDir)
	}
	// A backup of a database on the pointer log holds no Cesium directory, and the
	// restore leaves the Cesium files as they are.
	holdsTS, err := src.Exists(cesiumDir)
	if err != nil {
		return Restored{}, err
	}
	if err = xfs.WriteFile(b.fs, restoreMarkerFile, []byte(name)); err != nil {
		return Restored{}, err
	}
	var orphaned string
	if holdsTS {
		if orphaned, err = b.restoreTS(src); err != nil {
			return Restored{}, err
		}
	}
	if err = b.replaceKV(src); err != nil {
		return Restored{}, err
	}
	// A data directory that no Core recorded a version for has no version file.
	if backup.Version == UnknownVersion {
		err = b.fs.Remove(versionFile)
	} else {
		err = xfs.WriteFile(b.fs, versionFile, []byte(backup.Version))
	}
	if err != nil {
		return Restored{}, err
	}
	if err = b.fs.Remove(updateMarkerFile); err != nil {
		return Restored{}, err
	}
	// This sync makes each change above durable before the restore marker goes, so an
	// update marker cannot stay after it.
	if err = b.fs.SyncDir(""); err != nil {
		return Restored{}, err
	}
	if err = b.fs.Remove(restoreMarkerFile); err != nil {
		return Restored{}, err
	}
	if err = b.fs.SyncDir(""); err != nil {
		return Restored{}, err
	}
	res = Restored{Backup: backup}
	if orphaned != "" {
		res.OrphanedDir = filepath.Join(b.cfg.Dirname, filepath.FromSlash(orphaned))
	}
	return res, nil
}

// ErrUndone is returned when an earlier undo already restored the newest backup.
var ErrUndone = errors.New("update already undone")

// Undo restores the newest backup, as Restore does. When a Restore did not finish, Undo
// finishes it instead. It returns an error when there is no backup. When an earlier
// undo already restored the newest backup and the lock closes, it returns ErrUndone
// and that backup in Restored.Backup. With any other error, it returns a zero Restored.
func (b *Backups) Undo() (Restored, error) {
	return b.locked(func() (Restored, error) {
		pending, err := xfs.ReadFile(b.fs, restoreMarkerFile)
		if err == nil {
			return b.restore(string(pending))
		}
		if !errors.Is(err, os.ErrNotExist) {
			return Restored{}, err
		}
		backups, err := b.List()
		if err != nil {
			return Restored{}, err
		}
		if len(backups) == 0 {
			return Restored{}, errors.New(
				"there is no update to undo: the data has no backups",
			)
		}
		newest := backups[len(backups)-1]
		recorded, err := b.readVersion()
		if err != nil {
			return Restored{}, err
		}
		if recorded == newest.Version {
			return Restored{Backup: newest}, errors.Mark(errors.Newf(
				"The last update is already undone. To restore backup %s again, "+
					"run `synnax update undo %s`.",
				newest.Name,
				newest.Name,
			), ErrUndone)
		}
		return b.restore(newest.Name)
	})
}

// extract unpacks the archive of the named backup into an empty directory and returns
// it.
func (b *Backups) extract(name string) (xfs.FS, error) {
	dir := extractedDir(name)
	if err := b.fs.Remove(dir); err != nil {
		return nil, err
	}
	dst, err := b.fs.Sub(dir)
	if err != nil {
		return nil, err
	}
	archive := path.Join(backupsDir, name+archiveExt)
	if err = extractArchive(b.fs, archive, dst, restorable); err != nil {
		return nil, err
	}
	return dst, nil
}

// checkStores fails when the time-series engine is a link to nothing, or when
// checkMounted fails. With no entry for the key-value store, a person removed it, so a
// Restore makes it again. A Restore that stopped can leave the store with no database.
// Its copy of the backup is then in stagedDir, and the next Restore goes on.
func (b *Backups) checkStores() error {
	if _, err := b.openStore(cesiumDir); err != nil {
		return err
	}
	if exists, err := b.hasKVEntry(); err != nil || !exists {
		return err
	}
	staged, err := b.fs.Exists(path.Join(kvDir, stagedDir))
	if err != nil || staged {
		return err
	}
	if err = b.checkMounted(); errors.Is(err, errNoData) {
		return errors.Mark(errors.Newf(
			"%s. To make the store again from the backup, move %s away",
			err.Error(),
			filepath.Join(b.cfg.Dirname, kvDir),
		), errNoData)
	}
	return err
}

// hasKVEntry reports whether the data directory has an entry for the key-value store, a
// link to nothing included.
func (b *Backups) hasKVEntry() (bool, error) {
	// KVFS lists a link to nothing, which b.fs skips.
	entries, err := b.cfg.KVFS.List(b.cfg.Dirname)
	return slices.Contains(entries, kvDir), err
}

// restorable reports whether a Restore puts back the archive entry called name. A Core
// before 0.63.0 archived everything in the directory of the key-value store, which can
// be the top of a disk.
func restorable(name string) bool {
	file, ok := strings.CutPrefix(name, kvDir+"/")
	return !ok || pebblekv.IsFile(file)
}

// extractedDir returns the directory that extract unpacks the named backup into.
func extractedDir(name string) string {
	return path.Join(backupsDir, name+".restore")
}

// checkRestore returns an error when a Restore did not finish.
func (b *Backups) checkRestore() error {
	name, err := xfs.ReadFile(b.fs, restoreMarkerFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Mark(errors.Newf(
		"The restore of backup %s did not finish. Run `synnax update undo %s` again.",
		name,
		name,
	), ErrRefused)
}

// restoreTS puts back the Cesium metadata of the backup src. It returns the path of the
// directory that holds the channels the backup does not know, or an empty string when
// there are none.
func (b *Backups) restoreTS(src xfs.FS) (string, error) {
	ts, err := b.openStore(cesiumDir)
	if err != nil {
		return "", err
	}
	tsBackup, err := src.Sub(cesiumDir)
	if err != nil {
		return "", err
	}
	if err = cesium.RestoreMeta(ts, tsBackup, cesium.OrphansDir); err != nil {
		return "", err
	}
	if exists, err := ts.Exists(cesium.OrphansDir); err != nil || !exists {
		return "", err
	}
	// The directory stays in the Cesium directory, which can be on another disk than
	// the rest of the data. A rename cannot cross disks.
	var dir string
	for at := time.Now().Unix(); ; at++ {
		dir = fmt.Sprintf("%s-%d", cesium.OrphansDir, at)
		if exists, err := ts.Exists(dir); err != nil {
			return "", err
		} else if !exists {
			break
		}
	}
	if err := ts.Rename(cesium.OrphansDir, dir); err != nil {
		return "", err
	}
	if err := ts.SyncDir(""); err != nil {
		return "", err
	}
	return path.Join(cesiumDir, dir), nil
}

// replaceKV replaces the key-value store with the copy in the backup src. It works
// inside the directory of the store, which can be a link or a mount point, and keeps
// each entry there that is not a file of the store. The files of the live store stay
// until the copy is complete.
func (b *Backups) replaceKV(src xfs.FS) error {
	kv, err := src.Sub(kvDir)
	if err != nil {
		return err
	}
	live, err := b.openStore(kvDir)
	if err != nil {
		return err
	}
	staged, err := live.Sub(stagedDir)
	if err != nil {
		return err
	}
	// A Restore that stopped can leave files in stagedDir. Only the files go: while the
	// store has no database, checkStores lets a Restore go on only if stagedDir exists.
	stale, err := staged.List("")
	if err != nil {
		return err
	}
	for _, info := range stale {
		if err = staged.Remove(info.Name()); err != nil {
			return err
		}
	}
	if err = xfs.CopyDir(kv, staged, ""); err != nil {
		return err
	}
	// After a power loss from here on, the copy or the whole store is in place, so
	// checkStores lets the next Restore go on.
	if err = live.SyncDir(""); err != nil {
		return err
	}
	replaced, _, err := listKV(live)
	if err != nil {
		return err
	}
	for _, name := range replaced {
		if err = live.Remove(name); err != nil {
			return err
		}
	}
	restored, err := staged.List("")
	if err != nil {
		return err
	}
	for _, info := range restored {
		name := info.Name()
		if err = live.Rename(path.Join(stagedDir, name), name); err != nil {
			return err
		}
	}
	if err = live.Remove(stagedDir); err != nil {
		return err
	}
	return live.SyncDir("")
}

// listKV returns the names of the files of the key-value store in its directory kv, and
// those of the other entries there.
func listKV(kv xfs.FS) (files, others []string, err error) {
	infos, err := kv.List("")
	if err != nil {
		return nil, nil, err
	}
	for _, info := range infos {
		if !info.IsDir() && pebblekv.IsFile(info.Name()) {
			files = append(files, info.Name())
		} else {
			others = append(others, info.Name())
		}
	}
	return files, others, nil
}

// recoverRetiredKV puts back the store, or the link to it, that a Restore of a Core
// before 0.63.0 moved to oldRetiredDir before it stopped, and removes the copy that the
// Restore staged. Such a Restore moves the store only while its copy is staged. Without
// the copy, or with a store in place, a person can have made oldRetiredDir, so it
// stays.
func (b *Backups) recoverRetiredKV() error {
	for _, name := range []string{restoreMarkerFile, oldStagedDir} {
		if exists, err := b.fs.Exists(name); err != nil || !exists {
			return err
		}
	}
	exists, err := b.hasKVEntry()
	if err != nil {
		return err
	}
	if !exists {
		// There was no store to move when a person removed it before that Restore.
		err = errors.Skip(b.fs.Rename(oldRetiredDir, kvDir), os.ErrNotExist)
		if err != nil {
			return err
		}
	}
	return b.fs.Remove(oldStagedDir)
}
