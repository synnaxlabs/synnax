// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// declaresTime reports whether c declares time groups or a kind of time.
func (c Config) declaresTime() bool {
	return len(c.TimeGroups) > 0 || c.TimeOf != 0 || c.arrivalTimed()
}

func (c Config) arrivalTimed() bool { return c.ArrivalTimed != nil && *c.ArrivalTimed }

// timeField returns the field of the kind of time that c declares, for the path of an
// error that concerns the kind.
func (c Config) timeField() string {
	switch {
	case c.TimeOf != 0:
		return "time_of"
	case c.arrivalTimed():
		return "arrival_timed"
	default:
		return "time_groups"
	}
}

func invalid(msg string) error { return errors.Wrap(validate.ErrValidation, msg) }

func channelInvalid(key channel.Key, msg string) error {
	return channel.Error{Key: key, Err: invalid(msg)}
}

// validateTime checks the time that c declares with keys alone.
func (c Config) validateTime() error {
	if !c.declaresTime() {
		return nil
	}
	if (c.AutoIndex != nil && *c.AutoIndex) ||
		(c.arrivalTimed() && c.TimeOf != 0) ||
		(c.TimeOf != 0 && len(c.TimeGroups) > 0) {
		return validate.PathedError(
			invalid(
				"a writer takes one kind of time: supplied, arrival_timed, or time_of",
			),
			c.timeField(),
		)
	}
	if c.TimeOf != 0 {
		if c.Start.IsZero() {
			return validate.PathedError(
				invalid("a writer with time_of needs a start"),
				"time_of",
			)
		}
		if c.Keys.Contains(c.TimeOf) {
			return validate.PathedError(channelInvalid(
				c.TimeOf,
				"times itself, so it cannot be the time_of source",
			), "time_of")
		}
		return nil
	}
	return c.validateGroups()
}

// validateGroups checks the time groups of c with keys alone.
func (c Config) validateGroups() error {
	var (
		opened  = set.New(c.Keys...)
		grouped = set.New[channel.Key]()
	)
	for i, group := range c.TimeGroups {
		var (
			path = []string{"time_groups", strconv.Itoa(i)}
			own  = set.New[channel.Key]()
		)
		if len(group) == 0 {
			return validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"time group %d has no channels",
					i,
				),
				path...,
			)
		}
		for _, key := range group {
			var err error
			switch {
			case own.Contains(key):
				err = channel.Error{Key: key, Err: errors.Wrapf(
					validate.ErrValidation,
					"is twice in time group %d",
					i,
				)}
			case grouped.Contains(key):
				err = channelInvalid(key, "is in two time groups")
			case !opened.Contains(key):
				err = channelInvalid(
					key,
					"is in a time group, but the writer does not open it",
				)
			}
			if err != nil {
				return validate.PathedError(err, path...)
			}
			own.Add(key)
			grouped.Add(key)
		}
	}
	return nil
}

// checkTime checks the time that cfg declares against the records of its channels.
// stored holds the records of the stored keys of cfg, and virtual the leased virtual
// keys.
func (s *Service) checkTime(
	ctx context.Context,
	cfg Config,
	stored []channel.Channel,
	virtual set.Set[channel.Key],
) error {
	if !cfg.declaresTime() {
		return nil
	}
	if !*s.cfg.PointerLogEnabled {
		return validate.PathedError(
			invalid("the Core's storage layout does not take declared time"),
			cfg.timeField(),
		)
	}
	if (cfg.TimeOf != 0 || cfg.arrivalTimed()) && len(stored) == 0 {
		return validate.PathedError(
			invalid("no channel of the writer has stored time"),
			cfg.timeField(),
		)
	}
	byKey := make(map[channel.Key]channel.Channel, len(stored))
	for _, ch := range stored {
		byKey[ch.Key()] = ch
	}
	if cfg.TimeOf != 0 {
		return validate.PathedError(s.checkTimeOf(ctx, cfg, stored), "time_of")
	}
	if len(cfg.TimeGroups) == 0 {
		return nil
	}
	if err := checkGroupRecords(cfg, stored, byKey, virtual); err != nil {
		return err
	}
	return s.checkUnwrittenClocks(ctx, cfg, byKey)
}

