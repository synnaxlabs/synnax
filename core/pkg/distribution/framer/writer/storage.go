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
	"slices"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

// leasedChannels are the leased virtual channels of a writer.
type leasedChannels struct {
	keys     channel.Keys
	channels []cesium.Channel
	aligner  *aligner
	// release releases the hold of the writer on the channels.
	release func()
}

// newStorage opens the session that writes the stored channels of cfg, whose Cesium
// records are channels, and the channels of leased. gated holds both, in the order of
// the writer, which is the order the session opens their gates in. The session
// releases the hold of leased when it closes, but not when newStorage fails.
func (s *Service) newStorage(
	ctx context.Context,
	cfg Config,
	gated Config,
	channels []cesium.Channel,
	leased leasedChannels,
) (StreamWriter, error) {
	indexes := channel.StampedIndexes(channels)
	var (
		autoIndex *indexStamper
		err       error
	)
	if *cfg.AutoIndex {
		cfg = withIndexes(cfg, indexes)
		gated = withIndexes(gated, indexes)
		autoIndex = newIndexStamper(cfg.Keys.Uint32(), indexes, cfg.Start)
	}
	releaseStored, err := s.claims.hold(ctx, cfg.Keys)
	if err != nil {
		return nil, err
	}
	// The hold waits out a delete claim, so the channels are read again once held: a
	// channel that a delete removed fails as not found. The session also gates the
	// indexes that withIndexes adds.
	channels, err = s.cfg.TS.RetrieveChannels(ctx, cfg.Keys.Uint32()...)
	if err != nil {
		releaseStored()
		return nil, err
	}
	ws, err := s.clockWriters(ctx, cfg, channels)
	if err != nil {
		releaseStored()
		return nil, err
	}
	// The gates open after the own Cesium writers, which can block, so that no other
	// session's transfer or write waits on them.
	if err = s.openOwn(ctx, cfg, ws); err != nil {
		err = errors.Combine(
			s.controls.nameOpenHolder(err, cfg.ControlSubject),
			closeOwn(ctx, ws, nil),
		)
		s.controls.releaseClocks(ws)
		releaseStored()
		return nil, err
	}
	// A shared writer opens for the session that leads its clock, so it opens in join,
	// after the gates, under the locks of the clocks.
	unlock := lockEntries(ws)
	g, transfers, err := s.controls.openGates(
		gated,
		slices.Concat(channels, leased.channels),
	)
	if err == nil {
		if err = join(ctx, s.cfg.TS, ws); err != nil {
			transfers = append(transfers, g.release()...)
			err = errors.Join(
				s.controls.nameOpenHolder(err, cfg.ControlSubject),
				leaveClocks(ctx, ws),
			)
			followAll(ctx, s.cfg.TS, ws)
		}
	}
	unlock()
	s.controls.notify(transfers)
	if err != nil {
		err = errors.Combine(err, closeOwn(ctx, ws, nil))
		s.controls.releaseClocks(ws)
		releaseStored()
		return nil, err
	}
	return s.newSession(ws, cfg, autoIndex, g, leased, releaseStored), nil
}

// join adds each sharing handle of ws to the entry of its clock, and moves the writer
// of each clock to its leader. It returns the error of a writer that a handle of ws
// needed and that failed to open. The caller holds the entries' locks.
func join(ctx context.Context, ts *cesium.DB, ws []*clockWriter) error {
	for _, c := range ws {
		if c.shares {
			c.entry.members[c.member.subject.Key] = c.member
		}
		if c.synced {
			c.entry.own[c.member] = c.own
		}
	}
	followAll(ctx, ts, ws)
	for _, c := range ws {
		if c.shares && c.member.err != nil {
			return c.member.err
		}
	}
	return nil
}

