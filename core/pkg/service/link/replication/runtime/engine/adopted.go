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
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Adopted holds, for each channel here, the times for which its copy had samples when a
// link took it over. Nobody asked to replace those, so an Engine deletes none of them,
// and sends only what the copy lacks. It is safe for concurrent use.
type Adopted struct {
	mu        sync.Mutex
	byChannel map[channel.Key][]telem.TimeRange
}

// NewAdopted returns Adopted that holds nothing.
func NewAdopted() *Adopted {
	return &Adopted{byChannel: make(map[channel.Key][]telem.TimeRange)}
}

// Set replaces the times of the channel with key with ranges, which must be in time
// order and not overlap.
func (a *Adopted) Set(key channel.Key, ranges []telem.TimeRange) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set(key, ranges)
}

// set is Set with a.mu held.
func (a *Adopted) set(key channel.Key, ranges []telem.TimeRange) {
	if len(ranges) == 0 {
		delete(a.byChannel, key)
		return
	}
	a.byChannel[key] = ranges
}

// Track drops the times of every channel that is not in keys.
func (a *Adopted) Track(keys channel.Keys) {
	a.mu.Lock()
	defer a.mu.Unlock()
	tracked := set.New(keys...)
	maps.DeleteFunc(a.byChannel, func(key channel.Key, _ []telem.TimeRange) bool {
		return !tracked.Contains(key)
	})
}

// Keep drops the times of the channel with key outside owed, and returns the ones left.
// Samples that come later in a dropped time are a change of their own. The last sample
// stays, since its group can still grow.
func (a *Adopted) Keep(key channel.Key, owed []telem.TimeRange) []telem.TimeRange {
	a.mu.Lock()
	defer a.mu.Unlock()
	ranges := a.byChannel[key]
	if len(ranges) == 0 {
		return nil
	}
	end := ranges[len(ranges)-1].End
	last := telem.TimeRange{Start: end - 1, End: end}
	left := without(ranges, []telem.TimeRange{last})
	if len(owed) > 0 {
		owed = join(slices.Clone(owed))
	}
	left = append(overlap(left, owed), last)
	a.set(key, left)
	return left
}

// Channels returns the channels with times, in order.
func (a *Adopted) Channels() channel.Keys {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Sorted(maps.Keys(a.byChannel))
}

// of returns the times of the channel with key in tr.
func (a *Adopted) of(key channel.Key, tr telem.TimeRange) []telem.TimeRange {
	a.mu.Lock()
	defer a.mu.Unlock()
	return within(a.byChannel[key], tr)
}

// lose drops tr from the times of the channel with key.
func (a *Adopted) lose(key channel.Key, tr telem.TimeRange) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.set(key, without(a.byChannel[key], []telem.TimeRange{tr}))
}
