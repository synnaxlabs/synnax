// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
)

// StampCache memoizes the stamps that timed iterators read, so the iterators of a read
// on one clock read the stamps of each segment once. A cached read can be stale after a
// write, so Reset the StampCache before each read. The iterators that share one must
// share a reduction, bounds, and seeks. A nil StampCache passes each read to the clock.
// A StampCache is not safe for concurrent use.
type StampCache struct{ reads map[stampsKey]segmentRead }

type stampsKey struct {
	clock channel.Key
	// deletes is the count of deletes of the clock that names the version of the clock
	// that the stamps come from.
	deletes   uint64
	seg       index.Segment
	groupSize uint32
}

// NewStampCache returns an empty StampCache.
func NewStampCache() *StampCache {
	return &StampCache{reads: make(map[stampsKey]segmentRead)}
}

// Reset removes every cached read.
func (c *StampCache) Reset() {
	if c != nil {
		clear(c.reads)
	}
}

func (c *StampCache) get(key stampsKey) (segmentRead, bool) {
	if c == nil {
		return segmentRead{}, false
	}
	res, ok := c.reads[key]
	return res, ok
}

func (c *StampCache) put(key stampsKey, res segmentRead) {
	if c != nil {
		c.reads[key] = res
	}
}
