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

	"github.com/synnaxlabs/x/telem"
)

// shareBytes returns the most bytes that a chunk takes from each channel of a variable
// type, so that it holds at most chunkBytes summed over them, and false when the read
// has no such channel.
func (i *Iterator) shareBytes() (telem.Size, bool) {
	var n telem.Size
	for _, u := range i.internal {
		if u.Channel.DataType.IsVariable() {
			n++
		}
	}
	return i.chunkBytes / max(1, n), n > 0
}

// cutToBytes returns end, or the earlier chunk end at which no channel of a variable
// type holds more than its share of chunkBytes. ends are the ends of the range of each
// channel. A channel whose lookup fails does not move end, and its next read fails.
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
		if !u.Channel.DataType.IsVariable() || stop <= u.View().End {
			continue
		}
		if cut := u.EndWithin(ctx, stop, size); cut < stop {
			end = cut
		}
	}
	return end
}

// capAuto caps the next AutoSpan chunk of each channel, so that no channel of a
// variable type holds more than its share of chunkBytes. The channels of one clock take
// one cap, so their chunks end together and share their stamps. A channel on several
// clocks joins them under one cap. In a limited read, a cap holds only for the channels
// of variable types, as the other chunks count points.
func (i *Iterator) capAuto(ctx context.Context, prev bool) {
	size, ok := i.shareBytes()
	if !ok {
		return
	}
	i.view.load(nil)
	caps := make(clockCaps)
	for j, u := range i.internal {
		if u.Error() != nil || !u.Channel.DataType.IsVariable() {
			continue
		}
		n := u.FitAuto(ctx, size, prev)
		if u.Error() != nil {
			i.report(u)
		} else if n < u.AutoChunkSize {
			caps.lower(i.view.chs[j], n)
		}
	}
	for spread := len(caps) > 0; spread; {
		spread = false
		for j := range i.internal {
			if n := i.capOf(j, caps); n > 0 && caps.lower(i.view.chs[j], n) {
				spread = true
			}
		}
	}
	for j, u := range i.internal {
		u.CapAuto(i.capOf(j, caps))
	}
}

// capOf returns the lowest cap of the clocks of channel j, or zero for none.
func (i *Iterator) capOf(j int, caps clockCaps) int64 {
	if i.limited && !i.internal[j].Channel.DataType.IsVariable() {
		return 0
	}
	var n int64
	for _, clocks := range i.view.chs[j].names() {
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
func (c clockCaps) lower(k viewKey, n int64) bool {
	changed := false
	for _, clocks := range k.names() {
		for _, clock := range clocks {
			if held, ok := c[clock]; !ok || n < held {
				c[clock], changed = n, true
			}
		}
	}
	return changed
}
