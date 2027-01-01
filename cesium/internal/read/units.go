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
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/telem"
)

// Units implements DB.Units.
func Units(
	ctx context.Context,
	e *store.Engine,
	key channel.Key,
	tr telem.TimeRange,
) ([]uint16, error) {
	if err := e.CheckRange(ctx, tr); err != nil {
		return nil, err
	}
	if tr.Start == tr.End {
		return nil, nil
	}
	// The registered count keeps each part that the read of parts uses.
	count := e.Register()
	defer e.Unregister(count)
	var units []uint16
	err := eachRange(e, key, tr, func(r state.Range, _ telem.TimeRange) {
		// The clock can go on to a first sample that comes after tr.
		if r.Pointer.First < tr.End && !slices.Contains(units, r.Segment.Unit) {
			units = append(units, r.Segment.Unit)
		}
	})
	return units, err
}
