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
	// which could bring back what the delete removes.
	parts sync.Mutex
	// deleting closes when a delete waits for parts, which ends the part early. parts
	// guards it.
	deleting chan struct{}
}

func newPlain(copies map[channel.Key]writer.Copy) *plain {
	return &plain{
		copies:   copies,
		keys:     slices.Sorted(maps.Keys(copies)),
		holds:    make(map[channel.Key]writer.Hold, len(copies)),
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
		if h, ok := p.holds[key]; ok && h.Next < end {
			return true
		}
	}
	return false
}

// free returns the times still to send of each of spans that the live writer does not
// hold, and notes the others as waiting.
func (p *plain) free(spans []*span) [][]telem.TimeRange {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waiting = make(map[channel.Key]telem.TimeStamp)
	free := make([][]telem.TimeRange, len(spans))
	for i, sp := range spans {
		held := telem.TimeStampMax
		if h, ok := p.holds[sp.Channel]; ok {
			held = h.From
		}
		free[i] = within(sp.ranges, telem.TimeRange{End: held})
		if n := len(sp.ranges); n > 0 && sp.ranges[n-1].End > held {
			end := sp.ranges[n-1].End
			p.waiting[sp.Channel] = max(p.waiting[sp.Channel], end)
		}
	}
	return free
}
