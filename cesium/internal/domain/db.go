// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package domain implements a database for reading and writing chunks of data (called
// domains) to and from an underlying file system. For information on how to use
// a database, see the DB struct and Open function.
package domain

import (
	"context"
	"math"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// DB provides a persistent, concurrent store for reading and writing domains of
// telemetry to and from an underlying file system.
//
// A DB provides two types for accessing data:
//
//   - Writer allows the caller to write a blob of telemetry occupying a particular time
//     domain.
//   - Iterator allows the caller to iterate over the telemetry domains in a DB in time
//     order, and provides an io.Reader like interface for accessing the data.
//
// A DB is safe for concurrent use, and multiple writers and iterators can access the DB
// at once.
//
// A DB is optimized for large (several megabytes to gigabytes), append-only writes.
// Small, out-of-order writes are valid but much slower.
//
// A DB must be closed after use to avoid leaking any underlying resources/locks.
type DB struct {
	idx           *index
	fc            *fileController
	closed        *atomic.Bool
	resourceCount *atomic.Int64
	// retains counts the pins of Retain within resourceCount.
	retains *atomic.Int64
	// drop holds the free of Drop until the last pin goes.
	drop *dropState
	cfg  Config
}

type dropState struct {
	free func()
	mu   sync.Mutex
}

// Config is the configuration for opening a DB.
type Config struct {
	// FS is the filesystem that the DB will use to store its data. DB will write to the
	// root of the filesystem, so this should probably be a subdirectory. DB should have
	// exclusive access, and it should be empty when the DB is first opened.
	//
	// [REQUIRED]
	FS fs.FS
	alamos.Instrumentation
	// FileSize is the maximum size, in bytes, of a file that a writer opens on. A file
	// can grow past this size. With frequent commits, it grows past it by little.
	//
	// [OPTIONAL] Default: 800 MB
	FileSize telem.Size
	// MaxDescriptors is the maximum number of file descriptors that the DB will use for
	// domain files, plus one that only a reader can open, so writers that hold every
	// descriptor never block all reads. An open waits for a descriptor at its limit. A
	// higher value allows more concurrent reads and writes.
	//
	// [OPTIONAL] Default: 100
	MaxDescriptors int
	// GCThreshold is the minimum tombstone proportion of the FileSize to trigger a GC.
	// Must be in (0, 1]. Zero takes the default, so set a small positive value instead.
	//
	// [OPTIONAL] Default: 0.2
	GCThreshold float32
	// OnHistoryChange receives the time range of each domain inserted before the last
	// and each commit to a domain that is not the last, after the index releases its
	// lock. Delete returns its range and the changes of the commits that it reveals
	// instead.
	//
	// [OPTIONAL]
	OnHistoryChange func(context.Context, telem.TimeRange)
	// ErrorHandler receives each error that Open or a write of the index survives and
	// does not return. It must not block or call the DB.
	//
	// [OPTIONAL] Default: logs the error as a warning.
	ErrorHandler func(error)
	// Clock times the AutoIndexPersistInterval of each writer. It must be monotonic, so
	// that a change to the system clock does not delay a persist.
	//
	// [OPTIONAL] Default: xtime.Real
	Clock xtime.Clock
}

var _ config.Config[Config] = Config{}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.Positive("file_size", c.FileSize)
	// FileSize holds 80% of the configured size, and file offsets are 32-bit.
	v.Ternaryf(
		"file_size",
		math.Round(1.25*float64(c.FileSize)) > math.MaxUint32,
		"must be at most %d bytes",
		uint32(math.MaxUint32),
	)
	v.Positive("max_descriptors", c.MaxDescriptors)
	v.NotNil("fs", c.FS)
	v.GreaterThanEq("gc_threshold", c.GCThreshold, 0)
	v.LessThanEq("gc_threshold", c.GCThreshold, 1)
	return v.Error()
}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.MaxDescriptors = override.Numeric(c.MaxDescriptors, other.MaxDescriptors)
	c.FileSize = override.Numeric(c.FileSize, other.FileSize)
	c.FS = override.Nil(c.FS, other.FS)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.GCThreshold = override.Numeric(c.GCThreshold, other.GCThreshold)
	c.OnHistoryChange = override.Nil(c.OnHistoryChange, other.OnHistoryChange)
	c.ErrorHandler = override.Nil(c.ErrorHandler, other.ErrorHandler)
	c.Clock = override.Nil(c.Clock, other.Clock)
	// Store 80% of the desired maximum file size as file size since we must leave some
	// buffer for when we stop acquiring a new writer on a file.
	c.FileSize = telem.Size(math.Round(0.8 * float64(c.FileSize)))
	return c
}

