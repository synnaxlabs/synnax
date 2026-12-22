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
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Group lists the keys to write on one clock. Include Index in Keys to write its
// stamps. Without it, the writer uses stored stamps from Start until a write includes
// Index. Each later write must then include Index.
//
// The open picks the clock of a group with no Index: the clock that the most of its
// channels stored their newest samples on, or else a new key from WithClockKeys. It
// picks no clock that has a channel, that another open writer writes, or that holds a
// stamp at or after the start of the writer. Writer.Clocks returns the clock, and each
// frame that holds a series of the group holds its stamps under that key.
//
// A group with TimeOf writes sample k of each key at the stamp of sample k of the
// source from Start, on the clock of the source at that sample. When the source moves
// to another clock, or its alignment does not go on, the commit splits there, and each
// key starts a new segment on the new clock. Writer.Clocks returns the clock of the
// source at Start, and each series that a write returns names the clock of its samples.
type Group struct {
	// Index identifies the channel that supplies the timestamps. No group without an
	// Index can write an index channel.
	//
	// [OPTIONAL]
	Index channel.Key
	// Keys lists the channels to write. Duplicate keys count once.
	Keys []channel.Key
	// TimeOf identifies a channel of data whose stamps time Keys, from a sample at the
	// start of the writer. The writer claims no channel of the source. A group sets at
	// most one of Index and TimeOf, and its Keys hold neither TimeOf nor an index. The
	// clock of the source at the start is the clock of no other group.
	//
	// [OPTIONAL]
	TimeOf channel.Key
	// SyncClock makes the stamps that time the group durable, for a group with TimeOf
	// or one whose Keys leave Index out. The writer calls it when the stamps of its
	// commits are not durable, with no lock of the database held: in Sync, in a Write
	// that follows the source to another clock, and in Close on a background context.
	// Close does not wait: when those stamps are still not durable, it takes back the
	// commits that no sync made durable, and its error keeps the error of SyncClock.
	// The writer does not call SyncClock for stamps that the clock took back, so a
	// caller that synced every writer of the clock may hold the lock that SyncClock
	// takes.
	//
	// [OPTIONAL]
	SyncClock func(ctx context.Context) error
	// Adaptive lets a frame hold some of Keys, with the stamps of the group's clock. A
	// frame that holds only the stamps stores nothing. A key pauses when a frame of the
	// group leaves it out after one that held it. A key that pauses often moves to
	// another clock. The returned frame names the clock of each series of the group in
	// its Clock, and holds the stamps of each clock of a series. Clocks still names the
	// clock of the group. A group with an Index or a TimeOf cannot be adaptive, and a
	// Bounded or Unstored writer moves no key.
	//
	// [OPTIONAL]
	Adaptive bool
}

// ErrNoSampleAtStart is the error of an open, a Commit, a Sync, or a Close of a writer
// whose group has TimeOf, when its start is not a sample of the source and no open
// writer of the source can still write one there, or when the source writes its sample
// at start on another clock than the one that the writer waits on.
var ErrNoSampleAtStart = errors.Wrap(
	validate.ErrValidation,
	"start is not a sample of the source",
)

// errSourceDeleted is the error of each Commit and Close of a writer whose group has
// TimeOf, after a delete of the source. Earlier commits keep their samples.
var errSourceDeleted = errors.Wrap(
	channel.ErrNotFound,
	"the source of the group was deleted",
)

// errTimeOfHandoff is the error of a Handoff that would move a key into or out of a
// group that has TimeOf. The Handoff moves nothing.
var errTimeOfHandoff = errors.Wrap(
	errors.ErrUnsupported,
	"a handoff moves no key into or out of a group with a source",
)

