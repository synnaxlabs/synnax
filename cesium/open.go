// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync/atomic"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// CheckOldLayout returns the error with which Open, without WithPointerLog, refuses the
// database in root when it is on the pointer log layout, and nil for any other root.
// The error matches errors.ErrUnsupported. CheckOldLayout changes nothing in root.
func CheckOldLayout(root fs.FS) error {
	info, err := root.List("")
	if err != nil {
		return err
	}
	return checkOldLayout(info)
}

func checkOldLayout(info []fs.FileInfo) error {
	for _, i := range info {
		_, head := numberOf(i.Name(), ".head")
		_, log := numberOf(i.Name(), ".log")
		if !i.IsDir() && (head || log) {
			return errors.Mark(errors.New(
				"a newer version of Synnax wrote this data, and this version cannot "+
					"read it, so start the newer version",
			), errors.ErrUnsupported)
		}
	}
	return nil
}

// Open opens a Cesium database on the specified directory. If the directory is not
// empty, Open attempts to parse its subdirectories into Cesium channels. Open skips a
// channel directory whose metadata is missing or invalid, reports it to the error
// handler, and continues. It does not report a directory that holds only files that
// RestoreMeta renamed. Open finishes each delete that a crash or a Close cut short.
// The old layout refuses a root of the pointer log with errors.ErrUnsupported, and
// writes nothing to it. The pointer log converts a root of the old layout, and the
// conversion changes no file of the old layout. A later delete removes an old data file
// once no segment names it. After an unclean stop on the pointer log layout, Open drops
// the samples that a short segment file lost, from each channel on their index, and
// reports them. When the log refuses the entry of that recovery, as on a full disk,
// Open reports the cause and serves reads, and Run writes the entry again. ctx covers
// only the open.
func Open(ctx context.Context, dirname string, opts ...Option) (_ *DB, err error) {
	o, err := newOptions(dirname, opts...)
	if err != nil {
		return nil, err
	}
	if err := openFS(o); err != nil {
		return nil, err
	}

	o.L.Debug("opening cesium time series engine", o.Report().ZapFields()...)
	if o.pointerLog {
		return openLog(ctx, o)
	}

	info, err := o.fs.List("")
	if err != nil {
		return nil, err
	}
	if err = checkOldLayout(info); err != nil {
		return nil, err
	}
	in, corrupt, err := openIntents(o.fs)
	if err != nil {
		return nil, err
	}
	if corrupt > 0 {
		o.errorHandler(damagedIntentsError(corrupt))
	}
	db := &DB{
		options:        o,
		intents:        in,
		closed:         &atomic.Bool{},
		historyChanges: observe.New[HistoryChange](),
	}
	db.mu.dbs.unary = make(map[channel.Key]unary.DB, len(info))
	db.mu.indexRetains = make(map[channel.Key]func())
	db.drops.pending = make(set.Set[*unary.DB])
	db.mu.virtualDirs = set.New[channel.Key]()
	db.mu.skippedDirs = set.New[channel.Key]()
	if err = db.openChannels(ctx, info); err != nil {
		return nil, errors.Join(err, db.Close(ctx))
	}
	return db, nil
}

// openLog opens the database of o on its pointer log layout.
func openLog(ctx context.Context, o *options) (*DB, error) {
	changes := observe.New[HistoryChange]()
	e, recovered, err := openEngine(o, changes.Notify)
	if err != nil {
		return nil, err
	}
	db := &DB{
		options:        o,
		closed:         &atomic.Bool{},
		historyChanges: changes,
		engine:         e,
	}
	db.mu.skippedDirs = set.New[channel.Key]()
	db.mu.removeFailed = make(map[channel.Key]error)
	db.mu.removed = make(chan struct{})
	if err = db.loadChannels(recovered); err != nil {
		return nil, errors.Join(err, db.Close(ctx))
	}
	if len(db.mu.deleting) > 0 {
		e.askDelete()
	}
	return db, nil
}

