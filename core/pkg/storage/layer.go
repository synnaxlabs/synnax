// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// All included pebble code is copyrighted by the cockroachdb team, and is licensed
// under the BSD 3-Clause License. See the repository file license/BSD-3-Clause.txt for
// more information.

// Package storage provides entities for managing node local storage. Synnax implements
// two database classes for storing its data:
//
//  1. A key-value store (implementing the kv.DB interface) for storing cluster wide
//     metadata.
//  2. A time-series engine (Cesium) for writing frames of telemetry.
//
// The storage package does not manage distributed storage.
package storage

import (
	"cmp"
	"context"
	"io"
	"io/fs"
	"math/rand/v2"
	"path"
	"syscall"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// LayerConfig is used to configure the Synnax storage layer. See fields for details on
// defining the configuration.
type LayerConfig struct {
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// InMemory defines whether the node should use a memory-backed file system.
	//
	// [OPTIONAL] - Defaults to false.
	InMemory *bool
	// Dirname defines the root directory the Layer resides. Another process
	// shouldn't use the given directory while the node is running.
	//
	// [REQUIRED] - Unless InMemory is true.
	Dirname string
	// Perm is the file permissions to use for the storage directory.
	//
	// [OPTIONAL] - Defaults to xfs.UserRWX.
	Perm fs.FileMode
	// KVFS is the file system of the key-value store and the directory lock.
	//
	// [OPTIONAL] - Defaults to the OS file system, or to memory when InMemory is true.
	KVFS vfs.FS
	// TSFS is the file system of the time-series engine.
	//
	// [OPTIONAL] - Defaults to the OS file system, or to memory when InMemory is true.
	TSFS xfs.FS
	// Clock is the clock that the time-series engine and the watches of the free space
	// and of the size of the telemetry read the time from. It also times the messages
	// of a conversion and an undo.
	//
	// [OPTIONAL] - Defaults to the clock of the engine.
	Clock xtime.Clock
	// Random is the source of every random choice of the time-series engine.
	//
	// [OPTIONAL] - Defaults to the source of the engine.
	Random rand.Source
	// ClockKeys returns n new clock keys for the time-series engine, which no channel
	// and no other clock has. An open of a writer that needs a new clock returns its
	// error.
	//
	// [OPTIONAL] - Without it, an open that needs a new clock fails.
	ClockKeys func(ctx context.Context, n int) ([]cesium.ChannelKey, error)
	// Executor runs each step of the owners of the time-series engine and each sync of
	// its files.
	//
	// [OPTIONAL] - Defaults to the executor of the engine.
	Executor func(f func())
	// LogFileSize is the size of each new log file of the pointer log layout, a whole
	// number of 4 KiB blocks of at least 8 times LogDeleteReserve. When InMemory is
	// true, it defaults to 8 MiB, or to 8 times LogDeleteReserve if that is more.
	//
	// [OPTIONAL] - Defaults to 64 MiB.
	LogFileSize telem.Size
	// LogDeleteReserve is the space at the end of each log file of the pointer log
	// layout that only deletes, Restarts, and take-back Seals may use, a whole number
	// of 4 KiB blocks from 64 KiB to 1 GiB. A live log smaller than 8 times the
	// reserve does not open. Reserves under 1 MiB are for tests.
	//
	// [OPTIONAL] - Defaults to 1 MiB.
	LogDeleteReserve telem.Size
	// PartSize is the size of the sealed segment records in a head of the pointer log
	// layout at which a switch of the log moves them to a part.
	//
	// [OPTIONAL] - Defaults to 8 MiB.
	PartSize telem.Size
	// ReadsChecked makes each data read of the time-series engine check the checksum of
	// each block that it reads.
	//
	// [OPTIONAL] - Defaults to false.
	ReadsChecked *bool
	// Version is the semantic version of the Core, without a "v" prefix. Open checks it
	// against the version recorded in the data directory, unless it is a 0.0 version.
	//
	// [REQUIRED] - Unless InMemory is true.
	Version string
	// UpdateBackupDisabled skips the backup before a new version first opens the data,
	// so a failed update cannot be undone.
	//
	// [OPTIONAL] - Defaults to false.
	UpdateBackupDisabled *bool
	// UpdateDisabled makes Open refuse data that Version did not commit, so the open
	// neither updates the data nor undoes an update. A dev Version opens any data. Open
	// also refuses a directory that holds no data, before it writes anything there, and
	// damaged time-series files, which it repairs otherwise.
	//
	// [OPTIONAL] - Defaults to false.
	UpdateDisabled *bool
	// DiskReserve is the free space of the disk of the time-series engine at which
	// saving stops. It starts again at 1.25 times the reserve. Zero never stops saving
	// and never reports a disk that fills. WriteBackup also leaves this much free on
	// the disk of the key-value store. A Layer with InMemory true never stops saving.
	//
	// [OPTIONAL] - Defaults to the smaller of 1 GB and 5 % of the disk.
	DiskReserve *telem.Size
	// CompressionDisabled leaves new telemetry as it is on the disk, instead of
	// compressing it in the background. Compressed telemetry still reads, and a later
	// open with compression compresses what this one left. When very much telemetry
	// waits, some of it stays uncompressed for good.
	//
	// [OPTIONAL] - Defaults to false.
	CompressionDisabled *bool
	// BackgroundDiskRate is the most bytes a second that the background work of the
	// time-series engine reads: the compression, the copies that free the space of
	// deleted telemetry, and the check of data from before 0.63. It writes no more than
	// it reads. The rate must be positive.
	//
	// [OPTIONAL] - Defaults to DefaultBackgroundDiskRate.
	BackgroundDiskRate *telem.Size
	// GorpWaitWarning is the wait for a lock, a commit delivery, or the start of the
	// index populates past which the key-value layer logs a warning. It must not be
	// negative.
	//
	// [OPTIONAL] - Defaults to 500 ms. Zero means the default.
	GorpWaitWarning time.Duration
	// ErrorHandler gets each error that the time-series engine survives and no call
	// returns, a DiskFullError, and a DiskLowError. It must not block.
	//
	// [OPTIONAL] - Defaults to a log of the error at the Error level.
	ErrorHandler func(error)
	// ClearHandler gets the marker of each kind of fault of ErrorHandler that cleared,
	// such as cesium.ErrCheckpointFailed, which it also gets at the first checkpoint of
	// each open, ErrDiskFull, or ErrDiskLow. It must not block.
	//
	// [OPTIONAL] - Defaults to none.
	ClearHandler func(error)
	// SpaceHandler gets the TSSize after each measure, and the DiskSpace. A Layer with
	// no DiskSpace never calls it.
	//
	// [OPTIONAL] - Defaults to none.
	SpaceHandler func(telemetry telem.Size, disk DiskSpace)
}

// DefaultBackgroundDiskRate is the default of LayerConfig.BackgroundDiskRate.
const DefaultBackgroundDiskRate = 64 * telem.Megabyte

var _ config.Config[LayerConfig] = LayerConfig{}

func defaultLayerConfig() LayerConfig {
	return LayerConfig{
		Perm:                 xfs.UserRWX,
		InMemory:             new(false),
		UpdateBackupDisabled: new(false),
		UpdateDisabled:       new(false),
		ReadsChecked:         new(false),
		CompressionDisabled:  new(false),
		BackgroundDiskRate:   new(DefaultBackgroundDiskRate),
	}
}

// Override implements config.Config.
func (cfg LayerConfig) Override(other LayerConfig) LayerConfig {
	cfg.Instrumentation = override.Zero(cfg.Instrumentation, other.Instrumentation)
	cfg.Dirname = override.String(cfg.Dirname, other.Dirname)
	cfg.Perm = override.Numeric(cfg.Perm, other.Perm)
	cfg.InMemory = override.Nil(cfg.InMemory, other.InMemory)
	cfg.KVFS = override.Nil(cfg.KVFS, other.KVFS)
	cfg.TSFS = override.Nil(cfg.TSFS, other.TSFS)
	cfg.Clock = override.Nil(cfg.Clock, other.Clock)
	cfg.Random = override.Nil(cfg.Random, other.Random)
	cfg.ClockKeys = override.Nil(cfg.ClockKeys, other.ClockKeys)
	cfg.Executor = override.Nil(cfg.Executor, other.Executor)
	cfg.ReadsChecked = override.Nil(cfg.ReadsChecked, other.ReadsChecked)
	cfg.LogFileSize = override.Numeric(cfg.LogFileSize, other.LogFileSize)
	cfg.LogDeleteReserve = override.Numeric(
		cfg.LogDeleteReserve,
		other.LogDeleteReserve,
	)
	cfg.PartSize = override.Numeric(cfg.PartSize, other.PartSize)
	cfg.Version = override.String(cfg.Version, other.Version)
	cfg.UpdateBackupDisabled = override.Nil(
		cfg.UpdateBackupDisabled,
		other.UpdateBackupDisabled,
	)
	cfg.UpdateDisabled = override.Nil(cfg.UpdateDisabled, other.UpdateDisabled)
	cfg.DiskReserve = override.Nil(cfg.DiskReserve, other.DiskReserve)
	cfg.CompressionDisabled = override.Nil(
		cfg.CompressionDisabled,
		other.CompressionDisabled,
	)
	cfg.BackgroundDiskRate = override.Nil(
		cfg.BackgroundDiskRate,
		other.BackgroundDiskRate,
	)
	cfg.ErrorHandler = override.Nil(cfg.ErrorHandler, other.ErrorHandler)
	cfg.ClearHandler = override.Nil(cfg.ClearHandler, other.ClearHandler)
	cfg.SpaceHandler = override.Nil(cfg.SpaceHandler, other.SpaceHandler)
	cfg.GorpWaitWarning = override.Numeric(cfg.GorpWaitWarning, other.GorpWaitWarning)
	if cfg.InMemory != nil && *cfg.InMemory {
		cfg.Dirname = ""
	}
	return cfg
}

// Validate implements config.Config.
func (cfg LayerConfig) Validate() error {
	v := validate.New()
	v.Ternaryf("dirname", !*cfg.InMemory && cfg.Dirname == "", "dirname must be set")
	v.Ternary("permissions", cfg.Perm == 0, "insufficient permission bits on directory")
	v.Ternary("gorp_wait_warning", cfg.GorpWaitWarning < 0, "must not be negative")
	v.Ternary(
		"disk_reserve",
		cfg.DiskReserve != nil && *cfg.DiskReserve < 0,
		"must not be negative",
	)
	v.Ternary(
		"background_disk_rate",
		cfg.BackgroundDiskRate != nil && *cfg.BackgroundDiskRate <= 0,
		"must be positive",
	)
	v.Ternaryf(
		"version",
		!*cfg.InMemory && !version.IsDev(cfg.Version) && !version.Valid(cfg.Version),
		"invalid version %q",
		cfg.Version,
	)
	return v.Error()
}

// Report implements the alamos.ReportProvider interface.
func (cfg LayerConfig) Report() alamos.Report {
	return alamos.Report{
		"dirname":                cfg.Dirname,
		"permissions":            cfg.Perm,
		"in_memory":              cfg.InMemory,
		"version":                cfg.Version,
		"update_backup_disabled": cfg.UpdateBackupDisabled,
		"reads_checked":          cfg.ReadsChecked,
		"compression_disabled":   cfg.CompressionDisabled,
		"background_disk_rate":   cfg.BackgroundDiskRate,
		"update_disabled":        cfg.UpdateDisabled,
	}
}

// Layer represents a node's local storage. The provided KV and TS engines can be
// used to read and write data.
//
// The Layer must be closed when it is no longer in use. It is not safe to modify any
// of the public fields in this struct, or to access these fields after Close has
// been called.
type Layer struct {
	// KV is the key-value store for the node.
	KV kv.DB
	// TS is the time-series engine for the node.
	TS *cesium.DB
	// Gorp is the metadata DB of the node, stored in KV.
	Gorp *gorp.DB
	// Update is the update of the data that OpenLayer started, or nil when it started
	// none. The caller commits it before the Core serves clients. If the Core fails
	// before that, the caller closes the Layer, then undoes the update.
	Update *Update
	// disk is nil when nothing watches the free space.
	disk        *disk
	tsSize      sizeWatch
	checkpoints checkpoints
	// closer closes everything but TS, which closes first.
	closer xio.MultiCloser
}

// OpenLayer opens a new storage Layer with the given configuration(s). Specified fields
// in later configurations override those in previous configurations. If the
// configuration is invalid, OpenLayer returns a nil Layer and the configuration error.
//
// When LayerConfig.InMemory is false, OpenLayer acquires an exclusive lock on the
// directory specified in LayerConfig.Dirname. If the lock cannot be acquired (commonly
// due to another storage layer or unrelated process accessing it), then OpenLayer will
// return a nil Layer and an error. OpenLayer then undoes an update that an earlier open
// did not commit, or finishes that undo, and checks the version recorded in the
// directory against LayerConfig.Version. Before a newer Core first opens the directory,
// OpenLayer backs up the metadata and starts a Layer.Update, which it undoes if it
// fails after that. It returns an error when a newer Core last opened the directory,
// when its time-series data is in a layout that only a newer Core reads, when a Restore
// on it did not finish, when an update to LayerConfig.Version failed before, or while
// the disk of its key-value store is not mounted. It repairs damaged time-series files
// once, and sends a RepairedError to LayerConfig.ErrorHandler, but it refuses files
// whose heads and logs are lost.
//
// If the returned error is nil, then the Layer must be closed after use. None of the
// services in the Layer should be used after Close is called. It is the caller's
// responsibility to ensure that the Layer is not accessed after it is closed.
func OpenLayer(ctx context.Context, cfgs ...LayerConfig) (l *Layer, err error) {
	cfg, err := config.New(defaultLayerConfig(), cfgs...)
	if err != nil {
		return nil, err
	}
	l = &Layer{}
	var (
		update  *Update
		ts      *cesium.DB
		backups *Backups
	)
	cleanup, ok := service.NewOpener(ctx, &l.closer)
	defer func() {
		if err = errors.Combine(err, ctx.Err()); err != nil && ts != nil {
			err = errors.Combine(err, ts.Close(ctx))
		}
		if err != nil && update != nil {
			update.endWatch()
		}
		if err = cleanup(err); err != nil && update != nil {
			err = update.Undo(ctx, err)
		}
	}()

	cfg.logStart()

	kvFS, tsFS, lock, err := lockStorageDir(cfg)
	if !ok(err, lock) {
		return nil, err
	}

	// This comes before checkData, whose backup can need the space.
	l.checkpoints = openCheckpoints(cfg, kvFS, tsFS)
	if !*cfg.InMemory {
		backups, update, err = checkData(ctx, cfg, kvFS, tsFS)
		if !ok(err, nil) {
			return nil, err
		}
	}

	if err = l.openMetadata(cfg, kvFS, ok); !ok(err, nil) {
		return nil, err
	}

	ts, err = openOrRepairTS(ctx, cfg, tsFS, l.KV, backups, update)
	if !ok(err, nil) {
		return nil, err
	}
	l.TS = ts
	reportConversion(cfg, backups, tsFS, l.TS.Identity())
	// Neither store syncs the path to the storage directory, nor Cesium's entry in it.
	syncStorageDir(cfg, tsFS)
	l.Update = update
	l.disk = openDisk(cfg, kvFS, path.Join(cfg.Dirname, cesiumDir))
	l.tsSize.cfg, l.tsSize.disk = cfg, l.disk
	return l, nil
}

// Run runs the time-series engine, the Gorp DB, and the watches of the free space and
// of the size of the telemetry until ctx ends or one of them fails, then waits for all
// to stop and returns the first error. Writes to the engine, its streamers, and the
// opening of Gorp tables with indexes or references need Run to run. Call Run once.
func (s *Layer) Run(ctx context.Context) error {
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return s.TS.Run(ctx) })
	g.Go(func() error { return s.Gorp.Run(ctx) })
	g.Go(func() error { return s.tsSize.run(ctx, s.TS) })
	if s.disk != nil {
		g.Go(func() error { return s.disk.run(ctx) })
	}
	return g.Wait()
}

