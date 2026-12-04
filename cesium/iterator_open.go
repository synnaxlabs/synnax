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
		clocks   map[ChannelKey]*logClock
	)
	if db.engine != nil {
		clocks = make(map[ChannelKey]*logClock, 1)
	}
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
			iter, iterErr := db.openLogIterator(key, ucfg, clocks)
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
	iter = &Iterator{
		internal:  internal,
		cache:     cache,
		limited:   limited,
		chunkSize: db.chunkSize,
		ins:       db.Instrumentation,
		guard:     &db.guard,
	}
	iter.views = iter.viewArr[:0]
	for _, c := range clocks {
		iter.views = append(iter.views, &c.view)
	}
	return iter, nil
}

// logClock is the view, the index, and the source of the index of a clock, which the
// keys of a read on it share. A logClock must not be copied.
type logClock struct {
	view logView
	src  logSource
	idx  index.Domain
}

// openLogIterator opens the iterator of key on the pointer log layout, which takes the
// stamps of a data channel from its clock. The keys on one clock share its view and its
// index in clocks, so they read one state in each step and share the lookups of
// cfg.Cache. The caller holds db.mu.
func (db *DB) openLogIterator(
	key ChannelKey,
	cfg unary.IteratorConfig,
	clocks map[ChannelKey]*logClock,
) (*unary.Iterator, error) {
	ch, ok := db.mu.channels[key]
	if !ok {
		return nil, channel.Wrap(key, channel.ErrNotFound)
	}
	clock := ch.Clock()
	c, ok := clocks[clock]
	if !ok {
		c = &logClock{}
		c.view.init(db.engine, clock)
		c.src.view = &c.view
		c.idx = index.Domain{
			Instrumentation: db.Instrumentation,
			DB:              &c.src,
			Channel:         db.mu.channels[clock].Channel,
		}
		clocks[clock] = c
	}
	data := &logSource{view: &c.view, nth: c.view.add(key)}
	return ch.reads.OpenIterator(data, &c.idx, cfg)
}

// logChannel is a channel of the pointer log layout, with the reads of its key, which
// live as long as the channel.
type logChannel struct {
	Channel
	reads *unary.Reads
}

// newLogChannel returns the logChannel of ch.
func (db *DB) newLogChannel(ch Channel) logChannel {
	return logChannel{Channel: ch, reads: unary.NewReads(db.Instrumentation, ch)}
}
