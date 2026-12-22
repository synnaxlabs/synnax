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
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

// leasedChannels are the leased virtual channels of a writer.
type leasedChannels struct {
	keys     channel.Keys
	channels []channel.Channel
	aligner  *aligner
	// release releases the hold of the writer on the channels.
	release func()
}

// newStorage opens the session that writes the stored channels of cfg, whose records
// are channels, and the channels of leased. gated holds both, in the order of
// the writer, which is the order the session opens their gates in. The session
// releases the hold of leased when it closes, but not when newStorage fails. It also
// returns the clock that storage picked for each channel with no index channel.
func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
	gated Config,
	channels []channel.Channel,
	leased leasedChannels,
) (StreamWriter, PickedClocks, error) {
	indexes := channel.StampedIndexes(channels)
	if *cfg.AutoIndex || cfg.arrivalTimed() {
		cfg = withIndexes(cfg, indexes)
		gated = withIndexes(gated, indexes)
	}
	releaseStored, err := s.claims.hold(ctx, cfg.Keys)
	if err != nil {
		return nil, nil, err
	}
	// The hold waits out a delete claim, so the channels are read again once held: a
	// channel that a delete removed fails as not found. The session also gates the
	// indexes that withIndexes adds.
	channels, err = s.storedRecords(ctx, cfg.Keys)
	if err != nil {
		releaseStored()
		return nil, nil, err
	}
	withDataTypes(cfg, channels)
	var source *channel.Channel
	if cfg.TimeOf != 0 {
		sources, err := s.storedRecords(ctx, channel.Keys{cfg.TimeOf})
		if err != nil {
			releaseStored()
			return nil, nil, err
		}
		source = &sources[0]
	}
	ws, err := s.clockWriters(ctx, cfg, channels, source)
	if err != nil {
		releaseStored()
		return nil, nil, err
	}
	// The gates open after the Cesium writers, which can block, so that no other
	// session's transfer or write waits on them.
	var shared *cesium.Writer
	if len(ws) > 0 && ws[0].shares {
		shared, err = s.openShared(ctx, cfg, ws)
	} else {
		err = s.openOwn(ctx, cfg, ws)
	}
	var picked PickedClocks
	if err == nil {
		if picked, err = pickedClocks(ws, shared); err != nil && shared != nil {
			unlock := lockEntries(ws)
			err = errors.Join(err, closeShared(ctx, ws, shared, nil))
			unlock()
		}
	}
	if err != nil {
		err = errors.Combine(s.controls.nameHolder(err), closeOwn(ctx, ws, nil))
		s.controls.releaseClocks(ws)
		releaseStored()
		return nil, nil, err
	}
	if cfg.Mode != ModeStreamOnly {
		s.controls.storeUnindexed(ws, shared)
	}
	autoIndex := newIndexStamper(cfg, indexes, picked)
	unlock := lockEntries(ws)
	g, transfers, err := s.controls.openGates(
		gated,
		slices.Concat(channels, leased.channels),
	)
	if err == nil {
		join(ws)
	} else if shared != nil {
		err = errors.Join(err, closeShared(ctx, ws, shared, nil))
	}
	unlock()
	s.controls.notify(transfers)
	if err != nil {
		err = errors.Combine(err, closeOwn(ctx, ws, nil))
		s.controls.releaseClocks(ws)
		releaseStored()
		return nil, nil, err
	}
	return s.newSession(
		ws,
		shared,
		cfg,
		autoIndex,
		g,
		leased,
		releaseStored,
	), picked, nil
}

// join adds the own writer of each handle of ws that writes its clock in the entry's
// own. The caller holds the entries' locks.
func join(ws []*clockWriter) {
	for _, c := range ws {
		if c.synced {
			c.entry.own[c.member] = c.own
			c.entry.addSyncing(c.own)
		}
	}
}

