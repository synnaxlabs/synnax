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

	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// TimesWithData returns the parts of tr that key holds samples for, in time order, with
// none that overlap or touch. A new domain, a delete, or a commit that skipped key
// starts a new time range. Time that passes inside a domain does not. It reads the
// pointers of the segments and no samples or stamps. A key with no samples in tr has no
// time ranges. It returns the error of a part that it cannot read, ErrDBClosed after
// Close, and the error of ctx when ctx ends first.
func (db *DB) TimesWithData(
	ctx context.Context,
	key ChannelKey,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	db.guard.check()
	if err := db.engine.checkRange(ctx, tr); err != nil {
		return nil, err
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := db.engine.register()
	defer db.engine.unregister(count)
	return timesWithDataOf(db.engine, key, tr)
}

func timesWithDataOf(
	e *engine,
	key ChannelKey,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	m := checkpoint.Merge{Channel: e.state.Channel(key)}
	if m.Channel == nil {
		return nil, nil
	}
	if m.Channel.Oldest != 0 {
		var err error
		m.Window, err = e.ckpt.Cache().Window(m.Channel, tr.Start, tr.End-1)
		if err != nil {
			return nil, errors.Wrapf(
				err,
				"failed to read the time ranges of channel %d in parts",
				key,
			)
		}
	}
	var ranges []telem.TimeRange
	for r, ok := m.SeekGE(tr.Start); ok && r.Start < tr.End; r, ok = m.Next(r) {
		next := r.TimeRange().Intersection(tr)
		if n := len(ranges); n > 0 && next.Start <= ranges[n-1].End {
			ranges[n-1].End = next.End
			continue
		}
		ranges = append(ranges, next)
	}
	return ranges, nil
}
