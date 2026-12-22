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

	"github.com/synnaxlabs/cesium/internal/unary"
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
// channel.
func (i *Iterator) cutToBytes(
	ctx context.Context,
	ends []telem.TimeStamp,
	end telem.TimeStamp,
) (telem.TimeStamp, error) {
	size, ok := i.shareBytes()
	if !ok {
		return end, nil
	}
	for j, u := range i.internal {
		stop := min(end, ends[j])
		if !u.Channel.DataType.IsVariable() || stop <= u.View().End {
			continue
		}
		cut, err := u.EndWithin(ctx, stop, size)
		if err != nil {
			return 0, err
		}
		if cut < stop {
			end = cut
		}
	}
	return end, nil
}

// capAuto caps the next AutoSpan chunk of each channel, so that no channel of a
// variable type holds more than its share of chunkBytes. The channels of one clock take
// one cap, so their chunks end together and share their stamps. In a limited read, a
// cap holds only for the channels of variable types, as the other chunks count points.
func (i *Iterator) capAuto(ctx context.Context, prev bool) {
	size, ok := i.shareBytes()
	if !ok {
		return
	}
	caps := make(map[ChannelKey]int64)
	for _, u := range i.internal {
		if u.Error() != nil || !u.Channel.DataType.IsVariable() {
			continue
		}
		n := u.FitAuto(ctx, size, prev)
		if u.Error() != nil {
			i.report(u)
			continue
		}
		clock := u.Channel.Clock()
		if held, ok := caps[clock]; !ok || n < held {
			caps[clock] = n
		}
	}
	for _, u := range i.internal {
		u.CapAuto(i.capOf(u, caps))
	}
}

// capOf returns the cap of u from the caps of the clocks, or zero for none.
func (i *Iterator) capOf(u *unary.Iterator, caps map[ChannelKey]int64) int64 {
	if i.limited && !u.Channel.DataType.IsVariable() {
		return 0
	}
	return caps[u.Channel.Clock()]
}
