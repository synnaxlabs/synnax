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
	"os"
	"sync"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

const (
	// rebuildDir is the directory in the data directory that a Rebuild unpacks the
	// backup into. Its name differs from restoreMarkerFile in more than case, because
	// macOS and Windows take two such names for one.
	rebuildDir = restoreMarkerFile + ".unpacked"
	// lostFoundDir is the directory that Linux makes at the top of a disk.
	lostFoundDir = "lost+found"
	// rebuildMark is what restoreMarkerFile holds for a Rebuild. No backup has this
	// name. An empty file does not mark a Rebuild: a Core before 0.63.0 did not sync
	// the file, so a power loss during its Restore can leave it empty.
	rebuildMark = "rebuild"
)

// rebuiltKey is the key that a Rebuild sets in the key-value store and that TakeRebuilt
// deletes. It is in the store before the backup of an update, so an undo that puts back
// the store from before the first start, with the auto start of each task on, brings
// the key back too.
var rebuiltKey = []byte("core.rebuilt")

// errRebuilding refuses data that a Rebuild did not finish. No Core opened it.
var errRebuilding = errors.Mark(errors.New(
	"`synnax restore` did not finish on this data. Run it again with the same backup, "+
		"or move the data folder away.",
), ErrRefused)

// RebuildConfig is the configuration of a Rebuild.
type RebuildConfig struct {
	// Backup is the archive that Layer.WriteBackup wrote.
	//
	// [REQUIRED]
	Backup io.ReadSeeker
	// Confirm reports whether to go on. Rebuild calls it once, after it checked the
	// data directory and the backup, and before it changes the data directory.
	//
	// [REQUIRED]
	Confirm func() bool
	// CheckStore returns an error to refuse the metadata store of the backup, before
	// Rebuild changes the data. The store is read-only.
	//
	// [REQUIRED]
	CheckStore func(ctx context.Context, store kv.DB) error
	// ChangeStore changes the metadata store of the backup, after CheckStore and before
	// Rebuild changes the data. A Rebuild that starts over calls it on a new copy of
	// the backup, so the data holds its changes once.
	//
	// [REQUIRED]
	ChangeStore func(ctx context.Context, store kv.DB) error
	// WriteKeyFile writes the file KeyFilename to the data directory. Rebuild calls it
	// after ChangeStore, while no Core can open the data.
	//
	// [REQUIRED]
	WriteKeyFile func() error
	// KeyFilename is the name of the file in the data directory that holds the secrets
	// key. Rebuild accepts a data directory with this file in it, because a refused
	// start leaves one.
	//
	// [REQUIRED]
	KeyFilename string
}

var _ config.Config[RebuildConfig] = RebuildConfig{}

// Override implements config.Config.
func (c RebuildConfig) Override(other RebuildConfig) RebuildConfig {
	c.Backup = override.Nil(c.Backup, other.Backup)
	c.Confirm = override.Nil(c.Confirm, other.Confirm)
	c.CheckStore = override.Nil(c.CheckStore, other.CheckStore)
	c.ChangeStore = override.Nil(c.ChangeStore, other.ChangeStore)
	c.WriteKeyFile = override.Nil(c.WriteKeyFile, other.WriteKeyFile)
	c.KeyFilename = override.String(c.KeyFilename, other.KeyFilename)
	return c
}

// Validate implements config.Config.
func (c RebuildConfig) Validate() error {
	v := validate.New()
	v.NotNil("backup", c.Backup)
	v.NotNil("confirm", c.Confirm)
	v.NotNil("check_store", c.CheckStore)
	v.NotNil("change_store", c.ChangeStore)
	v.NotNil("write_key_file", c.WriteKeyFile)
	v.NotEmptyString("key_filename", c.KeyFilename)
	return v.Error()
}