// WriterConfig sets the configuration used to open a new writer on the DB.
type WriterConfig struct {
	// Groups sets the groups of the writer on the pointer log layout, each with a clock
	// of its own. A channel is in at most one group. Start, Bounded, Inheriting,
	// Unstored, Streamed, and Holder apply to every group. Leave Clock and Channels
	// unset when you supply groups.
	//
	// [OPTIONAL]
	Groups []Group
	// EnableAutoCommit makes Write commit right after it writes.
	//
	// [OPTIONAL] - Defaults to false.
	EnableAutoCommit *bool
	// Channels are the keys that the writer writes: its clock, the channels that the
	// clock times, or both. The writer takes a key listed twice once. A writer of
	// channels without their clock writes against the stored stamps of the clock. On
	// the pointer log layout, it also writes the clock from its first write that holds
	// a series of the clock, and each later write must hold one.
	//
	// [REQUIRED] - Unless Groups is set.
	Channels []channel.Key
	// Clock is the key of the clock that times every channel of the writer.
	//
	// [REQUIRED] - Unless Groups is set.
	Clock channel.Key
	// Start marks the start of the writer's claim. When Start is zero, the writer
	// claims no time until its first write. If a sample exists for any channel at a
	// non-zero Start, the writer fails to open. The domains of the clock start at the
	// first timestamp written to it, not at Start. The claim moves back to a domain
	// that starts before it.
	//
	// A writer that writes channels without their clock needs a Start that is a sample
	// of the clock.
	//
	// [OPTIONAL]
	Start telem.TimeStamp
	// Bounded limits the writer's claim to the time it has committed, so that it can
	// write behind a live writer. The writer fails to open when another writer holds a
	// non-zero Start, and a commit fails when it reaches another writer's claim.
	//
	// [OPTIONAL] - Defaults to false.
	Bounded bool
	// Inheriting opens the writer to take channels from another writer through
	// DB.Handoff. On the pointer log layout, the writer then takes no claim on a
	// channel that another writer that is not Bounded claims. Its writes of that
	// channel fail until a Handoff moves the channel to it, or until that writer
	// closes. Without Inheriting, the open fails on such a channel.
	//
	// [OPTIONAL] - Defaults to false.
	Inheriting bool
	// Unstored makes the writer check, claim, stamp, and commit its frames as any
	// writer does, and write no sample to disk. It does not check the order of the
	// clock's stamps. It stamps its series in an alignment domain of its own. On the
	// pointer log layout it takes no claim, so it opens beside a writer of the same
	// channels and at any start. On the old layout, its commit ends the stored data of
	// each channel at the last stored sample that the commit holds, never at its own
	// stamps, and Commit still returns the end of its own stamps. A writer of channels
	// without their clock commits even when the clock holds no stamp for its last
	// sample: Commit then returns the end of the last commit.
	//
	// [OPTIONAL] - Defaults to false.
	Unstored bool
	// Streamed is for a caller that streams the frames that Write returns. A writer of
	// channels without their clock then also returns, after the series of each run of
	// samples that it places on the stored stamps of the clock, the stamps of that run
	// as a series of the clock at the same alignment. The series holds the stamps of
	// the samples of the run before the first one that the clock has not committed, and
	// Write returns none when that is the first sample. Each data series of the run
	// then names the clock.
	//
	// [OPTIONAL] - Defaults to false.
	Streamed bool
	// Types sets the data type of each key that the writer writes, its clock and
	// the index of each group included. A key missing from Types is a validation
	// error that names the key, and keys that the writer does not write are ignored.
	// A key that holds segments of another type refuses the open.
	//
	// [REQUIRED]
	Types map[channel.Key]telem.DataType
	// Holder names the writer in the HeldError of a refusal that reaches its time
	// range. Cesium copies it into the refusal and never reads it.
	//
	// [OPTIONAL]
	Holder any
}

// commitsNeverPersist is the persist interval of the internal writers. Their commits
// never persist the index: Writer.Sync and Writer.Close do.
const commitsNeverPersist = telem.TimeSpanMax

var _ config.Config[WriterConfig] = WriterConfig{}

