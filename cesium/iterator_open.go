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
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// OpenIterator opens an iterator over the channels of cfg. It returns an error for a
// channel that db does not hold.
func (db *DB) OpenIterator(cfg IteratorConfig) (iter *Iterator, err error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var (
		internal []*unary.Iterator
		cache    = index.NewCache()
	)
	defer func() {
		if err == nil {
			return
		}
		for _, u := range internal {
			err = errors.Combine(err, u.Close())
		}
	}()
	for _, key := range cfg.Channels {
		ucfg := unary.IteratorConfig{
			Bounds:        cfg.Bounds,
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
		}
		if db.engine != nil {
			iter, iterErr := db.openLogIterator(key, ucfg)
			if iterErr != nil {
				return nil, iterErr
			}
			internal = append(internal, iter)
			continue
		}
		uDB, ok := db.mu.dbs.unary[key]
		if !ok {
			return nil, channel.Wrap(key, channel.ErrNotFound)
		}
		u, err := uDB.OpenIterator(ucfg)
		if err != nil {
			return nil, err
		}
		internal = append(internal, u)
	}
	_, limited := cfg.Reduction.Variant.(telem.LimitReduction)
	return &Iterator{
		internal:  internal,
		cache:     cache,
		limited:   limited,
		chunkSize: db.chunkSize,
		ins:       db.Instrumentation,
		guard:     &db.guard,
	}, nil
}

// openLogIterator opens the iterator of key on the pointer log layout, which takes the
// stamps of a data channel from its clock. The caller holds db.mu.
func (db *DB) openLogIterator(
	key ChannelKey,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	ch, ok := db.mu.channels[key]
	if !ok {
		return nil, channel.Wrap(key, channel.ErrNotFound)
	}
	clock := ch.Index
	if ch.IsIndex {
		clock = ch.Key
	}
	idx := db.mu.channels[clock].idx
	if idx == nil {
		// Open skipped the channel file of the clock, which keeps its segments.
		idx = &index.Domain{
			Instrumentation: db.Instrumentation,
			DB:              &logSource{e: db.engine, key: clock},
		}
	}
	return ch.reads.OpenIterator(idx, cfg)
}

// logChannel is a channel of the pointer log layout, with the reads of its key, which
// live as long as the channel.
type logChannel struct {
	Channel
	src   *logSource
	reads *unary.Reads
	// idx reads the stamps of an index channel, and is nil for a data channel.
	idx *index.Domain
}

// newLogChannel returns the logChannel of ch.
func (db *DB) newLogChannel(ch Channel) logChannel {
	src := &logSource{e: db.engine, key: ch.Key}
	lc := logChannel{
		Channel: ch,
		src:     src,
		reads:   unary.NewReads(db.Instrumentation, ch, src),
	}
	if ch.IsIndex {
		lc.idx = &index.Domain{
			Instrumentation: db.Instrumentation,
			DB:              src,
			Channel:         ch,
		}
	}
	return lc
}
