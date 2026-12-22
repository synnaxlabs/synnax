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
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// OpenIterator opens an iterator over the channels of cfg. A channel that holds no
// segment reads nothing until the first seek or SetBounds after a write of it. It
// returns ErrChannelNotFound for a channel whose delete has not finished, also while a
// writer still holds its files.
func (db *DB) OpenIterator(cfg IteratorConfig) (iter *Iterator, err error) {
	db.guard.check()
	if db.closed.Load() {
		return nil, ErrDBClosed
	}
	if err = validateTimed(cfg); err != nil {
		return nil, err
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	var (
		internal   []*unary.Iterator
		cache      = index.NewCache()
		_, limited = cfg.Reduction.Variant.(telem.LimitReduction)
		it         = &Iterator{
			cache:     cache,
			limited:   limited,
			chunkSize: db.chunkSize,
			ins:       db.Instrumentation,
			guard:     &db.guard,
		}
	)
	if db.engine != nil {
		it.db, it.deletes = db, db.deletes.Load()
		it.bounds = cfg.Bounds
		it.late = unary.IteratorConfig{
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
		}
	}
	if len(cfg.Timed) > 0 {
		it.timed, it.requested = set.New(cfg.Timed...), set.New(cfg.Channels...)
		it.stamps = unary.NewStampCache()
		it.late.Stamps = it.stamps
	}
	defer func() {
		if err == nil {
			return
		}
		for _, u := range internal {
			err = errors.Combine(err, u.Close())
		}
		if it.view != nil {
			it.view.free()
		}
	}()
	for _, key := range cfg.Channels {
		if db.mu.skippedDirs.Contains(key) || db.deleteRunning(key) {
			return nil, db.noChannelError(key)
		}
	}
	internal = make([]*unary.Iterator, 0, len(cfg.Channels))
	if db.engine != nil {
		it.view = newLogView(db.engine, db.Instrumentation, len(cfg.Channels))
	}
	for _, key := range cfg.Channels {
		ucfg := unary.IteratorConfig{
			Bounds:        cfg.Bounds,
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
			Timed:         it.timed.Contains(key),
			Stamps:        it.stamps,
		}
		if db.engine != nil {
			// The clock of the newest segment is the first index of the key. A key
			// with no segment, or whose newest segment only a part holds, reads
			// nothing until Iterator.take opens it.
			r, clock, parted := db.readsAt(key)
			if r == nil {
				it.untaken = it.untaken || parted
				it.pending = append(it.pending, key)
				continue
			}
			iter, iterErr := it.openLog(key, clock, ucfg)
			if iterErr != nil {
				return nil, iterErr
			}
			internal = append(internal, iter)
			continue
		}
		uDB, ok := db.mu.dbs.unary[key]
		if !ok {
			return nil, db.noChannelError(key)
		}
		u, err := uDB.OpenIterator(ucfg)
		if err != nil {
			return nil, err
		}
		internal = append(internal, u)
	}
	if len(it.pending) > 0 {
		if err = unary.CheckIteratorConfig(it.late); err != nil {
			return nil, err
		}
	}
	it.internal = internal
	return it, nil
}

// validateTimed returns an error that wraps validate.ErrValidation for the first timed
// channel of cfg that is not a channel of cfg.
func validateTimed(cfg IteratorConfig) error {
	if len(cfg.Timed) == 0 {
		return nil
	}
	read := set.New(cfg.Channels...)
	for _, key := range cfg.Timed {
		if !read.Contains(key) {
			return channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"timed channel is not a channel of the read",
			))
		}
	}
	return nil
}

// openLog opens the iterator of key on the pointer log layout, in the view of i, with
// clock, the clock of its newest segment, and the Reads that readsAt gave key. The
// caller holds db.mu.
func (i *Iterator) openLog(
	key, clock ChannelKey,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	src, idx := i.view.join(key, clock)
	cfg.Index = i.view
	return i.view.e.heldReads(key).OpenIterator(src, idx, cfg)
}

// take opens the iterator of each key of the read that held no segment at the open or
// at the last take and now holds one, at the bounds of the read. The key joins the view
// of the read, as at the open, so all keys read one state in each step. A seek or
// SetBounds then places it, as it places the others. take runs only
// between the calls of the read. It reads the parts of a key that only parts hold
// before it takes db.mu, and only when a part can hold a stamp in the bounds. It
// returns the errors of those parts, and keeps their keys for the next take.
func (i *Iterator) take() error {
	i.untaken = false
	if len(i.pending) == 0 || i.closed || i.gone != nil || i.db.closed.Load() {
		return nil
	}
	db := i.db
	var (
		parts map[ChannelKey]state.Segment
		errs  error
	)
	for _, key := range i.pending {
		seg, ok, err := db.engine.partSegment(key, i.bounds)
		if err != nil {
			errs = errors.Join(errs, channel.Wrap(key, err))
			continue
		}
		if ok {
			if parts == nil {
				parts = make(map[ChannelKey]state.Segment, len(i.pending))
			}
			parts[key] = seg
		}
	}
	db.mu.RLock()
	defer db.mu.RUnlock()
	keep := i.pending[:0]
	for n, key := range i.pending {
		r, clock, parted := db.readsAt(key)
		if seg, ok := parts[key]; r == nil && parted && ok {
			r, clock = db.engine.readsOfSegment(key, seg), seg.Clock
		}
		if r == nil {
			keep = append(keep, key)
			continue
		}
		cfg := i.late
		cfg.Bounds, cfg.Timed = i.bounds, i.timed.Contains(key)
		// A failed open would leave the key in the view, and only cfg can fail it.
		if err := unary.CheckIteratorConfig(cfg); err != nil {
			i.pending = append(keep, i.pending[n:]...)
			return errors.Join(errs, err)
		}
		u, err := i.openLog(key, clock, cfg)
		if err != nil {
			i.pending = append(keep, i.pending[n:]...)
			return errors.Join(errs, err)
		}
		i.internal = append(i.internal, u)
	}
	i.pending = keep
	return errs
}
