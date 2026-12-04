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
	"strings"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// Open opens a Cesium database on the specified directory. If the directory is not
// empty, Open attempts to parse its subdirectories into Cesium channels. If any of the
// subdirectories are not in the Cesium format, an error is logged and Open continues
// execution. ctx covers only the open.
func Open(ctx context.Context, dirname string, opts ...Option) (*DB, error) {
	o, err := newOptions(dirname, opts...)
	if err != nil {
		return nil, err
	}
	if err := openFS(o); err != nil {
		return nil, err
	}

	o.L.Debug("opening cesium time series engine", o.Report().ZapFields()...)

	info, err := o.fs.List("")
	if err != nil {
		return nil, err
	}
	db := &DB{
		options:        o,
		closed:         &atomic.Bool{},
		historyChanges: observe.New[HistoryChange](),
	}
	db.mu.dbs.unary = make(map[channel.Key]unary.DB, len(info))
	db.mu.indexRetains = make(map[channel.Key]func())
	db.drops.pending = make(set.Set[*unary.DB])
	db.mu.virtualDirs = set.New[channel.Key]()
	db.mu.creating = make(set.Set[channel.Key])
	var detached []string
	for _, i := range info {
		if !i.IsDir() {
			db.L.Warn(fmt.Sprintf(
				"found unknown file %s in database root directory",
				i.Name(),
			))
			continue
		}
		if strings.Contains(i.Name(), deletedDirInfix) {
			detached = append(detached, i.Name())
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

		if err = db.openChannel(ctx, Channel{Key: key}); err != nil {
			return nil, err
		}
	}

	db.removeDirs(detached...)
	return db, nil
}

func (db *DB) openUnary(ctx context.Context, ch Channel, fs fs.FS) (err error) {
	if _, isOpen := db.mu.dbs.unary[ch.Key]; isOpen {
		return nil
	}
	u, err := unary.Open(ctx, unary.Config{
		FS:              fs,
		MetaCodec:       db.metaCodec,
		Channel:         ch,
		Instrumentation: db.Instrumentation,
		FileSize:        db.fileSize,
		GCThreshold:     db.gcCfg.Threshold,
		OnHistoryChange: func(ctx context.Context, tr telem.TimeRange) {
			db.historyChanges.Notify(ctx, HistoryChange{Key: ch.Key, TimeRange: tr})
		},
	})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, u.Close())
		}
	}()
	// For non-index channels, resolve the index DB. The index DB is always a
	// fixed-density unary DB (index channels are TimestampT with IsIndex=true).
	if u.Channel().Index != 0 && !u.Channel().IsIndex {
		var idxDB unary.DB
		if idxDB, err = db.openIndex(ctx, u.Channel().Index); err != nil {
			return err
		}
		u.SetIndex(idxDB.Index())
		// A failed truncation does not stop the DB from opening. The channel opens
		// untruncated, as a crash leaves it, or cut in memory when only the save of
		// the cut failed.
		if truncErr := u.TruncateToIndex(ctx); truncErr != nil {
			db.L.Error(
				"failed to truncate a channel to the samples its index has timestamps for",
				zap.Error(truncErr),
			)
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
func (db *DB) openIndex(ctx context.Context, key ChannelKey) (unary.DB, error) {
	idxDB, ok := db.mu.dbs.unary[key]
	if !ok {
		if err := db.openChannel(ctx, Channel{Key: key}); err != nil {
			return unary.DB{}, err
		}
		if idxDB, ok = db.mu.dbs.unary[key]; !ok {
			return unary.DB{}, validate.PathedError(
				indexChannelNotFoundError(key),
				"index",
			)
		}
	}
	// The metadata of a channel names its index, and a damaged one can name a data
	// channel.
	if !idxDB.Channel().IsIndex {
		return unary.DB{}, notAnIndexError(key)
	}
	return idxDB, nil
}

// openChannel opens the channel in the directory of ch.Key. A directory whose metadata
// names a virtual channel holds no storage: openChannel records its key and leaves the
// directory in place.
func (db *DB) openChannel(ctx context.Context, ch Channel) error {
	fs, err := db.fs.Sub(keyToDirName(ch.Key))
	if err != nil {
		return err
	}
	err = db.openUnary(ctx, ch, fs)
	if errors.Is(err, unary.ErrVirtual) {
		db.mu.virtualDirs.Add(ch.Key)
		return nil
	}
	return errors.Skip(err, meta.ErrIgnoreChannel)
}

func openFS(opts *options) error {
	subFS, err := opts.fs.Sub(opts.dirname)
	opts.fs = subFS
	return err
}
