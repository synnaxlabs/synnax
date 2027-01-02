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
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

// maxAskFirst is the most times that AskFirst holds for a channel. A time too many
// costs one question.
const maxAskFirst = 16

// AskFirst holds times of channels here at which the other Core likely holds the late
// samples already. An Engine asks it before it sends any of them. A time goes once the
// Engine asked for the samples that this Core stores in it, so the rest of a part that
// this Core still stores keeps its time. It is safe for concurrent use.
type AskFirst struct {
	mu    sync.Mutex
	times map[channel.Key][]telem.TimeRange
}

// NewAskFirst returns an AskFirst with no times.
func NewAskFirst() *AskFirst {
	return &AskFirst{times: make(map[channel.Key][]telem.TimeRange)}
}

// Add adds tr for keys. Call it before this Core stores the samples in tr.
func (a *AskFirst) Add(tr telem.TimeRange, keys ...channel.Key) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, key := range keys {
		a.set(key, join(append(a.times[key], tr)))
	}
}

// overlaps reports whether a holds a part of ranges for the channel with key.
func (a *AskFirst) overlaps(key channel.Key, ranges []telem.TimeRange) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.ContainsFunc(ranges, func(tr telem.TimeRange) bool {
		return len(within(a.times[key], tr)) > 0
	})
}

// drop takes ranges, which are in time order, out of the times of the channel with key.
func (a *AskFirst) drop(key channel.Key, ranges []telem.TimeRange) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set(key, without(a.times[key], ranges))
}

// set sets the times of the channel with key, as one when they are too many. times must
// be in time order, and a.mu must be held.
func (a *AskFirst) set(key channel.Key, times []telem.TimeRange) {
	if len(times) == 0 {
		delete(a.times, key)
		return
	}
	if last := len(times) - 1; last >= maxAskFirst {
		times = []telem.TimeRange{{Start: times[0].Start, End: times[last].End}}
	}
	a.times[key] = times
}
