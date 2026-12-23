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
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/telem"
)

// maxCommandAge is how much older than the last command of another control subject on
// the same channel a command can be before a writer with Config.SkipsLate stores it and
// does not stream it.
const maxCommandAge = telem.Second

// commands holds the times of the last commands on each data channel, from its first
// writer until the channel is deleted. Safe for concurrent use.
type commands struct {
	byKey map[channel.Key]*commandTimes
	mu    sync.Mutex
}

// of returns the times of key.
func (c *commands) of(key channel.Key) *commandTimes {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.byKey[key]
	if !ok {
		t = &commandTimes{}
		c.byKey[key] = t
	}
	return t
}

func (c *commands) forget(keys channel.Keys) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, key := range keys {
		delete(c.byKey, key)
	}
}

// commandTimes holds the times of the last commands on one channel that a writer
// streamed. A zero time stands for no command. Safe for concurrent use.
type commandTimes struct {
	// subject is the key of the control subject of the newest command.
	subject string
	// newest is the time of the newest command, and other that of the newest one of any
	// other subject.
	newest, other telem.TimeStamp
	mu            sync.Mutex
}

// add records a command of subject at the time at.
func (t *commandTimes) add(subject string, at telem.TimeStamp) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case subject == t.subject:
		t.newest = max(t.newest, at)
	case at > t.newest:
		t.other = t.newest
		t.subject, t.newest = subject, at
	default:
		t.other = max(t.other, at)
	}
}

// besides returns the time of the newest command of a subject other than subject.
func (t *commandTimes) besides(subject string) telem.TimeStamp {
	t.mu.Lock()
	defer t.mu.Unlock()
	if subject == t.subject {
		return t.other
	}
	return t.newest
}

// openCommands returns the times of each channel of ws.
func (cs *controls) openCommands(
	ws []*clockWriter,
) map[cesium.ChannelKey]*commandTimes {
	times := make(map[cesium.ChannelKey]*commandTimes)
	for _, c := range ws {
		for _, key := range c.member.keys {
			times[key] = cs.commands.of(channel.Key(key))
		}
	}
	return times
}

// piece is what one Cesium call of the running write stored for c on clock: the clock
// of c, or one that storage moved a channel of c to. Its channels hold one sample each
// for each stamp. Two pieces of a clock can hold other channels, since each call reads
// control.
type piece struct {
	c     *clockWriter
	clock cesium.ChannelKey
	fr    cesium.Frame
}

// addPieces adds fr, which a Cesium call of c returned, to the pieces of the running
// write, with the series of each clock that fr holds stamps of in a piece of its own.
func (s *session) addPieces(c *clockWriter, fr cesium.Frame) {
	moved := false
	for _, series := range fr.Entries() {
		if series.Clock != 0 && series.Clock != c.clock {
			moved = true
			break
		}
	}
	if !moved {
		s.pieces = append(s.pieces, piece{c: c, clock: c.clock, fr: fr})
		return
	}
	first := len(s.pieces)
	for key, series := range fr.Entries() {
		clock := series.Clock
		if clock != c.clock && !holdsSamples(fr, clock) {
			clock = c.clock
		}
		i := first + slices.IndexFunc(s.pieces[first:], func(p piece) bool {
			return p.clock == clock
		})
		if i < first {
			i = len(s.pieces)
			s.pieces = append(s.pieces, piece{c: c, clock: clock})
		}
		s.pieces[i].fr = s.pieces[i].fr.Append(key, series)
	}
}

// sendCommands returns written, the frame that the pieces of the running write make,
// without its old commands when the session skips late samples. It records the last
// command of each channel of the rest.
func (s *session) sendCommands(written cesium.Frame) cesium.Frame {
	var (
		old     []Late
		arrival = telem.NewTimeStamp(s.clock.Now())
	)
	for i := range s.pieces {
		p := &s.pieces[i]
		if s.skipsLate {
			old = s.removeOld(p, old)
		}
		s.recordCommands(*p, arrival)
	}
	if len(old) > 0 {
		written = cesium.Frame{}
		for _, p := range s.pieces {
			written = written.Extend(p.fr)
		}
		for _, l := range old {
			s.addOld(l)
		}
	}
	return written
}

// removeOld takes out of p the samples that are more than maxCommandAge older than the
// last command of another subject on their channel, and returns old, which holds one
// entry per channel, with those added. The stamps of a write rise, so on each channel
// they are the first samples. A stamp stays while a channel sends its sample.
func (s *session) removeOld(p *piece, old []Late) []Late {
	var (
		stamps = p.fr.Get(p.clock)
		cuts   map[cesium.ChannelKey]int64
		first  = stamps.Len()
	)
	for _, key := range p.c.member.keys {
		if !holdsSamples(p.fr, key) {
			continue
		}
		last := s.commands[key].besides(s.subject)
		n := samplesBefore(stamps, last-telem.TimeStamp(maxCommandAge))
		first = min(first, n)
		if n == 0 {
			continue
		}
		if cuts == nil {
			cuts = make(map[cesium.ChannelKey]int64)
		}
		cuts[key] = n
		i := slices.IndexFunc(old, func(l Late) bool {
			return l.Keys[0] == channel.Key(key)
		})
		if i < 0 {
			i = len(old)
			old = append(old, Late{
				Clock:   channel.Key(p.c.clock),
				Keys:    channel.Keys{channel.Key(key)},
				Outcome: LateOutcomeOld,
			})
		}
		old[i].Samples += n
		old[i].Stamp, old[i].Last = stampAt(stamps, n-1), last
	}
	if cuts == nil {
		return old
	}
	cuts[p.clock] = first
	var out cesium.Frame
	for key, series := range p.fr.Entries() {
		n := min(cuts[key], series.Len())
		cuts[key] -= n
		if n < series.Len() {
			_, tail := series.SplitAt(n)
			out = out.Append(key, tail)
		}
	}
	p.fr = out
	return old
}

// addOld adds l to the late samples that the response names, with the channels of the
// clock that lose the same samples in one entry.
func (s *session) addOld(l Late) {
	for i := range s.late {
		o := &s.late[i]
		if o.Outcome == l.Outcome && o.Clock == l.Clock && o.Samples == l.Samples &&
			o.Stamp == l.Stamp && o.Last == l.Last {
			o.Keys = append(o.Keys, l.Keys...)
			return
		}
	}
	s.late = append(s.late, l)
}

// recordCommands records the last sample of each channel of p at its stamp, or at
// arrival when its stamp is later.
func (s *session) recordCommands(p piece, arrival telem.TimeStamp) {
	stamps := p.fr.Get(p.clock)
	n := stamps.Len()
	if n == 0 {
		return
	}
	at := min(stampAt(stamps, n-1), arrival)
	for key, series := range p.fr.Entries() {
		if t := s.commands[key]; t != nil && series.Len() > 0 {
			t.add(s.subject, at)
		}
	}
}

// samplesBefore returns the number of stamps before end, of stamps that rise.
func samplesBefore(stamps telem.MultiSeries, end telem.TimeStamp) int64 {
	var n int64
	for _, series := range stamps.Series {
		for i := range int(series.Len()) {
			if series.ValueAt[telem.TimeStamp](i) >= end {
				return n
			}
			n++
		}
	}
	return n
}

// stampAt returns the stamp at index i of stamps.
func stampAt(stamps telem.MultiSeries, i int64) telem.TimeStamp {
	for _, series := range stamps.Series {
		if i < series.Len() {
			return series.ValueAt[telem.TimeStamp](int(i))
		}
		i -= series.Len()
	}
	return 0
}