// DiskFull reports whether the disk has no room for telemetry. The first reading comes
// in OpenLayer, and the later ones while Run runs. It never blocks and is safe for
// concurrent use.
func (s *Layer) DiskFull() bool { return s.disk != nil && s.disk.full.Load() }

// DiskSpace returns the newest reading of the disk that holds the telemetry. The first
// reading comes in OpenLayer, and then one each second while Run runs. DiskSpace
// returns false for a Layer with InMemory true and when OpenLayer cannot read the disk.
// It never blocks and is safe for concurrent use.
func (s *Layer) DiskSpace() (DiskSpace, bool) {
	if s.disk == nil {
		return DiskSpace{}, false
	}
	return *s.disk.space.Load(), true
}

// Close closes the Layer, releasing the lock on the storage directory. Close
// must be called when the Layer is no longer in use, and after Run returns. The caller
// must ensure that all routines interacting with the Layer have finished before calling
// Close.
func (s *Layer) Close(ctx context.Context) error {
	err := s.TS.Close(ctx)
	// The closer releases the lock, and another Core can then own the marker file.
	if s.Update != nil {
		s.Update.endWatch()
	}
	return errors.Join(err, s.closer.Close())
}

// KVSize returns the disk space used by the key-value store in bytes.
func (s *Layer) KVSize() telem.Size { return s.KV.Size() }

