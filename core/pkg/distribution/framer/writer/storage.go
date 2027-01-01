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
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

// leasedChannels are the leased virtual channels of a writer.
type leasedChannels struct {
	keys     set.Set[channel.Key]
	channels []channel.Channel
	aligner  *aligner
	// release releases the hold of the writer on the channels.
	release func()
}

// newStorage opens the session that writes the stored channels of cfg and the channels
// of leased. gated holds both, in the order of the writer, which is the order the
// session opens their gates in. The session releases the hold of leased when it closes,
// but not when newStorage fails. It also returns the clock that storage picked for each
// channel.
func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
	gated Config,
	leased leasedChannels,
) (StreamWriter, PickedClocks, error) {
	releaseStored, err := s.claims.hold(ctx, holdOf(cfg))
	if err != nil {
		return nil, nil, err
	}
	// The hold waits out a claim, so the channels are read once held: a channel that a
	// delete removed fails as not found, and a changed unit is the new one.
	channels, err := s.storedRecords(ctx, cfg.Keys)
	if err != nil {
		releaseStored()
		return nil, nil, err
	}
	cfg.DataTypes = dataTypes(cfg, channels)
	if err = nameUnits(cfg, channels); err != nil {
		releaseStored()
		return nil, nil, err
	}
	source, err := s.timeSource(ctx, cfg.TimeOf)
	if err != nil {
		releaseStored()
		return nil, nil, err
	}
	ws := s.clockWriters(cfg, channels, source)
	// The gates open after the Cesium writer, which can block, so that no other
	// session's transfer or write waits on them.
	w, picked, err := s.openWriter(ctx, cfg, ws)
	if err != nil {
		s.controls.releaseGroups(ws)
		releaseStored()
		return nil, nil, err
	}
	if cfg.Mode != ModeStreamOnly {
		s.controls.storeGroups(ws, w)
	}
	stamper := newTimeStamper(cfg, picked)
	unlock := lockEntries(ws)
	g, transfers, err := s.controls.openGates(
		gated,
		slices.Concat(channels, leased.channels),
	)
	if err != nil {
		err = errors.Join(err, s.controls.closeWriter(ctx, ws, w))
	}
	unlock()
	s.controls.notify(transfers)
	if err != nil {
		s.controls.releaseGroups(ws)
		releaseStored()
		return nil, nil, err
	}
	return s.newSession(
		ws,
		w,
		cfg,
		stamper,
		g,
		leased,
		releaseStored,
	), picked, nil
}

// timeSource returns the record of key, the time_of source of a session, or nil when
// key is zero.
func (s *Service) timeSource(
	ctx context.Context,
	key channel.Key,
) (*channel.Channel, error) {
	if key == 0 {
		return nil, nil
	}
	sources, err := s.storedRecords(ctx, channel.Keys{key})
	if err != nil {
		return nil, err
	}
	return &sources[0], nil
}

// openWriter opens the Cesium writer of the session of cfg, with one group for each
// handle of ws, and returns it with the clock that storage picked for each channel. A
// session that takes keys joins the entry of each group first, so a write that the open
// refuses finds the session. On a failure, it leaves the entries.
func (s *Service) openWriter(
	ctx context.Context,
	cfg Config,
	ws []*clockWriter,
) (*cesium.Writer, PickedClocks, error) {
	if cfg.Mode.takes() {
		for _, c := range ws {
			c.entry.join(c.member)
		}
	}
	w, err := s.openCesium(ctx, cfg, ws)
	if err != nil {
		s.controls.left.Add(1)
	}
	for _, c := range ws {
		c.entry.mu.Lock()
		c.member.w = w
		if err != nil {
			c.entry.leave(c.member)
		}
		close(c.member.ready)
		c.entry.mu.Unlock()
	}
	if err != nil {
		return nil, nil, s.controls.nameHolder(err)
	}
	picked, err := pickClocks(ws, w)
	if err != nil {
		unlock := lockEntries(ws)
		defer unlock()
		return nil, nil, errors.Join(err, s.controls.closeWriter(ctx, ws, w))
	}
	return w, picked, nil
}

