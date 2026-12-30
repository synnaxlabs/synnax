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
	"context"
	"maps"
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
	// ends holds, for each channel in list, the lowest end that Add got.
	ends map[channel.Key]telem.TimeStamp
	// count is how many times Add took a delete.
	count uint64
	// added holds a value after an Add that no Engine has seen.
	added chan struct{}
}

// NewDeletes returns Deletes that hold nothing and track no channel.
func NewDeletes() *Deletes {
	return &Deletes{
		ends:  make(map[channel.Key]telem.TimeStamp),
		added: make(chan struct{}, 1),
	}
}

// EndAfter returns the end of what this Core stores of the channel with key after a
// delete in tr, or zero when it stores nothing.
func EndAfter(
	ctx context.Context,
	channels *channel.Service,
	key channel.Key,
	tr telem.TimeRange,
) (telem.TimeStamp, error) {
	for _, part := range []telem.TimeRange{
		{Start: tr.End, End: telem.TimeStampMax}, {End: tr.Start},
	} {
		held, err := channels.TimesWithData(ctx, key, part)
		if err != nil {
			return 0, err
		}
		if n := len(held); n > 0 {
			return held[n-1].End, nil
		}
	}
	return 0, nil
}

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
	d.clean()
}

// clean drops each delete with no channels, and the ends of the channels with no
// delete. d.mu must be held.
func (d *Deletes) clean() {
	d.list = slices.DeleteFunc(
		d.list, func(del Delete) bool { return len(del.Channels) == 0 },
	)
	owed := make(set.Set[channel.Key])
	for _, del := range d.list {
		owed.Add(del.Channels...)
	}
	maps.DeleteFunc(d.ends, func(key channel.Key, _ telem.TimeStamp) bool {
		return !owed.Contains(key)
	})
}

// Add adds a delete of the samples of the channel with key in tr, and reports whether
// the channel is tracked. A delete with the times of the last one joins it.
//
// end is what EndAfter returned right after the delete. This Core reports a sample as
// late only while it stores a newer one, so the position of the channel must go back to
// end. For a position that did so before, end is telem.TimeStampMax.
func (d *Deletes) Add(key channel.Key, tr telem.TimeRange, end telem.TimeStamp) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.keys.Contains(key) {
		return false
	}
	if held, ok := d.ends[key]; !ok || end < held {
		d.ends[key] = end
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

// Ends returns, for each channel with a delete, the lowest end that Add got. A caller
// that saves the positions of an Engine must read the deletes first, then the ends, and
// then the positions, which hold the ends of the deletes that the other Core made.
func (d *Deletes) Ends() map[channel.Key]telem.TimeStamp {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.ends)
}

// back returns the position of the channel with key once its deletes are made, which is
// pos or an earlier one.
func (d *Deletes) back(key channel.Key, pos telem.TimeStamp) telem.TimeStamp {
	d.mu.Lock()
	defer d.mu.Unlock()
	if end, ok := d.ends[key]; ok {
		return min(pos, end)
	}
	return pos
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
	left := set.New(made.Channels...)
	for i := range d.list {
		if d.list[i].TimeRange != made.TimeRange {
			continue
		}
		// A channel of made can also be in a later delete with the same times.
		d.list[i].Channels = slices.DeleteFunc(
			d.list[i].Channels, func(key channel.Key) bool {
				if !left.Contains(key) {
					return false
				}
				left.Remove(key)
				return true
			},
		)
	}
	d.clean()
}
