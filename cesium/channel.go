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
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// metaWrites is the most metadata files that CreateChannel writes at once. A file
// system commits concurrent syncs together, so a create of many channels on a disk with
// a slow sync takes a few commits in place of two for each channel.
const metaWrites = 128

// CreateChannel creates the channels of ch in order, up to the first that fails, and
// returns that failure. It waits for a DeleteTimeRange on the index of a channel in ch
// to return, and returns ctx.Err() if ctx ends first. Each channel that it creates is
// durable when it returns. It writes and syncs the channels' files with no lock held,
// so reads and writes of other channels go on meanwhile. It refuses a key whose delete
// has not finished, and a key whose directory Open skipped.
func (db *DB) CreateChannel(ctx context.Context, ch ...Channel) error {
	db.guard.check()
	if db.closed.Load() {
		return ErrDBClosed
	}
	valid, err := db.reserveNewChannels(ctx, ch)
	if len(valid) == 0 {
		return err
	}
	defer db.creates.Done()
	defer db.releaseNewChannels(valid)
	written, writeErr := db.writeMeta(valid)
	syncErr := db.keepDirs(valid, len(written))
	opened, openErr := db.openNewChannels(ctx, written)
	if len(opened) < len(written) {
		syncErr = errors.Combine(syncErr, db.keepDirs(valid, len(opened)))
	}
	return errors.Combine(lo.CoalesceOrEmpty(openErr, writeErr, err), syncErr)
}

// reserveNewChannels waits for a DeleteTimeRange on the index of a channel in ch to
// return. It returns the channels of ch before the first that cannot be created, as
// they are stored, and the error of that channel. It reserves their keys, so no other
// call creates them until releaseNewChannels, and counts the call in db.creates when
// it returns a channel. It returns ErrDBClosed after Close.
func (db *DB) reserveNewChannels(ctx context.Context, ch []Channel) ([]Channel, error) {
	if err := db.lockAfterIndexDeletes(ctx, ch); err != nil {
		return nil, err
	}
	defer db.mu.Unlock()
	valid, err := db.validateNewChannels(ch)
	for _, c := range valid {
		db.mu.creating.Add(c.Key)
	}
	if len(valid) > 0 {
		db.creates.Add(1)
	}
	return valid, err
}