// TSSize returns the disk space of the files of the time-series store. Run measures it
// at its start, then each minute, or less often in a store with many files. TSSize
// returns false before the first measure. It never blocks and is safe for concurrent
// use.
func (s *Layer) TSSize() (telem.Size, bool) {
	size := s.tsSize.size.Load()
	if size == nil {
		return 0, false
	}
	return *size, true
}

// logStart logs where the storage keeps its data, and its configuration.
func (cfg LayerConfig) logStart() {
	if *cfg.InMemory {
		cfg.L.Info("starting with memory-backed storage. no data will be persisted")
	} else {
		cfg.L.Info("starting in directory", zap.String("dirname", cfg.Dirname))
	}
	cfg.L.Debug("config", cfg.Report().ZapFields()...)
}

func openFileSystems(cfg LayerConfig) (vfs.FS, xfs.FS) {
	kvFS, tsFS := cfg.KVFS, cfg.TSFS
	if kvFS == nil {
		kvFS = vfs.Default
		if *cfg.InMemory {
			kvFS = vfs.NewMem()
		}
	}
	if tsFS == nil {
		tsFS = xfs.Default
		if *cfg.InMemory {
			tsFS = xfs.NewMem()
		}
	}
	return kvFS, tsFS
}

// lockStorageDir makes the storage directory of cfg, as configureStorageDir does, and
// locks it until the caller closes lock. It returns the file system of the key-value
// store and that of the time-series engine, which needs seekable file handles. It
// returns ErrLocked while another process holds the directory.
func lockStorageDir(cfg LayerConfig) (
	kvFS vfs.FS,
	tsFS xfs.FS,
	lock io.Closer,
	err error,
) {
	kvFS, tsFS = openFileSystems(cfg)
	if err = configureStorageDir(cfg, kvFS, tsFS); err != nil {
		return nil, nil, nil, err
	}
	if lock, err = acquireLock(cfg.Dirname, kvFS); err != nil {
		return nil, nil, nil, err
	}
	return kvFS, tsFS, lock, nil
}

