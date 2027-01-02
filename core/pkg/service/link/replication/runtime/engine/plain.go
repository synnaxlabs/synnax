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

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/telem"
)

// plain holds the copies of samples as they are here, and what the live and the late
// sender of an attempt share.
type plain struct {
	all    map[channel.Key]Copy
	copies map[channel.Key]writer.Copy
	keys   channel.Keys
	// mu guards holds and waiting.
	mu sync.Mutex
	// holds is, for each channel, the time for which the live writer keeps the late
	// spans off the copy. That writer holds none of a channel that is not in holds.
	holds map[channel.Key]writer.Hold
	// waiting is, for each channel, the end of the late spans that holds kept back.
	waiting map[channel.Key]telem.TimeStamp
	// parts keeps a delete out of the time in which a part of a late span goes out,
	// which could bring back what the delete removes. Each part holds it for reading.
	parts sync.RWMutex
	// deleting closes when a delete waits for parts, which ends the part early. parts
	// guards it.
	deleting chan struct{}
}

func newPlain(copies map[channel.Key]Copy) *plain {
	return &plain{
		all:      copies,
		copies:   writersOf(copies),
		keys:     slices.Sorted(maps.Keys(copies)),
		holds:    make(map[channel.Key]writer.Hold, len(copies)),
		waiting:  make(map[channel.Key]telem.TimeStamp),
		deleting: make(chan struct{}),
	}
}

// owns returns whether p has a copy of the channel with key.
func (p *plain) owns(key channel.Key) bool { return lo.HasKey(p.copies, key) }

// hold notes that the live writer keeps the late spans of keys off the time of h.
func (p *plain) hold(keys channel.Keys, h writer.Hold) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		p.holds[key] = h
	}
}

// held returns whether late spans wait for a time that no answer to the live writer
// frees.
func (p *plain) held() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, end := range p.waiting {
		if h, ok := p.holds[key]; ok && p.copies[key].Slot.Start(h.Next) < end {
			return true
		}
	}
	return false
}

// limits returns, for each channel of spans, the time from which on the live writer
// holds its copy, and notes the spans after it as waiting. Late samples of a slot give
// the copy its value again, so a slot that the writer holds a part of waits whole.
func (p *plain) limits(spans []*span) map[channel.Key]telem.TimeStamp {
	p.mu.Lock()
	defer p.mu.Unlock()
	limits := make(map[channel.Key]telem.TimeStamp, len(spans))
	for _, sp := range spans {
		limit := telem.TimeStampMax
		if h, ok := p.holds[sp.Channel]; ok {
			limit = p.copies[sp.Channel].Slot.Start(h.From)
		}
		limits[sp.Channel] = limit
		delete(p.waiting, sp.Channel)
	}
	for _, sp := range spans {
		n := len(sp.ranges)
		if n > 0 && sp.ranges[n-1].End > limits[sp.Channel] {
			end := sp.ranges[n-1].End
			p.waiting[sp.Channel] = max(p.waiting[sp.Channel], end)
		}
	}
	return limits
}
