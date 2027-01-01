// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remove

import (
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// beginDelete begins the delete of times from keys and clocks in the state. It ends the
// times of a key early where keepKeyframes asks for it, and leaves out a key with
// nothing left to delete. The caller holds a registered count, and ends the delete.
func beginDelete(
	e *store.Engine,
	rd *segment.Reader,
	keys, clocks []channel.Key,
	drops uint64,
	times []telem.TimeRange,
) (*state.Delete, error) {
	early := make(map[channel.Key][]telem.TimeRange)
	for {
		d, err := e.State.BeginDelete(keys, early, drops, times, clocks...)
		if err != nil {
			return nil, err
		}
		ends, err := keepKeyframes(e, rd, d)
		if err != nil {
			return nil, errors.Join(err, d.Release())
		}
		if len(ends) == 0 {
			return d, nil
		}
		// The samples can change once the claim goes, so the claim of the earlier ends
		// gets the same check.
		if err = d.Release(); err != nil {
			return nil, err
		}
		for _, end := range ends {
			if early[end.key] == nil {
				early[end.key] = slices.Clone(times)
			}
			tr := &early[end.key][timeAfter(times, end.start)]
			tr.End = max(tr.Start, end.stamp)
		}
		keys = lo.Reject(keys, func(key channel.Key, _ int) bool {
			own, ok := early[key]
			return ok && lo.EveryBy(own, func(tr telem.TimeRange) bool {
				return tr.Start == tr.End
			})
		})
	}
}

// timeAfter returns the index of the first of times, which rise and do not overlap,
// that ends after stamp, or their count when none does.
func timeAfter(times []telem.TimeRange, stamp telem.TimeStamp) int {
	return sort.Search(len(times), func(i int) bool { return times[i].End > stamp })
}

// earlyEnd is an earlier end, stamp, for the time of a delete of key that starts at
// start.
type earlyEnd struct {
	key          channel.Key
	start, stamp telem.TimeStamp
}

// keepKeyframes returns an earlier end for each time of a key of d that would take the
// keyframe of a sample that d leaves.
func keepKeyframes(
	e *store.Engine,
	rd *segment.Reader,
	d *state.Delete,
) ([]earlyEnd, error) {
	var (
		earlier []earlyEnd
		buf     []byte
	)
	for _, ends := range d.Ends {
		if ends.Next == nil || ends.Next.Segment.Version != segment.KeyframeVersion {
			continue
		}
		if buf == nil {
			buf = make([]byte, segment.BlockSize)
		}
		stamp, ok, err := keyframeEnd(e, rd, buf, ends, d.Times(ends.Key))
		if err != nil {
			return nil, channel.Wrap(ends.Key, err)
		}
		if ok {
			earlier = append(earlier, earlyEnd{ends.Key, ends.TimeRange.Start, stamp})
		}
	}
	return earlier, nil
}

// keyframeEnd returns the stamp at which the delete of ends must stop to keep the
// keyframe of the first sample after it. When an earlier pointer holds that keyframe,
// the stamp is the last one of that pointer, and the caller asks again from there. It
// returns false when that sample is a keyframe, when no keyframe leads to it without a
// gap, and when it lies in one of times, the times of the delete. buf is scratch space
// of a block.
func keyframeEnd(
	e *store.Engine,
	rd *segment.Reader,
	buf []byte,
	ends state.Ends,
	times []telem.TimeRange,
) (_ telem.TimeStamp, ok bool, err error) {
	next, k := ends.Next, 0
	after := next.Pointer.First
	var stamps *read.StampReader
	if after < ends.TimeRange.End {
		stamps = read.OpenStamps(e, rd, next.Segment.Clock, next)
		defer func() { err = errors.Join(err, stamps.Close()) }()
		if k, after, err = stamps.Search(ends.TimeRange.End, false); err != nil {
			return 0, false, err
		}
	}
	// A sample that is not durable has no stamp here, and lies in none of times.
	if k < int(next.Pointer.Samples) {
		if i := timeAfter(times, after); i < len(times) && times[i].Start <= after {
			return 0, false, nil
		}
	}
	com, err := e.Files.ReadCommitted(ends.Key, next.Segment)
	if err != nil {
		return 0, false, err
	}
	h := e.Files.Open(ends.Key, next.Segment)
	defer func() { err = errors.Join(err, h.Close()) }()
	first := int64(next.Pointer.Offset)
	at, err := com.SeekFrom(rd, h, buf, first, uint32(k))
	if err != nil {
		return 0, false, err
	}
	joined := next.Segment.Pointers.Joined(next.Pointer)
	key, ok, err := com.LastKeyframe(rd, h, buf, int64(joined[0].Offset), at)
	if err != nil || !ok || key == at {
		return 0, false, err
	}
	if key < first {
		i := sort.Search(len(joined), func(i int) bool {
			return int64(joined[i].Offset) > key
		})
		return joined[i-1].Last, true, nil
	}
	n, err := com.CountWithin(rd, h, buf, first, key)
	if err != nil {
		return 0, false, err
	}
	stamp, err := stamps.At(int(n))
	return stamp, err == nil, err
}