// Validate implements config.Config.
func (c WriterConfig) Validate() error {
	v := validate.New()
	if len(c.Groups) == 0 {
		v.NotEmptySlice("channels", c.Channels)
		v.Ternary("clock", c.Clock == 0, "must be set")
	} else {
		v.Ternary(
			"groups",
			c.Clock != 0 || len(c.Channels) > 0,
			"cannot set clock or channels with groups",
		)
		indexes := make(set.Set[channel.Key], len(c.Groups))
		grouped := make(map[channel.Key]int)
		for i, g := range c.Groups {
			path := fmt.Sprintf("groups.%d.", i)
			v.Ternary(path+"index", indexes.Contains(g.Index), "must be unique")
			if g.Index != 0 {
				indexes.Add(g.Index)
			}
			v.NotEmptySlice(path+"keys", g.Keys)
			v.Ternary(path+"keys", slices.Contains(g.Keys, 0), "keys must be nonzero")
			if g.TimeOf != 0 {
				v.Ternary(path+"time_of", g.Index != 0, "cannot be set with an index")
				v.Ternaryf(
					path+"keys",
					slices.Contains(g.Keys, g.TimeOf),
					"channel %d is the source of the group",
					g.TimeOf,
				)
				v.Ternary(path+"time_of", c.Start.IsZero(), "needs a start")
			}
			if g.Adaptive {
				v.Ternary(path+"adaptive", g.Index != 0, "cannot be set with an index")
				v.Ternary(path+"adaptive", g.TimeOf != 0, "cannot be set with time_of")
			}
			for _, key := range g.Keys {
				j, ok := grouped[key]
				v.Ternaryf(
					path+"keys",
					ok && j != i,
					"channel %d is also in group %d",
					key,
					j,
				)
				grouped[key] = i
			}
		}
	}
	v.NotNil("enable_auto_commit", c.EnableAutoCommit)
	return v.Error()
}

// Override implements config.Config.
func (c WriterConfig) Override(other WriterConfig) WriterConfig {
	c.Start = override.Zero(c.Start, other.Start)
	c.Groups = override.Slice(c.Groups, other.Groups)
	c.Channels = override.Slice(c.Channels, other.Channels)
	c.Types = override.If(c.Types, other.Types, len(other.Types) > 0)
	c.Clock = override.Numeric(c.Clock, other.Clock)
	c.Bounded = c.Bounded || other.Bounded
	c.Inheriting = c.Inheriting || other.Inheriting
	c.Unstored = c.Unstored || other.Unstored
	c.Streamed = c.Streamed || other.Streamed
	c.EnableAutoCommit = override.Nil(c.EnableAutoCommit, other.EnableAutoCommit)
	c.Holder = override.Nil(c.Holder, other.Holder)
	return c
}

func (c WriterConfig) unaryConfig() unary.WriterConfig {
	return unary.WriterConfig{
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: commitsNeverPersist,
		Start:                    c.Start,
		Bounded:                  new(c.Bounded),
		Unstored:                 new(c.Unstored),
		Holder:                   c.Holder,
	}
}

// OpenWriter opens a Writer of cfgs. EnableAutoCommit defaults to false. It returns
// ErrDBClosed if db is closed. On the pointer log layout, it refuses a writer that
// stores data while the recovery entry of Open is pending, and returns the cause. When
// a group needs a new clock, it returns the error of the function of WithClockKeys, or
// an error when db has none.
func (db *DB) OpenWriter(
	ctx context.Context,
	cfgs ...WriterConfig,
) (w *Writer, err error) {
	db.guard.check()
	cfg, err := config.New(WriterConfig{EnableAutoCommit: new(false)}, cfgs...)
	if err != nil {
		return nil, err
	}
	if db.engine != nil {
		groups, err := db.openLogWriters(ctx, cfg)
		if err != nil {
			return nil, err
		}
		w := assembleWriter(cfg, nil, &db.guard)
		w.groups, w.lock, w.order = groups, groups[0].lock, db.writers.Add(1)
		w.due, w.db = groups[0].due, db
		if err = w.adapt(ctx, cfg); err != nil {
			return nil, err
		}
		return w, nil
	}
	if len(cfg.Groups) > 0 {
		return nil, validate.PathedError(
			validate.Errorf("groups require the pointer log"), "groups",
		)
	}
	cfg.Channels = lo.Uniq(cfg.Channels)
	if err = db.checkStart(cfg); err != nil {
		return nil, err
	}
	cfg, dbs, err := db.channelDBsFor(cfg)
	if err != nil {
		return nil, err
	}
	idx, err := openClockWriter(ctx, dbs, cfg)
	if err != nil {
		return nil, err
	}
	return assembleWriter(cfg, idx, &db.guard), nil
}

// checkStart refuses a writer of cfg that does not write its clock and has no start, on
// either layout, since it writes against stamps that its clock already stores.
func (db *DB) checkStart(cfg WriterConfig) error {
	if !cfg.Start.IsZero() || slices.Contains(cfg.Channels, cfg.Clock) {
		return nil
	}
	return channel.Wrap(cfg.Channels[0], errors.Wrap(
		channel.Wrap(
			cfg.Clock,
			errors.Wrap(validate.ErrValidation, "index not written"),
		),
		"writer needs a start to write the channel without its index",
	))
}

