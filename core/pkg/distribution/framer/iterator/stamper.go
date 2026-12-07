// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// stamper adds to each data response the time of each timed series whose clock the read
// does not request, which it reads from the clock over the series' time range.
type stamper struct {
	// clocks holds the readers of each clock that a timed key names.
	clocks []clockReader
	// unreduced holds the timed keys whose samples the read's limit leaves unreduced.
	unreduced set.Set[channel.Key]
	untimed   set.Set[channel.Key]
	// held collects the series of one clock that a stampsOf reads.
	held    []telem.Series
	collect func(cesium.Frame) error
}

// clockReader reads one clock on iterators of its own, so the chunks of one clock
// never share a chunk budget with another.
type clockReader struct {
	key channel.Key
	// reduced reads the clock with the read's bounds and reduction, so its stamps fall
	// on the alignments of the samples that the read reduces.
	reduced *cesium.Iterator
	// raw reads the clock with no reduction. It is nil when no key that the clock times
	// is in unreduced.
	raw *cesium.Iterator
}

// newStamper opens a stamper over clocks. unreduced maps each timed key whose samples
// the read's limit leaves unreduced to its clock.
func newStamper(
	ts *cesium.DB,
	cfg Config,
	clocks channel.Keys,
	unreduced map[channel.Key]channel.Key,
) (*stamper, error) {
	st := &stamper{
		clocks:    make([]clockReader, 0, len(clocks)),
		unreduced: set.New(lo.Keys(unreduced)...),
		untimed:   set.New(cfg.UntimedKeys...),
	}
	st.collect = func(fr cesium.Frame) error {
		st.held = slices.AppendSeq(st.held, fr.Series())
		return nil
	}
	rawClocks := set.New(lo.Values(unreduced)...)
	for _, clock := range clocks {
		r := clockReader{key: clock}
		var err error
		if r.reduced, err = openClock(
			ts,
			cfg.Bounds,
			clock,
			cfg.Reduction,
		); err != nil {
			return nil, errors.Combine(err, st.close())
		}
		st.clocks = append(st.clocks, r)
		if !rawClocks.Contains(clock) {
			continue
		}
		if st.clocks[len(st.clocks)-1].raw, err = openClock(
			ts,
			cfg.Bounds,
			clock,
			telem.Reduction{},
		); err != nil {
			return nil, errors.Combine(err, st.close())
		}
	}
	return st, nil
}

func openClock(
	ts *cesium.DB,
	bounds telem.TimeRange,
	clock channel.Key,
	reduction telem.Reduction,
) (*cesium.Iterator, error) {
	return ts.OpenIterator(cesium.IteratorConfig{
		Bounds:    bounds,
		Channels:  []cesium.ChannelKey{uint32(clock)},
		Reduction: reduction,
	})
}

// setBounds moves the stamper's readers to bounds, as the read moves.
func (st *stamper) setBounds(bounds telem.TimeRange) {
	for _, r := range st.clocks {
		r.reduced.SetBounds(bounds)
		if r.raw != nil {
			r.raw.SetBounds(bounds)
		}
	}
}

// clearErrors clears the errors of the stamper's readers, as a seek of the read clears
// its own. A seek clears an error and keeps the group size of a limited read, which a
// SetBounds would count again.
func (st *stamper) clearErrors() {
	for _, r := range st.clocks {
		r.reduced.SeekFirst()
		if r.raw != nil {
			r.raw.SeekFirst()
		}
	}
}

func (st *stamper) close() error {
	var err error
	for _, r := range st.clocks {
		err = errors.Combine(err, r.reduced.Close())
		if r.raw != nil {
			err = errors.Combine(err, r.raw.Close())
		}
	}
	return err
}

// time returns fr with the time of each of its timed series that fr does not already
// hold under the series' clock. It fails with a channel.Error of the series' channel
// that holds the error of its clock.
func (st *stamper) time(ctx context.Context, fr frame.Frame) (frame.Frame, error) {
	out := fr
	for key, s := range fr.Entries() {
		clock := channel.Key(s.Clock)
		if st.untimed.Contains(key) || holdsTime(out, clock, s) {
			continue
		}
		r, ok := st.readerOf(clock)
		if !ok {
			continue
		}
		stamps, err := st.stampsOf(ctx, key, r, s)
		if err != nil {
			return frame.Frame{}, channel.Error{Key: key, Err: err}
		}
		out = out.Append(clock, stamps)
	}
	return out, nil
}

