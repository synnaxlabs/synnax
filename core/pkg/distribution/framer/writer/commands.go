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

// openCommands returns the times of each indexed data channel of ws.
func (cs *controls) openCommands(
	ws []*clockWriter,
) map[cesium.ChannelKey]*commandTimes {
	times := make(map[cesium.ChannelKey]*commandTimes)
	for _, c := range ws {
		if c.unindexed != nil {
			continue
		}
		for _, key := range c.member.keys {
			if key != c.clock {
				times[key] = cs.commands.of(channel.Key(key))
			}
		}
	}
	return times
}

// removeOld returns written, a frame that the session stored, without the samples that
// are more than maxCommandAge older than the last command of another subject on their
// channel, and adds those to the late samples that the response names. The stamps of a
// write rise, so on each channel they are the first samples. A stamp stays while a
// channel of its clock sends its sample.
func (s *session) removeOld(written cesium.Frame) cesium.Frame {
	var old map[cesium.ChannelKey]int64
	for _, c := range s.ws {
		if c.unindexed != nil {
			continue
		}
		stamps := written.Get(c.clock)
		first, sent := stamps.Len(), false
		for _, key := range c.member.keys {
			if key == c.clock || !holdsSamples(written, key) {
				continue
			}
			sent = true
			last := s.commands[key].besides(s.subject)
			own := pairStamps(stamps, written.Get(key))
			n := samplesBefore(own, last-telem.TimeStamp(maxCommandAge))
			if own.Len() == stamps.Len() {
				first = min(first, n)
			} else {
				first = 0
			}
			if n == 0 {
				continue
			}
			if old == nil {
				old = make(map[cesium.ChannelKey]int64)
			}
			old[key] = n
			s.addOld(Late{
				Clock:   channel.Key(c.clock),
				Keys:    channel.Keys{channel.Key(key)},
				Samples: n,
				Stamp:   stampAt(own, n-1),
				Last:    last,
				Outcome: LateOutcomeOld,
			})
		}
		if sent && first > 0 {
			old[c.clock] = first
		}
	}
	if old == nil {
		return written
	}
	var out cesium.Frame
	for key, series := range written.Entries() {
		n := min(old[key], series.Len())
		old[key] -= n
		if n < series.Len() {
			_, tail := series.SplitAt(n)
			out = out.Append(key, tail)
		}
	}
	return out
}

// addOld adds l to the late samples that the response names, with the channels of the
// clock that lose the same samples in one entry.
func (s *session) addOld(l Late) {
	for i := range s.late {
		o := &s.late[i]
		if o.Outcome == l.Outcome && o.Clock == l.Clock && o.Samples == l.Samples &&
			o.Last == l.Last {
			o.Keys = append(o.Keys, l.Keys...)
			return
		}
	}
	s.late = append(s.late, l)
}

// recordCommands records the last sample of each channel of sent, the frame that the
// session streams, at its stamp, or at its arrival when its stamp is later.
func (s *session) recordCommands(sent cesium.Frame) {
	arrival := telem.NewTimeStamp(s.clock.Now())
	for key, series := range sent.Entries() {
		if c := s.route[key]; c != nil && c.clock == key && series.Len() > 0 {
			c.sentAt = min(series.ValueAt[telem.TimeStamp](-1), arrival)
		}
	}
	for key, series := range sent.Entries() {
		if t := s.commands[key]; t != nil && series.Len() > 0 {
			t.add(s.subject, s.route[key].sentAt)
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

// pairStamps is a probe: it returns the stamps of the samples of data, by alignment.
func pairStamps(stamps, data telem.MultiSeries) telem.MultiSeries {
	var out telem.MultiSeries
	for _, d := range data.Series {
		own := make([]telem.TimeStamp, 0, d.Len())
		bounds := d.AlignmentBounds()
		for _, t := range stamps.Series {
			held := t.AlignmentBounds()
			for i := range int(t.Len()) {
				at := held.Lower + telem.Alignment(i)
				if bounds.Lower <= at && at < bounds.Upper {
					own = append(own, t.ValueAt[telem.TimeStamp](i))
				}
			}
		}
		if int64(len(own)) != d.Len() {
			panic("probe: a sample has no stamp")
		}
		out = out.Append(telem.NewSeries(own))
	}
	return out
}
