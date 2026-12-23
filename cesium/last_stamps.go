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
	"slices"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

// LastStamps returns the time of the newest stored sample of each of keys. It reads the
// times from the records alone, in one pass for all of keys, and reads no sample. A key
// with no sample or no channel is not in the map. A part that it cannot read goes to
// the error handler, and each key that the part can hold samples of stays out of the
// map. While the recovery entry of Open is pending, it returns the cause. It returns
// ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) LastStamps(
	ctx context.Context,
	keys []ChannelKey,
) (map[ChannelKey]telem.TimeStamp, error) {
	db.guard.check()
	if err := db.waitForRange(ctx, telem.TimeRange{}); err != nil {
		return nil, err
	}
	keys = slices.Clone(keys)
	slices.Sort(keys)
	keys = slices.Compact(keys)
	last := make(map[ChannelKey]telem.TimeStamp, len(keys))
	var unread []ChannelKey
	if err := db.engine.scanSegments(
		keys,
		func(key ChannelKey, seg state.Segment) {
			for _, p := range seg.Pointers.All() {
				if t, ok := last[key]; !ok || t < p.Last {
					last[key] = p.Last
				}
			}
		},
		func(p state.Part, chs []*state.Channel) {
			for i, ch := range chs {
				if mayHold(p, ch) {
					unread = append(unread, keys[i])
				}
			}
		},
	); err != nil {
		return nil, err
	}
	for _, key := range unread {
		delete(last, key)
	}
	return last, nil
}