// configureStorageDir makes the storage directory of cfg and checks its permissions. It
// makes nothing, and returns an error, when cfg disables updates and the directory
// holds no data of a Core.
func configureStorageDir(cfg LayerConfig, vfs vfs.FS, tsFS xfs.FS) error {
	if *cfg.UpdateDisabled && !*cfg.InMemory {
		if err := checkHoldsData(vfs, cfg.Dirname); err != nil {
			return err
		}
	}
	if err := vfs.MkdirAll(cfg.Dirname, cfg.Perm); err != nil {
		return errors.Wrapf(err, "failed to create storage directory %s", cfg.Dirname)
	}
	// The two file systems are one on disk, but an injected pair needs the directory in
	// each.
	if _, err := tsFS.Sub(cfg.Dirname); err != nil {
		return errors.Wrapf(err, "failed to create storage directory %s", cfg.Dirname)
	}
	if !*cfg.InMemory {
		return validateSufficientDirPermissions(cfg, vfs)
	}
	return nil
}

// syncStorageDir makes durable the entries of the storage directory and of each of its
// parents, on every open, so a directory that an earlier open made is covered too. The
// two file systems are one on disk, so the syncs on tsFS cover both stores. A failed
// sync is logged, since it leaves the entries no less durable than no sync.
func syncStorageDir(cfg LayerConfig, tsFS xfs.FS) {
	if *cfg.InMemory {
		return
	}
	for dir := cfg.Dirname; ; dir = path.Dir(dir) {
		if err := tsFS.SyncDir(dir); err != nil {
			cfg.L.Warn(
				"failed to sync storage directory",
				zap.String("dir", dir),
				zap.Error(err),
			)
		}
		if path.Dir(dir) == dir {
			return
		}
	}
}