// assembleWriter returns a Writer of cfg over idx, which is nil on the pointer log
// layout.
func assembleWriter(cfg WriterConfig, idx *idxWriter, guard *skipGuard) *Writer {
	w := &Writer{
		lock:       new(writerLock),
		idx:        idx,
		autoCommit: *cfg.EnableAutoCommit,
		guard:      guard,
	}
	if invariants.Enabled {
		w.guarded = w.callSkip
	}
	return w
}

// channelDBsFor returns cfg, and the DBs of its clock and of its channels. Writers open
// on these copies with db.mu unlocked, because an open can block on the file system. It
// returns ErrDBClosed if db is closed.
func (db *DB) channelDBsFor(cfg WriterConfig) (WriterConfig, channelDBs, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	if db.closed.Load() {
		return WriterConfig{}, channelDBs{}, ErrDBClosed
	}
	dbs := channelDBs{unary: make(map[ChannelKey]unary.DB, len(cfg.Channels)+1)}
	clock, ok := db.mu.dbs.unary[cfg.Clock]
	if !ok {
		return WriterConfig{}, channelDBs{}, db.noChannelError(cfg.Clock)
	}
	dbs.unary[cfg.Clock] = clock
	for _, key := range cfg.Channels {
		u, ok := db.mu.dbs.unary[key]
		if !ok {
			return WriterConfig{}, channelDBs{}, db.noChannelError(key)
		}
		dbs.unary[key] = u
	}
	return cfg, dbs, nil
}

// openClockWriter opens the writers of the clock of cfg and of each channel of cfg that
// it times. Alignment is not decided here: data channels resolve it from their clock on
// every write, so a writer that joins an existing claim cannot end up in a different
// alignment space than the clock it writes against.
func openClockWriter(
	ctx context.Context,
	dbs channelDBs,
	cfg WriterConfig,
) (_ *idxWriter, err error) {
	idx, err := openDomainIdxWriter(dbs.unary[cfg.Clock], cfg)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, idx.Close(ctx))
		}
	}()
	// The clock opens first, so that it holds its claim before its channels do.
	if slices.Contains(cfg.Channels, cfg.Clock) {
		if err = openChannelWriter(ctx, dbs, cfg, idx, cfg.Clock); err != nil {
			return nil, err
		}
		idx.writingToIdx = true
	}
	for _, key := range cfg.Channels {
		if key == cfg.Clock {
			continue
		}
		u := dbs.unary[key]
		if ch := u.Channel(); ch.IsIndex || ch.Index != cfg.Clock {
			return nil, channel.Wrap(key, errors.Wrapf(
				validate.ErrValidation,
				"channel is not timed by the writer clock %v",
				idx.idx.ch,
			))
		}
		if err = openChannelWriter(ctx, dbs, cfg, idx, key); err != nil {
			return nil, err
		}
	}
	return idx, nil
}

// openChannelWriter opens the unary writer of key and adds it to idx.
func openChannelWriter(
	ctx context.Context,
	dbs channelDBs,
	cfg WriterConfig,
	idx *idxWriter,
	key ChannelKey,
) error {
	u := dbs.unary[key]
	uW, err := u.OpenWriter(ctx, cfg.unaryConfig())
	if err != nil {
		return err
	}
	idx.internal[key] = &unaryWriterState{Writer: *uW}
	return nil
}

func openDomainIdxWriter(
	u unary.DB,
	cfg WriterConfig,
) (*idxWriter, error) {
	if !u.Channel().IsIndex {
		return nil, channel.Wrap(u.Channel().Key, errors.Wrap(
			validate.ErrValidation,
			"writer clock is not an index",
		))
	}
	w := &idxWriter{internal: make(map[ChannelKey]*unaryWriterState)}
	w.idx.ch = u.Channel()
	w.idx.Domain = u.Index()
	w.idx.db = &u
	w.idx.highWaterMark = cfg.Start
	w.writingToIdx = false
	w.unstored = cfg.Unstored
	w.start = cfg.Start
	w.lastCommitEnd = cfg.Start
	return w, nil
}
