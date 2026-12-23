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
	"slices"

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
// sample reads nothing until the first seek or SetBounds after a commit of it. It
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
		cache      = index.NewCache()
		_, limited = cfg.Reduction.Variant.(telem.LimitReduction)
		it         = &Iterator{
			cache:      cache,
			limited:    limited,
			chunkSize:  db.chunkSize,
			chunkBytes: telem.Int64T.Density().Size(db.chunkSize),
			ins:        db.Instrumentation,
			guard:      &db.guard,
			db:         db,
			deletes:    db.deletes.Load(),
			bounds:     cfg.Bounds,
			late: unary.IteratorConfig{
				AutoChunkSize: cfg.AutoChunkSize,
				Reduction:     cfg.Reduction,
				Cache:         cache,
			},
		}
	)
	if len(cfg.Timed) > 0 {
		it.timed, it.requested = set.New(cfg.Timed...), set.New(cfg.Channels...)
		it.stamps = unary.NewStampCache()
		it.late.Stamps = it.stamps
	}
	defer func() {
		if err == nil {
			return
		}
		for _, u := range it.internal {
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
	it.internal = make([]*unary.Iterator, 0, len(cfg.Channels))
	it.view = newLogView(db.engine, db.Instrumentation, len(cfg.Channels))
	if it.pending, it.untaken, err = it.join(cfg.Channels, nil); err != nil {
		return nil, err
	}
	if len(it.pending) > 0 {
		if err = unary.CheckIteratorConfig(it.late); err != nil {
			return nil, err
		}
	}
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

// openLog opens the iterator of key in the view of i, with clock, the clock of its
// newest segment, and the Reads that readsAt gave key. The caller holds db.mu.
func (i *Iterator) openLog(
	key, clock ChannelKey,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	src, idx := i.view.join(key, clock)
	cfg.Index = i.view
	return i.view.e.heldReads(key).OpenIterator(src, idx, cfg)
}

// join opens the iterator of each of keys that the read can read now, from one load of
// the state. It returns the other keys, and parted true when only parts hold one of
// them. parts holds the segments that partSegment found. On an error, the returned keys
// include the key that failed and those after it. The caller holds db.mu.
//
// A writer makes the segments of its keys one by one, but a commit shows its samples in
// all of them at once. So a key with a segment and no sample waits for its clock: else
// the first commit could show in the read without the clock, or without the key.
func (i *Iterator) join(
	keys []ChannelKey,
	parts map[ChannelKey]state.Segment,
) (left []ChannelKey, parted bool, err error) {
	chs := i.view.peek(keys)
	for n, key := range keys {
		r, clock, inParts := i.db.readsAt(key, chs[n])
		if seg, ok := parts[key]; r == nil && inParts && ok {
			r, clock = i.db.engine.readsOfSegment(key, seg), seg.Clock
		}
		if r == nil || (!holdsSample(chs[n]) && i.lacksClock(clock, keys, chs, parts)) {
			parted = parted || inParts
			left = append(left, key)
			continue
		}
		cfg := i.late
		cfg.Bounds, cfg.Timed = i.bounds, i.timed.Contains(key)
		u, err := i.openLog(key, clock, cfg)
		if err != nil {
			return append(left, keys[n:]...), parted, err
		}
		i.internal = append(i.internal, u)
	}
	return left, parted, nil
}

// lacksClock reports whether clock is a channel of the read that has not joined it and
// that the join of keys, with their load chs, does not join for a sample.
func (i *Iterator) lacksClock(
	clock ChannelKey,
	keys []ChannelKey,
	chs []*state.Channel,
	parts map[ChannelKey]state.Segment,
) bool {
	if slices.ContainsFunc(i.internal, func(u *unary.Iterator) bool {
		return u.Channel.Key == clock
	}) {
		return false
	}
	n := slices.Index(keys, clock)
	if n < 0 {
		return false
	}
	if _, ok := parts[clock]; ok {
		return false
	}
	return !holdsSample(chs[n]) || chs[n].Len() == 0
}

// take opens the iterator of each key of the read that join left at the open or at the
// last take and can now join, at the bounds of the read. The key joins the view of the
// read, as at the open, so all keys read one state in each step. A seek or SetBounds
// then places it, as it places the others. take runs only between the calls of the
// read. It reads the parts of a key that only parts hold before it takes db.mu, and
// only
// when a part can hold a stamp in the bounds. It returns the errors of those parts, and
// keeps their keys for the next take.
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
	left, _, err := i.join(i.pending, parts)
	i.pending = left
	return errors.Join(errs, err)
}
