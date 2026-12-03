// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"sync"

	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/set"
)

// skipGuard catches a skip predicate that calls into Cesium, which can deadlock on a
// claim lock. In a test build, enter marks the goroutine that runs a predicate, and
// check panics on a Cesium call from a marked goroutine. A release build never marks
// a goroutine, and check returns at once.
type skipGuard struct {
	mu     sync.Mutex
	marked set.Set[uint64]
}

// enter marks the calling goroutine and returns its ID for leave.
func (g *skipGuard) enter() uint64 {
	id := invariants.GoroutineID()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.marked == nil {
		g.marked = set.New[uint64]()
	}
	g.marked.Add(id)
	return id
}

// leave unmarks the goroutine with id.
func (g *skipGuard) leave(id uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.marked.Remove(id)
}

// check panics in a test build when the calling goroutine runs a skip predicate.
func (g *skipGuard) check() {
	if !invariants.Enabled {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.marked) > 0 && g.marked.Contains(invariants.GoroutineID()) {
		panic("cesium: a skip predicate called into Cesium")
	}
}
