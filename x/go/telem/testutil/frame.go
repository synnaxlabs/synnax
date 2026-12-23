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
	"iter"

	"github.com/synnaxlabs/x/telem"
)

// frame is a frame of any key type, or a type that embeds one.
type frame interface {
	Series() iter.Seq[telem.Series]
	Count() int
}

// SeriesAt returns the series at index i of fr, counting only the series that no key
// filter excludes. A negative i counts back from the end. It panics when i is out of
// range.
func SeriesAt(fr frame, i int) telem.Series {
	if i < 0 {
		i += fr.Count()
	}
	if i >= 0 {
		for s := range fr.Series() {
			if i == 0 {
				return s
			}
			i--
		}
	}
	panic("index out of range")
}

// TimeRangeOf returns the range from the start of the first series of m to the end of
// the last one. It is zero when m is empty.
func TimeRangeOf(m telem.MultiSeries) telem.TimeRange {
	if len(m.Series) == 0 {
		return telem.TimeRange{}
	}
	return m.Series[0].TimeRange.Start.
		Range(m.Series[len(m.Series)-1].TimeRange.End)
}

// DataOf returns the data of each series of m, one after the other.
func DataOf(m telem.MultiSeries) []byte {
	var data []byte
	for _, s := range m.Series {
		data = append(data, s.Data...)
	}
	return data
}