// checkGroupRecords checks the time groups of cfg against the records of their
// channels. byKey maps each channel of stored to its key.
func checkGroupRecords(
	cfg Config,
	stored []channel.Channel,
	byKey map[channel.Key]channel.Channel,
	virtual set.Set[channel.Key],
) error {
	grouped := set.New[channel.Key]()
	for i, group := range cfg.TimeGroups {
		for _, key := range group {
			ch, ok := byKey[key]
			var err error
			switch {
			case !ok || virtual.Contains(key):
				err = channelInvalid(
					key,
					"is virtual and has no stored time, so it is in no time group",
				)
			case ch.IsIndex:
				err = channelInvalid(
					key,
					"is an index channel. It times its group, so it is in no time "+
						"group. An index channel in keys and in no group is valid",
				)
			}
			if err != nil {
				return validate.PathedError(err, "time_groups", strconv.Itoa(i))
			}
			grouped.Add(key)
		}
	}
	for _, ch := range stored {
		if key := ch.Key(); !ch.IsIndex && ch.Index() == 0 && !grouped.Contains(key) {
			return validate.PathedError(channelInvalid(
				key,
				"has no index channel and is in no time group. Each channel of the "+
					"writer with no index channel is in exactly one time group",
			), "time_groups")
		}
	}
	return nil
}

// checkUnwrittenClocks fails when an index of a set of cfg that cfg does not write
// holds samples at or after the start of cfg, since no write of the set could then
// take its time there. A writer with no start claims no time, so it skips the check.
func (s *Service) checkUnwrittenClocks(
	ctx context.Context,
	cfg Config,
	byKey map[channel.Key]channel.Channel,
) error {
	if cfg.Start.IsZero() || cfg.arrivalTimed() {
		return nil
	}
	sets := newTimeSets(cfg.TimeGroups, func(k channel.Key) channel.Key {
		return byKey[k].Index()
	})
	for _, ts := range sets {
		for _, index := range ts.indexes {
			if _, written := byKey[index]; written {
				continue
			}
			sampled, err := s.sampledFrom(ctx, index, cfg.Start)
			if err != nil {
				return err
			}
			if sampled {
				key, at := ts.groupChannelOf(index, byKey)
				return validate.PathedError(channelInvalid(
					key,
					"already has samples at or after the start",
				), "time_groups", strconv.Itoa(at))
			}
		}
	}
	return nil
}

// groupChannelOf returns the first channel of the groups of ts whose index is index,
// and the position of its group in the writer. byKey holds the record of each key of
// the groups.
func (ts timeSet) groupChannelOf(
	index channel.Key,
	byKey map[channel.Key]channel.Channel,
) (channel.Key, int) {
	for i, group := range ts.groups {
		for _, key := range group {
			if byKey[key].Index() == index {
				return key, ts.positions[i]
			}
		}
	}
	panic(errors.Newf("writer: no channel of a time set has index %d", index))
}

// sampledFrom reports whether index holds a sample at or after start.
func (s *Service) sampledFrom(
	ctx context.Context,
	index channel.Key,
	start telem.TimeStamp,
) (bool, error) {
	it, err := s.cfg.TS.OpenIterator(cesium.IteratorConfig{
		Channels: []cesium.ChannelKey{uint32(index)},
		Bounds:   start.Range(telem.TimeStampMax),
	})
	if err != nil {
		return false, err
	}
	sampled := it.SeekFirst(ctx)
	if err := errors.Combine(it.Error(), it.Close()); err != nil {
		return false, err
	}
	return sampled, nil
}