const insufficientDirPermissions = `
Existing storage directory

%s

has permissions

%v

Synnax requires the storage directory to have at least

%v

permissions.
`

func validateSufficientDirPermissions(cfg LayerConfig, fs vfs.FS) error {
	stat, err := fs.Stat(cfg.Dirname)
	if err != nil {
		return err
	}
	// The directory must have at least the permissions in LayerConfig.Perm.
	if !xfs.HasSufficientPermissions(stat.Mode().Perm(), cfg.Perm) {
		return errors.Newf(
			insufficientDirPermissions,
			cfg.Dirname,
			stat.Mode().Perm(),
			cfg.Perm,
		)
	}
	return nil
}

const failedToAcquireLockMsg = `
Failed to acquire lock on storage directory

	%s

Is there another Synnax node using the same directory?
`

// checkData refuses data that a Restore did not finish, that a newer Core opened or
// wrote, or that cfg.Version failed to update. It also fails while the metadata is on a
// disk that is not mounted. It undoes an update that did not commit, or finishes that
// undo, marks the data that a Rebuild made, and starts an update of data that an older
// Core opened, which records a stop once ctx ends. It can return that update with an
// error, and the caller then undoes it.
func checkData(
	ctx context.Context,
	cfg LayerConfig,
	kvFS vfs.FS,
	fs xfs.FS,
) (*Backups, *Update, error) {
	backups, err := NewBackups(BackupsConfig{
		Instrumentation: cfg.Child("backups"),
		Dirname:         cfg.Dirname,
		FS:              fs,
		KVFS:            kvFS,
		Clock:           cfg.Clock,
	})
	if err != nil {
		return nil, nil, err
	}
	if !*cfg.UpdateDisabled {
		if err = backups.finishUndo(); err != nil {
			return nil, nil, err
		}
	}
	if err = backups.checkRestore(); err != nil {
		return nil, nil, err
	}
	// Without its metadata, all the data would look new, or like data that no channel
	// names.
	if err = backups.checkMounted(); errors.Is(err, errNoData) {
		return nil, nil, errors.Mark(errors.Newf(
			"%s. To start with no data, move the data directory away",
			err.Error(),
		), errNoData)
	}
	if err != nil {
		return nil, nil, err
	}
	if *cfg.UpdateDisabled {
		if err = backups.checkCommitted(cfg.Version); err != nil {
			return nil, nil, err
		}
		return backups, nil, nil
	}
	if err = backups.checkUpdate(cfg.Version); err != nil {
		return nil, nil, err
	}
	update, err := backups.checkVersion(cfg)
	if update != nil {
		update.watch(ctx)
	}
	if err != nil {
		return nil, update, err
	}
	return backups, update, nil
}

