// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
)

// Flight is the running write of one writer. A write marks each gate it reads control
// of, and its marks end with the write. A transfer that takes control from a marked
// gate makes the gate stale, and the later writes of the gate's channel wait until the
// write ends or drops the gate. A writer runs one write at a time, and only the writer
// calls the exported methods of its Flight.
type Flight struct {
	// epoch numbers the running write. A gate is marked when its mark equals epoch.
	epoch uint64
	// state holds epoch shifted left by one, with the low bit set while stale holds a
	// gate. A transfer reads the epoch of the running write from it.
	state atomic.Uint64
	// mu guards stale, and staleAt and ended of the gates in it. No one waits while
	// holding mu.
	mu sync.Mutex
	// stale holds the marked gates that lost control during the running write.
	stale []*Gate
	// dropping holds the gates that Drop takes out of stale, until it clears their
	// marks.
	dropping []*Gate
	barriers []*barrier
	// lost gets a signal, without blocking, when a gate of the flight goes stale.
	lost chan struct{}
}

// NewFlight returns a flight with no running write.
func NewFlight() *Flight {
	f := &Flight{epoch: 1, lost: make(chan struct{}, 1)}
	f.state.Store(f.epoch << 1)
	return f
}

// add adds b, the barrier of a channel that the running write marked a gate of.
func (f *Flight) add(b *barrier) {
	if !slices.Contains(f.barriers, b) {
		f.barriers = append(f.barriers, b)
	}
}

// marks reports whether g carries a mark of the running write of f. The caller holds a
// lock of g's controller.
func (f *Flight) marks(g *Gate) bool { return g.mark == f.state.Load()>>1 }

// markStale makes g, which lost control while marked, stale, and returns the channel
// that closes when the write ends or drops g. It returns false when the write already
// ended or g is stale already. It sets the stale bit and adds g to stale in one hold of
// mu, so an End that sees the bit finds g. The caller holds the write lock of g's
// controller.
func (f *Flight) markStale(g *Gate) (chan struct{}, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if g.staleAt == g.mark {
		return nil, false
	}
	for {
		st := f.state.Load()
		if st>>1 != g.mark {
			return nil, false
		}
		if st&1 != 0 || f.state.CompareAndSwap(st, st|1) {
			break
		}
	}
	g.staleAt, g.ended = g.mark, make(chan struct{})
	f.stale = append(f.stale, g)
	select {
	case f.lost <- struct{}{}:
	default:
	}
	return g.ended, true
}

// Pending returns a channel that closes when one of the writes that f waits for ends,
// or nil once all of them have ended.
func (f *Flight) Pending() <-chan struct{} {
	for _, b := range f.barriers {
		if ch := b.pending(); ch != nil {
			return ch
		}
	}
	return nil
}

// Lost returns a channel that receives when a gate of f goes stale.
func (f *Flight) Lost() <-chan struct{} { return f.lost }

// Drop ends the marks of the stale gates of f whose channel keep does not report, so
// that no write waits for them, and appends the channel of each to keys. The gates that
// keep reports stay stale until the write ends. Drop calls keep while it holds a lock
// of f.
func (f *Flight) Drop(keys []channel.Key, keep func(channel.Key) bool) []channel.Key {
	f.mu.Lock()
	kept := f.stale[:0]
	for _, g := range f.stale {
		key := g.controller.key
		if keep(key) {
			kept = append(kept, g)
			continue
		}
		g.staleAt = 0
		close(g.ended)
		f.dropping = append(f.dropping, g)
		keys = append(keys, key)
	}
	clear(f.stale[len(kept):])
	f.stale = kept
	if len(kept) == 0 {
		f.state.And(^uint64(1))
	}
	f.mu.Unlock()
	for _, g := range f.dropping {
		g.controller.mu.RLock()
		g.mark = 0
		g.controller.mu.RUnlock()
	}
	clear(f.dropping)
	f.dropping = f.dropping[:0]
	return keys
}

// End ends the running write of f, so that no write waits for it.
func (f *Flight) End() {
	f.epoch++
	if f.state.Swap(f.epoch<<1)&1 != 0 {
		f.mu.Lock()
		for _, g := range f.stale {
			close(g.ended)
		}
		clear(f.stale)
		f.stale = f.stale[:0]
		f.mu.Unlock()
	}
	clear(f.barriers)
	f.barriers = f.barriers[:0]
	select {
	case <-f.lost:
	default:
	}
}

// barrier holds the writes that lost control of a channel while in flight. A write that
// marks a gate of the channel after the loss waits for them, so the writes of a channel
// land in the order of its control. A barrier does not change once made.
type barrier struct {
	ended []chan struct{}
}

// pending returns the channel of a write of b that has not ended, or nil.
func (b *barrier) pending() chan struct{} {
	for _, ch := range b.ended {
		select {
		case <-ch:
		default:
			return ch
		}
	}
	return nil
}

// extend returns a barrier of b's writes that have not ended and of ended, or nil when
// there are none.
func (b *barrier) extend(ended []chan struct{}) *barrier {
	if b != nil {
		for _, ch := range b.ended {
			select {
			case <-ch:
			default:
				ended = append(ended, ch)
			}
		}
	}
	if len(ended) == 0 {
		return nil
	}
	return &barrier{ended: ended}
}