func (st *stamper) readerOf(clock channel.Key) (clockReader, bool) {
	for _, r := range st.clocks {
		if r.key == clock {
			return r, true
		}
	}
	return clockReader{}, false
}

// stampsOf returns the stamps of r's clock at the alignments of s, a series of key,
// reduced as the read reduces s. It reads the clock over the time range of s in as many
// chunks as the range takes. It fails with an error of the clock when the clock holds
// no stamps there, since stored data always takes its time from its clock.
func (st *stamper) stampsOf(
	ctx context.Context,
	key channel.Key,
	r clockReader,
	s telem.Series,
) (telem.Series, error) {
	reader := r.reduced
	if st.unreduced.Contains(key) {
		reader = r.raw
	}
	st.held = st.held[:0]
	if reader.SeekGE(s.TimeRange.Start) {
		if _, err := reader.NextChunks(
			ctx,
			s.TimeRange.Span(),
			st.collect,
		); err != nil {
			return telem.Series{}, err
		}
	}
	if err := reader.Error(); err != nil {
		return telem.Series{}, err
	}
	// An alignment's domain part is the position of its domain. A write of an earlier
	// domain between the read of s and this read moves that position. Only the clock's
	// domain of s holds stamps in the time range of s, so they take the domain of s.
	for i, stamps := range st.held {
		st.held[i].Alignment = telem.NewAlignment(
			s.Alignment.DomainIndex(),
			stamps.Alignment.SampleIndex(),
		)
	}
	if stamps, ok := cut(st.held, s); ok {
		return stamps, nil
	}
	return telem.Series{}, channel.Error{
		Key: r.key,
		Err: errors.Newf("has no stamps for the samples in %s", s.TimeRange),
	}
}

// cut returns the stamps of held at the alignments of s. held holds the series of one
// clock in alignment order. A series of held that covers s gives a slice of its own
// data, and a run of contiguous series gives a copy.
func cut(held []telem.Series, s telem.Series) (telem.Series, bool) {
	bounds := s.AlignmentBounds()
	for _, stamps := range held {
		if !covers(stamps, s) {
			continue
		}
		density := int(stamps.DataType.Density())
		offset := uint32(bounds.Lower-stamps.Alignment) / stamps.Multiple()
		start := int(offset) * density
		stamps.Data = stamps.Data[start : start+int(s.Len())*density]
		stamps.Alignment, stamps.TimeRange = s.Alignment, s.TimeRange
		return stamps, true
	}
	var (
		out    telem.Series
		filled int64
		next   = bounds.Lower
	)
	for _, stamps := range held {
		at := stamps.AlignmentBounds()
		if stamps.Multiple() != s.Multiple() || at.Lower > next || at.Upper <= next ||
			uint32(next-at.Lower)%s.Multiple() != 0 {
			continue
		}
		density := int64(stamps.DataType.Density())
		if out.Data == nil {
			out = stamps
			out.Data = make([]byte, s.Len()*density)
		}
		offset := int64(uint32(next-at.Lower) / s.Multiple())
		n := min(stamps.Len()-offset, s.Len()-filled)
		copy(out.Data[filled*density:], stamps.Data[offset*density:(offset+n)*density])
		filled += n
		next = next.AddSamples(uint32(n) * s.Multiple())
		if filled == s.Len() {
			out.Alignment, out.TimeRange = s.Alignment, s.TimeRange
			return out, true
		}
	}
	return telem.Series{}, false
}

// holdsTime reports whether fr holds a series of clock at every alignment of s.
func holdsTime(fr frame.Frame, clock channel.Key, s telem.Series) bool {
	for key, held := range fr.Entries() {
		if key == clock && covers(held, s) {
			return true
		}
	}
	return false
}

// covers reports whether stamps holds a sample at every alignment of s, at the same
// step.
func covers(stamps, s telem.Series) bool {
	held, bounds := stamps.AlignmentBounds(), s.AlignmentBounds()
	return stamps.Multiple() == s.Multiple() &&
		held.Lower <= bounds.Lower && held.Upper >= bounds.Upper &&
		uint32(bounds.Lower-held.Lower)%s.Multiple() == 0
}
