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
	"maps"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// coverage tells which deletes here go to another Core: those of the channels that a
// policy covers when the delete happens. A writer waits for it, so no holder of its
// lock does I/O. It is safe for concurrent use.
type coverage struct {
	deletes *engine.Deletes
	mu      sync.Mutex
	// covered holds the channels that a policy covers.
	covered set.Set[channel.Key]
	// isStale is true while covered can miss a change of a policy. No delete goes to
	// the other Core then: what it keeps can still be deleted there later, and what it
	// lost cannot come back.
	isStale bool
	// ends holds the lowest end that each channel with no policy had after a delete.
	ends map[channel.Key]telem.TimeStamp
}

func newCoverage(deletes *engine.Deletes) *coverage {
	return &coverage{
		deletes: deletes,
		covered: make(set.Set[channel.Key]),
		isStale: true,
		ends:    make(map[channel.Key]telem.TimeStamp),
	}
}

// doubt makes the coverage stale until the next set. Call it in the commit that changes
// a policy.
func (c *coverage) doubt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.isStale = true
}

// set makes covered the channels that a policy covers.
func (c *coverage) set(covered set.Set[channel.Key]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.covered, c.isStale = covered, false
}

// lose notes that the samples of the channel with key in tr left this Core, which ends
// the channel at end. crosses is false when the other Core keeps them in any case.
func (c *coverage) lose(
	key channel.Key,
	tr telem.TimeRange,
	end telem.TimeStamp,
	crosses bool,
) (noted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.covered.Contains(key):
		if held, ok := c.ends[key]; !ok || end < held {
			c.ends[key] = end
		}
		return true
	case crosses && !c.isStale:
		return c.deletes.Add(key, tr, end)
	default:
		return c.deletes.AddKept(key, tr, end)
	}
}

// takeEnds returns the ends that the channels with no policy got since the last call.
func (c *coverage) takeEnds() map[channel.Key]telem.TimeStamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	ends := maps.Clone(c.ends)
	clear(c.ends)
	return ends
}