// Rebuild puts a backup of a lost Core into the empty data directory of layer, and
// records the version of the backup. It makes the directory when there is none. The
// metadata store then holds the records and the identity of the lost Core, and
// TakeRebuilt returns true once. The backup holds no telemetry, so the time-series
// store starts empty.
//
// It reports whether it put the backup back, which is false with a nil error when
// Confirm returns false. It returns an error that wraps validate.ErrValidation when the
// directory holds other data or the version of the backup does not fit the Core,
// ErrLocked while a Core uses the directory, and ErrDiskFull with no room for the
// backup. None of these changes the data. When Rebuild fails later, or after a power
// loss, OpenLayer refuses the data until a Rebuild finishes, and a Rebuild can start
// over.
func Rebuild(ctx context.Context, cfg RebuildConfig, layer LayerConfig) (
	done bool,
	err error,
) {
	if cfg, err = config.New(RebuildConfig{}, cfg); err != nil {
		return false, err
	}
	if layer, err = config.New(defaultLayerConfig(), layer); err != nil {
		return false, err
	}
	if *layer.InMemory {
		return false, errors.Wrap(
			validate.ErrValidation,
			"a Core that keeps its data in memory takes no backup",
		)
	}
	kvFS, fs, lock, err := lockStorageDir(layer)
	if err != nil {
		return false, err
	}
	defer func() {
		if err = errors.Combine(err, lock.Close()); err != nil {
			done = false
		}
	}()
	backups, err := NewBackups(BackupsConfig{
		Instrumentation: layer.Child("backups"),
		Dirname:         layer.Dirname,
		FS:              fs,
		KVFS:            kvFS,
		Clock:           layer.Clock,
	})
	if err != nil {
		return false, err
	}
	recorded, err := backups.checkRebuild(cfg, layer.Version)
	if err != nil || !cfg.Confirm() {
		return false, err
	}
	if err = backups.rebuild(ctx, cfg, recorded); err != nil {
		return false, err
	}
	syncStorageDir(layer, fs)
	return true, nil
}

// checkRebuild refuses a data directory that is not empty, a backup that is damaged or
// that the Core of version current does not take, and a disk with no room. It changes
// nothing, and returns the version of the backup.
func (b *Backups) checkRebuild(cfg RebuildConfig, current string) (string, error) {
	if err := b.checkEmpty(cfg.KeyFilename); err != nil {
		return "", err
	}
	recorded, err := CheckBackup(cfg.Backup)
	if err != nil {
		return "", err
	}
	if err = checkBackupVersion(current, recorded); err != nil {
		return "", err
	}
	size, err := cfg.Backup.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	if _, err = cfg.Backup.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return recorded, b.checkRebuildRoom(uint64(size))
}

// checkBackupVersion refuses a backup of version recorded that the Core of version
// current cannot open. A dev build takes each backup, as it opens any data.
func checkBackupVersion(current, recorded string) error {
	switch {
	case version.IsDev(current):
		return nil
	case recorded == UnknownVersion:
		return errors.Wrap(
			validate.ErrValidation,
			"the backup names no version, because a dev build of the Core made it. "+
				"Only a dev build can restore it",
		)
	case version.Compare(current, recorded) < 0:
		return errors.Wrapf(
			validate.ErrValidation,
			"the backup is from Core %s, and this is Core %s. Restore it with "+
				"Core %s or newer",
			recorded,
			current,
			recorded,
		)
	}
	return nil
}

