// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/x/telem/versions"
)

var (
	// TimeRangeMax represents the maximum possible value for a TimeRange.
	TimeRangeMax TimeRange = versions.TimeRangeMax
	// TimeRangeMin represents the minimum possible value for a TimeRange.
	TimeRangeMin TimeRange = versions.TimeRangeMin
	// TimeRangeZero represents the zero value for a TimeRange.
	TimeRangeZero TimeRange = versions.TimeRangeZero
)

// NewRangeSeconds creates a new TimeRange between start and end seconds.
func NewRangeSeconds(start, end int) TimeRange {
	return TimeRange{Start: TimeStamp(start) * SecondTS, End: TimeStamp(end) * SecondTS}
}

// MergeTimeRanges returns ranges in the order of their starts, with ranges that overlap
// or touch merged into one. It does not change ranges, and each must be valid.
func MergeTimeRanges(ranges []TimeRange) []TimeRange {
	if len(ranges) == 0 {
		return nil
	}
	sorted := slices.SortedFunc(slices.Values(ranges), func(a, b TimeRange) int {
		return cmp.Compare(a.Start, b.Start)
	})
	merged := sorted[:1]
	for _, tr := range sorted[1:] {
		if last := &merged[len(merged)-1]; tr.Start <= last.End {
			last.End = max(last.End, tr.End)
			continue
		}
		merged = append(merged, tr)
	}
	return merged
}

// SubtractTimeRanges returns the parts of tr that no range in removed covers, in the
// order of time. A range in removed that does not end after its start covers nothing.
func SubtractTimeRanges(tr TimeRange, removed []TimeRange) []TimeRange {
	var left []TimeRange
	start := tr.Start
	for _, r := range MergeTimeRanges(removed) {
		if r.End <= max(r.Start, start) {
			continue
		}
		if r.Start >= tr.End {
			break
		}
		if r.Start > start {
			left = append(left, start.Range(r.Start))
		}
		start = r.End
	}
	if start < tr.End {
		left = append(left, start.Range(tr.End))
	}
	return left
}