// openChannels opens the channel of each directory in info, then finishes each delete
// that a crash or a Close cut short.
func (db *DB) openChannels(ctx context.Context, info []fs.FileInfo) error {
	var (
		detached []string
		dirs     = set.New[channel.Key]()
	)
	for _, i := range info {
		if !i.IsDir() {
			if i.Name() != intentsFile {
				db.L.Warn(fmt.Sprintf(
					"found unknown file %s in database root directory",
					i.Name(),
				))
			}
			continue
		}
		if strings.Contains(i.Name(), deletedDirInfix) {
			detached = append(detached, i.Name())
			continue
		}
		if isOrphansDir(i.Name()) {
			continue
		}
		key, err := dirNameToKey(i.Name())
		if err != nil {
			db.L.Error(fmt.Sprintf(
				"failed parsing existing folder <%s> to channel key",
				i.Name(),
			),
				zap.Error(err),
			)
			continue
		}
		dirs.Add(key)
		// A removal can leave a directory part gone, so Open loads a deleted channel
		// only as the index of a kept one, through openIndex.
		if db.intents.has(key) {
			continue
		}
		if err = db.loadChannel(ctx, key, false); err != nil {
			// A crash can leave the directory of a create with no metadata.
			if !errors.Is(err, meta.ErrInvalid) {
				return err
			}
			// A delete keeps the directory of a key with the files of an undone pointer
			// log layout, which holds no channel.
			undone, listErr := undoneOnly(db.fs, i.Name())
			if listErr != nil {
				return listErr
			}
			if undone {
				continue
			}
			db.mu.skippedDirs.Add(key)
			db.errorHandler(channel.Wrap(key, errors.Wrap(
				err,
				"skipped a channel whose metadata or index is invalid",
			)))
		}
	}
	if err := db.retainSkippedIndexes(ctx); err != nil {
		return err
	}
	db.finishDrops(dirs)
	db.removeDirs(detached...)
	return nil
}

// retainSkippedIndexes takes a retain on the index that the metadata of each skipped
// directory names, as an open data channel does, so the index of a deleted channel
// stays while a skipped directory names it. A delete of the skipped directory, or
// Close, releases the retain.
func (db *DB) retainSkippedIndexes(ctx context.Context) error {
	for _, key := range lo.Keys(db.mu.skippedDirs) {
		dir, err := db.fs.Sub(keyToDirName(key))
		if err != nil {
			return err
		}
		idx, err := namedIndex(dir, db.metaCodec)
		if err != nil {
			return err
		}
		if idx == 0 {
			continue
		}
		idxDB, err := db.openIndex(ctx, idx)
		// An index that does not load has no files for the retain to keep.
		if errors.Is(err, meta.ErrInvalid) {
			continue
		}
		if err != nil {
			return err
		}
		release, err := idxDB.Retain()
		if err != nil {
			return err
		}
		db.mu.indexRetains[key] = release
	}
	return nil
}

// namedIndex returns the index that the metadata file in dir names, or zero when the
// file is missing, does not decode, or names no index. It reads the file as stored, so
// it finds the index of a channel whose metadata does not validate.
func namedIndex(dir fs.FS, codec encoding.Codec) (ChannelKey, error) {
	exists, err := dir.Exists(meta.File)
	if err != nil || !exists {
		return 0, err
	}
	ch, err := meta.Read(dir, codec)
	if errors.Is(err, meta.ErrInvalid) {
		return 0, nil
	}
	if err != nil || ch.IsIndex {
		return 0, err
	}
	return ch.Index, nil
}

// finishDrops drops each channel with a live intent. dirs holds the keys of the channel
// directories. The files of an index that a kept channel names go once that channel
// goes.
func (db *DB) finishDrops(dirs set.Set[ChannelKey]) {
	for _, key := range db.intents.live() {
		if _, ok := db.mu.dbs.unary[key]; ok {
			db.drop(key)
		} else if dirs.Contains(key) {
			db.startRemoval(key, nil)
		} else if err := db.intents.clear(key); err != nil {
			db.errorHandler(channel.Wrap(key, err))
		}
	}
}

func (db *DB) openUnary(
	ctx context.Context,
	ch channel.Channel,
	fs fs.FS,
) (err error) {
	u, err := unary.Open(ctx, unary.Config{
		FS:              fs,
		Channel:         ch,
		Instrumentation: db.Instrumentation,
		FileSize:        db.fileSize,
		GCThreshold:     db.gcCfg.Threshold,
		Clock:           db.clock,
		OnHistoryChange: func(ctx context.Context, tr telem.TimeRange) {
			db.historyChanges.Notify(ctx, HistoryChange{Key: ch.Key, TimeRange: tr})
		},
		ErrorHandler: func(err error) { db.errorHandler(channel.Wrap(ch.Key, err)) },
	})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, u.Close())
		}
	}()
	// A failed place or truncation does not stop the DB from opening. The channel opens
	// untruncated, as a crash leaves it, or changed in memory when only the save
	// failed.
	report := func(err, mark error) {
		if err != nil {
			db.errorHandler(errors.Mark(errors.Wrap(err, mark.Error()), mark))
		}
	}
	if u.Channel().IsIndex {
		report(u.Place(ctx), ErrPlaceFailed)
	}
	// For non-index channels, resolve the index DB. The index DB is always a
	// fixed-density unary DB (index channels are TimestampT with IsIndex=true).
	if u.Channel().Index != 0 && !u.Channel().IsIndex {
		var idxDB unary.DB
		if idxDB, err = db.openIndex(ctx, u.Channel().Index); err != nil {
			return err
		}
		u.SetIndex(idxDB.Index())
		report(u.Place(ctx), ErrPlaceFailed)
		// The timestamps of an unplaced domain of the index can fit the samples that a
		// truncation would cut.
		if !idxDB.HasUnplaced() {
			report(u.TruncateToIndex(ctx), ErrTruncateFailed)
		}
		var release func()
		if release, err = idxDB.Retain(); err != nil {
			return err
		}
		db.mu.indexRetains[ch.Key] = release
	}
	db.mu.dbs.unary[ch.Key] = *u
	return nil
}

