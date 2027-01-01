// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Group lists the keys to write on one clock, which the open picks: the clock that the
// most of its channels stored their newest samples on, or else a new key from
// WithClockKeys. It picks no clock that has a channel, that another open writer writes,
// or that holds a stamp at or after the start of the writer. Writer.Clocks returns the
// clock, and each frame that holds a series of the group holds its stamps under that
// key.
//
// A group with TimeOf writes each sample at the stored sample of the source with the
// same time. Each frame holds those times under the key that Writer.Clocks returns: the
// clock of the source at Start, also after the source moved to another clock. The times
// of a frame go forward and may leave out samples of the source. When the samples move
// to another clock, the commit splits there, and each key starts a new segment on the
// new clock. Each series that a write returns names the clock of its samples.
type Group struct {
	// Keys lists the channels to write. Duplicate keys count once.
	Keys []channel.Key
	// TimeOf identifies a channel of data whose stamps time Keys, from a sample at the
	// start of the writer. The writer claims no channel of the source. Keys cannot hold
	// it, and the clock of the source at the start is the clock of no other group.
	//
	// [OPTIONAL]
	TimeOf channel.Key
	// SyncClock makes the stamps that time the group durable, for a group with TimeOf.
	// The writer calls it when the stamps of its commits are not durable, with no lock
	// of the database held: in Sync, in a Write that follows the source to another
	// clock, and in Close on a background context. A Sync can call the SyncClock of
	// several groups at once. Close does not wait: when those stamps are still not
	// durable, it takes back the commits that no sync made durable, and its error keeps
	// the error of SyncClock. The writer does not call SyncClock for stamps that the
	// clock took back, so a caller that synced every writer of the clock may hold the
	// lock that SyncClock takes.
	//
	// [OPTIONAL]
	SyncClock func(ctx context.Context) error
	// Adaptive lets a frame hold some of Keys, with the stamps of the group's clock. A
	// frame that holds only the stamps stores nothing. A key pauses when a frame of the
	// group leaves it out after one that held it. A key that pauses often moves to
	// another clock. The returned frame names the clock of each series of the group in
	// its Clock, and holds the stamps of each clock of a series. Clocks still names the
	// clock of the group. A group with a TimeOf cannot be adaptive, and a Bounded or
	// Unstored writer moves no key.
	//
	// [OPTIONAL]
	Adaptive bool
	// Clock is the clock of an Unstored group, such as the clock of a stored writer
	// that the group streams in place of. The group then picks no clock.
	//
	// [OPTIONAL]
	Clock channel.Key
}

// ErrNoSampleAtStart is the error of an open of a writer whose group has TimeOf, when
// the source holds no stored sample at its start.
var ErrNoSampleAtStart = errors.Wrap(
	validate.ErrValidation,
	"start is not a sample of the source",
)

// errTimeOfTakeover is the error of a Takeover that would move a key into or out of a
// group that has TimeOf. The Takeover moves nothing.
var errTimeOfTakeover = errors.Wrap(
	errors.ErrUnsupported,
	"a takeover moves no key into or out of a group with a source",
)