// ErrLocked is returned when another process holds the data directory. An open after
// that process exits succeeds.
var ErrLocked = errors.New("data locked")

// lockFile is the file of a data directory that its lock holds.
const lockFile = "LOCK"

func acquireLock(dirname string, fs vfs.FS) (io.Closer, error) {
	fName := fs.PathJoin(dirname, lockFile)
	release, err := fs.Lock(fName)
	if err == nil {
		return release, nil
	}
	if heldByOtherProcess(err) {
		err = errors.Mark(err, ErrLocked)
	}
	return nil, errors.Wrapf(err, failedToAcquireLockMsg, dirname)
}

const (
	// inMemoryLogFileSize is the least size of a Cesium log file in memory. Cesium
	// keeps the live log, the one before it, and the next one, whose zeros xfs.NewMem
	// does not store.
	inMemoryLogFileSize telem.Size = 8 << 20
	// inMemoryMemTableSize is the size of a Pebble memtable in memory. Pebble keeps up
	// to six WAL files of about this size.
	inMemoryMemTableSize telem.Size = 4 << 20
)

func openPebbleCache(cfg LayerConfig) (*pebble.Cache, io.Closer, error) {
	// Create a shared block cache for Pebble.
	// For read-heavy workloads, a large cache is critical for performance.
	// Default is 8 MB, we're using 1 GB for production workloads.
	// Adjust based on available system memory.
	cacheSize := 1 * telem.Gigabyte
	if *cfg.InMemory {
		// Use smaller cache for in-memory mode
		cacheSize = 256 * telem.Megabyte
	}
	cache := pebble.NewCache(int64(cacheSize))
	if cache == nil {
		return nil, nil, errors.New("[storage] - failed to create block cache")
	}
	return cache, xio.CloserFunc(func() error {
		cache.Unref()
		return nil
	}), nil
}

