// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/x/telem"
)

// NewMultiSeries returns a MultiSeries of series. It sorts series in place by
// alignment.
func NewMultiSeries(series []telem.Series) telem.MultiSeries {
	slices.SortFunc(series, func(a, b telem.Series) int {
		return cmp.Compare(a.Alignment, b.Alignment)
	})
	return telem.MultiSeries{Series: series}
}

// NewMultiSeriesV returns a MultiSeries of series, sorted by alignment.
func NewMultiSeriesV(series ...telem.Series) telem.MultiSeries {
	return NewMultiSeries(series)
}
