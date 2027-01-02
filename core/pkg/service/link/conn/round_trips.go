// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package conn

import (
	"sync"
	"time"
)

// roundTrips holds the lowest round trip of the last beats. A beat can wait behind
// data, so the lowest of some beats is the closest to the delay of the line itself.
type roundTrips struct {
	mu sync.Mutex
	// began is when the current second began, by the clock of the Conn.
	began time.Duration
	// lowest is that of the current second, and before that of the second before it.
	// Each is zero with no beat.
	lowest, before time.Duration
}

// add notes a beat that came back at now after trip.
func (r *roundTrips) add(now, trip time.Duration) {
	// A trip within one tick of the clock measures zero, which means no beat here.
	trip = max(trip, 1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if now-r.began >= time.Second {
		r.began, r.before, r.lowest = now, r.lowest, 0
	}
	if r.lowest == 0 || trip < r.lowest {
		r.lowest = trip
	}
}

// get returns the lowest round trip of the last one to two seconds, or zero before the
// first beat came back.
func (r *roundTrips) get() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.before == 0 || r.lowest == 0 {
		return max(r.before, r.lowest)
	}
	return min(r.before, r.lowest)
}
