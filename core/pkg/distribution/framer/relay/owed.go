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
	// sent holds, for each clock, one stretch of alignments whose stamps the reader got
	// because it was owed them. A writer on the stored stamps of the clock can stream
	// those stamps again, and the reader drops them from such a repeat. A stretch
	// outlives the owed clock, so that it trims a repeat that comes after the clock
	// reached its owed end.
	sent []sentStamps
}

// sentStamps is the stretch of alignments from lower up to upper, upper excluded, whose
// stamps of clock a reader got because it was owed them.
type sentStamps struct {
	clock        channel.Key
	lower, upper telem.Alignment
}

// overlaps reports whether the stamps of s overlap the stretch.
func (t sentStamps) overlaps(s telem.Series) bool {
	b := s.AlignmentBounds()
	return b.Lower < t.upper && b.Upper > t.lower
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

// send records the time series in fr of each clock of passed as sent. A series that
// touches the sent stretch of its clock grows the stretch. Any other series takes the
// place of the stretch when it starts later, so that a stretch never spans stamps that
// the reader did not get.
func (o *owed) send(fr frame.Frame, passed channel.Keys) {
	for i, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || !slices.Contains(passed, k) {
			continue
		}
		s := fr.RawSeriesAt(i)
		if s.Clock != uint32(k) || s.Len() == 0 {
			continue
		}
		b := s.AlignmentBounds()
		j := slices.IndexFunc(o.sent, func(t sentStamps) bool { return t.clock == k })
		if j < 0 {
			o.sent = append(
				o.sent,
				sentStamps{clock: k, lower: b.Lower, upper: b.Upper},
			)
			continue
		}
		t := &o.sent[j]
		switch {
		case b.Lower <= t.upper && b.Upper >= t.lower:
			t.lower, t.upper = min(t.lower, b.Lower), max(t.upper, b.Upper)
		case b.Lower > t.lower:
			t.lower, t.upper = b.Lower, b.Upper
		}
	}
}

// repeated returns the sent stretch of each clock of repeats that a time series of the
// clock in fr overlaps. It clears the stretch of a clock whose time series in fr start
// a later domain, since no later stamp of the clock can fall in it.
func (o *owed) repeated(fr frame.Frame, repeats channel.Keys) []sentStamps {
	if len(o.sent) == 0 {
		return nil
	}
	var trims []sentStamps
	o.sent = slices.DeleteFunc(o.sent, func(t sentStamps) bool {
		if !slices.Contains(repeats, t.clock) {
			return false
		}
		overlaps, later := false, false
		for i, k := range fr.RawKeys() {
			if k != t.clock || fr.ShouldExcludeRaw(i) {
				continue
			}
			s := fr.RawSeriesAt(i)
			overlaps = overlaps || t.overlaps(s)
			later = later || s.Alignment.DomainIndex() > t.lower.DomainIndex()
		}
		if overlaps {
			trims = append(trims, t)
		}
		return later
	})
	return trims
}

// trimSent returns fr without the stamps at the alignments of each stretch of trims, in
// the series of the clock of the stretch. It keeps the stamps of such a series before
// and after the stretch, and returns fr when no series overlaps a stretch.
func trimSent(fr frame.Frame, trims []sentStamps) frame.Frame {
	if len(trims) == 0 ||
		!slices.ContainsFunc(
			trims,
			func(t sentStamps) bool { return trimsAny(fr, t) },
		) {
		return fr
	}
	var out frame.Frame
	for k, s := range fr.Entries() {
		i := slices.IndexFunc(trims, func(t sentStamps) bool {
			return t.clock == k && t.overlaps(s)
		})
		if i < 0 || s.DataType.IsVariable() {
			out = out.Append(k, s)
			continue
		}
		// The samples of s from index before up to index after fall in the stretch.
		var (
			t             = trims[i]
			first, step   = uint64(s.Alignment), uint64(s.Multiple())
			n             = s.Len()
			before, after = int64(0), n
		)
		if lower := uint64(t.lower); lower > first {
			before = int64(divCeil(lower-first, step))
		}
		if upper := uint64(t.upper); upper < uint64(s.AlignmentBounds().Upper) {
			after = min(int64(divCeil(upper-first, step)), n)
		}
		if before > 0 {
			out = out.Append(k, samplesOf(s, 0, before))
		}
		if after < n {
			out = out.Append(k, samplesOf(s, after, n))
		}
	}
	return out
}

// trimsAny reports whether a series of fr that fr keeps overlaps t.
func trimsAny(fr frame.Frame, t sentStamps) bool {
	for i, k := range fr.RawKeys() {
		if k == t.clock && !fr.ShouldExcludeRaw(i) && t.overlaps(fr.RawSeriesAt(i)) {
			return true
		}
	}
	return false
}

func divCeil(a, b uint64) uint64 { return (a + b - 1) / b }

// samplesOf returns the samples of s from index from up to index to, to excluded, as a
// series that shares the buffer of s. s must have a fixed density.
func samplesOf(s telem.Series, from, to int64) telem.Series {
	den := int64(s.DataType.Density())
	out := s
	out.Data = s.Data[from*den : to*den : to*den]
	out.Alignment = s.Alignment.AddSamples(uint32(from) * s.Multiple())
	if s.DataType == telem.TimestampT {
		out.TimeRange = telem.TimeRange{
			Start: out.ValueAt[telem.TimeStamp](0),
			End:   out.ValueAt[telem.TimeStamp](-1) + 1,
		}
	}
	return out
}

// unsend clears the sent stretch of each clock of clocks.
func (o *owed) unsend(clocks channel.Keys) {
	if len(o.sent) == 0 || len(clocks) == 0 {
		return
	}
	o.sent = slices.DeleteFunc(o.sent, func(t sentStamps) bool {
		return slices.Contains(clocks, t.clock)
	})
}

// reset clears every owed clock and every sent stretch.
func (o *owed) reset() {
	o.clocks = o.clocks[:0]
	o.sent = o.sent[:0]
}

// retain clears the owed clocks of each key that keys no longer holds.
func (o *owed) retain(keys set.Set[channel.Key]) {
	o.clocks = slices.DeleteFunc(o.clocks, func(c owedClock) bool {
		return !keys.Contains(c.by)
	})
}
