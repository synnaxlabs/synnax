// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"maps"
	"slices"
	"sort"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// beginDelete begins the delete of tr from keys and clocks in the state. It ends the
// range of a key early where keepKeyframes asks for it, and leaves out a key with
// nothing left to delete. The caller holds a registered count, and ends the delete.
func (e *engine) beginDelete(
	rd *segment.Reader,
	keys, clocks []ChannelKey,
	drops uint64,
	tr telem.TimeRange,
) (*state.Delete, error) {
	ends := make(map[ChannelKey]telem.TimeStamp)
	for {
		d, err := e.state.BeginDeleteTo(keys, ends, drops, tr.Start, tr.End, clocks...)
		if err != nil {
			return nil, err
		}
		earlier, err := e.keepKeyframes(rd, d)
		if err != nil {
			return nil, errors.Join(err, d.Release())
		}
		if len(earlier) == 0 {
			return d, nil
		}
		// The samples can change once the claim goes, so the claim of the earlier ends
		// gets the same check.
		if err = d.Release(); err != nil {
			return nil, err
		}
		maps.Copy(ends, earlier)
		keys = lo.Filter(keys, func(key ChannelKey, _ int) bool {
			end, ok := ends[key]
			return !ok || end > tr.Start
		})
		maps.DeleteFunc(ends, func(key ChannelKey, _ telem.TimeStamp) bool {
			return !slices.Contains(keys, key)
		})
	}
}

// keepKeyframes returns an earlier end for the range of each key of d that would take
// the keyframe of a sample that it leaves. The clock of that sample gets the same end,
// since the samples from there on need their stamps.
func (e *engine) keepKeyframes(
	rd *segment.Reader,
	d *state.Delete,
) (map[ChannelKey]telem.TimeStamp, error) {
	var (
		earlier = make(map[ChannelKey]telem.TimeStamp)
		buf     []byte
	)
	for _, ends := range d.Ends {
		next := ends.Next
		if ends.Right != nil {
			next = &ends.Right.Ref
		}
		if next == nil || next.Segment.Version != segment.KeyframeVersion {
			continue
		}
		if buf == nil {
			buf = make([]byte, segment.BlockSize)
		}
		end, ok, err := e.keyframeEnd(rd, buf, ends, d.EndOf(ends.Key))
		if err != nil {
			return nil, channel.Wrap(ends.Key, err)
		}
		if !ok {
			continue
		}
		earlier[ends.Key] = end
		clock := next.Segment.Clock
		if was, ok := earlier[clock]; end < d.EndOf(clock) && (!ok || end < was) {
			earlier[clock] = end
		}
	}
	return earlier, nil
}

// keyframeEnd returns the stamp at which a delete of ends that runs to end must stop to
// keep the keyframe of the first sample after it. When an earlier pointer holds that
// keyframe, the stamp is the last one of that pointer, and the caller asks again from
// there. It returns false when that sample is a keyframe, and when no keyframe leads to
// it without a gap. buf is scratch space of a block.
func (e *engine) keyframeEnd(
	rd *segment.Reader,
	buf []byte,
	ends state.Ends,
	end telem.TimeStamp,
) (_ telem.TimeStamp, ok bool, err error) {
	// The delete takes no sample of ends.Next, so k is its first one.
	next, k := ends.Next, 0
	var stamps *stampReader
	if ends.Right != nil {
		next = &ends.Right.Ref
		stamps = e.openStamps(rd, next.Segment.Clock, ends.Right)
		defer func() { err = errors.Join(err, stamps.close()) }()
		if k, _, err = stamps.search(end, false); err != nil {
			return 0, false, err
		}
	}
	com, err := e.readCommitted(ends.Key, next.Segment)
	if err != nil {
		return 0, false, err
	}
	h := e.budget.Open(
		e.dataFS(next.Segment.File),
		dataFileName(ends.Key, next.Segment.ID, next.Segment.File),
	)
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
	stamp, err := stamps.at(int(n))
	return stamp, err == nil, err
}
