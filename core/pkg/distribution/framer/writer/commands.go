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
	"sort"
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
// of c, or one that storage moved a channel of c to. A sample and its stamp have the
// same alignment. A writer with Config.TimeOf can write a sample before its stamp, so a
// piece can hold one without the other. Two pieces of a clock can hold other channels,
// since each call reads control.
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

// removeOld takes out of p the samples whose stamps are more than maxCommandAge older
// than the last command of another subject on their channel, and returns old, which
// holds one entry per channel, with those added. A sample with no stamp in p stays.
func (s *session) removeOld(p *piece, old []Late) []Late {
	var (
		stamps = p.fr.Get(p.clock)
		// cuts holds how many of its first samples each series of p loses.
		cuts []int64
		i    = -1
	)
	for key, series := range p.fr.Entries() {
		i++
		t := s.commands[key]
		if t == nil {
			continue
		}
		last := t.besides(s.subject)
		n, stamp := samplesBefore(series, stamps, last-telem.TimeStamp(maxCommandAge))
		if n == 0 {
			continue
		}
		if cuts == nil {
			cuts = make([]int64, p.fr.Count())
		}
		cuts[i] = n
		j := slices.IndexFunc(old, func(l Late) bool {
			return l.Keys[0] == channel.Key(key)
		})
		if j < 0 {
			j = len(old)
			old = append(old, Late{
				Clock:   channel.Key(p.c.clock),
				Keys:    channel.Keys{channel.Key(key)},
				Outcome: LateOutcomeOld,
			})
		}
		old[j].Samples += n
		old[j].Stamp, old[j].Last = stamp, last
	}
	if cuts == nil {
		return old
	}
	var out cesium.Frame
	i = -1
	for key, series := range p.fr.Entries() {
		i++
		n := cuts[i]
		if key == p.clock {
			n = s.stampsToCut(*p, series, cuts)
		}
		if n < series.Len() {
			_, tail := series.SplitAt(n)
			out = out.Append(key, tail)
		}
	}
	p.fr = out
	return old
}

// stampsToCut returns how many of the first stamps of stamps, a series of the clock of
// p, belong only to samples that p loses. cuts holds how many of its first samples each
// series of p loses. A stamp whose sample an earlier write sent stays.
func (s *session) stampsToCut(p piece, stamps telem.Series, cuts []int64) int64 {
	var (
		bounds = stamps.AlignmentBounds()
		// lost ends the first stamps that have a lost sample, and sent starts the first
		// stamp that has a sent one.
		lost, sent = bounds.Lower, bounds.Upper
		i          = -1
	)
	for key, series := range p.fr.Entries() {
		i++
		if key == p.clock && s.commands[key] == nil {
			continue
		}
		var (
			own  = series.AlignmentBounds()
			from = own.Lower.AddSamples(uint32(cuts[i]))
		)
		if own.Lower <= lost {
			lost = max(lost, from)
		}
		if from < own.Upper && own.Upper > bounds.Lower {
			sent = min(sent, max(from, bounds.Lower))
		}
	}
	return int64(min(lost, sent, bounds.Upper) - bounds.Lower)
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

// samplesBefore returns how many of the first samples of series have a stamp before end
// in stamps, and the last of those stamps. The stamps of a series rise.
func samplesBefore(
	series telem.Series,
	stamps telem.MultiSeries,
	end telem.TimeStamp,
) (n int64, last telem.TimeStamp) {
	for _, st := range stamps.Series {
		k := sort.Search(int(st.Len()), func(i int) bool {
			return st.ValueAt[telem.TimeStamp](i) >= end
		})
		if k == 0 {
			continue
		}
		var (
			at    = series.Alignment.AddSamples(uint32(n))
			upper = min(
				st.Alignment.AddSamples(uint32(k)),
				series.AlignmentBounds().Upper,
			)
		)
		if at < st.Alignment || at >= upper {
			continue
		}
		n += int64(upper - at)
		last = st.ValueAt[telem.TimeStamp](int(upper-st.Alignment) - 1)
	}
	return n, last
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