// openKV opens the key-value store. It returns the Pebble database below it too, which
// makes the checkpoints of the store.
func openKV(
	cfg LayerConfig,
	fs vfs.FS,
	cache *pebble.Cache,
) (kv.DB, *pebble.DB, error) {
	ins := cfg.Child("kv")
	dirname := fs.PathJoin(cfg.Dirname, kvDir)
	requiresMigration, err := pebblekv.RequiresMigration(dirname, fs)
	if err != nil {
		return nil, nil, err
	}
	if requiresMigration {
		cfg.L.Info(
			"existing key-value store requires migration. this may take a moment. Be patient and do not kill this process or risk corrupting data",
		)
		if err = pebblekv.Migrate(dirname, ins); err != nil {
			return nil, nil, err
		}
	}

	logger := pebblekv.NewLogger(ins)
	opts := pebblekv.Options(fs, cache, logger)
	if *cfg.InMemory {
		opts.MemTableSize = uint64(inMemoryMemTableSize)
	}
	db, err := pebble.Open(dirname, opts)
	if err != nil {
		return nil, nil, errors.Wrapf(
			err,
			"[storage] - failed to open key-value store in %s",
			dirname,
		)
	}
	if err = deleteAspenKeys(db); err != nil {
		err = errors.Wrap(err, "failed to delete the Aspen digest and version keys")
		return nil, nil, errors.Combine(err, db.Close())
	}
	return pebblekv.Wrap(db, pebblekv.Config{Logger: logger}), db, nil
}

// report sends err to the error handler of cfg, when it has one.
func (cfg LayerConfig) report(err error) {
	if cfg.ErrorHandler != nil {
		cfg.ErrorHandler(err)
	}
}

// openMetadata opens the key-value store of cfg on fs and the Gorp DB over it. It gives
// ok the closer of each part that it opens, and stops when ok returns false.
func (s *Layer) openMetadata(
	cfg LayerConfig,
	fs vfs.FS,
	ok func(err error, c io.Closer) bool,
) error {
	cache, cacheCloser, err := openPebbleCache(cfg)
	if !ok(err, cacheCloser) {
		return err
	}
	if s.KV, s.checkpoints.db, err = openKV(cfg, fs, cache); !ok(err, s.KV) {
		return err
	}
	s.Gorp = gorp.Wrap(
		s.KV,
		gorp.WithCodec(encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec)),
		gorp.WithInstrumentation(cfg.Child("gorp")),
		gorp.WithWaitWarning(cfg.GorpWaitWarning),
	)
	return nil
}

// openOrRepairTS opens the time-series data of cfg on fs. When Cesium refuses it, it
// converts the old files again inside update, or repairs the damage once, as far as cfg
// allows. db stores the database identity.
func openOrRepairTS(
	ctx context.Context,
	cfg LayerConfig,
	fs xfs.FS,
	db kv.DB,
	backups *Backups,
	update *Update,
) (*cesium.DB, error) {
	// The open of the engine can store an identity, so this read comes first.
	held, err := readIdentity(db)
	if err != nil {
		return nil, err
	}
	ts, err := openTS(ctx, cfg, fs, db, backups)
	// A repair of a root whose heads are lost sets aside every segment file, so only
	// a person starts it.
	corrupt := errors.Is(err, cesium.ErrCorrupt) && !errors.Is(err, cesium.ErrHeadsLost)
	switch {
	// With no identity held, no Core served the files of the pointer log, and the old
	// files hold every sample, so a conversion again loses nothing.
	case held == 0 && update.converts() && (errors.Is(err, cesium.ErrCorrupt) ||
		errors.Is(err, cesium.ErrIdentity)):
		ts, err = convertAgain(ctx, cfg, fs, db, backups)
	case corrupt && *cfg.UpdateDisabled:
		err = errors.Wrap(err, damageRefusal)
	case corrupt:
		ts, err = repairAndOpen(ctx, cfg, fs, db, backups, held, err)
	}
	switch {
	case errors.Is(err, cesium.ErrIdentity):
		return nil, errors.Wrap(err, identityRefusal)
	case errors.Is(err, cesium.ErrHeadsLost):
		return nil, errors.Wrap(err, headsLostRefusal)
	// In an update, the undo puts back the version that wrote the record.
	case update == nil && errors.Is(err, cesium.ErrRecordRefused):
		return nil, errors.Wrap(err, recordRefusal)
	case err != nil:
		return nil, err
	}
	return ts, nil
}

