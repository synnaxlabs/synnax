// Copyright 2026 Synnax Labs, Inc.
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

// Delete is a delete here that the other Core has not made yet.
type Delete struct {
	// Channel is the channel here.
	Channel channel.Key
	// TimeRange holds each sample that the delete removed.
	TimeRange telem.TimeRange
}

// Deletes holds the deletes that the other Core has not made yet. It outlives an
// Engine, so that the other Core also makes those from the time in between. It is safe
// for concurrent use.
type Deletes struct {
	mu   sync.Mutex
	list []Delete
	// added holds a value after an Add that no Engine has seen.
	added chan struct{}
}

// NewDeletes returns Deletes that hold list.
func NewDeletes(list ...Delete) *Deletes {
	d := &Deletes{added: make(chan struct{}, 1)}
	for _, del := range list {
		d.Add(del)
	}
	return d
}

// Add adds del.
func (d *Deletes) Add(del Delete) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = append(d.list, del)
	d.signal()
}

// signal puts a value in added when the other Core owes a delete. d.mu must be held.
func (d *Deletes) signal() {
	if len(d.list) == 0 {
		return
	}
	select {
	case d.added <- struct{}{}:
	default:
	}
}

// restart makes the next Engine see the deletes that the one before it did not make.
func (d *Deletes) restart() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.signal()
}

// All returns the deletes, oldest first.
func (d *Deletes) All() []Delete {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.list)
}

// drop drops the oldest n deletes.
func (d *Deletes) drop(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.list = slices.Delete(d.list, 0, n)
}
