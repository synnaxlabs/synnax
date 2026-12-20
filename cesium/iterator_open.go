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
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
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
	if err = db.validateTimed(cfg); err != nil {
		return nil, err
	}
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
	}
	it.clocks = it.clockArr[:0]
	var timed set.Set[ChannelKey]
	if len(cfg.Timed) > 0 {
		timed = set.New(cfg.Timed...)
		it.stamps = unary.NewStampCache()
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
	internal = make([]*unary.Iterator, 0, len(cfg.Channels))
	var (
		clockBuf [maxScannedClocks]*logClock
		clocks   = clockBuf[:0]
	)
	if db.engine != nil {
		if len(cfg.Channels) > len(clockBuf) {
			clocks = make([]*logClock, 0, len(cfg.Channels))
		}
		if clocks, err = db.logClocks(clocks, cfg.Channels, it); err != nil {
			return nil, err
		}
	}
	for i, key := range cfg.Channels {
		ucfg := unary.IteratorConfig{
			Bounds:        cfg.Bounds,
			AutoChunkSize: cfg.AutoChunkSize,
			Reduction:     cfg.Reduction,
			Cache:         cache,
			Timed:         timed.Contains(key),
			Stamps:        it.stamps,
		}
		if db.engine != nil {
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
	it.internal = internal
	return it, nil
}

// validateTimed returns an error that wraps validate.ErrValidation for the first timed
// channel of cfg that is not a channel of cfg, is an index, or has an index that cfg
// reads. The caller holds db.mu.
func (db *DB) validateTimed(cfg IteratorConfig) error {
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
		ch, err := db.retrieveChannel(key)
		if err != nil {
			return err
		}
		if ch.IsIndex {
			return channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"timed channel is an index",
			))
		}
		if read.Contains(ch.Index) {
			return channel.Wrap(key, errors.Wrapf(
				validate.ErrValidation,
				"index <%d> of the timed channel is a channel of the read",
				ch.Index,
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
	// spare holds the data sources that the read of c has yet to take, in a chunk that
	// never moves, so a read of n keys makes about log n chunks.
	spare []logSource
	idx   index.Domain
}

// source returns the data source of key nth of the view of c.
func (c *logClock) source(nth int) *logSource {
	if nth == 1 {
		c.first = logSource{view: &c.view, nth: nth}
		return &c.first
	}
	if len(c.spare) == 0 {
		c.spare = make([]logSource, len(c.view.keys))
	}
	s := &c.spare[0]
	c.spare = c.spare[1:]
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
// segment names. The home clock of a key is that of its newest segment, or of its
// channel when the key has none. The keys of one home clock share its view and its
// indexes in the clocks of iter, so they read one state in each step and share the
// lookups of cfg.Cache. logClocks sizes each view for its keys, and appends the clocks
// to
// clocks. The caller holds db.mu.
func (db *DB) logClocks(
	clocks []*logClock,
	keys []ChannelKey,
	iter *Iterator,
) ([]*logClock, error) {
	for _, key := range keys {
		ch, ok := db.mu.channels[key]
		if !ok {
			return nil, db.noChannelError(key)
		}
		clock, ok := db.engine.state.Channel(key).NewestClock()
		if !ok {
			clock = ch.Clock()
		}
		c := iter.clock(clock)
		if c == nil {
			if c, ok = db.engine.clocks.Get().(*logClock); !ok {
				c = &logClock{}
			} else if invariants.Enabled && c.view.e != nil {
				panic("cesium: the engine pools a pointer log clock that its release " +
					"did not clear")
			}
			c.view.init(db.engine, db.Instrumentation, clock)
			c.src = logSource{view: &c.view, clock: true}
			c.idx = index.Domain{
				Instrumentation: db.Instrumentation,
				DB:              &c.src,
				Channel:         clockChannel(clock),
			}
			iter.addClock(c)
		}
		c.view.want++
		clocks = append(clocks, c)
	}
	for _, c := range iter.clocks {
		c.view.grow()
	}
	return clocks, nil
}

// openLogIterator opens the iterator of key on the pointer log layout, on c, the home
// clock of key that logClocks returned. The caller holds db.mu.
func (db *DB) openLogIterator(
	key ChannelKey,
	c *logClock,
	cfg unary.IteratorConfig,
) (*unary.Iterator, error) {
	cfg.Index = c
	return db.mu.channels[key].reads.OpenIterator(
		c.source(c.view.add(key)),
		&c.idx,
		cfg,
	)
}

// logChannel is a channel of the pointer log layout, with the reads of its key, which
// live as long as the channel.
type logChannel struct {
	Channel
	reads *unary.Reads
}

func (db *DB) newLogChannel(ch Channel) logChannel {
	return logChannel{Channel: ch, reads: unary.NewReads(db.Instrumentation, ch)}
}
