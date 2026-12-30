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
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/telem"
)

// UnitRange is a stretch of the samples of a channel that have one unit.
type UnitRange struct {
	// Unit is the key of the unit, or 0 for samples with no unit.
	Unit uint16
	// TimeRange runs from the first sample of the stretch, or from the end of the
	// stretch before when the clock goes on there, to right after its last sample. It
	// can hold time with no samples.
	TimeRange telem.TimeRange
}

// Units implements DB.Units.
func Units(
	ctx context.Context,
	e *store.Engine,
	key channel.Key,
	tr telem.TimeRange,
) ([]UnitRange, error) {
	if err := e.CheckRange(ctx, tr); err != nil {
		return nil, err
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := e.Register()
	defer e.Unregister(count)
	var units []UnitRange
	err := eachRange(e, key, tr, func(r state.Range, next telem.TimeRange) {
		// The clock can go on to a first sample that comes after tr.
		if r.Pointer.First >= tr.End {
			return
		}
		if n := len(units); n > 0 && units[n-1].Unit == r.Segment.Unit {
			units[n-1].TimeRange.End = next.End
			return
		}
		units = append(units, UnitRange{Unit: r.Segment.Unit, TimeRange: next})
	})
	return units, err
}