// lockAfterIndexDeletes locks db.mu once no DeleteTimeRange runs on the index of a
// channel in ch. It leaves db.mu unlocked while it waits, and when it returns ctx.Err()
// because ctx ends first, or ErrDBClosed after Close.
func (db *DB) lockAfterIndexDeletes(ctx context.Context, ch []Channel) error {
	for {
		db.mu.Lock()
		if db.closed.Load() {
			db.mu.Unlock()
			return ErrDBClosed
		}
		done := db.indexDeleteDone(ch)
		if done == nil {
			return nil
		}
		db.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// releaseNewChannels releases the keys that reserveNewChannels reserved for ch.
func (db *DB) releaseNewChannels(ch []Channel) {
	db.mu.Lock()
	defer db.mu.Unlock()
	for _, c := range ch {
		db.mu.creating.Remove(c.Key)
	}
}

// keepDirs removes the directories of the channels of ch from the nth on, which would
// open as channels at the next Open, and syncs the root, so the directories of the
// first n channels are durable. From a directory that also holds files of an undone
// pointer log layout, it removes only the files of the channel, as a delete does.
func (db *DB) keepDirs(ch []Channel, n int) error {
	var err error
	for _, c := range ch[n:] {
		err = errors.Combine(err, removeUncreated(db.fs, keyToDirName(c.Key)))
	}
	return errors.Combine(err, db.fs.SyncDir(""))
}

// RetrieveChannels retrieves the channels by the specified keys. It is atomic and will
// either return all the channels or no channels if there is an error. It returns the
// error of RetrieveChannel for the first key that fails.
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

// RetrieveChannel retrieves one channel from the database. The error wraps
// ErrMetaInvalid when Open skipped the directory of key, and ErrChannelNotFound when
// the database holds no channel with key.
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
	if ch, ok := db.channelOf(key); ok {
		return ch, nil
	}
	return Channel{}, db.noChannelError(key)
}

// noChannelError returns the error of a call that names key when db holds no channel
// with key. The error wraps ErrMetaInvalid when Open skipped the directory of key, and
// ErrChannelNotFound otherwise. The caller holds db.mu.
func (db *DB) noChannelError(key ChannelKey) error {
	if db.mu.skippedDirs.Contains(key) {
		return channel.Wrap(key, errors.Wrap(
			ErrMetaInvalid,
			"Open skipped the directory of the channel",
		))
	}
	return channel.Wrap(key, channel.ErrNotFound)
}

// validateNewChannels returns the channels of ch before the first that cannot be
// created, as they are stored, and the error of that channel. A channel can name an
// index that ch creates before it.
func (db *DB) validateNewChannels(ch []Channel) ([]Channel, error) {
	valid := make([]Channel, 0, len(ch))
	pending := make(map[ChannelKey]Channel, len(ch))
	for _, c := range ch {
		if err := db.validateNewChannel(c, pending, db.mu.creating); err != nil {
			db.logCreate(c, err)
			return valid, err
		}
		if c.IsIndex {
			c.Index = c.Key
		}
		c.Version = channel.VersionCurrent
		valid = append(valid, c)
		pending[c.Key] = c
	}
	return valid, nil
}

// channelOf returns the channel of key, and false when the DB holds none. The caller
// holds db.mu.
func (db *DB) channelOf(key ChannelKey) (Channel, bool) {
	if db.engine != nil {
		ch, ok := db.mu.channels[key]
		return ch.Channel, ok
	}
	u, ok := db.mu.dbs.unary[key]
	if !ok {
		return Channel{}, false
	}
	return u.Channel(), true
}

// writeMeta writes the metadata file of each channel of ch, metaWrites at a time. It
// writes the indexes that other channels of ch name first and syncs the root, so a
// crash cannot keep a channel whose index has no metadata. It returns the channels
// before the first whose write failed, and that failure.
func (db *DB) writeMeta(ch []Channel) ([]Channel, error) {
	errs := make([]error, len(ch))
	indexes, rest := namedIndexes(ch)
	if len(indexes) > 0 {
		db.writeMetaAt(ch, indexes, errs)
		if err := db.fs.SyncDir(""); err != nil {
			errs[indexes[0]] = errors.Combine(errs[indexes[0]], err)
		}
		// A channel names only an index before it, so the channels before the first
		// failure name no index that failed.
		failed := slices.IndexFunc(errs, func(err error) bool { return err != nil })
		if failed >= 0 {
			n, _ := slices.BinarySearch(rest, failed)
			rest = rest[:n]
		}
	}
	db.writeMetaAt(ch, rest, errs)
	for i, err := range errs {
		if err != nil {
			db.logCreate(ch[i], err)
			return ch[:i], err
		}
	}
	return ch, nil
}

// namedIndexes returns the positions in ch of the indexes that another channel of ch
// names, and the positions of the other channels, each in order.
func namedIndexes(ch []Channel) (indexes, rest []int) {
	named := make(set.Set[ChannelKey], len(ch))
	for _, c := range ch {
		if !c.IsIndex && c.Index != 0 {
			named.Add(c.Index)
		}
	}
	for i, c := range ch {
		if c.IsIndex && named.Contains(c.Key) {
			indexes = append(indexes, i)
		} else {
			rest = append(rest, i)
		}
	}
	return indexes, rest
}

// writeMetaAt writes the metadata file of each channel of ch at the positions of at,
// metaWrites at a time, and sets the error of each in errs. On the pointer log layout,
// it writes the channel file in place of the metadata file.
func (db *DB) writeMetaAt(ch []Channel, at []int, errs []error) {
	var (
		slots = make(chan struct{}, metaWrites)
		wg    sync.WaitGroup
	)
	for _, i := range at {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			fs, err := db.fs.Sub(keyToDirName(ch[i].Key))
			if err == nil && db.engine != nil {
				err = writeChannelFile(fs, db.metaCodec, db.engine.db, ch[i])
			} else if err == nil {
				err = meta.Write(fs, ch[i], db.metaCodec)
			}
			errs[i] = err
		})
	}
	wg.Wait()
}

// openNewChannels opens the channels of ch in order, so an index opens before the
// channels that it indexes. It waits for index deletes and checks each channel again
// first, since a delete can start or an index can go while the files are written. It
// returns the channels before the first that failed to open, and that failure, or
// ErrDBClosed and no channel after Close.
func (db *DB) openNewChannels(ctx context.Context, ch []Channel) ([]Channel, error) {
	if err := db.lockAfterIndexDeletes(ctx, ch); err != nil {
		return nil, err
	}
	defer db.mu.Unlock()
	for i, c := range ch {
		err := db.validateNewChannel(c, nil, nil)
		if err == nil {
			err = db.openNewChannel(ctx, c)
		}
		db.logCreate(c, err)
		if err != nil {
			return ch[:i], err
		}
	}
	return ch, nil
}

// openNewChannel opens ch, whose metadata file writeMeta wrote and synced, with no read
// of the file. On the pointer log layout, it adds ch to the channel list.
func (db *DB) openNewChannel(ctx context.Context, ch Channel) error {
	if db.engine != nil {
		db.mu.channels[ch.Key] = db.newLogChannel(ch)
		db.mu.torn.Remove(ch.Key)
		return nil
	}
	fs, err := db.fs.Sub(keyToDirName(ch.Key))
	if err != nil {
		return err
	}
	return db.openUnary(ctx, ch, fs)
}

