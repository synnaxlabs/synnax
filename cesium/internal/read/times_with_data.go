// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"context"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// TimesWithData returns the time ranges of the samples of key, as DB.TimesWithData
// does.
func TimesWithData(
	ctx context.Context,
	e *store.Engine,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	if err := e.CheckRange(ctx, tr); err != nil {
		return nil, err
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := e.Register()
	defer e.Unregister(count)
	var ranges []telem.TimeRange
	err := eachRange(e, key, tr, func(_ *state.Segment, next telem.TimeRange) {
		if n := len(ranges); n > 0 && next.Start <= ranges[n-1].End {
			ranges[n-1].End = next.End
			return
		}
		ranges = append(ranges, next)
	})
	return ranges, err
}

// eachRange calls f with each committed range of key in tr, in time order: its segment
// and its time range in tr. It calls f for no range when it cannot read a part.
func eachRange(
	e *store.Engine,
	key channel.Key,
	tr telem.TimeRange,
	f func(seg *state.Segment, tr telem.TimeRange),
) error {
	m := checkpoint.Merge{Channel: e.LoadChannel(key)}
	if m.Channel == nil {
		return nil
	}
	if m.Channel.Oldest != 0 {
		var err error
		m.Window, err = e.Ckpt.Cache().Window(m.Channel, tr.Start, tr.End-1)
		if err != nil {
			return errors.Wrapf(
				err,
				"failed to read the time ranges of channel %d in parts",
				key,
			)
		}
	}
	for r, ok := m.SeekGE(tr.Start); ok && r.Start < tr.End; r, ok = m.Next(r) {
		f(r.Segment, r.TimeRange().Intersection(tr))
	}
	return nil
}