// clockWriters returns the handle of the session of cfg on each group of channels,
// which are the stored channels of cfg, in rising order of the first channel of the
// group. A write calls the groups in that order, so all writes wait for their groups in
// one order. A handle follows the entry of its group, so that a call of the session
// reads control of the group's channels at one state. A session that only persists
// holds no control, so its handles have entries that no other session locks. source is
// the time_of source of cfg, or nil.
func (s *Service) clockWriters(
	cfg Config,
	channels []channel.Channel,
	source *channel.Channel,
) []*clockWriter {
	var (
		firsts []cesium.ChannelKey
		keys   = make(map[cesium.ChannelKey][]cesium.ChannelKey, 1)
		byKey  = make(map[cesium.ChannelKey]channel.Channel, len(channels))
		ws     = make([]*clockWriter, 0, 1)
	)
	groupOf := groupsOf(cfg.TimeGroups, channels)
	for _, ch := range channels {
		first, key := cesium.ChannelKey(groupOf[ch.Key()]), cesium.ChannelKey(ch.Key())
		if _, ok := keys[first]; !ok {
			firsts = append(firsts, first)
		}
		keys[first] = append(keys[first], key)
		byKey[key] = ch
	}
	slices.Sort(firsts)
	for _, first := range firsts {
		// The handle has no clock until storage picks one at the open.
		c := &clockWriter{
			member: &groupMember{
				subject: cfg.ControlSubject,
				keys:    keys[first],
				ready:   make(chan struct{}),
			},
			group:  &group{entry: s.controls.groupEntry(byKey[first]), source: source},
			units:  unitsOf(keys[first], byKey),
			lacked: make([]cesium.ChannelKey, 0, len(keys[first])),
		}
		c.entry = c.group.entry
		if cfg.Mode == ModePersistOnly {
			c.entry = &groupEntry{first: first}
		}
		s.controls.joinGroup(c.group, c.member.keys)
		ws = append(ws, c)
	}
	return ws
}

// dataTypes returns the data type that the writer of cfg writes for each of channels:
// the type that cfg.DataTypes names, or else the type of the channel.
func dataTypes(
	cfg Config,
	channels []channel.Channel,
) map[channel.Key]telem.DataType {
	types := make(map[channel.Key]telem.DataType, len(channels))
	for _, ch := range channels {
		types[ch.Key()] = cmp.Or(cfg.DataTypes[ch.Key()], ch.DataType)
	}
	return types
}

// unitsOf returns the unit of each of keys that has one, from their records in byKey.
func unitsOf(
	keys []cesium.ChannelKey,
	byKey map[cesium.ChannelKey]channel.Channel,
) map[cesium.ChannelKey]uint16 {
	var units map[cesium.ChannelKey]uint16
	for _, k := range keys {
		if unit := byKey[k].Unit; unit != 0 {
			if units == nil {
				units = make(map[cesium.ChannelKey]uint16, len(keys))
			}
			units[k] = unit
		}
	}
	return units
}

// storedRecords returns the record of each of keys, which holds no free key, in the
// order of keys. A key with no record, or with the record of a virtual channel, fails
// as not found.
func (s *Service) storedRecords(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Channel, error) {
	r, err := s.resolve(ctx, keys)
	if err != nil {
		return nil, err
	}
	if len(r.virtual) > 0 {
		return nil, channel.Error{
			Key: r.virtual[0].Key(),
			Err: cesium.ErrChannelNotFound,
		}
	}
	return r.stored, nil
}