// clockWriters returns the handle of the session of cfg on each clock of channels,
// which are the stored channels of cfg, in rising order of the key of their entries:
// the clock, or for a group with no index the first channel of the group. A write calls
// the clocks in that order, so all writes wait for their clocks in one order. A handle
// whose session holds gates follows the entry of its clock, so that a call of the
// session reads control of the clock's channels at one state. On the pointer log, a
// session that persists and streams writes every clock through one shared writer,
// which openShared opens. The other handles hold their own writer, which openOwn
// opens. On the pointer log, a handle of a session that only persists takes the entry
// of its clock for syncs alone, and its own writer of the clock joins the entry's own.
// source is the time_of source of cfg, or nil.
func (s *Service) clockWriters(
	ctx context.Context,
	cfg Config,
	channels []channel.Channel,
	source *channel.Channel,
) ([]*clockWriter, error) {
	var (
		clocks    []cesium.ChannelKey
		unwritten []cesium.ChannelKey
		keys      = make(map[cesium.ChannelKey][]cesium.ChannelKey, 1)
		byKey     = make(map[cesium.ChannelKey]channel.Channel, len(channels))
		ws        = make([]*clockWriter, 0, 1)
		sharing   = cfg.Mode == ModePersistStream && *s.cfg.PointerLogEnabled
		gated     = cfg.Mode != ModePersistOnly
		// Writers of data against a clock's stamps sync the clock's writers through its
		// entry before they wait for the stamps.
		syncs = gated || *s.cfg.PointerLogEnabled
	)
	groupOf := unindexedGroups(cfg.TimeGroups, channels)
	for _, ch := range channels {
		clock, key := cesium.ChannelKey(clockOf(ch)), cesium.ChannelKey(ch.Key())
		if first, ok := groupOf[ch.Key()]; ok {
			clock = cesium.ChannelKey(first)
		}
		if _, ok := keys[clock]; !ok {
			clocks = append(clocks, clock)
		}
		keys[clock] = append(keys[clock], key)
		byKey[key] = ch
	}
	slices.Sort(clocks)
	for _, clock := range clocks {
		if _, ok := byKey[clock]; !ok && syncs {
			unwritten = append(unwritten, clock)
		}
	}
	if len(unwritten) > 0 {
		indexes, err := s.storedRecords(ctx, channel.KeysFromUint32(unwritten))
		if err != nil {
			return nil, err
		}
		for _, ch := range indexes {
			byKey[cesium.ChannelKey(ch.Key())] = ch
		}
	}
	for _, clock := range clocks {
		// The handle of a group with no index has no clock until storage picks one at
		// the open, so its entry is keyed by its first data channel.
		unindexed := isUnindexed(byKey[clock])
		c := &clockWriter{
			clock: lo.Ternary(unindexed, 0, clock),
			member: &clockMember{
				subject: cfg.ControlSubject,
				keys:    keys[clock],
				end:     cfg.Start,
			},
		}
		c.types = typesOf(c.clock, keys[clock], byKey)
		if syncs {
			entry, err := s.controls.clockEntry(byKey[clock])
			if err != nil {
				s.controls.releaseClocks(ws)
				return nil, err
			}
			c.entry = entry
			if entry.unindexed {
				c.unindexed = &unindexedGroup{entry: entry, source: source}
				s.controls.joinUnindexed(c.unindexed, c.member.keys)
			}
		}
		if *s.cfg.PointerLogEnabled && !unindexed &&
			!slices.Contains(keys[clock], clock) {
			index := byKey[clock]
			c.deferred = &index
		}
		if !gated {
			c.synced = syncs && !unindexed && slices.Contains(keys[clock], clock)
		} else {
			c.shares = sharing
			c.lacked = make([]cesium.ChannelKey, 0, len(c.member.keys))
			c.skipLacked = c.lackedAtRead
		}
		ws = append(ws, c)
	}
	return ws, nil
}

// typesOf returns the data type of clock and of each of keys, the keys of clock that a
// session writes, from their records in byKey. A clock that byKey lacks holds
// timestamps, as every clock does.
func typesOf(
	clock cesium.ChannelKey,
	keys []cesium.ChannelKey,
	byKey map[cesium.ChannelKey]channel.Channel,
) map[cesium.ChannelKey]telem.DataType {
	types := make(map[cesium.ChannelKey]telem.DataType, len(keys)+1)
	for _, k := range keys {
		types[k] = byKey[k].DataType
	}
	if ch, ok := byKey[clock]; ok {
		types[clock] = ch.DataType
	} else if clock != 0 {
		types[clock] = telem.TimestampT
	}
	return types
}

// storedRecords returns the record of each of keys, which holds no free key, in the
// order of keys. A key with no record, or with the record of a virtual channel, fails
// as not found.
func (s *Service) storedRecords(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Channel, error) {
	stored, virtual, _, err := s.resolve(ctx, keys)
	if err != nil {
		return nil, err
	}
	if len(virtual) > 0 {
		return nil, channel.Error{Key: virtual[0].Key(), Err: cesium.ErrChannelNotFound}
	}
	return stored, nil
}

// isUnindexed reports whether ch is a stored data channel with no index channel, whose
// clock storage picks.
func isUnindexed(ch channel.Channel) bool {
	return !ch.Virtual && !ch.IsIndex && ch.Index() == 0
}

