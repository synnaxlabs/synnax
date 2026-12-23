// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// past is a series of a frame that names a clock past the stamps of the clock in the
// same frame. A writer on the stored stamps of a clock streams the samples ahead of the
// visible stamps with no stamps, and the writer of the clock streams them later in a
// frame of its own.
type past struct {
	// key is the key of the series.
	key channel.Key
	// clock is the clock that the series names.
	clock channel.Key
	// end is the alignment after the last sample of the series.
	end telem.Alignment
}

// stampEnd is the end alignment of the time series of one clock in a frame.
type stampEnd struct {
	clock channel.Key
	end   telem.Alignment
}

// findPast appends to dst each series of fr that names a clock past the end of the time
// series of the clock in fr, and returns dst. ends is scratch space, which it returns
// for reuse.
func findPast(fr frame.Frame, dst []past, ends []stampEnd) ([]past, []stampEnd) {
	ends = ends[:0]
	foreign := false
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) {
			continue
		}
		s := fr.RawSeriesAt(i)
		switch s.Clock {
		case 0:
		case uint32(k):
			end := s.AlignmentBounds().Upper
			j := slices.IndexFunc(ends, func(e stampEnd) bool { return e.clock == k })
			if j < 0 {
				ends = append(ends, stampEnd{clock: k, end: end})
			} else if end > ends[j].end {
				ends[j].end = end
			}
		default:
			foreign = true
		}
	}
	if !foreign {
		return dst, ends
	}
	for i, k := range fr.RawKeys() {
		s := fr.RawSeriesAt(i)
		if fr.ShouldExcludeRaw(i) || s.Clock == 0 || s.Clock == uint32(k) {
			continue
		}
		clock := channel.Key(s.Clock)
		var stamped telem.Alignment
		for _, e := range ends {
			if e.clock == clock {
				stamped = e.end
				break
			}
		}
		if end := s.AlignmentBounds().Upper; end > stamped {
			dst = append(dst, past{key: k, clock: clock, end: end})
		}
	}
	return dst, ends
}

// owedClock is a clock whose time series a reader is owed up to end, for the series of
// key by that named the clock past its stamps.
type owedClock struct {
	clock channel.Key
	end   telem.Alignment
	by    channel.Key
}

// owed holds the clocks whose later time series a reader of the relay is owed: a series
// that the reader keeps named the clock past the stamps of the clock in its frame. The
// reader keeps the later time series of such a clock until they reach the end of the
// series that named it. It holds at most one entry per clock and key. The zero value
// owes nothing.
type owed struct {
	clocks []owedClock
}

// settle returns kept with each owed clock whose time series in fr hold samples before
// the owed end, in the domain of that end. It then clears each owed clock whose time
// series in fr reach that end or start a later domain.
func (o *owed) settle(fr frame.Frame, kept channel.Keys) channel.Keys {
	if len(o.clocks) == 0 {
		return kept
	}
	o.clocks = slices.DeleteFunc(o.clocks, func(c owedClock) bool {
		pass, covered := false, false
		domain := c.end.DomainIndex()
		for i, k := range fr.RawKeys() {
			if k != c.clock || fr.ShouldExcludeRaw(i) {
				continue
			}
			s := fr.RawSeriesAt(i)
			if s.Clock != uint32(k) {
				continue
			}
			switch d := s.Alignment.DomainIndex(); {
			case d > domain:
				covered = true
			case d == domain:
				pass = pass || s.Alignment < c.end
				covered = covered || s.AlignmentBounds().Upper >= c.end
			}
		}
		if pass && !slices.Contains(kept, c.clock) {
			kept = append(kept, c.clock)
		}
		return covered
	})
	return kept
}

// owe adds the clock of each series of ahead whose key keys holds and untimed does not,
// or moves the owed end of that clock and key on to the end of the series.
func (o *owed) owe(ahead []past, keys, untimed set.Set[channel.Key]) {
	for _, p := range ahead {
		if !keys.Contains(p.key) || untimed.Contains(p.key) {
			continue
		}
		i := slices.IndexFunc(o.clocks, func(c owedClock) bool {
			return c.clock == p.clock && c.by == p.key
		})
		switch {
		case i < 0:
			o.clocks = append(
				o.clocks,
				owedClock{clock: p.clock, end: p.end, by: p.key},
			)
		case p.end > o.clocks[i].end:
			o.clocks[i].end = p.end
		}
	}
}

// reset clears every owed clock.
func (o *owed) reset() { o.clocks = o.clocks[:0] }

// retain clears the owed clocks of each key that keys no longer holds.
func (o *owed) retain(keys set.Set[channel.Key]) {
	o.clocks = slices.DeleteFunc(o.clocks, func(c owedClock) bool {
		return !keys.Contains(c.by)
	})
}
