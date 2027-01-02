// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"time"

	"github.com/synnaxlabs/x/telem"
)

const (
	// partTime is how long a part should take. A Core stores each part as a domain, so
	// short parts would give it many.
	partTime = time.Minute
	// maxWindow is the longest part.
	maxWindow = 100 * telem.Day
	// maxGrowth is how much longer or shorter a part can be than the one before it.
	maxGrowth = 8
)

// Window is the length of the next part of stored samples that crosses a link.
type Window struct {
	// Span is the length of the next part.
	Span telem.TimeSpan
	// Min is the shortest part.
	Min telem.TimeSpan
}

// Took makes the next part longer or shorter, so that it takes about a minute, after a
// part that took d.
func (w *Window) Took(d time.Duration) {
	growth := partTime.Seconds() / max(d.Seconds(), 1e-3)
	growth = min(max(growth, 1.0/maxGrowth), maxGrowth)
	w.Span = min(max(w.Min, telem.TimeSpan(float64(w.Span)*growth)), maxWindow)
}

// Reset makes the next part the shortest one, after a part that did not get through.
func (w *Window) Reset() { w.Span = w.Min }

// Halve makes the next part half as long, and returns false when that is too short.
func (w *Window) Halve() bool {
	if w.Span <= w.Min {
		return false
	}
	w.Span = max(w.Min, w.Span/2)
	return true
}