// unindexedGroups maps each stored data channel of channels with no index channel to
// the first such channel of its group. Each time group of groups is one group, and with
// no time groups all such channels form one group.
func unindexedGroups(
	groups []channel.Keys,
	channels []channel.Channel,
) map[channel.Key]channel.Key {
	var (
		groupOf = make(map[channel.Key]channel.Key)
		at      = make(map[channel.Key]int)
		first   = make(map[int]channel.Key)
	)
	for i, group := range groups {
		for _, key := range group {
			at[key] = i
		}
	}
	for _, ch := range channels {
		if !isUnindexed(ch) {
			continue
		}
		key := ch.Key()
		pos, ok := at[key]
		if !ok {
			pos = -1
		}
		if _, ok := first[pos]; !ok {
			first[pos] = key
		}
		groupOf[key] = first[pos]
	}
	return groupOf
}

// pickedClocks sets the clock of each handle of ws with no clock to the clock that
// storage picked for it, from the clocks of the shared writer, or else of the own
// writer of the handle, and returns the picked clock of each of their keys.
func pickedClocks(ws []*clockWriter, shared *cesium.Writer) (PickedClocks, error) {
	var (
		picked PickedClocks
		clocks []cesium.ChannelKey
	)
	if shared != nil {
		clocks = shared.Clocks()
	}
	for i, c := range ws {
		if c.clock != 0 {
			continue
		}
		var clock cesium.ChannelKey
		switch {
		case shared != nil && i < len(clocks):
			clock = clocks[i]
		case c.own != nil:
			if own := c.own.Clocks(); len(own) > 0 {
				clock = own[0]
			}
		}
		if clock == 0 {
			return nil, errors.Newf(
				"writer: storage picked no clock for the group of channel %d",
				c.member.keys[0],
			)
		}
		c.clock = clock
		if picked == nil {
			picked = make(PickedClocks)
		}
		for _, key := range c.member.keys {
			picked[channel.Key(key)] = channel.Key(clock)
		}
	}
	return picked, nil
}

// clockOf returns the key of the clock that times ch: its own key for an index, and its
// index for a data channel.
func clockOf(ch channel.Channel) channel.Key {
	if ch.IsIndex {
		return ch.Key()
	}
	return ch.Index()
}

// storageGroup returns the storage group of c, a handle of the session of cfg that has
// no writer yet. A group with no index is adaptive when cfg has no time groups and no
// source, so a frame can hold some of its channels.
func (cs *controls) storageGroup(cfg Config, c *clockWriter) cesium.Group {
	g := cesium.Group{Index: c.clock, Keys: c.member.keys}
	if cfg.TimeOf != 0 {
		g.Index, g.TimeOf = 0, uint32(cfg.TimeOf)
	} else {
		g.Adaptive = c.clock == 0 && len(cfg.TimeGroups) == 0
	}
	if c.deferred != nil {
		g.SyncClock = c.entry.syncClock
	} else if c.unindexed != nil && c.unindexed.source != nil {
		source := *c.unindexed.source
		g.SyncClock = func(ctx context.Context) error {
			return cs.syncStamps(ctx, source)
		}
	}
	return g
}

// openShared opens the shared writer of the session of cfg, with one group for the
// handle of each clock of ws. The session joins the entry of each clock first, so a
// write that the open refuses finds the session. A group of data without its clock
// syncs the clock through the entry. On a failure, the session leaves the entries.
func (s *Service) openShared(
	ctx context.Context,
	cfg Config,
	ws []*clockWriter,
) (*cesium.Writer, error) {
	var (
		groups = make([]cesium.Group, len(ws))
		types  = make(map[cesium.ChannelKey]telem.DataType)
	)
	for i, c := range ws {
		c.member.ready = make(chan struct{})
		c.entry.join(c.member)
		groups[i] = s.controls.storageGroup(cfg, c)
		maps.Copy(types, c.types)
	}
	w, err := s.cfg.TS.OpenWriter(ctx, cesium.WriterConfig{
		Groups:     groups,
		Start:      cfg.Start,
		Inheriting: true,
		Streamed:   cfg.Mode.stream(),
		Holder:     cfg.ControlSubject,
		Types:      types,
	})
	for _, c := range ws {
		c.entry.mu.Lock()
		if err == nil {
			c.member.w = w
		} else {
			delete(c.entry.members, c.member.subject.Key)
		}
		close(c.member.ready)
		c.entry.mu.Unlock()
	}
	return w, err
}

