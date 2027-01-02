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
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const (
	kvDir         = "kv"
	cesiumDir     = "cesium"
	backupsDir    = "backups"
	partialSuffix = ".partial"
	keptBackups   = 3
)

// backupFile matches the archive of a complete backup: the Unix seconds of the backup,
// padded so that names sort by time, and the version of the data.
var backupFile = regexp.MustCompile(`^((\d{10})-(.+))\.tar$`)

// Backup is a copy of the metadata in a data directory: the key-value store, and the
// metadata of each Cesium channel when the database is not on the pointer log or the
// update converts it. It holds no telemetry.
type Backup struct {
	// Name names the backup. Its archive in the backups directory is Name with a .tar
	// extension.
	Name string
	// Time is when the backup was taken, to the second.
	Time time.Time
	// Version is the version of the Core that last opened the data before the backup,
	// or UnknownVersion when no Core recorded one.
	Version string
}

// BackupsConfig is the configuration for the metadata backups of a data directory.
type BackupsConfig struct {
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Dirname is the data directory. It must exist.
	//
	// [REQUIRED]
	Dirname string
	// FS is the file system that holds Dirname.
	//
	// [OPTIONAL] - Defaults to xfs.Default.
	FS xfs.FS
	// KVFS is the file system of the key-value store. It also locks Dirname, so that a
	// restore and a Core never run on the data at once. A restore also reads the
	// metadata stores through it.
	//
	// [OPTIONAL] - Defaults to vfs.Default.
	KVFS vfs.FS
	// Clock times the messages of a restore.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

var _ config.Config[BackupsConfig] = BackupsConfig{}

var defaultBackupsConfig = BackupsConfig{
	FS:    xfs.Default,
	KVFS:  vfs.Default,
	Clock: xtime.Real,
}

// Override implements config.Config.
func (cfg BackupsConfig) Override(other BackupsConfig) BackupsConfig {
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.Dirname = override.String(cfg.Dirname, other.Dirname)
	cfg.FS = override.Nil(cfg.FS, other.FS)
	cfg.KVFS = override.Nil(cfg.KVFS, other.KVFS)
	cfg.Clock = override.Nil(cfg.Clock, other.Clock)
	return cfg
}

// Validate implements config.Config.
func (cfg BackupsConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("dirname", cfg.Dirname)
	v.NotNil("fs", cfg.FS)
	v.NotNil("kv_fs", cfg.KVFS)
	v.NotNil("clock", cfg.Clock)
	return v.Error()
}

// Backups are the metadata backups of a data directory. A Core takes one before a new
// version first opens the data, and keeps the newest three.
type Backups struct {
	cfg BackupsConfig
	fs  xfs.FS
}

// NewBackups returns the backups of the data directory in the configuration. It returns
// an error that matches fs.ErrNotExist when the data directory does not exist.
func NewBackups(cfgs ...BackupsConfig) (*Backups, error) {
	cfg, err := config.New(defaultBackupsConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	if _, err = cfg.FS.Stat(cfg.Dirname); err != nil {
		return nil, err
	}
	fs, err := cfg.FS.Sub(cfg.Dirname)
	if err != nil {
		return nil, err
	}
	return &Backups{cfg: cfg, fs: fs}, nil
}

// List returns the complete backups, oldest first.
func (b *Backups) List() ([]Backup, error) {
	if exists, err := b.fs.Exists(backupsDir); err != nil || !exists {
		return nil, err
	}
	infos, err := b.fs.List(backupsDir)
	if err != nil {
		return nil, err
	}
	var backups []Backup
	for _, info := range infos {
		match := backupFile.FindStringSubmatch(info.Name())
		if info.IsDir() || match == nil {
			continue
		}
		seconds, err := strconv.ParseInt(match[2], 10, 64)
		if err != nil {
			return nil, err
		}
		backups = append(backups, Backup{
			Name:    match[1],
			Time:    time.Unix(seconds, 0),
			Version: listedVersion(match[3]),
		})
	}
	return backups, nil
}

// listedVersion returns the version that a backup's name holds. A name without a
// valid version, such as the "unknown" that 0.61 Cores wrote, holds UnknownVersion.
func listedVersion(v string) string {
	if version.Valid(v) {
		return v
	}
	return UnknownVersion
}

// create archives the metadata in a new backup labeled with version v, then removes all
// but the newest keptBackups backups.
func (b *Backups) create(v string) (Backup, error) {
	if err := b.removePartial(); err != nil {
		return Backup{}, err
	}
	now := time.Now()
	backup := Backup{
		Name:    fmt.Sprintf("%010d-%s", now.Unix(), v),
		Time:    time.Unix(now.Unix(), 0),
		Version: v,
	}
	ts, err := b.openStore(cesiumDir)
	if err != nil {
		return Backup{}, err
	}
	metaFiles, err := cesium.MetaFiles(ts)
	if err != nil {
		return Backup{}, err
	}
	pointerLog, err := cesium.HoldsPointerLog(ts)
	if err != nil {
		return Backup{}, err
	}
	kv, err := b.openStore(kvDir)
	if err != nil {
		return Backup{}, err
	}
	kvFiles, others, err := listKV(kv)
	if err != nil {
		return Backup{}, err
	}
	if len(others) > 0 {
		b.cfg.L.Warn(
			"left out of the backup what is not a file of the key-value store",
			zap.String("backup", backup.Name),
			zap.Strings("entries", others),
		)
	}
	files := make([]string, 0, len(kvFiles)+len(metaFiles))
	for _, file := range kvFiles {
		files = append(files, path.Join(kvDir, file))
	}
	// A backup of a database on the pointer log holds no Cesium directory, and its
	// restore leaves the Cesium files as they are. A backup before a conversion holds
	// one even when an undo by an older Core left the files of an earlier conversion:
	// that Core restores no backup without it.
	dirs := []string{kvDir}
	if !pointerLog || converts(v) {
		dirs = append(dirs, cesiumDir)
		for _, file := range metaFiles {
			files = append(files, path.Join(cesiumDir, file))
		}
	}
	if err = b.writeBackup(backup.Name, dirs, files); err != nil {
		return Backup{}, err
	}
	if err = b.prune(); err != nil {
		return Backup{}, err
	}
	return backup, nil
}

// writeBackup writes the archive of the backup named name, with dirs and files, and
// makes it durable.
func (b *Backups) writeBackup(name string, dirs, files []string) error {
	if _, err := b.fs.Sub(backupsDir); err != nil {
		return err
	}
	// A power loss can keep the update marker, which names the backup, and drop a
	// directory whose entry is not durable.
	if err := b.fs.SyncDir(""); err != nil {
		return err
	}
	archive := path.Join(backupsDir, name+archiveExt)
	partial := archive + partialSuffix
	if err := writeArchive(b.fs, partial, dirs, files); err != nil {
		return err
	}
	if err := xfs.Replace(b.fs, partial, archive); err != nil {
		return err
	}
	return b.fs.SyncDir(backupsDir)
}

// removePartial removes the backups that a failed or interrupted create left.
func (b *Backups) removePartial() error {
	if exists, err := b.fs.Exists(backupsDir); err != nil || !exists {
		return err
	}
	infos, err := b.fs.List(backupsDir)
	if err != nil {
		return err
	}
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), partialSuffix) {
			if err = xfs.Remove(b.fs, path.Join(backupsDir, info.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// prune removes all but the newest keptBackups backups.
func (b *Backups) prune() error {
	backups, err := b.List()
	if err != nil {
		return err
	}
	for _, old := range backups[:max(len(backups)-keptBackups, 0)] {
		archive := path.Join(backupsDir, old.Name+archiveExt)
		if err = xfs.Remove(b.fs, archive); err != nil {
			return err
		}
	}
	return nil
}