// clockWriters returns the handle of the session of cfg on each clock of channels,
// which are the stored channels of cfg, in rising order of clock. A write calls the
// clocks in that order, so all writes wait for their clocks in one order. A handle
// whose session holds gates follows the entry of its clock, so that a call of the
// session reads control of the clock's channels at one state. On the pointer log, a
// session that persists and streams, and that writes the index of a clock, shares the
// clock's writer with the other sessions on it. The other handles hold their own
// writer, which openOwn opens. On the pointer log, a handle of a session that only
// persists takes the entry of its clock for syncs alone, and its own writer of the
// clock joins the entry's own.
func (s *Service) clockWriters(
	ctx context.Context,
	cfg Config,
	channels []cesium.Channel,
) ([]*clockWriter, error) {
	var (
		clocks    []cesium.ChannelKey
		unwritten []cesium.ChannelKey
		keys      = make(map[cesium.ChannelKey][]cesium.ChannelKey, 1)
		byKey     = make(map[cesium.ChannelKey]cesium.Channel, len(channels))
		ws        = make([]*clockWriter, 0, 1)
		sharing   = cfg.Mode == ModePersistStream && *s.cfg.PointerLogEnabled
		gated     = cfg.Mode != ModePersistOnly
		// Writers of data against a clock's stamps sync the clock's writers through its
		// entry before they wait for the stamps.
		syncs = gated || *s.cfg.PointerLogEnabled
	)
	for _, ch := range channels {
		clock := ch.Clock()
		if _, ok := keys[clock]; !ok {
			clocks = append(clocks, clock)
		}
		keys[clock] = append(keys[clock], ch.Key)
		byKey[ch.Key] = ch
	}
	slices.Sort(clocks)
	for _, clock := range clocks {
		if _, ok := byKey[clock]; !ok && syncs {
			unwritten = append(unwritten, clock)
		}
	}
	if len(unwritten) > 0 {
		indexes, err := s.cfg.TS.RetrieveChannels(ctx, unwritten...)
		if err != nil {
			return nil, err
		}
		for _, ch := range indexes {
			byKey[ch.Key] = ch
		}
	}
	for _, clock := range clocks {
		c := &clockWriter{
			clock: clock,
			ts:    s.cfg.TS,
			member: &clockMember{
				subject: cfg.ControlSubject,
				keys:    keys[clock],
				end:     cfg.Start,
			},
		}
		if syncs {
			entry, err := s.controls.clockEntry(byKey[clock])
			if err != nil {
				s.controls.releaseClocks(ws)
				return nil, err
			}
			c.entry = entry
		}
		if *s.cfg.PointerLogEnabled && !slices.Contains(keys[clock], clock) {
			index := byKey[clock]
			c.deferred = &index
		}
		if !gated {
			c.synced = syncs && slices.Contains(keys[clock], clock)
		} else {
			c.shares = sharing && slices.Contains(keys[clock], clock)
			c.lacked = make([]cesium.ChannelKey, 0, len(c.member.keys))
			c.skipLacked = c.lackedAtRead
		}
		ws = append(ws, c)
	}
	return ws, nil
}

// openOwn opens the writer of each handle of ws that does not share its clock's writer.
// A failed open returns its error, and the caller closes the writers that opened.
func (s *Service) openOwn(ctx context.Context, cfg Config, ws []*clockWriter) error {
	for _, c := range ws {
		if c.shares {
			continue
		}
		wCfg := cesium.WriterConfig{
			Start:            cfg.Start,
			Bounded:          cfg.Mode == ModePersistOnly,
			Unstored:         cfg.Mode == ModeStreamOnly,
			EnableAutoCommit: cfg.EnableAutoCommit,
			Holder:           cfg.ControlSubject,
		}
		if *s.cfg.PointerLogEnabled {
			group := cesium.Group{Index: c.clock, Keys: c.member.keys}
			if !slices.Contains(c.member.keys, c.clock) {
				group.SyncClock = c.syncClock
			}
			wCfg.Groups = []cesium.Group{group}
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

// leaveClocks leaves each shared clock of ws. The caller holds the entries' locks.
func leaveClocks(ctx context.Context, ws []*clockWriter) error {
	var err error
	for _, c := range ws {
		if c.shares {
			err = errors.Join(err, c.entry.leave(ctx, c.member))
		}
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