func (db *DB) logCreate(ch Channel, err error) {
	lo.Ternary(err == nil, db.L.Debug, db.L.Error)(
		"creating channel",
		zap.Uint32("key", ch.Key),
		zap.Uint32("index", ch.Index),
		zap.String("data_type", string(ch.DataType)),
		zap.Bool("isIndex", ch.IsIndex),
		zap.Error(err),
	)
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

// deleteRunning reports whether the delete of key has not finished. The caller holds
// db.mu.
func (db *DB) deleteRunning(key ChannelKey) bool {
	if db.engine != nil {
		return db.mu.deleting.Contains(key) || db.engine.dropping(key)
	}
	return db.intents.has(key)
}

// validateNewChannel checks that ch can be created after the channels of pending, with
// none of the keys of reserved.
func (db *DB) validateNewChannel(
	ch Channel,
	pending map[ChannelKey]Channel,
	reserved set.Set[ChannelKey],
) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	_, exists := db.channelOf(ch.Key)
	_, pendingExists := pending[ch.Key]
	if exists ||
		db.mu.virtualDirs.Contains(ch.Key) ||
		pendingExists ||
		reserved.Contains(ch.Key) {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because it already exists",
		))
	}
	if db.deleteRunning(ch.Key) {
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
	if db.engine != nil && db.hiddenClock(ch.Key) {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because its key is a clock that holds stamps",
		))
	}
	if ch.Virtual {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create a virtual channel, which has no storage",
		))
	}
	if ch.Index != 0 && !ch.IsIndex {
		index, ok := pending[ch.Index]
		if c, open := db.channelOf(ch.Index); open {
			index, ok = c, true
		}
		if !ok {
			return validate.PathedError(db.noChannelError(ch.Index), "index")
		}
		if !index.IsIndex {
			return notAnIndexError(index.Key)
		}
	}
	return nil
}

// StoredKey is a channel key that the DB holds files for.
type StoredKey struct {
	// Key is the channel whose files the DB holds.
	Key ChannelKey
	// Size is the size of the data of the channel. It is zero for a deleted channel
	// and for the directory that an older Core wrote for a virtual channel. For a
	// directory that Open skipped, it is the size of its files. For a torn directory,
	// it is the size of its files other than the meta.json of an older Core.
	Size telem.Size
	// Deleted is true when a delete of the channel has not yet removed its files.
	Deleted bool
	// Clock is true for a clock that has no channel: a key that an open picked for a
	// group with no index, which holds the stamps of other channels.
	Clock bool
	// Users are the other keys whose kept segments or part records name Key as their
	// clock, in rising order.
	Users []ChannelKey
}

// Keys returns each key that the DB holds channel files for, in key order: each
// channel, each deleted channel whose files have not gone, each directory that an older
// Core wrote for a virtual channel, each channel directory that Open skipped, and each
// clock that has no channel. It leaves out a directory that holds only the files of an
// undone pointer log layout. On the pointer log layout, a deleted key leaves the list
// once Run takes it out of the state, while a read may still hold its segment files.
func (db *DB) Keys() ([]StoredKey, error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var keys []StoredKey
	if db.engine != nil {
		for key := range db.mu.channels {
			keys = append(keys, StoredKey{
				Key:  key,
				Size: storedSize(db.engine.state.Channel(key)),
			})
		}
		for key := range db.mu.deleting {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
		for key := range db.engine.state.Keys() {
			if db.hiddenClock(key) {
				keys = append(keys, StoredKey{
					Key:   key,
					Size:  storedSize(db.engine.state.Channel(key)),
					Clock: true,
				})
			}
		}
	} else {
		for key, u := range db.mu.dbs.unary {
			keys = append(keys, StoredKey{Key: key, Size: u.Size()})
		}
		for key := range db.mu.virtualDirs {
			keys = append(keys, StoredKey{Key: key})
		}
		for _, key := range db.intents.live() {
			keys = append(keys, StoredKey{Key: key, Deleted: true})
		}
	}
	for _, dirs := range []struct {
		keys set.Set[ChannelKey]
		// skip names a file that holds no data: the meta.json that an older Core
		// wrote in a directory that the conversion left torn, such as that of a
		// virtual channel.
		skip string
	}{{keys: db.mu.skippedDirs}, {keys: db.mu.torn, skip: meta.File}} {
		for key := range dirs.keys {
			files, err := db.fs.List(keyToDirName(key))
			if err != nil {
				return nil, err
			}
			var size telem.Size
			for _, f := range files {
				if f.Name() != dirs.skip {
					size += telem.Size(f.Size())
				}
			}
			keys = append(keys, StoredKey{Key: key, Size: size})
		}
	}
	slices.SortFunc(keys, func(a, b StoredKey) int { return cmp.Compare(a.Key, b.Key) })
	return keys, nil
}
