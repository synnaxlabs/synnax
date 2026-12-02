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
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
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
// durable when it returns.
func (db *DB) CreateChannel(ctx context.Context, ch ...Channel) (err error) {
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
	valid, err := db.validateNewChannels(ch)
	if len(valid) == 0 {
		return err
	}
	// One sync of the root makes the directory of each channel created here durable,
	// also when a later channel fails.
	defer func() { err = errors.Combine(err, db.fs.SyncDir("")) }()
	written, writeErr := db.writeMeta(ctx, valid)
	opened, openErr := db.openNewChannels(ctx, written)
	err = lo.CoalesceOrEmpty(openErr, writeErr, err)
	// writeMeta wrote the files of the channels after the first that failed, so they
	// would open as channels at the next Open.
	for _, c := range valid[len(opened):] {
		err = errors.Combine(err, db.fs.Remove(keyToDirName(c.Key)))
	}
	return err
}

// RetrieveChannels retrieves the channels by the specified keys. It is atomic and will
// either return all the channels or no channels if there is an error.
func (db *DB) RetrieveChannels(
	ctx context.Context,
	keys ...ChannelKey,
) ([]Channel, error) {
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
	if v, ok := db.mu.dbs.virtual[key]; ok {
		return v.Channel(), nil
	}
	return Channel{}, channel.Wrap(key, channel.ErrNotFound)
}

// validateNewChannels returns the channels of ch before the first that cannot be
// created, as they are stored, and the error of that channel. A channel can name an
// index that ch creates before it.
func (db *DB) validateNewChannels(ch []Channel) ([]Channel, error) {
	valid := make([]Channel, 0, len(ch))
	pending := make(map[ChannelKey]Channel, len(ch))
	for _, c := range ch {
		if err := db.validateNewChannel(c, pending); err != nil {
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

// writeMeta writes the metadata file of each channel of ch, metaWrites at a time. It
// returns the channels before the first whose write failed, and that failure.
func (db *DB) writeMeta(ctx context.Context, ch []Channel) ([]Channel, error) {
	var (
		errs  = make([]error, len(ch))
		slots = make(chan struct{}, metaWrites)
		wg    sync.WaitGroup
	)
	for i, c := range ch {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			fs, err := db.fs.Sub(keyToDirName(c.Key))
			if err == nil {
				_, err = meta.Open(ctx, fs, c, db.metaCodec)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			db.logCreate(ch[i], err)
			return ch[:i], err
		}
	}
	return ch, nil
}

// openNewChannels opens the channels of ch in order, so an index opens before the
// channels that it indexes. It returns the channels before the first that failed to
// open, and that failure.
func (db *DB) openNewChannels(ctx context.Context, ch []Channel) ([]Channel, error) {
	for i, c := range ch {
		err := db.openVirtualOrUnary(ctx, c)
		db.logCreate(c, err)
		if err != nil {
			return ch[:i], err
		}
	}
	return ch, nil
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

// validateNewChannel checks that ch can be created after the channels of pending.
func (db *DB) validateNewChannel(ch Channel, pending map[ChannelKey]Channel) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	_, unaryExists := db.mu.dbs.unary[ch.Key]
	_, virtualExists := db.mu.dbs.virtual[ch.Key]
	_, pendingExists := pending[ch.Key]
	if unaryExists || virtualExists || pendingExists {
		return channel.Wrap(ch.Key, errors.Wrap(
			validate.ErrValidation,
			"cannot create the channel because it already exists",
		))
	}
	if ch.Virtual {
		return nil
	}
	if ch.Index != 0 && !ch.IsIndex {
		index, ok := pending[ch.Index]
		if indexDB, open := db.mu.dbs.unary[ch.Index]; open {
			index, ok = indexDB.Channel(), true
		}
		if !ok || index.Virtual {
			return validate.PathedError(indexChannelNotFoundError(ch.Index), "index")
		}
		if !index.IsIndex {
			return validate.PathedError(
				channel.Wrap(
					index.Key,
					errors.Wrap(validate.ErrValidation, "not an index"),
				),
				"index",
			)
		}
	}
	return nil
}
