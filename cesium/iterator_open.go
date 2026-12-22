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
	"github.com/synnaxlabs/x/invariants"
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
	it.clocks = it.clockArr[:0]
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
		for _, c := range it.clocks {
			c.release()
		}
	}()
	for _, key := range cfg.Channels {
		if db.mu.skippedDirs.Contains(key) || db.deleteRunning(key) {
			return nil, db.noChannelError(key)
		}
	}
	internal = make([]*unary.Iterator, 0, len(cfg.Channels))
	var (
		clockBuf [maxScannedClocks]*logClock
		clocks   = clockBuf[:0]
	)
	if db.engine != nil {
		if len(cfg.Channels) > len(clockBuf) {
			clocks = make([]*logClock, 0, len(cfg.Channels))
		}
		clocks = db.logClocks(clocks, cfg.Channels, it)
	}
	for i, key := range cfg.Channels {
		ucfg := unary.IteratorConfig{
			Bounds:        cfg.Bounds,
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
			Timed:         it.timed.Contains(key),
			Stamps:        it.stamps,
		}
		if db.engine != nil {
			if clocks[i] == nil {
				it.pending = append(it.pending, key)
				continue
			}
			iter, iterErr := db.openLogIterator(key, clocks[i], ucfg)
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

// logClock is the view, the index, and the source of the index of a home clock, which
// the keys of a read on it share. first is the source of the first data key of the
// read. The engine pools a logClock, which must not be copied.
type logClock struct {
	view  logView
	src   logSource
	first logSource
	// spare holds the data sources after first that the open of the read has yet to
	// take. The open sizes it once, and it never moves, since the cursors keep their
	// sources. A key that joins after the open gets a source of its own.
	spare []logSource
	idx   index.Domain
}

// source returns the data source of key nth of the view of c.
func (c *logClock) source(nth int) *logSource {
	s := &c.first
	if nth > 1 && len(c.spare) == 0 {
		s = &logSource{}
	} else if nth > 1 {
		s, c.spare = &c.spare[0], c.spare[1:]
	}
	*s = logSource{view: &c.view, nth: nth}
	return s
}

var _ unary.Indexes = (*logClock)(nil)

// Of implements unary.Indexes. It panics when clock is not a clock of the view of c,
// since every range of a key of the view comes from a load that added the clocks of the
// key.
func (c *logClock) Of(clock uint32) *index.Domain {
	if c.view.keys[0] == clock {
		return &c.idx
	}
	for _, x := range c.view.extra {
		if c.view.keys[x.src.nth] == clock {
			return &x.idx
		}
	}
	panic(errors.Newf("cesium: clock %d is not a clock of the view of clock %d",
		clock, c.view.keys[0]))
}

// clocks returns the number of clocks of the view of c.
func (c *logClock) clocks() int { return 1 + len(c.view.extra) }

// index returns the index of clock k of the view of c: the home clock at 0, and then
// each clock of extra.
func (c *logClock) index(k int) *index.Domain {
	if k == 0 {
		return &c.idx
	}
	return &c.view.extra[k-1].idx
}

// live panics in a build with invariants when c went back to the engine.
func (c *logClock) live() {
	if invariants.Enabled && c.view.e == nil {
		panic("cesium: use of a pointer log clock after the Close of its iterator")
	}
}

// maxScannedClocks is the most clocks of a read that its open finds by a scan. The open
// of a read on more clocks finds them in a map, so it stays linear in the channels.
const maxScannedClocks = 8

// clock returns the clock of the read of i with key, or nil.
func (i *Iterator) clock(key ChannelKey) *logClock {
	if i.byClock != nil {
		return i.byClock[key]
	}
	for _, c := range i.clocks {
		if c.view.keys[0] == key {
			return c
		}
	}
	return nil
}

// addClock adds c to the clocks of the read of i, and builds byClock when the read
// holds more than maxScannedClocks clocks. In a build with invariants, it panics when
// byClock misses a clock of the read.
func (i *Iterator) addClock(c *logClock) {
	i.clocks = append(i.clocks, c)
	switch {
	case i.byClock != nil:
		i.byClock[c.view.keys[0]] = c
	case len(i.clocks) > maxScannedClocks:
		i.byClock = make(map[ChannelKey]*logClock, len(i.clocks))
		for _, c := range i.clocks {
			i.byClock[c.view.keys[0]] = c
		}
	}
	if invariants.Enabled && i.byClock != nil && len(i.byClock) != len(i.clocks) {
		panic("cesium: the clock map of a read misses a clock of the read")
	}
}

// release clears c and gives it back to the engine. The iterators of the read on c must
// be closed, and c must not be used after it.
func (c *logClock) release() {
	c.live()
	e := c.view.e
	*c = logClock{}
	e.clocks.Put(c)
}

// logClocks returns the home clock in the read of iter of each of keys, on the pointer
// log layout, where each range of a key takes its stamps from the clock that its
// segment names. The home clock of a key is that of its newest segment, and nil for a
// key with no segment, or one whose newest segment only a part holds, which reads
// nothing until Iterator.take opens it. The keys of one home clock share its view and
// its indexes in the clocks of iter, so they read one state in each step and share the
// lookups of cfg.Cache. logClocks sizes each view and its sources for its keys, and
// appends the clocks to clocks. The caller holds db.mu.
func (db *DB) logClocks(
	clocks []*logClock,
	keys []ChannelKey,
	iter *Iterator,
) []*logClock {
	for _, key := range keys {
		r, clock, parted := db.readsAt(key)
		if r == nil {
			iter.untaken = iter.untaken || parted
			clocks = append(clocks, nil)
			continue
		}
		c := iter.clock(clock)
		if c == nil {
			c = db.newLogClock(clock)
			iter.addClock(c)
		}
		c.view.want++
		clocks = append(clocks, c)
	}
	for _, c := range iter.clocks {
		if n := c.view.want - 1; n > 0 {
			c.spare = make([]logSource, n)
		}
		c.view.grow()
	}
	return clocks
}

// newLogClock returns a clock of the engine for a read on clock, from the pool of the
// engine when it holds one.
func (db *DB) newLogClock(clock ChannelKey) *logClock {
	c, ok := db.engine.clocks.Get().(*logClock)
	if !ok {
		c = &logClock{}
	} else if invariants.Enabled && c.view.e != nil {
		panic("cesium: the engine pools a pointer log clock that its release did not " +
			"clear")
	}
	c.view.init(db.engine, db.Instrumentation, clock)
	c.src = logSource{view: &c.view, clock: true}
	c.idx = index.Domain{
		Instrumentation: db.Instrumentation,
		DB:              &c.src,
		Channel:         clockChannel(clock),
	}
	return c
}

// openLogIterator opens the iterator of key on the pointer log layout, on c, the home
// clock of key that logClocks or take returned, with the Reads that readsAt gave key.
// The caller holds db.mu.
func (db *DB) openLogIterator(
	key ChannelKey,
	c *logClock,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	cfg.Index = c
	return db.engine.heldReads(key).
		OpenIterator(c.source(c.view.join(key)), &c.idx, cfg)
}

// take opens the iterator of each key of the read that held no segment at the open or
// at the last take and now holds one, at the bounds of the read. The key joins the view
// of its home clock, as at the open, so the keys of one clock read one state in each
// step. A seek or SetBounds then places it, as it places the others. take runs only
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
		c := i.clock(clock)
		if c == nil {
			c = db.newLogClock(clock)
			i.addClock(c)
		}
		u, err := db.openLogIterator(key, c, cfg)
		if err != nil {
			i.pending = append(keep, i.pending[n:]...)
			return errors.Join(errs, err)
		}
		i.internal = append(i.internal, u)
	}
	i.pending = keep
	return errs
}
