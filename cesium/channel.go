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
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// CreateChannel creates a channel in the database. It waits for a DeleteTimeRange on
// the index of a channel in ch to return, and returns ctx.Err() if ctx ends first. Each
// channel that it creates is durable when it returns. It refuses a key whose delete has
// not finished, and a key whose directory Open skipped.
func (db *DB) CreateChannel(ctx context.Context, ch ...Channel) (err error) {
	db.guard.check()
	if db.closed.Load() {
		return ErrDBClosed
	}
	for {
		db.mu.Lock()
		done := db.indexDeleteDone(ch)
		if done == nil {
			break
		}
		db.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer db.mu.Unlock()
	created := 0
	// One sync of the root makes the directory of each channel created here durable,
	// also when a later channel fails.
	defer func() {
		if created > 0 {
			err = errors.Combine(err, db.fs.SyncDir(""))
		}
	}()
	for _, c := range ch {
		if err = db.createChannel(ctx, c); err != nil {
			return err
		}
		created++
	}
	return nil
}

// RetrieveChannels retrieves the channels by the specified keys. It is atomic and will
// either return all the channels or no channels if there is an error.
func (db *DB) RetrieveChannels(
	ctx context.Context,
	keys ...ChannelKey,
) ([]Channel, error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	chs := make([]Channel, 0, len(keys))
	for _, key := range keys {
		ch, err := db.retrieveChannel(key)
		if err != nil {
			return nil, err
		}
		chs = append(chs, ch)
	}
	return chs, nil
}

// RetrieveChannel retrieves one channel from the database.
func (db *DB) RetrieveChannel(ctx context.Context, key ChannelKey) (Channel, error) {
	db.guard.check()
	if db.closed.Load() {
		return Channel{}, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.retrieveChannel(key)
}

// retrieveChannel retrieves a channel from the database. This method is not safe for
// concurrent use, and the db must be locked before calling.
func (db *DB) retrieveChannel(key ChannelKey) (Channel, error) {
	if u, ok := db.mu.dbs.unary[key]; ok {
		return u.Channel(), nil
	}
	return Channel{}, channel.Wrap(key, channel.ErrNotFound)
}

func (db *DB) createChannel(ctx context.Context, ch Channel) (err error) {
	defer func() {
		lo.Ternary(err == nil, db.L.Debug, db.L.Error)(
			"creating channel",
			zap.Uint32("key", ch.Key),
			zap.Uint32("index", ch.Index),
			zap.String("data_type", string(ch.DataType)),
			zap.Bool("isIndex", ch.IsIndex),
			zap.Error(err),
		)
	}()

	if err = db.validateNewChannel(ch); err != nil {
		return err
	}
	if ch.IsIndex {
		ch.Index = ch.Key
	}
	ch.Version = channel.VersionCurrent
	err = db.openChannel(ctx, ch, false)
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

func (db *DB) validateNewChannel(ch Channel) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	_, unaryExists := db.mu.dbs.unary[ch.Key]
	if unaryExists || db.mu.virtualDirs.Contains(ch.Key) {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because it already exists",
		))
	}
	if db.intents.has(ch.Key) {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because its delete has not finished",
		))
	}
	// A new channel must never open the old data files of a skipped directory.
	if db.mu.skippedDirs.Contains(ch.Key) {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because Open skipped a directory with its key",
		))
	}
	if ch.Virtual {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create a virtual channel, which has no storage",
		))
	}
	if ch.Index != 0 && !ch.IsIndex {
		indexDB, ok := db.mu.dbs.unary[ch.Index]
		if !ok {
			return validate.PathedError(indexChannelNotFoundError(ch.Index), "index")
		}
		if !indexDB.Channel().IsIndex {
			return notAnIndexError(indexDB.Channel().Key)
		}
	}
	return nil
}

// StoredKey is a channel key that the DB holds files for.
type StoredKey struct {
	// Key is the key of the channel.
	Key ChannelKey
	// Size is the size of the data of the channel. It is zero for a deleted channel
	// and for the directory that an older Core wrote for a virtual channel. For a
	// directory that Open skipped, it is the size of its files.
	Size telem.Size
	// Deleted is true when a delete of the channel has not yet removed its files.
	Deleted bool
}

// Keys returns each key that the DB holds files for, in key order: each channel, each
// deleted channel whose files have not gone, each directory that an older Core wrote
// for a virtual channel, and each channel directory that Open skipped.
func (db *DB) Keys() ([]StoredKey, error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	live := db.intents.live()
	keys := make(
		[]StoredKey,
		0,
		len(db.mu.dbs.unary)+len(db.mu.virtualDirs)+len(db.mu.skippedDirs)+len(live),
	)
	for key, u := range db.mu.dbs.unary {
		keys = append(keys, StoredKey{Key: key, Size: u.Size()})
	}
	for key := range db.mu.virtualDirs {
		keys = append(keys, StoredKey{Key: key})
	}
	for key := range db.mu.skippedDirs {
		files, err := db.fs.List(keyToDirName(key))
		if err != nil {
			return nil, err
		}
		var size telem.Size
		for _, f := range files {
			size += telem.Size(f.Size())
		}
		keys = append(keys, StoredKey{Key: key, Size: size})
	}
	for _, key := range live {
		keys = append(keys, StoredKey{Key: key, Deleted: true})
	}
	slices.SortFunc(keys, func(a, b StoredKey) int { return cmp.Compare(a.Key, b.Key) })
	return keys, nil
}