// Open opens a DB using a merged view of the provided configurations (where the next
// configuration overrides the previous).
func Open(configs ...Config) (*DB, error) {
	cfg, err := config.New(Config{
		FileSize:       800 * telem.Megabyte,
		GCThreshold:    0.2,
		MaxDescriptors: 100,
		Clock:          xtime.Real,
	}, configs...)
	if err != nil {
		return nil, err
	}
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = func(err error) {
			cfg.L.Warn("domain storage error", zap.Error(err))
		}
	}
	idx := &index{onHistoryChange: cfg.OnHistoryChange}
	idx.mu.rewrites = make(map[uint16]uint64)
	idxPst, err := openIndexPersist(idx, cfg)
	if err != nil {
		return nil, err
	}
	idx.indexPersist = idxPst
	pointers, err := idxPst.load()
	if err != nil {
		return nil, errors.Combine(err, idxPst.Close())
	}
	idx.mu.pointers, idx.mu.unplaced = wholePointers(pointers)
	// The file holds every kept pointer, so an append stays in place when Open dropped
	// none. After a drop, inPlace still counts the pointers of the file, so a write
	// replaces the file unless it rewrites only the file's last pointer.
	idx.persistHead = len(idx.mu.pointers)
	dropped := len(pointers) - len(idx.mu.pointers) - len(idx.mu.unplaced)
	if dropped > 0 {
		cfg.ErrorHandler(errors.Mark(errors.Newf(
			"dropped %d of %d domain pointers, because no write left them whole",
			dropped,
			len(pointers),
		), ErrTorn))
	}
	var initialSize int64
	for i := range idx.mu.pointers {
		idx.mu.pointers[i].id = idx.unprotectedNextID()
		initialSize += int64(idx.mu.pointers[i].size)
	}
	idx.totalSize = &atomic.Int64{}
	idx.totalSize.Store(initialSize)
	controller, err := openFileController(cfg)
	if err != nil {
		return nil, errors.Combine(err, idx.close())
	}
	return &DB{
		cfg:           cfg,
		idx:           idx,
		fc:            controller,
		closed:        &atomic.Bool{},
		resourceCount: &atomic.Int64{},
		retains:       &atomic.Int64{},
		drop:          &dropState{},
	}, nil
}

// HasDataFor returns whether any time stamp in the time range tr exists in the
// database.
func (db *DB) HasDataFor(ctx context.Context, tr telem.TimeRange) (bool, error) {
	if db.closed.Load() {
		return false, ErrDBClosed
	}
	i := db.OpenIterator(IterRange(telem.TimeRangeMax))
	if i.SeekGE(ctx, tr.Start) && i.TimeRange().OverlapsWith(tr) {
		return true, i.Close()
	}
	return i.SeekLE(ctx, tr.End) && i.TimeRange().OverlapsWith(tr), i.Close()
}

// Size returns the total size of all data stored in the database.
func (db *DB) Size() telem.Size {
	return telem.Size(db.idx.totalSize.Load())
}

// MarkClosed marks the DB closed, so that it refuses new writers. It returns an error
// wrapping resource.ErrOpen and leaves the DB open if a writer, iterator, pin, or
// retain is open, or ErrDBClosed if the DB is already closed. After a nil error, call
// Release.
func (db *DB) MarkClosed() error {
	if !db.closed.CompareAndSwap(false, true) {
		return ErrDBClosed
	}
	if count := db.resourceCount.Load(); count > 0 {
		db.closed.Store(false)
		return errors.Wrapf(
			resource.ErrOpen,
			"there are %d unclosed writers/iterators accessing it",
			count,
		)
	}
	return nil
}

// Pin holds db for an operation that is not a writer or iterator, such as one that
// opens a writer. MarkClosed returns an error wrapping resource.ErrOpen, and Drop holds
// its free, until the caller calls unpin.
func (db *DB) Pin() (unpin func()) {
	db.resourceCount.Add(1)
	return db.unpin
}

// Retain keeps db open for another DB that reads it, such as a channel that db indexes.
// It pins db as Pin does, but Holds does not count it.
func (db *DB) Retain() (release func()) {
	db.retains.Add(1)
	db.resourceCount.Add(1)
	return func() {
		db.retains.Add(-1)
		db.unpin()
	}
}

// Holds returns the number of writers, iterators, and pins open on db. It does not
// count retains.
func (db *DB) Holds() int64 { return db.resourceCount.Load() - db.retains.Load() }

// Drop marks db closed, then releases its files and calls free once no writer,
// iterator, delete, or retain pins db: in the call, or when the last pin goes.
func (db *DB) Drop(free func()) {
	db.drop.mu.Lock()
	db.closed.Store(true)
	if db.resourceCount.Load() > 0 {
		db.drop.free = free
		db.drop.mu.Unlock()
		return
	}
	db.drop.mu.Unlock()
	db.releaseAndFree(free)
}

// unpin ends one pin of db, and runs the free of Drop when it ends the last one.
func (db *DB) unpin() {
	if db.resourceCount.Add(-1) > 0 {
		return
	}
	db.drop.mu.Lock()
	free := db.drop.free
	db.drop.free = nil
	db.drop.mu.Unlock()
	if free != nil {
		db.releaseAndFree(free)
	}
}

// releaseAndFree releases the files of a dropped db, then calls free. The files go
// anyway, so a failed release only logs its error.
func (db *DB) releaseAndFree(free func()) {
	if err := db.release(); err != nil {
		db.cfg.L.Error("failed to release the files of a dropped DB", zap.Error(err))
	}
	free()
}

// Release frees the files of a DB that MarkClosed marked closed. It first rewrites the
// index file when a failed delete or garbage collection left it behind the data files.
func (db *DB) Release() error { return errors.Join(db.idx.repair(), db.release()) }

func (db *DB) release() error { return errors.Join(db.fc.close(), db.idx.close()) }

// Persist writes the index of db to disk, so that a reopen sees every commit made
// before the call. It needs no writer, and is safe to call concurrently with the
// methods of any writer of db.
func (db *DB) Persist() error { return db.idx.persist() }

// Close closes the DB. Close should not be called concurrently with any other DB
// methods. If close fails for a reason other than unclosed writers/readers, the
// database will still be marked closed and no read/write operations are allowed on it
// to protect data integrity.
func (db *DB) Close() error {
	if err := db.MarkClosed(); err != nil {
		return errors.Skip(err, ErrDBClosed)
	}
	return db.Release()
}