// openIndex returns the DB of the index channel key, opening it when it is not open.
// The error wraps meta.ErrInvalid when the index has invalid metadata, does not exist,
// or is not an index, so that Open skips the channels that it indexes.
func (db *DB) openIndex(ctx context.Context, key ChannelKey) (unary.DB, error) {
	idxDB, ok := db.mu.dbs.unary[key]
	if !ok {
		if err := db.loadChannel(ctx, key, true); err != nil {
			return unary.DB{}, errors.Wrap(channel.Wrap(key, err), "index")
		}
		// The second read of a skipped index can load it.
		db.mu.skippedDirs.Remove(key)
		if idxDB, ok = db.mu.dbs.unary[key]; !ok {
			return unary.DB{}, errors.Mark(
				validate.PathedError(indexChannelNotFoundError(key), "index"),
				meta.ErrInvalid,
			)
		}
	}
	// The metadata of a channel names its index, and a damaged one can name a data
	// channel.
	if !idxDB.Channel().IsIndex {
		return unary.DB{}, errors.Mark(notAnIndexError(key), meta.ErrInvalid)
	}
	return idxDB, nil
}

// loadChannel opens the channel of the directory of key, unless it is open. The channel
// must be an index when asIndex is true. A read can get bytes that the disk does not
// hold, so loadChannel reads the metadata again when the first read is invalid. The
// error wraps meta.ErrInvalid when the directory has no metadata file, when its
// metadata is invalid on both reads, or when it names a data channel and asIndex is
// true.
func (db *DB) loadChannel(ctx context.Context, key ChannelKey, asIndex bool) error {
	if _, isOpen := db.mu.dbs.unary[key]; isOpen {
		return nil
	}
	dir := keyToDirName(key)
	exists, err := db.fs.Exists(path.Join(dir, meta.File))
	if err != nil {
		return err
	}
	if !exists {
		return errors.Wrap(meta.ErrInvalid, "no metadata file")
	}
	fs, err := db.fs.Sub(dir)
	if err != nil {
		return err
	}
	ch, err := meta.Load(fs, key, db.metaCodec)
	if errors.Is(err, meta.ErrInvalid) {
		ch, err = meta.Load(fs, key, db.metaCodec)
	}
	if err != nil {
		return errors.Skip(err, meta.ErrIgnoreChannel)
	}
	return db.openChannel(ctx, ch, fs, asIndex)
}

// openChannel opens ch, whose directory is fs. A virtual channel holds no storage:
// openChannel records its key and leaves the directory in place. A channel opened
// asIndex must be an index.
func (db *DB) openChannel(
	ctx context.Context,
	ch channel.Channel,
	fs fs.FS,
	asIndex bool,
) error {
	if ch.Virtual {
		db.mu.virtualDirs.Add(ch.Key)
		return nil
	}
	// A damaged metadata file can name a data channel as an index. Refusing it before
	// it opens its own index keeps a cycle of such names from recursing.
	if asIndex && !ch.IsIndex {
		return errors.Mark(
			errors.Wrap(validate.ErrValidation, "not an index"),
			meta.ErrInvalid,
		)
	}
	return db.openUnary(ctx, ch, fs)
}

func openFS(opts *options) error {
	subFS, err := opts.fs.Sub(opts.dirname)
	opts.fs = subFS
	return err
}

func indexChannelNotFoundError(key ChannelKey) error {
	return channel.Wrap(key, errors.Wrap(query.ErrNotFound, "does not exist"))
}

// notAnIndexError returns the error for an index that names the channel with key, which
// is not an index.
func notAnIndexError(key ChannelKey) error {
	return validate.PathedError(
		channel.Wrap(key, errors.Wrap(validate.ErrValidation, "not an index")),
		"index",
	)
}
