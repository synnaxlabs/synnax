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
	"context"
	"math"

	"github.com/synnaxlabs/cesium/internal/read"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/telem"
)

// isVariable reports whether channel j holds samples of a variable type in the load of
// the step.
func (i *Iterator) isVariable(j int) bool {
	return i.view.Chs[j].Variable()
}

// shareBytes returns the most bytes that a chunk takes from each channel with samples
// of a variable type, so that it holds at most chunkBytes summed over them, and false
// when the read has no such channel.
func (i *Iterator) shareBytes() (telem.Size, bool) {
	var n telem.Size
	for j := range i.internal {
		if i.isVariable(j) {
			n++
		}
	}
	return i.chunkBytes / max(1, n), n > 0
}

// cutToBytes returns end, or the earlier chunk end at which no channel holds more than
// its share of chunkBytes in samples of variable types. ends are the ends of the range
// of each channel. A channel whose lookup fails does not move end, and its next read
// fails.
func (i *Iterator) cutToBytes(
	ctx context.Context,
	ends []telem.TimeStamp,
	end telem.TimeStamp,
) telem.TimeStamp {
	size, ok := i.shareBytes()
	if !ok {
		return end
	}
	for j, u := range i.internal {
		stop := min(end, ends[j])
		if !i.isVariable(j) || stop <= u.View().End {
			continue
		}
		if cut := u.EndWithin(ctx, stop, size); cut < stop {
			end = cut
		}
	}
	return end
}

// shareAuto returns the most samples that the next AutoSpan chunk takes from each
// channel, so that its samples of fixed types take at most chunkBytes summed over the
// channels, or half of that beside samples of variable types, which have a share of
// their own. A sample counts for at least the size of its stamp, so the stamps of the
// chunk stay within the same limit.
func (i *Iterator) shareAuto() int64 {
	// The lookups for the channels with no sample cost time, so they run only when the
	// share of all channels would cut a chunk.
	n := i.shareFixed(false)
	if len(i.internal) == 0 || n >= i.internal[0].AutoChunkSize {
		return n
	}
	return i.shareFixed(true)
}

// shareFixed returns the share of shareAuto over all channels, or over those with a
// sample to read when skip is set.
func (i *Iterator) shareFixed(skip bool) int64 {
	size, row := i.chunkBytes, telem.Size(0)
	for j, u := range i.internal {
		if skip && i.view.Skips(j) {
			continue
		}
		if i.isVariable(j) {
			size = i.chunkBytes / 2
			row += segment.StampSize
		} else {
			row += max(segment.StampSize, u.Channel.DataType.Density().Size(1))
		}
	}
	return max(1, int64(size/max(1, row)))
}

// capAuto caps the next AutoSpan chunk of each channel, so that the chunk holds at most
// chunkBytes of samples of variable types, and of fixed types what shareAuto gives. The
// channels of one clock take one cap, so their chunks end together and share their
// stamps. A channel on several clocks joins them under one cap. In a limited read, a
// cap holds only for the channels with samples of variable types, as the other chunks
// count points.
func (i *Iterator) capAuto(ctx context.Context, prev bool) {
	i.view.Load()
	var n int64 = math.MaxInt64
	if !i.limited {
		n = i.shareAuto()
	}
	for _, u := range i.internal {
		u.CapAuto(n)
	}
	size, variable := i.shareBytes()
	if !variable {
		return
	}
	caps := make(clockCaps)
	for j, u := range i.internal {
		if u.Error() != nil || !i.isVariable(j) {
			continue
		}
		fit := u.FitAuto(ctx, size, prev)
		if u.Error() != nil {
			i.report(u)
		} else if fit < min(n, u.AutoChunkSize) {
			caps.lower(i.view.Chs[j], fit)
		}
	}
	for spread := len(caps) > 0; spread; {
		spread = false
		for j := range i.internal {
			if n := i.capOf(j, caps); n > 0 && caps.lower(i.view.Chs[j], n) {
				spread = true
			}
		}
	}
	for j, u := range i.internal {
		if n := i.capOf(j, caps); n > 0 {
			u.CapAuto(n)
		}
	}
}

// capOf returns the lowest cap of the clocks of channel j, or zero for none.
func (i *Iterator) capOf(j int, caps clockCaps) int64 {
	if i.limited && !i.isVariable(j) {
		return 0
	}
	var n int64
	for _, clocks := range i.view.Chs[j].Names() {
		for _, clock := range clocks {
			if held, ok := caps[clock]; ok && (n == 0 || held < n) {
				n = held
			}
		}
	}
	return n
}

// clockCaps holds the most samples of a chunk by the clock that times them.
type clockCaps map[ChannelKey]int64

// lower lowers the cap of each clock of k to n, and reports whether it changed one.
func (c clockCaps) lower(k read.ViewKey, n int64) bool {
	changed := false
	for _, clocks := range k.Names() {
		for _, clock := range clocks {
			if held, ok := c[clock]; !ok || n < held {
				c[clock], changed = n, true
			}
		}
	}
	return changed
}
