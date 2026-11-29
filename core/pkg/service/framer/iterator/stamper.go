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

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// stamper adds to each data response the time of each timed series, which it reads
// from the series' clock over the series' time range. Each storage iterator moves
// through its own samples, so the read leaves the clocks out of its storage keys
// instead of reading them beside their data.
type stamper struct {
	confluence.AbstractLinear[Response, Response]
	// indexes reads the stamps of the clocks of the timed keys.
	indexes   *framer.Iterator
	untimed   set.Set[channel.Key]
	clocks    set.Set[channel.Key]
	reduction telem.Reduction
}

func newStamper(
	ctx context.Context,
	dist *framer.Service,
	cfg Config,
	clocks channel.Keys,
) (*stamper, error) {
	it, err := dist.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   clocks,
		Bounds: cfg.Bounds,
	})
	if err != nil {
		return nil, err
	}
	return &stamper{
		indexes:   it,
		untimed:   set.New(cfg.UntimedKeys...),
		clocks:    set.New(clocks...),
		reduction: cfg.Reduction,
	}, nil
}

// Flow implements confluence.Flow.
func (t *stamper) Flow(ctx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(t.Out)
	ctx.Go(func(ctx context.Context) (err error) {
		defer func() { err = errors.Combine(err, t.indexes.Close()) }()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case res, ok := <-t.In.Outlet():
				if !ok {
					return nil
				}
				if res.Variant == ResponseVariantData {
					if res.Frame, err = t.time(res.Frame); err != nil {
						return err
					}
				}
				if err = signal.SendUnderContext(ctx, t.Out.Inlet(), res); err != nil {
					return err
				}
			}
		}
	}, o.Signal...)
}

// time returns fr with the time of each of its timed series that fr does not already
// hold under the series' clock.
func (t *stamper) time(fr frame.Frame) (frame.Frame, error) {
	out := fr
	for key, s := range fr.Entries() {
		clock := channel.Key(s.Clock)
		if t.untimed.Contains(key) || !t.clocks.Contains(clock) ||
			holdsTime(out, clock, s) {
			continue
		}
		stamps, ok, err := t.stampsOf(clock, s)
		if err != nil {
			return fr, err
		}
		if ok {
			out = out.Append(clock, stamps)
		}
	}
	return out, nil
}

// stampsOf returns the stamps of clock at the alignments of s, reduced as the read
// reduces s, and false when the clock holds none there.
func (t *stamper) stampsOf(
	clock channel.Key,
	s telem.Series,
) (telem.Series, bool, error) {
	t.indexes.SetBounds(s.TimeRange)
	if !t.indexes.SeekFirst() || !t.indexes.Next(s.TimeRange.Span()) {
		return telem.Series{}, false, t.indexes.Error()
	}
	bounds := s.AlignmentBounds()
	for _, stamps := range t.indexes.Value().Get(clock).Series {
		stamps = t.reduce(stamps, s.Multiple())
		if !covers(stamps, s) {
			continue
		}
		density := int(stamps.DataType.Density())
		offset := uint32(bounds.Lower-stamps.Alignment) / stamps.Multiple()
		start := int(offset) * density
		stamps.Data = stamps.Data[start : start+int(s.Len())*density]
		stamps.Alignment, stamps.TimeRange = s.Alignment, s.TimeRange
		return stamps, true, nil
	}
	return telem.Series{}, false, nil
}

// reduce returns stamps reduced as the read reduces a data series whose samples step
// by multiple alignments.
func (t *stamper) reduce(stamps telem.Series, multiple uint32) telem.Series {
	if multiple <= 1 {
		return stamps
	}
	if limit, ok := t.reduction.Variant.(telem.LimitReduction); ok {
		agg := limit.Aggregation
		groupSize := multiple * uint32(agg.PointsPerGroup())
		reduced, _, _ := stamps.ReduceCut(agg, groupSize)
		return reduced
	}
	stamps = stamps.Downsample(multiple)
	stamps.AlignmentMultiple = multiple
	return stamps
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