// openTS opens the time-series engine on fs with the database identity that db stores,
// so that an open of files that the metadata store does not record refuses. When the
// engine makes or converts a database, db stores its new identity. A conversion ends
// when ctx does. The engine replaces the old time-series files once no backup in
// backups, which is nil for data in memory, can need them.
func openTS(
	ctx context.Context,
	cfg LayerConfig,
	fs xfs.FS,
	db kv.DB,
	backups *Backups,
) (*cesium.DB, error) {
	held, err := readIdentity(db)
	if err != nil {
		return nil, err
	}
	opts := tsOptions(cfg, fs, held, func(id uint64) error {
		return writeIdentity(ctx, db, id)
	})
	p := &progress{
		ins:       cfg.Instrumentation,
		clock:     cmp.Or(cfg.Clock, xtime.Real),
		begins:    "converting the time-series data to the layout of this version",
		continues: "still converting the time-series data",
		ends:      "converted the time-series data",
	}
	opts = append(opts, cesium.WithConversionProgress(func(done, total int) error {
		p.set(done, total)
		return ctx.Err()
	}))
	if backups != nil {
		opts = append(opts, cesium.WithRewriteRoom(func() telem.Size {
			return copyRoom(cfg, backups.cfg.KVFS, path.Join(cfg.Dirname, cesiumDir))
		}))
		if needed, err := backups.needOldFiles(); err != nil {
			cfg.L.Warn(
				"failed to check whether a backup needs the old time-series files, so "+
					"they stay until the next start",
				zap.Error(err),
			)
		} else if !needed {
			opts = append(opts, cesium.WithVersion0Rewritable())
		}
	}
	ts, err := cesium.Open(ctx, path.Join(cfg.Dirname, cesiumDir), opts...)
	p.stop(err)
	return ts, err
}

// tsOptions returns the options of the time-series engine of cfg on fs, for the
// database identity held. The engine calls store with the identity of a database that
// it makes.
func tsOptions(
	cfg LayerConfig,
	fs xfs.FS,
	held uint64,
	store func(id uint64) error,
) []cesium.Option {
	opts := []cesium.Option{
		cesium.WithFS(fs),
		cesium.WithInstrumentation(cfg.Child("ts")),
		cesium.WithIdentity(held),
		cesium.WithIdentityStore(store),
	}
	if cfg.ErrorHandler != nil {
		opts = append(opts, cesium.WithErrorHandler(cfg.ErrorHandler))
	}
	if cfg.ClearHandler != nil {
		opts = append(opts, cesium.WithClearHandler(cfg.ClearHandler))
	}
	if cfg.Clock != nil {
		opts = append(opts, cesium.WithClock(cfg.Clock))
	}
	if cfg.Random != nil {
		opts = append(opts, cesium.WithRandom(cfg.Random))
	}
	if cfg.ClockKeys != nil {
		opts = append(opts, cesium.WithClockKeys(cfg.ClockKeys))
	}
	if cfg.Executor != nil {
		opts = append(opts, cesium.WithExecutor(cfg.Executor))
	}
	if *cfg.ReadsChecked {
		opts = append(opts, cesium.WithReadsChecked())
	}
	opts = append(opts, cesium.WithMaxRewriteRate(*cfg.BackgroundDiskRate))
	if *cfg.CompressionDisabled {
		opts = append(opts, cesium.WithEncodingDisabled())
	}
	if cfg.LogFileSize != 0 {
		opts = append(opts, cesium.WithLogFileSize(cfg.LogFileSize))
	} else if *cfg.InMemory {
		opts = append(opts, cesium.WithLogFileSize(
			max(inMemoryLogFileSize, 8*cfg.LogDeleteReserve),
		))
	}
	if cfg.LogDeleteReserve != 0 {
		opts = append(opts, cesium.WithLogDeleteReserve(cfg.LogDeleteReserve))
	}
	if cfg.PartSize != 0 {
		opts = append(opts, cesium.WithPartSize(cfg.PartSize))
	}
	return opts
}

// checkHoldsData returns an error that wraps validate.ErrValidation when dir holds no
// key-value data, which a Core writes at its first start.
func checkHoldsData(kvFS vfs.FS, dir string) error {
	info, err := kvFS.Stat(kvFS.PathJoin(dir, kvDir))
	if err == nil && info.IsDir() {
		return nil
	}
	missing := errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	if err != nil && !missing {
		return err
	}
	return errors.Wrapf(validate.ErrValidation, "found no data of a Core in %s", dir)
}