// checkRebuildRoom returns ErrDiskFull when the disk of the data directory has no room
// for a backup of size bytes, which a Rebuild unpacks and then copies.
func (b *Backups) checkRebuildRoom(size uint64) error {
	usage, err := b.cfg.KVFS.GetDiskUsage(b.cfg.Dirname)
	if errors.Is(err, vfs.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	if needed := 2 * size; usage.AvailBytes < needed {
		return backupRoomError{needed: needed, available: usage.AvailBytes}
	}
	return nil
}

// checkEmpty returns an error unless the data directory is empty. The directories of
// the stores can be there, since each can be a link to another disk, and so can the
// files that a refused start leaves and the marker that a Rebuild began to write. With
// a whole marker, the directory can hold anything.
func (b *Backups) checkEmpty(keyFilename string) error {
	marker, err := xfs.ReadFile(b.fs, restoreMarkerFile)
	if err == nil && string(marker) == rebuildMark {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// KVFS lists a link to nothing, which b.fs skips.
	entries, err := b.cfg.KVFS.List(b.cfg.Dirname)
	if err != nil {
		return err
	}
	for _, name := range entries {
		switch name {
		case lockFile,
			rebuildDir,
			lostFoundDir,
			keyFilename,
			restoreMarkerFile + ".tmp":
			continue
		case kvDir, cesiumDir, backupsDir:
			if name, err = b.firstFile(name); err != nil {
				return err
			}
		}
		if name != "" {
			return errors.Wrapf(
				validate.ErrValidation,
				"%s is not empty: it holds %s. The folder of a Core that was just "+
					"installed counts too, because the Core started once. Stop the "+
					"Core, move the folder away, and run the command again",
				b.cfg.Dirname,
				name,
			)
		}
	}
	return nil
}

// firstFile returns the path of an entry in the directory of the store called name, or
// "" when it is empty. The key-value store can be at the top of a disk, so only its own
// files count there.
func (b *Backups) firstFile(name string) (string, error) {
	fs, err := b.openStore(name)
	if err != nil {
		return "", err
	}
	infos, err := fs.List("")
	if err != nil {
		return "", err
	}
	for _, info := range infos {
		file := info.Name()
		if file == lostFoundDir || (name == kvDir && !pebblekv.IsFile(file)) {
			continue
		}
		return name + "/" + file, nil
	}
	return "", nil
}

// rebuild is Rebuild after the checks, for a caller that holds the lock on the data
// directory.
func (b *Backups) rebuild(
	ctx context.Context,
	cfg RebuildConfig,
	recorded string,
) (err error) {
	defer func() { err = errors.Combine(err, xfs.Remove(b.fs, rebuildDir)) }()
	src, err := b.extractTo(rebuildDir, cfg.Backup)
	if err != nil {
		return err
	}
	if err = b.checkRebuildStore(ctx, cfg); err != nil {
		return err
	}
	if err = b.changeRebuildStore(ctx, cfg); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = xfs.WriteFile(b.fs, restoreMarkerFile, []byte(rebuildMark)); err != nil {
		return err
	}
	if err = cfg.WriteKeyFile(); err != nil {
		return err
	}
	if err = b.replaceKV(src); err != nil {
		return err
	}
	// Nothing removes the copy after the marker goes.
	if err = xfs.Remove(b.fs, rebuildDir); err != nil {
		return err
	}
	return b.finishRestore(recorded)
}

// checkRebuildStore calls CheckStore of cfg on the unpacked metadata store.
func (b *Backups) checkRebuildStore(ctx context.Context, cfg RebuildConfig) error {
	dir := b.cfg.KVFS.PathJoin(b.cfg.Dirname, rebuildDir, kvDir)
	store, err := openReadOnly(b.cfg.KVFS, dir, b.cfg.Child("kv"))
	if err != nil {
		return err
	}
	return errors.Combine(cfg.CheckStore(ctx, store), store.Close())
}

// changeRebuildStore calls ChangeStore of cfg on the unpacked metadata store, and sets
// rebuiltKey in it.
func (b *Backups) changeRebuildStore(ctx context.Context, cfg RebuildConfig) error {
	dir := b.cfg.KVFS.PathJoin(b.cfg.Dirname, rebuildDir, kvDir)
	logger := &copyLogger{Instrumentation: b.cfg.Child("kv")}
	err := changeStore(
		unlockedFS{FS: b.cfg.KVFS},
		dir,
		logger,
		func(store kv.DB) error {
			if err := cfg.ChangeStore(ctx, store); err != nil {
				return err
			}
			return store.Set(ctx, rebuiltKey, []byte{})
		},
	)
	return errors.Join(err, logger.fatal)
}

// copyLogger is the logger of a store that Rebuild throws away when a change of it
// fails. Pebble calls Fatalf when the disk fails, and the logger of a live store then
// ends the process. copyLogger keeps the error instead, so that Rebuild returns it.
type copyLogger struct {
	alamos.Instrumentation
	once sync.Once
	// fatal is the first fatal error. Read it after the store closed.
	fatal error
}

var _ pebble.Logger = (*copyLogger)(nil)

// Infof implements pebble.Logger.
func (l *copyLogger) Infof(format string, args ...any) { l.L.Infof(format, args...) }

// Errorf implements pebble.Logger.
func (l *copyLogger) Errorf(format string, args ...any) {
	l.L.Error(fmt.Sprintf(format, args...))
}

// Fatalf implements pebble.Logger.
func (l *copyLogger) Fatalf(format string, args ...any) {
	l.once.Do(func() { l.fatal = errors.Newf(format, args...) })
}

// TakeRebuilt reports whether a Rebuild made the metadata store of tx, and deletes what
// says so in tx. After tx commits, it returns false. The store must come from
// OpenLayer.
func TakeRebuilt(ctx context.Context, tx kv.Tx) (bool, error) {
	_, closer, err := tx.Get(rebuiltKey)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = closer.Close(); err != nil {
		return false, err
	}
	if err = tx.Delete(ctx, rebuiltKey); err != nil {
		return false, err
	}
	return true, nil
}
