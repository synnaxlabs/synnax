// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// findAtOnce is the most channels of one search for the starts of groups. The search
// takes the square of it.
const findAtOnce = 128

// errNoTimes says that a read gave samples without those of their clock.
var errNoTimes = errors.New("some samples came without their times")

// start is the first sample of a group.
type start struct {
	at telem.TimeStamp
	// after is how long the group before it took, or zero when the read did not show
	// that.
	after telem.TimeSpan
}

// newStart returns the last of stamps, which are the times of starts, or the first one
// when last is false.
func newStart(stamps telem.Series, last bool) start {
	if !last {
		return start{at: stamps.ValueAt[telem.TimeStamp](0)}
	}
	n := int(stamps.Len())
	st := start{at: stamps.ValueAt[telem.TimeStamp](n - 1)}
	if n > 1 {
		st.after = telem.TimeSpan(st.at - stamps.ValueAt[telem.TimeStamp](n-2))
	}
	return st
}

// findStarts returns the last start of each of keys in tr, or the first one when last
// is false. The result does not hold a channel with none.
func (s *groupSender) findStarts(
	ctx context.Context, keys channel.Keys, tr telem.TimeRange, last bool,
) (map[channel.Key]start, error) {
	found := make(map[channel.Key]start, len(keys))
	if tr.Start >= tr.End {
		return found, nil
	}
	for _, keys := range lo.Chunk(keys, findAtOnce) {
		for some := true; some && len(keys) > 0; {
			// A channel can have none for long, and the search must not read the others
			// on for it.
			var err error
			if some, err = s.findSome(ctx, keys, tr, last, found); err != nil {
				return nil, err
			}
			keys = lo.Reject(keys, func(key channel.Key, _ int) bool {
				return lo.HasKey(found, key)
			})
		}
	}
	return found, nil
}

// findSome adds what findStarts returns to found for some of keys, and returns false
// when there is no start of any.
func (s *groupSender) findSome(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
	last bool,
	found map[channel.Key]start,
) (some bool, err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    tr,
		ChunkSize: 2 * int64(s.size),
		Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: s.size}},
		Units:     framer.UnitSelection{Stored: true},
	})
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	seek, next := it.SeekFirst, it.Next
	if last {
		seek, next = it.SeekLast, it.Prev
	}
	for ok := seek(); ok && !some && next(framer.IteratorAutoSpan); {
		fr := it.Value()
		for _, key := range keys {
			for _, d := range fr.Get(key).Series {
				if d.Len() == 0 {
					continue
				}
				stamps, ok := fr.Get(channel.Key(d.Clock)).Within(d.AlignmentBounds())
				if !ok {
					return false, errNoTimes
				}
				st := newStart(stamps, last)
				if f, ok := found[key]; !ok || (st.at > f.at) == last {
					found[key], some = st, true
				}
			}
		}
	}
	return some, it.Error()
}

// part is the part of a group that holds a sample and those before it on its stretch of
// a clock.
type part struct {
	// first and last are the times of the first and the last sample of the part.
	first, last telem.TimeStamp
	// whole is true when last is the last sample of the group.
	whole bool
}

// from returns the time from which values change when samples from t on do. No sample
// after a whole group changes its value.
func (p part) from(t telem.TimeStamp) telem.TimeStamp {
	if p.whole && p.last < t {
		return t
	}
	return p.first
}

// parts returns the part of a group that ends with the last sample of each of keys
// before end. The result does not hold a channel with no sample there.
func (s *groupSender) parts(
	ctx context.Context, keys channel.Keys, end telem.TimeStamp,
) (map[channel.Key]part, error) {
	found := make(map[channel.Key]part, len(keys))
	for _, keys := range lo.Chunk(keys, findAtOnce) {
		for len(keys) > 0 {
			// As in findStarts, the search does not read a channel on for the others.
			known, err := s.someParts(ctx, keys, end, found)
			if err != nil {
				return nil, err
			}
			if len(known) == 0 {
				break
			}
			keys = lo.Without(keys, known...)
		}
	}
	return found, nil
}

// someParts adds what parts returns to found, and returns the channels for which that
// is final. It returns none when that is so for all.
func (s *groupSender) someParts(
	ctx context.Context,
	keys channel.Keys,
	end telem.TimeStamp,
	found map[channel.Key]part,
) (known channel.Keys, err error) {
	it, err := s.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: keys, Bounds: telem.TimeRange{End: end}, ChunkSize: int64(s.size),
		Units: framer.UnitSelection{Stored: true},
	})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, it.Close()) }()
	groups := make(map[channel.Key]telem.Alignment, len(keys))
	for ok := it.SeekLast(); ok && len(known) == 0 &&
		it.Prev(framer.IteratorAutoSpan); {
		fr := it.Value()
		for _, key := range keys {
			for _, d := range slices.Backward(fr.Get(key).Series) {
				if d.Len() == 0 {
					continue
				}
				bounds := d.AlignmentBounds()
				in := telem.GroupStart(bounds.Upper-1, s.size)
				group, read := groups[key]
				if read && group != in {
					known = append(known, key)
					break
				}
				groups[key] = in
				first := max(in, bounds.Lower)
				stamps, ok := fr.Get(channel.Key(d.Clock)).Within(bounds)
				if !ok {
					return nil, errNoTimes
				}
				p := found[key]
				if !read {
					p.last = stamps.ValueAt[telem.TimeStamp](int(d.Len()) - 1)
					p.whole = telem.GroupStart(bounds.Upper, s.size) == bounds.Upper
				}
				p.first = stamps.ValueAt[telem.TimeStamp](int(first - bounds.Lower))
				found[key] = p
				if first == in {
					known = append(known, key)
					break
				}
			}
		}
	}
	return known, it.Error()
}

// around returns, for each of keys, the time from which its values change when its
// samples in tr do, and the first start of a group from the end of tr on. Where there
// is none, these are the start of the copy and the head of the channel. Samples in tr
// can divide the group before them, also when they begin a group of their own.
func (s *groupSender) around(
	ctx context.Context, keys channel.Keys, tr telem.TimeRange,
) (starts, ends map[channel.Key]telem.TimeStamp, err error) {
	before, err := s.parts(ctx, keys, tr.Start)
	if err != nil {
		return nil, nil, err
	}
	after, err := s.findStarts(
		ctx, keys, telem.TimeRange{Start: tr.End, End: telem.TimeStampMax}, false,
	)
	if err != nil {
		return nil, nil, err
	}
	starts = make(map[channel.Key]telem.TimeStamp, len(keys))
	ends = make(map[channel.Key]telem.TimeStamp, len(keys))
	for _, key := range keys {
		starts[key] = max(before[key].from(tr.Start), s.cfg.Start)
		ends[key] = s.heads[key].sent
		if a, ok := after[key]; ok {
			ends[key] = min(ends[key], a.at)
		}
	}
	return starts, ends, nil
}

// join returns ranges in time order, with those that touch as one.
func join(ranges []telem.TimeRange) []telem.TimeRange {
	slices.SortFunc(ranges, func(a, b telem.TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	joined := ranges[:1]
	for _, r := range ranges[1:] {
		if last := &joined[len(joined)-1]; r.Start <= last.End {
			last.End = max(last.End, r.End)
		} else {
			joined = append(joined, r)
		}
	}
	return joined
}
