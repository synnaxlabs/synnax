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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// stamper adds to each data response the time of each timed series, which it reads
// from the series' clock over the series' time range. Each storage iterator moves
// through its own samples, so the read leaves the clocks out of its storage keys
// instead of reading them beside their data.
type stamper struct {
	// reader reads the clocks with the read's bounds and reduction, so its stamps fall
	// on the alignments of the samples that the read reduces.
	reader *cesium.Iterator
	// raw reads the clocks of the keys in unreduced with no reduction. It is nil when
	// the read times no such key.
	raw *cesium.Iterator
	// unreduced holds the timed keys whose samples the read's limit leaves unreduced.
	unreduced set.Set[channel.Key]
	untimed   set.Set[channel.Key]
	clocks    set.Set[channel.Key]
}

// newStamper opens a stamper over clocks. unreduced maps each timed key whose samples
// the read's limit leaves unreduced to its clock.
func newStamper(
	ts *cesium.DB,
	cfg Config,
	clocks channel.Keys,
	unreduced map[channel.Key]channel.Key,
) (*stamper, error) {
	reader, err := ts.OpenIterator(cesium.IteratorConfig{
		Bounds:    cfg.Bounds,
		Channels:  clocks.Uint32(),
		Reduction: cfg.Reduction,
	})
	if err != nil {
		return nil, err
	}
	st := &stamper{
		reader:    reader,
		unreduced: set.New(lo.Keys(unreduced)...),
		untimed:   set.New(cfg.UntimedKeys...),
		clocks:    set.New(clocks...),
	}
	if len(unreduced) == 0 {
		return st, nil
	}
	if st.raw, err = ts.OpenIterator(cesium.IteratorConfig{
		Bounds:   cfg.Bounds,
		Channels: channel.Keys(lo.Uniq(lo.Values(unreduced))).Uint32(),
	}); err != nil {
		return nil, errors.Combine(err, reader.Close())
	}
	return st, nil
}

// setBounds moves the stamper's readers to bounds, as the read moves.
func (st *stamper) setBounds(bounds telem.TimeRange) {
	st.reader.SetBounds(bounds)
	if st.raw != nil {
		st.raw.SetBounds(bounds)
	}
}

func (st *stamper) close() error {
	err := st.reader.Close()
	if st.raw != nil {
		err = errors.Combine(err, st.raw.Close())
	}
	return err
}

// time returns fr with the time of each of its timed series that fr does not already
// hold under the series' clock.
func (st *stamper) time(fr frame.Frame) (frame.Frame, error) {
	out := fr
	for key, s := range fr.Entries() {
		clock := channel.Key(s.Clock)
		if st.untimed.Contains(key) || !st.clocks.Contains(clock) ||
			holdsTime(out, clock, s) {
			continue
		}
		stamps, err := st.stampsOf(key, clock, s)
		if err != nil {
			return fr, err
		}
		out = out.Append(clock, stamps)
	}
	return out, nil
}

// stampsOf returns the stamps of clock at the alignments of s, a series of key, reduced
// as the read reduces s. It fails when the clock holds no stamps there, since stored
// data always takes its time from its clock.
func (st *stamper) stampsOf(
	key, clock channel.Key,
	s telem.Series,
) (telem.Series, error) {
	reader := st.reader
	if st.unreduced.Contains(key) {
		reader = st.raw
	}
	if reader.SeekGE(s.TimeRange.Start) && reader.Next(s.TimeRange.Span()) {
		bounds := s.AlignmentBounds()
		held := frame.NewFromStorage(reader.Value()).Get(clock)
		for _, stamps := range held.Series {
			if !covers(stamps, s) {
				continue
			}
			density := int(stamps.DataType.Density())
			offset := uint32(bounds.Lower-stamps.Alignment) / stamps.Multiple()
			start := int(offset) * density
			stamps.Data = stamps.Data[start : start+int(s.Len())*density]
			stamps.Alignment, stamps.TimeRange = s.Alignment, s.TimeRange
			return stamps, nil
		}
	}
	if err := reader.Error(); err != nil {
		return telem.Series{}, err
	}
	return telem.Series{}, errors.Newf(
		"channel %d holds samples in %s that its clock %d has no stamps for",
		key,
		s.TimeRange,
		clock,
	)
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
