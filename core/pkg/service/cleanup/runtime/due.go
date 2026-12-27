// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/telem"
)

// stepsPerKeep is about how many steps the limit of a time makes in that time.
const stepsPerKeep = 30

// limitAt returns the time before which data is older than keep at now, or zero when
// keep is absent, which is forever. The limit moves in steps of 1 to 24 full hours, so
// that a pass does not rewrite the same file each time. It is always at least keep
// before now.
func limitAt(keep *telem.TimeSpan, now telem.TimeStamp) telem.TimeStamp {
	if keep == nil || telem.TimeSpan(now) <= *keep {
		return telem.TimeStampMin
	}
	step := (*keep / stepsPerKeep).Truncate(telem.Hour)
	step = min(max(step, telem.Hour), telem.Day)
	return telem.TimeStamp((telem.TimeSpan(now) - *keep).Truncate(step))
}

// keptAt returns the parts of ranges before due that the entries of KeepLonger of r
// keep at now, one for each range that has one.
func keptAt(
	r cleanup.Rule,
	now, due telem.TimeStamp,
	ranges []ranger.Range,
) []telem.TimeRange {
	limits := make([]telem.TimeStamp, len(r.KeepLonger))
	for i, p := range r.KeepLonger {
		limits[i] = limitAt(p.Keep, now)
	}
	var kept []telem.TimeRange
	for _, rng := range ranges {
		from := due
		for i, p := range r.KeepLonger {
			if p.Label == nil || slices.Contains(rng.Labels, *p.Label) {
				from = min(from, limits[i])
			}
		}
		tr := rng.TimeRange.MakeValid()
		tr.Start, tr.End = max(tr.Start, from), min(tr.End, due)
		if tr.Start < tr.End {
			kept = append(kept, tr)
		}
	}
	return kept
}
