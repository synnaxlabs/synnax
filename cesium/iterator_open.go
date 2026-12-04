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
		clocks   map[ChannelKey]*index.Domain
	)
	if db.engine != nil {
		clocks = make(map[ChannelKey]*index.Domain, 1)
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
// stamps of a data channel from its clock. The keys on one clock share its index in
// clocks, so they share the lookups of cfg.Cache. The caller holds db.mu.
func (db *DB) openLogIterator(
	key ChannelKey,
	cfg unary.IteratorConfig,
	clocks map[ChannelKey]*index.Domain,
) (*unary.Iterator, error) {
	ch, ok := db.mu.channels[key]
	if !ok {
		return nil, channel.Wrap(key, channel.ErrNotFound)
	}
	clock := ch.Index
	if ch.IsIndex {
		clock = ch.Key
	}
	idx, ok := clocks[clock]
	if !ok {
		idx = &index.Domain{
			Instrumentation: db.Instrumentation,
			DB:              &logSource{e: db.engine, key: clock},
			Channel:         db.mu.channels[clock],
		}
		clocks[clock] = idx
	}
	return unary.NewIterator(
		db.Instrumentation,
		ch,
		&logSource{e: db.engine, key: key},
		idx,
		cfg,
	)
}
