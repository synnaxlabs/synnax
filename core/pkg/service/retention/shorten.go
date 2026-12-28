// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention

import "github.com/synnaxlabs/x/telem"

// shortens returns whether next keeps some data for less time than prev. It compares
// the data outside every range, the data in ranges with no label that prev names, and
// the data in ranges with each label that prev names. Data in ranges with several
// labels takes the longest of these times, so no other case can get shorter.
func shortens(prev, next Rule) bool {
	if timeOf(next.Keep) < timeOf(prev.Keep) {
		return true
	}
	for _, p := range prev.KeepLonger {
		longest := timeOf(next.Keep)
		for _, n := range next.KeepLonger {
			if n.Label == nil || (p.Label != nil && *n.Label == *p.Label) {
				longest = max(longest, timeOf(n.Keep))
			}
		}
		if longest < timeOf(p.Keep) {
			return true
		}
	}
	return false
}

// timeOf returns the time that keep stands for, where an absent one is forever.
func timeOf(keep *telem.TimeSpan) telem.TimeSpan {
	if keep == nil {
		return telem.TimeSpanMax
	}
	return *keep
}
