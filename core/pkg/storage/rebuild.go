// Copyright 2027 Synnax Labs, Inc.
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
	"io"
	"os"
	"strings"

	"github.com/cockroachdb/pebble/v2/vfs"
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
	// Confirm reports whether to go on. Rebuild calls it once, after CheckStore, and
	// before it changes the data directory.
	//
	// [REQUIRED]
	Confirm func() bool
	// CheckStore returns an error to refuse the metadata store of the backup. Rebuild
	// calls it after it checked the data directory and the backup. The store is
	// read-only.
	//
	// [REQUIRED]
	CheckStore func(ctx context.Context, store kv.DB) error
	// ChangeStore changes the metadata store of the backup, after Confirm and before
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
// store starts empty. Rebuild holds the metadata store in memory while it works.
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
	if err != nil {
		return false, err
	}
	mem, err := unpackStore(cfg.Backup)
	if err != nil {
		return false, err
	}
	if err = backups.checkRebuildStore(ctx, cfg, mem); err != nil || !cfg.Confirm() {
		return false, err
	}
	if err = backups.rebuild(ctx, cfg, mem, recorded); err != nil {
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
// for a backup of size bytes.
func (b *Backups) checkRebuildRoom(size uint64) error {
	usage, err := b.cfg.KVFS.GetDiskUsage(b.cfg.Dirname)
	if errors.Is(err, vfs.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	if usage.AvailBytes < size {
		return backupRoomError{needed: size, available: usage.AvailBytes}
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

// rebuild is Rebuild after Confirm, for a caller that holds the lock on the data
// directory. The metadata store of the backup is in mem.
func (b *Backups) rebuild(
	ctx context.Context,
	cfg RebuildConfig,
	mem *vfs.MemFS,
	recorded string,
) error {
	err := b.changeRebuildStore(ctx, cfg, mem)
	if err != nil {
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
	if err = b.replaceKV(func(dst xfs.FS) error {
		return writeStore(mem, dst)
	}); err != nil {
		return err
	}
	return b.finishRestore(recorded)
}

// unpackStore returns a filesystem in memory that holds the metadata store of the
// backup in r, in kvDir. Pebble writes to a store when it opens it, and tries a write
// that fails again without end, so on a full disk the open would never return.
func unpackStore(r io.Reader) (*vfs.MemFS, error) {
	mem := vfs.NewMem()
	if err := mem.MkdirAll(kvDir, 0o700); err != nil {
		return nil, err
	}
	if err := visitArchive(
		r,
		func(entry string) bool {
			return strings.HasPrefix(entry, kvDir+"/") && restorable(entry)
		},
		func(entry string, _ bool, r io.Reader) error {
			f, err := mem.Create(entry, vfs.WriteCategoryUnspecified)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, r)
			return errors.Combine(err, f.Close())
		},
	); err != nil {
		return nil, err
	}
	return mem, nil
}

// writeStore writes the metadata store in mem to dst, and syncs it.
func writeStore(mem *vfs.MemFS, dst xfs.FS) error {
	names, err := mem.List(kvDir)
	if err != nil {
		return err
	}
	for _, name := range names {
		data, err := mem.UnsafeGetFileDataBuffer(mem.PathJoin(kvDir, name))
		if err != nil {
			return err
		}
		if err = xfs.WriteFile(dst, name, data); err != nil {
			return err
		}
	}
	return nil
}

// checkRebuildStore calls CheckStore of cfg on the metadata store in fs.
func (b *Backups) checkRebuildStore(
	ctx context.Context,
	cfg RebuildConfig,
	fs vfs.FS,
) error {
	store, err := openReadOnly(fs, kvDir, b.cfg.Child("kv"))
	if err != nil {
		return err
	}
	return errors.Combine(cfg.CheckStore(ctx, store), store.Close())
}

// changeRebuildStore calls ChangeStore of cfg on the metadata store in fs, and sets
// rebuiltKey in it.
func (b *Backups) changeRebuildStore(
	ctx context.Context,
	cfg RebuildConfig,
	fs vfs.FS,
) error {
	return changeStore(
		unlockedFS{FS: fs},
		kvDir,
		b.cfg.Child("kv"),
		func(store kv.DB) error {
			if err := cfg.ChangeStore(ctx, store); err != nil {
				return err
			}
			return store.Set(ctx, rebuiltKey, []byte{})
		},
	)
}

// TakeRebuilt reports whether a Rebuild made the metadata store of tx, and deletes what
// says so in tx. After tx commits, it returns false.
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