// checkTimeOf checks the time_of source of cfg and the channels that take its time.
// Storage checks at the open that the start is a sample of the source.
func (s *Service) checkTimeOf(
	ctx context.Context,
	cfg Config,
	stored []channel.Channel,
) error {
	if cfg.Mode == ModeStreamOnly {
		return invalid(
			"a writer with time_of stores its channels, so it cannot only stream",
		)
	}
	var (
		source channel.Channel
		found  bool
	)
	if !cfg.TimeOf.Free() {
		rp := s.resolver.Load()
		if rp == nil || *rp == nil {
			return errors.New("cannot open a writer: no channel resolver configured")
		}
		records, err := (*rp).Resolve(ctx, channel.Keys{cfg.TimeOf})
		if err != nil {
			return err
		}
		source, found = records[cfg.TimeOf]
	}
	if !found || source.Virtual {
		return channelInvalid(
			cfg.TimeOf,
			"is the time_of source, and has no stored time",
		)
	}
	if source.IsIndex {
		return channelInvalid(
			cfg.TimeOf,
			"times itself, so it cannot be the time_of source. Name a channel that "+
				"it times",
		)
	}
	var indexed, unindexed channel.Key
	for _, ch := range stored {
		key := ch.Key()
		if ch.IsIndex {
			return channelInvalid(
				key,
				"is an index channel, so it cannot take the time of another channel",
			)
		}
		if ch.Index() == 0 {
			unindexed = key
		} else {
			indexed = key
		}
		// The two would be two groups on the one clock of the source, and storage names
		// each group of a writer by its clock.
		if indexed != 0 && unindexed != 0 {
			return channel.Error{Key: indexed, Err: errors.Wrap(
				channelInvalid(
					unindexed,
					"has none. Open one writer with time_of for the channels with an "+
						"index channel, and one for the channels without",
				),
				"has an index channel",
			)}
		}
		// Storage picks the clock of a channel with no index, so it takes any clock.
		if ch.Index() == source.Index() || ch.Index() == 0 {
			continue
		}
		if source.Index() == 0 {
			return channelInvalid(
				key,
				"has an index channel, and the time_of source has none. Both need the "+
					"same index channel",
			)
		}
		return channel.Error{Key: key, Err: errors.Wrap(
			channel.Error{Key: ch.Index(), Err: errors.Wrap(
				channelInvalid(
					source.Index(),
					"is the index channel of the time_of source. Both need the same "+
						"index channel",
				),
				"is its index channel",
			)},
			"has another index channel than the time_of source",
		)}
	}
	return nil
}

// timeOfError returns err, an error of a writer with the time_of source source, with a
// start that is not a sample of source as an error of time_of that names source. It
// returns err when source is zero.
func timeOfError(source channel.Key, err error) error {
	if source == 0 || !errors.Is(err, cesium.ErrNoSampleAtStart) {
		return err
	}
	return validate.PathedError(channel.Error{Key: source, Err: errors.Combine(
		errors.Mark(
			invalid(
				"has no sample at the start. A writer with time_of starts at a "+
					"sample of that channel",
			),
			cesium.ErrNoSampleAtStart,
		),
		err,
	)}, "time_of")
}

// timeSet is a connected set of the time groups of a writer over shared indexes. Its
// groups take one time, under its clock.
type timeSet struct {
	// indexes holds the indexes of the channels of the set, its clock first.
	indexes channel.Keys
	// groups holds the time groups of the set, in the order of the writer.
	groups []channel.Keys
	// positions holds the position of each group of groups in the writer.
	positions []int
}

// newTimeSets returns the connected sets of groups over shared indexes, in the order of
// their first groups. indexOf returns the index of a channel of groups. An index of 0
// joins no groups and is in no set's indexes, since storage picks a clock for each
// group of channels with no index.
func newTimeSets(
	groups []channel.Keys,
	indexOf func(channel.Key) channel.Key,
) []timeSet {
	parent := make([]int, len(groups))
	for i := range parent {
		parent[i] = i
	}
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	owner := make(map[channel.Key]int)
	for i, group := range groups {
		for _, key := range group {
			index := indexOf(key)
			if index == 0 {
				continue
			}
			j, ok := owner[index]
			if !ok {
				owner[index] = i
				continue
			}
			if a, b := find(i), find(j); a != b {
				parent[max(a, b)] = min(a, b)
			}
		}
	}
	var (
		sets  []timeSet
		setOf = make(map[int]int, len(groups))
		seen  = set.New[channel.Key]()
	)
	for i, group := range groups {
		root := find(i)
		at, ok := setOf[root]
		if !ok {
			at = len(sets)
			setOf[root] = at
			sets = append(sets, timeSet{})
		}
		ts := &sets[at]
		ts.groups = append(ts.groups, group)
		ts.positions = append(ts.positions, i)
		for _, key := range group {
			if index := indexOf(key); index != 0 && !seen.Contains(index) {
				seen.Add(index)
				ts.indexes = append(ts.indexes, index)
			}
		}
	}
	return sets
}

// GroupClocks returns the clock of each group of c.TimeGroups, in the order of the
// groups: the clock of its set, which is the index of the first channel of the first
// group of the set. Groups of one set share its clock. indexOf returns the index of a
// channel of the groups, or the clock that storage picked for a channel with no index.
// A group whose channels indexOf maps to 0 has clock 0.
func (c Config) GroupClocks(indexOf func(channel.Key) channel.Key) channel.Keys {
	clocks := make(channel.Keys, len(c.TimeGroups))
	for _, ts := range newTimeSets(c.TimeGroups, indexOf) {
		if len(ts.indexes) == 0 {
			continue
		}
		for _, at := range ts.positions {
			clocks[at] = ts.indexes[0]
		}
	}
	return clocks
}