// WriterConfig sets the configuration used to open a new writer on the DB.
type WriterConfig struct {
	// Groups sets the groups of the writer, each with a clock of its own. A channel is
	// in at most one group. Start, Bounded, Inheriting, Unstored, Streamed, and Holder
	// apply to every group. Leave Clock, Channels, and SyncClock unset with groups.
	//
	// [OPTIONAL]
	Groups []Group
	// EnableAutoCommit makes Write commit right after it writes.
	//
	// [OPTIONAL] - Defaults to false.
	EnableAutoCommit *bool
	// Channels are the keys that the writer writes: its clock, the channels that the
	// clock times, or both. The writer takes a key listed twice once. A writer of
	// channels without their clock writes against the stored stamps of the clock, and
	// refuses a frame that holds a series of the clock.
	//
	// [REQUIRED] - Unless Groups is set.
	Channels []channel.Key
	// Clock is the key of the clock that times every channel of the writer. Only specs
	// use it, to store samples as an older release did, and CopyUnusedStamps, whose
	// channel is its own clock: other callers use Groups.
	//
	// [REQUIRED] - Unless Groups is set.
	Clock channel.Key
	// SyncClock is the Group.SyncClock of a writer that sets Clock. Only specs use it.
	//
	// [OPTIONAL]
	SyncClock func(ctx context.Context) error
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
	// DB.Takeover. The writer then takes no claim on a channel that another writer that
	// is not Bounded claims. Its writes of that channel fail until a Takeover moves the
	// channel to it, or until that writer closes. Without Inheriting, the open fails on
	// such a channel.
	//
	// [OPTIONAL] - Defaults to false.
	Inheriting bool
	// Unstored makes the writer check, claim, stamp, and commit its frames as any
	// writer does, and write no sample to disk. It does not check the order of the
	// clock's stamps. It stamps its series in an alignment domain of its own. It takes
	// no claim, so it opens beside a writer of the same channels and at any start.
	//
	// [OPTIONAL] - Defaults to false.
	Unstored bool
	// Streamed is for a caller that streams the frames that Write returns. A writer of
	// channels without their clock then also returns, after the series of the samples
	// that lie on stamps of a clock that follow each other, those stamps as a series of
	// the clock at the same alignment.
	//
	// [OPTIONAL] - Defaults to false.
	Streamed bool
	// SkipsLate makes the writer refuse a write whose time does not fit with a
	// LateError and stay open: a write out of order, or one whose time holds stored
	// samples or the claim of a bounded writer. It also lets the writer go on past
	// stored samples in front of it. Without SkipsLate, each of these breaks the
	// writer.
	//
	// [OPTIONAL] - Defaults to false.
	SkipsLate bool
	// ReportsLateCommits makes each commit report, as store.HistoryCommitted, the
	// channels whose first sample in it is more than a second old. Reads missed those
	// samples until then. Set it for a writer that does not commit each write at once.
	//
	// [OPTIONAL] - Defaults to false.
	ReportsLateCommits bool
	// Types sets the data type of each key that the writer writes, and of Clock. A key
	// missing from Types is a validation error that names the key, and keys that the
	// writer does not write are ignored. A key may hold segments of another type: the
	// writer starts a new segment in the type that Types gives, and older segments keep
	// their stored type.
	//
	// [REQUIRED]
	Types map[channel.Key]telem.DataType
	// Units sets the key of the unit of each key that the writer writes. A key missing
	// from Units has no unit, and keys that the writer does not write are ignored, as
	// is a clock, whose stamps have none. A key may hold segments of another unit: the
	// writer starts a new segment in its own, and older segments keep theirs. The
	// writer sets telem.Series.Unit of each series that it returns, and never reads it.
	// Cesium never reads the meaning of a unit.
	//
	// [OPTIONAL]
	Units map[channel.Key]uint16
	// Holder names the writer in the HeldError of a refusal that reaches its time
	// range. Cesium copies it into the refusal and never reads it.
	//
	// [OPTIONAL]
	Holder any
}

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
			c.Clock != 0 || len(c.Channels) > 0 || c.SyncClock != nil,
			"cannot set clock, channels, or sync_clock with groups",
		)
		grouped := make(map[channel.Key]int)
		for i, g := range c.Groups {
			path := fmt.Sprintf("groups.%d.", i)
			v.NotEmptySlice(path+"keys", g.Keys)
			v.Ternary(path+"keys", slices.Contains(g.Keys, 0), "keys must be nonzero")
			if g.TimeOf != 0 {
				v.Ternaryf(
					path+"keys",
					slices.Contains(g.Keys, g.TimeOf),
					"channel %d is the source of the group",
					g.TimeOf,
				)
				v.Ternary(path+"time_of", c.Start.IsZero(), "needs a start")
			}
			v.Ternary(
				path+"clock",
				g.Clock != 0 && (!c.Unstored || g.TimeOf != 0),
				"needs an unstored writer and no time_of",
			)
			v.Ternary(
				path+"adaptive",
				g.Adaptive && g.TimeOf != 0,
				"cannot be set with time_of",
			)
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
	c.Units = override.If(c.Units, other.Units, len(other.Units) > 0)
	c.Clock = override.Numeric(c.Clock, other.Clock)
	c.SyncClock = override.Nil(c.SyncClock, other.SyncClock)
	c.Bounded = c.Bounded || other.Bounded
	c.Inheriting = c.Inheriting || other.Inheriting
	c.Unstored = c.Unstored || other.Unstored
	c.Streamed = c.Streamed || other.Streamed
	c.SkipsLate = c.SkipsLate || other.SkipsLate
	c.ReportsLateCommits = c.ReportsLateCommits || other.ReportsLateCommits
	c.EnableAutoCommit = override.Nil(c.EnableAutoCommit, other.EnableAutoCommit)
	c.Holder = override.Nil(c.Holder, other.Holder)
	return c
}

// Writers opens the writers of a DB, and holds what they share.
type Writers struct {
	E *store.Engine
	// ClockKeys returns new clock keys. It is nil without WithClockKeys.
	ClockKeys func(ctx context.Context, n int) ([]channel.Key, error)
	// History gets each change of the stored samples that a writer makes.
	History func(context.Context, store.HistoryChange)
	Guard   *SkipGuard
	// opened counts the writers that opened.
	opened atomic.Uint64
}

// OpenWriter opens a Writer of cfgs, as DB.OpenWriter does.
func (ws *Writers) OpenWriter(
	ctx context.Context,
	cfgs ...WriterConfig,
) (*Writer, error) {
	cfg, err := config.New(WriterConfig{EnableAutoCommit: new(false)}, cfgs...)
	if err != nil {
		return nil, err
	}
	groups, err := ws.openWriters(ctx, cfg)
	if err != nil {
		return nil, err
	}
	w := &Writer{
		lock:       groups[0].lock,
		order:      ws.opened.Add(1),
		autoCommit: *cfg.EnableAutoCommit,
		skips:      groups[0].skips,
		groups:     groups,
		due:        groups[0].due,
		writers:    ws,
	}
	if err = w.adapt(ctx, cfg); err != nil {
		return nil, err
	}
	w.indexGroups()
	return w, nil
}

// checkStart refuses a writer of cfg that does not write its clock and has no start,
// since it writes against stamps that its clock already stores.
func checkStart(cfg WriterConfig) error {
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