// openOwn opens the writer of each handle of ws. A failed open returns its error, and
// the caller closes the writers that opened.
func (s *Service) openOwn(ctx context.Context, cfg Config, ws []*clockWriter) error {
	for _, c := range ws {
		wCfg := cesium.WriterConfig{
			Start:    cfg.Start,
			Bounded:  cfg.Mode == ModePersistOnly,
			Unstored: cfg.Mode == ModeStreamOnly,
			Streamed: cfg.Mode.stream(),
			Holder:   cfg.ControlSubject,
			Types:    c.types,
		}
		if *s.cfg.PointerLogEnabled {
			wCfg.Groups = []cesium.Group{s.controls.storageGroup(cfg, c)}
		} else {
			wCfg.Clock, wCfg.Channels = c.clock, c.member.keys
		}
		w, err := s.cfg.TS.OpenWriter(ctx, wCfg)
		if err != nil {
			return err
		}
		c.own = w
	}
	return nil
}

// closeShared closes w, the shared writer of the session of ws, and leaves the entry of
// each clock. First it commits, with no skip, the samples of each clock that the
// session writes and lacks control of, and drops its other uncommitted samples. lacks
// is nil for a session that did not finish its open. The close makes the records of w
// durable, also those that a handoff of a whole clock gave to it, and syncs the writer
// that a handoff of a whole clock took records of the session to. The caller holds the
// entries' locks, so the claims of w are free once the session leaves.
func closeShared(
	ctx context.Context,
	ws []*clockWriter,
	w *cesium.Writer,
	lacks func(cesium.ChannelKey) bool,
) error {
	var (
		lost set.Set[cesium.ChannelKey]
		err  error
	)
	for _, c := range ws {
		if lacks != nil && slices.Contains(c.member.keys, c.clock) && lacks(c.clock) {
			if lost == nil {
				lost = make(set.Set[cesium.ChannelKey])
			}
			lost.Add(c.member.keys...)
		}
	}
	if lost != nil {
		_, _, err = w.Commit(ctx, func(k cesium.ChannelKey) bool {
			return !lost.Contains(k)
		})
	}
	closeErr := w.Close(ctx)
	err = errors.Combine(closeErr, err)
	for _, c := range ws {
		c.entry.coverMoved(ctx, c.member)
		err = errors.Join(err, c.entry.leave(c.member, closeErr))
	}
	return err
}

// closeOwn closes the own writer of each handle of ws. First it commits, with no skip,
// the samples of the keys that lost holds at the handle's position, which the session
// lacks control of. lost is nil for a writer that did not finish its open. A writer of
// the clock in its entry's own commits and closes under the entry's read lock, as it
// writes, and leaves the entry only once closed, so a sync of the clock for a writer of
// data waits for its close. The caller holds no lock of the entries.
func closeOwn(
	ctx context.Context,
	ws []*clockWriter,
	lost [][]cesium.ChannelKey,
) error {
	var err error
	for i, c := range ws {
		if c.own == nil {
			continue
		}
		c.lock()
		var held error
		if lost != nil && len(lost[i]) > 0 {
			held = c.own.CommitHeld(ctx, lost[i])
		}
		// Close returns the error of a commit that broke the writer.
		err = errors.Join(err, errors.Combine(c.own.Close(ctx), held))
		if c.synced {
			c.member.closed = true
		}
		c.unlock()
		if c.synced {
			c.entry.mu.Lock()
			delete(c.entry.own, c.member)
			c.entry.mu.Unlock()
			c.entry.removeSyncing(c.own)
		}
	}
	return err
}

// unindexedStamper times each sample of a channel with no index 1ns after the one
// before it in the frame, from the host's clock. It is not safe for concurrent use.
type unindexedStamper[K types.SizedNumeric] struct {
	slots map[K]*stampSlot
	frame uint64
}

// stampSlot holds where a channel's last series ended, and in which frame.
type stampSlot struct {
	frame uint64
	end   telem.TimeStamp
}

func newUnindexedStamper[K types.SizedNumeric](keys []K) *unindexedStamper[K] {
	slots := make(map[K]*stampSlot, len(keys))
	for _, k := range keys {
		slots[k] = &stampSlot{}
	}
	return &unindexedStamper[K]{slots: slots}
}

func (st *unindexedStamper[K]) stamp(fr telem.Frame[K]) {
	if len(st.slots) == 0 {
		return
	}
	st.frame++
	now := telem.Now()
	for rawI, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		slot, ok := st.slots[k]
		if !ok {
			continue
		}
		start := now
		if slot.frame == st.frame {
			start = slot.end
		}
		s := fr.RawSeriesAt(rawI)
		s.TimeRange = start.SpanRange(telem.TimeSpan(s.Len()) * telem.Nanosecond)
		slot.frame, slot.end = st.frame, s.TimeRange.End
		fr.SetRawSeriesAt(rawI, s)
	}
}
