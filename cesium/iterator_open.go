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
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// OpenIterator opens an iterator over the channels of cfg. A channel that holds no
// sample in the bounds can read nothing until the first seek or SetBounds after a
// commit of it. It returns ErrChannelNotFound for a channel whose delete has not
// finished, also while a writer still holds its files.
func (db *DB) OpenIterator(cfg IteratorConfig) (iter *Iterator, err error) {
	db.guard.Check()
	if db.engine.Keys.Closed.Load() {
		return nil, ErrDBClosed
	}
	if err = validateTimed(cfg); err != nil {
		return nil, err
	}
	db.engine.Keys.RLock()
	defer db.engine.Keys.RUnlock()
	var internal []*unary.Iterator
	it := db.newIterator(cfg)
	defer func() {
		if err == nil {
			return
		}
		for _, u := range internal {
			err = errors.Combine(err, u.Close())
		}
		if it.view != nil {
			it.view.Free()
		}
	}()
	for _, key := range cfg.Channels {
		if err := db.engine.Usable(key); err != nil {
			return nil, err
		}
	}
	internal = make([]*unary.Iterator, 0, len(cfg.Channels))
	it.view = read.NewLogView(db.reads, db.opts.Instrumentation, len(cfg.Channels))
	chs, _ := it.view.Fill(cfg.Channels)
	for n, key := range cfg.Channels {
		ucfg := unary.IteratorConfig{
			Bounds:        cfg.Bounds,
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         it.cache,
			Timed:         it.timed.Contains(key),
			Stamps:        it.stamps,
		}
		// The clock of the newest segment is the first index of the key. A key with no
		// sample, or whose samples only parts hold, reads nothing until Iterator.take
		// opens it, unless db.reads holds its Reads.
		r, clock, parted := db.reads.At(key, chs[n])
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
	}
	if len(it.pending) > 0 {
		if err = unary.CheckIteratorConfig(it.late); err != nil {
			return nil, err
		}
	}
	it.internal = internal
	return it, nil
}

// newIterator returns an iterator over cfg that holds no channel yet.
func (db *DB) newIterator(cfg IteratorConfig) *Iterator {
	cache := index.NewCache()
	_, limited := cfg.Reduction.Variant.(telem.LimitReduction)
	it := &Iterator{
		cache:      cache,
		limited:    limited,
		chunkSize:  db.opts.chunkSize,
		chunkBytes: telem.Int64T.Density().Size(db.opts.chunkSize),
		ins:        db.opts.Instrumentation,
		guard:      db.guard,
		db:         db,
		deletes:    db.engine.Keys.Deletes.Load(),
		bounds:     cfg.Bounds,
		late: unary.IteratorConfig{
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
		},
	}
	if len(cfg.Timed) > 0 {
		it.timed, it.requested = set.New(cfg.Timed...), set.New(cfg.Channels...)
		it.stamps = unary.NewStampCache()
		it.late.Stamps = it.stamps
	}
	return it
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
// newest segment, and the Reads that reads.At gave key. The caller holds the lock of
// the keys.
func (i *Iterator) openLog(
	key, clock ChannelKey,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	src, idx := i.view.Join(key, clock)
	cfg.Index = i.view
	return i.view.Shared.Held(key).OpenIterator(src, idx, cfg)
}

// take opens the iterator of each key of the read that held no sample at the open or at
// the last take and now holds one, at the bounds of the read. A seek takes with the
// load of its view instead, through takeLoaded. take runs only between the calls of the
// read. It returns the errors of the parts that it could not read, and keeps their keys
// for the next take.
func (i *Iterator) take() error {
	i.untaken = false
	var (
		parts lateParts
		err   error
	)
	if len(i.pending) > 0 && !i.closed && i.gone == nil &&
		!i.db.engine.Keys.Closed.Load() {
		parts = make(lateParts)
		_, err = i.takeLoaded(parts)
	}
	return errors.Join(parts.err(), err)
}

// lateParts holds what SegmentInParts gave each pending key that only parts hold, so
// one call reads the parts of a key once.
type lateParts map[ChannelKey]latePart

// latePart is the newest record of a key in the parts, or nil when no part holds a
// stamp in the bounds, or the error of a part.
type latePart struct {
	seg *state.Segment
	err error
}

// err returns the errors of the parts of p.
func (p lateParts) err() error {
	var err error
	for key, part := range p {
		if part.err != nil {
			err = errors.Join(err, channel.Wrap(key, part.err))
		}
	}
	return err
}

// takeLoaded loads the state of the keys of the view and of the pending keys together,
// and opens the iterator of each pending key that holds a sample there. The key joins
// the view, as at the open. takeLoaded loads again while a key joins, so in the last
// load, which it leaves in the view and whose publish count it returns, no key that
// stays pending holds a sample. The count holds also with an error: err only joins the
// errors of keys that stay pending. It reads the parts of a key that only parts hold
// without the lock of the keys, and only when a part can hold a stamp in the bounds.
func (i *Iterator) takeLoaded(parts lateParts) (count uint64, err error) {
	i.untaken = false
	for {
		var (
			unread []ChannelKey
			joined bool
		)
		count, unread, joined, err = i.takeOnce(parts)
		if len(unread) == 0 && !joined {
			return count, err
		}
		for _, key := range unread {
			seg, ok, err := read.SegmentInParts(i.db.engine, key, i.bounds)
			part := latePart{err: err}
			if err == nil && ok {
				part.seg = &seg
			}
			parts[key] = part
		}
	}
}

// takeOnce opens the iterator of each pending key that holds a sample in one load of
// the state, so keys that got their first samples from one commit join together, and
// reports whether one joined. When parts lacks a key that only parts hold, takeOnce
// opens none and returns those keys. It returns the publish count of the load, which
// holds also with an error: err only joins the errors of keys that stay pending.
func (i *Iterator) takeOnce(
	parts lateParts,
) (count uint64, unread []ChannelKey, joined bool, err error) {
	db := i.db
	db.engine.Keys.RLock()
	defer db.engine.Keys.RUnlock()
	chs, count := i.view.Fill(i.pending)
	for n, key := range i.pending {
		if _, _, parted := db.reads.At(key, chs[n]); parted {
			if _, read := parts[key]; !read {
				unread = append(unread, key)
			}
		}
	}
	if len(unread) > 0 {
		return count, unread, false, nil
	}
	keep := i.pending[:0]
	for n, key := range i.pending {
		r, clock, parted := db.reads.At(key, chs[n])
		if seg := parts[key].seg; r == nil && parted && seg != nil {
			r, clock = db.reads.OfSegment(key, *seg), seg.Clock
		}
		if r == nil {
			keep = append(keep, key)
			continue
		}
		cfg := i.late
		cfg.Bounds, cfg.Timed = i.bounds, i.timed.Contains(key)
		// A failed open would leave the key in the view, and only cfg can fail it.
		if cfgErr := unary.CheckIteratorConfig(cfg); cfgErr != nil {
			keep, err = append(keep, key), errors.Join(err, cfgErr)
			continue
		}
		joined = true
		u, openErr := i.openLog(key, clock, cfg)
		if openErr != nil {
			keep, err = append(keep, key), errors.Join(err, openErr)
			continue
		}
		i.internal = append(i.internal, u)
		i.ins.L.Debug("a read takes a late key", zap.Uint32("key", key))
	}
	i.pending = keep
	return count, nil, joined, err
}
