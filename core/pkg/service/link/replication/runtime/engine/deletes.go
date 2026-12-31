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

// Delete is samples that left this Core. The other Core deletes them too, unless Kept
// is true.
type Delete struct {
	// Channels are the channels here that lost the samples.
	Channels []channel.Key
	// TimeRange holds each sample that the delete removed.
	TimeRange telem.TimeRange
	// Kept is true when the other Core keeps the samples. An Engine then only looks
	// again for what this Core stores after the delete.
	Kept bool
}

// Deletes holds the deletes that no Engine has handled yet. It outlives an Engine, so
// that the other Core also makes those from the time in between. It is safe for
// concurrent use.
type Deletes struct {
	mu   sync.Mutex
	keys set.Set[channel.Key]
	// every is true while every channel is tracked.
	every bool
	list  []Delete
	// byChannel holds what list holds of each channel.
	byChannel map[channel.Key]channelDeletes
	// count is how many times Add took a delete.
	count uint64
	// added holds a value after an Add that no Engine has seen.
	added chan struct{}
}

// channelDeletes is the deletes of a channel.
type channelDeletes struct {
	// count is how many there are.
	count int
	// end is the lowest end that Add got with them.
	end telem.TimeStamp
}

// NewDeletes returns Deletes that hold nothing and track no channel.
func NewDeletes() *Deletes {
	return &Deletes{
		byChannel: make(map[channel.Key]channelDeletes),
		added:     make(chan struct{}, 1),
	}
}

// Track sets the channels whose deletes the other Core makes. It drops the deletes of
// every other channel.
func (d *Deletes) Track(keys channel.Keys) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys, d.every = set.New(keys...), false
	d.drop(func(key channel.Key) bool { return !d.keys.Contains(key) })
}

// TrackAll tracks every channel until the next Track.
func (d *Deletes) TrackAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.every = true
}

// lack drops the deletes of the channels in keys, which have no copy to delete from.
func (d *Deletes) lack(keys set.Set[channel.Key]) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drop(keys.Contains)
}

// drop drops the deletes of every channel that ends accepts. d.mu must be held.
func (d *Deletes) drop(ends func(channel.Key) bool) {
	for i := range d.list {
		d.list[i].Channels = slices.DeleteFunc(
			slices.Clone(d.list[i].Channels), func(key channel.Key) bool {
				if !ends(key) {
					return false
				}
				d.forget(key)
				return true
			},
		)
	}
	d.clean()
}

// forget takes one delete of the channel with key out of byChannel. d.mu must be held.
func (d *Deletes) forget(key channel.Key) {
	own := d.byChannel[key]
	if own.count--; own.count > 0 {
		d.byChannel[key] = own
	} else {
		delete(d.byChannel, key)
	}
}

// clean drops each delete with no channels. d.mu must be held.
func (d *Deletes) clean() {
	d.list = slices.DeleteFunc(
		d.list, func(del Delete) bool { return len(del.Channels) == 0 },
	)
}

// Add adds a delete of the samples of the channel with key in tr, and reports whether
// the channel is tracked. A delete with the times of the last one joins it.
//
// end is the End of the channel right after the delete. This Core reports no sample
// from end on as late, so the position of the channel must go back to it. For a
// position that did so before, end is telem.TimeStampMax.
func (d *Deletes) Add(key channel.Key, tr telem.TimeRange, end telem.TimeStamp) bool {
	return d.add(key, tr, end, false)
}

// AddKept adds samples of the channel with key in tr that this Core has no more, and
// that the other Core keeps. It does the rest as Add does. The value of a group that
// lost only some of its samples stays there too, since it was made from all of them.
func (d *Deletes) AddKept(
	key channel.Key,
	tr telem.TimeRange,
	end telem.TimeStamp,
) bool {
	return d.add(key, tr, end, true)
}

func (d *Deletes) add(
	key channel.Key,
	tr telem.TimeRange,
	end telem.TimeStamp,
	kept bool,
) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.every && !d.keys.Contains(key) {
		return false
	}
	own := d.byChannel[key]
	if own.count == 0 || end < own.end {
		own.end = end
	}
	if last := len(d.list) - 1; last < 0 || d.list[last].TimeRange != tr ||
		d.list[last].Kept != kept {
		d.list = append(d.list, Delete{
			Channels: channel.Keys{key}, TimeRange: tr, Kept: kept,
		})
		own.count++
	} else if !slices.Contains(d.list[last].Channels, key) {
		d.list[last].Channels = append(d.list[last].Channels, key)
		own.count++
	}
	d.byChannel[key] = own
	if !kept {
		d.count++
	}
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
	return lo.MapValues(
		d.byChannel,
		func(own channelDeletes, _ channel.Key) telem.TimeStamp { return own.end },
	)
}

// back returns the position of the channel with key once its deletes are made, which is
// pos or an earlier one.
func (d *Deletes) back(key channel.Key, pos telem.TimeStamp) telem.TimeStamp {
	d.mu.Lock()
	defer d.mu.Unlock()
	if own, ok := d.byChannel[key]; ok {
		return min(pos, own.end)
	}
	return pos
}

// first returns the oldest delete of a channel that owns accepts, with only such
// channels, and false when there is none.
func (d *Deletes) first(owns func(channel.Key) bool) (Delete, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, del := range d.list {
		if own := lo.Filter(del.Channels, func(key channel.Key, _ int) bool {
			return owns(key)
		}); len(own) > 0 {
			return Delete{
				Channels: own, TimeRange: del.TimeRange, Kept: del.Kept,
			}, true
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
		if d.list[i].TimeRange != made.TimeRange || d.list[i].Kept != made.Kept {
			continue
		}
		// A channel of made can also be in a later delete with the same times.
		d.list[i].Channels = slices.DeleteFunc(
			d.list[i].Channels, func(key channel.Key) bool {
				if !left.Contains(key) {
					return false
				}
				left.Remove(key)
				d.forget(key)
				return true
			},
		)
	}
	d.clean()
}