// groupsOf maps each of channels to the first channel of its group. Each time group of
// groups is one group, and with no time groups all channels form one group.
func groupsOf(
	groups []channel.Keys,
	channels []channel.Channel,
) map[channel.Key]channel.Key {
	var (
		groupOf = make(map[channel.Key]channel.Key, len(channels))
		at      = make(map[channel.Key]int)
		first   = make(map[int]channel.Key)
	)
	for i, group := range groups {
		for _, key := range group {
			at[key] = i
		}
	}
	for _, ch := range channels {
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

// pickClocks sets the clock of each handle of ws to the clock that storage picked for
// its group of w, and returns the picked clock of each of their keys.
func pickClocks(ws []*clockWriter, w *cesium.Writer) (PickedClocks, error) {
	picked, clocks := make(PickedClocks), w.Clocks()
	for i, c := range ws {
		if i >= len(clocks) || clocks[i] == 0 {
			return nil, errors.Newf(
				"writer: storage picked no clock for the group of channel %d",
				c.member.keys[0],
			)
		}
		c.clock = clocks[i]
		for _, key := range c.member.keys {
			picked[channel.Key(key)] = channel.Key(c.clock)
		}
	}
	return picked, nil
}

// storageGroup returns the storage group of c, a handle of the session of cfg. A group
// is adaptive when cfg has no time groups and no source, so a frame can hold some of
// its channels. A handle whose stored writer picked a clock streams over that clock.
func (cs *controls) storageGroup(cfg Config, c *clockWriter) cesium.Group {
	g := cesium.Group{
		Keys:     c.member.keys,
		TimeOf:   uint32(cfg.TimeOf),
		Adaptive: cfg.TimeOf == 0 && len(cfg.TimeGroups) == 0,
	}
	if cfg.Mode == ModeStreamOnly {
		g.Clock = c.clock
	}
	if c.group.source != nil {
		source := *c.group.source
		g.SyncClock = func(ctx context.Context) error {
			return cs.syncStamps(ctx, source)
		}
	}
	return g
}

// openCesium opens a Cesium writer in the mode of cfg, with one group for each of ws.
func (s *Service) openCesium(
	ctx context.Context,
	cfg Config,
	ws []*clockWriter,
) (*cesium.Writer, error) {
	var (
		groups = make([]cesium.Group, len(ws))
		types  = make(map[cesium.ChannelKey]telem.DataType, len(cfg.DataTypes))
		units  = make(map[cesium.ChannelKey]uint16)
	)
	for i, c := range ws {
		groups[i] = s.controls.storageGroup(cfg, c)
		maps.Copy(units, c.units)
	}
	for key, dataType := range cfg.DataTypes {
		types[cesium.ChannelKey(key)] = dataType
	}
	return s.cfg.TS.OpenWriter(ctx, cesium.WriterConfig{
		Groups:     groups,
		Start:      cfg.Start,
		Bounded:    cfg.Mode == ModePersistOnly,
		Inheriting: cfg.Mode.takes(),
		Unstored:   cfg.Mode == ModeStreamOnly,
		Streamed:   cfg.Mode.stream(),
		SkipsLate:  *cfg.SkipsLate,
		Holder:     cfg.ControlSubject,
		Types:      types,
		Units:      units,

		ReportsLateCommits: !*cfg.EnableAutoCommit,
	})
}

// closeWriter closes w, the Cesium writer of the session of ws, which drops its
// uncommitted samples, and leaves the entry of each group. The caller holds the
// entries' locks, so the claims of w are free once the session leaves.
func (cs *controls) closeWriter(
	ctx context.Context,
	ws []*clockWriter,
	w *cesium.Writer,
) error {
	err := w.Close(ctx)
	for _, c := range ws {
		c.entry.leave(c.member)
	}
	cs.left.Add(1)
	return err
}

// virtualStamper times each sample of a virtual channel 1ns after the one before it in
// the frame, from the host's clock. It is not safe for concurrent use.
type virtualStamper[K types.SizedNumeric] struct {
	slots map[K]*stampSlot
	frame uint64
}

// stampSlot holds where a channel's last series ended, and in which frame.
type stampSlot struct {
	frame uint64
	end   telem.TimeStamp
}

func newVirtualStamper[K types.SizedNumeric](keys []K) *virtualStamper[K] {
	slots := make(map[K]*stampSlot, len(keys))
	for _, k := range keys {
		slots[k] = &stampSlot{}
	}
	return &virtualStamper[K]{slots: slots}
}

func (st *virtualStamper[K]) stamp(fr telem.Frame[K]) {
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
