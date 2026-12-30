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

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Delete is a delete here that the other Core has not made yet.
type Delete struct {
	// Channels are the channels here that lost the samples.
	Channels []channel.Key
	// TimeRange holds each sample that the delete removed.
	TimeRange telem.TimeRange
}

// Deletes holds the deletes that the other Core has not made yet. It outlives an
// Engine, so that the other Core also makes those from the time in between. It is safe
// for concurrent use.
type Deletes struct {
	mu   sync.Mutex
	keys set.Set[channel.Key]
	list []Delete
	// count is how many times Add took a delete.
	count uint64
	// added holds a value after an Add that no Engine has seen.
	added chan struct{}
}

// NewDeletes returns Deletes that hold nothing and track no channel.
func NewDeletes() *Deletes { return &Deletes{added: make(chan struct{}, 1)} }

// Track sets the channels whose deletes the other Core makes. It drops the deletes of
// every other channel.
func (d *Deletes) Track(keys channel.Keys) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys = set.New(keys...)
	d.drop(d.keys)
}

// keep drops the deletes of the channels that have no copy to delete from.
func (d *Deletes) keep(copied set.Set[channel.Key]) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drop(copied)
}

// drop drops the deletes of every channel not in keys. d.mu must be held.
func (d *Deletes) drop(keys set.Set[channel.Key]) {
	for i := range d.list {
		d.list[i].Channels = slices.DeleteFunc(
			slices.Clone(d.list[i].Channels),
			func(key channel.Key) bool { return !keys.Contains(key) },
		)
	}
	d.list = slices.DeleteFunc(
		d.list, func(del Delete) bool { return len(del.Channels) == 0 },
	)
}

// Add adds a delete of the samples of the channel with key in tr, and reports whether
// the channel is tracked. A delete with the times of the last one joins it.
func (d *Deletes) Add(key channel.Key, tr telem.TimeRange) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.keys.Contains(key) {
		return false
	}
	if last := len(d.list) - 1; last >= 0 && d.list[last].TimeRange == tr {
		if !slices.Contains(d.list[last].Channels, key) {
			d.list[last].Channels = append(d.list[last].Channels, key)
		}
	} else {
		d.list = append(d.list, Delete{Channels: channel.Keys{key}, TimeRange: tr})
	}
	d.count++
	d.signal()
	return true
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

// Count returns how many times Add took a delete, once for each channel, with the
// deletes that the other Core made since.
func (d *Deletes) Count() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.count
}

// All returns the deletes, oldest first.
func (d *Deletes) All() []Delete {
	d.mu.Lock()
	defer d.mu.Unlock()
	all := slices.Clone(d.list)
	for i := range all {
		all[i].Channels = slices.Clone(all[i].Channels)
	}
	return all
}

// first returns the part for keys of the oldest delete that has one, and false when
// there is none.
func (d *Deletes) first(keys channel.Keys) (Delete, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, del := range d.list {
		if own := lo.Intersect(del.Channels, keys); len(own) > 0 {
			return Delete{Channels: own, TimeRange: del.TimeRange}, true
		}
	}
	return Delete{}, false
}

// made drops made from the deletes. A channel that joined it since first stays.
func (d *Deletes) made(made Delete) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.list {
		if d.list[i].TimeRange != made.TimeRange {
			continue
		}
		for _, key := range made.Channels {
			if at := slices.Index(d.list[i].Channels, key); at >= 0 {
				d.list[i].Channels = slices.Delete(d.list[i].Channels, at, at+1)
			}
		}
		if len(d.list[i].Channels) == 0 {
			d.list = slices.Delete(d.list, i, i+1)
		}
		return
	}
}
