// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0

// PointsPerGroup returns the number of points a reduction emits for each group.
func (a Aggregation) PointsPerGroup() int64 {
	if a == AggregationMinMax {
		return 2
	}
	return 1
}
