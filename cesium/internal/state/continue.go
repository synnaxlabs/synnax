// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ErrClockTaken asks the caller to pick again when a clock can no longer continue.
var ErrClockTaken = errors.New("clock can no longer continue")

type pickRequest struct {
	groups [][]uint32
	taken  []uint32
	start  telem.TimeStamp
	idle   bool
	clocks []uint32
	done   chan error
}

func (r *pickRequest) fail(err error) { r.done <- err }

// PickClocks selects a clock per group in one view, or zero for a group that needs a
// lease. Include explicit clocks and skipped directories in taken. For an idle writer,
// pass the open time as start and set idle: its first stamp can come before the open
// time, so it continues only a clock whose last stamp is a stamp of a key of the group.
// Use Continuing at open because a pick holds no claim.
func (s *State) PickClocks(
	ctx context.Context,
	groups [][]uint32,
	taken []uint32,
	start telem.TimeStamp,
	idle bool,
) ([]uint32, error) {
	r := &pickRequest{
		groups: groups,
		taken:  taken,
		start:  start,
		idle:   idle,
		done:   make(chan error, 1),
	}
	if err := waitFor(ctx, s, r, r.done); err != nil {
		return nil, err
	}
	return r.clocks, nil
}

type candidate struct {
	group int
	clock uint32
	votes int
	last  telem.TimeStamp
}

func (r *pickRequest) run(s *State) {
	taken := set.New(r.taken...)
	var choices []candidate
	for i, group := range r.groups {
		keys := set.New(group...)
		votes := make(map[uint32]int)
		for key := range keys {
			clock, _ := s.core.candidate(key)
			if clock != 0 && !keys.Contains(clock) && !taken.Contains(clock) {
				votes[clock]++
			}
		}
		for clock, n := range votes {
			if s.core.canContinue(clock, r.start) &&
				(!r.idle || s.core.endsWithKeys(clock, group)) {
				choices = append(choices, candidate{
					group: i,
					clock: clock,
					votes: n,
					last:  s.core.channels[clock].visSpan.last,
				})
			}
		}
	}

	// Taking one group and its clock leaves every other pair's vote count unchanged.
	slices.SortFunc(choices, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(b.votes, a.votes), cmp.Compare(a.group, b.group),
			cmp.Compare(b.last, a.last), cmp.Compare(a.clock, b.clock))
	})
	r.clocks = make([]uint32, len(r.groups))
	for _, c := range choices {
		if r.clocks[c.group] == 0 && !taken.Contains(c.clock) {
			r.clocks[c.group] = c.clock
			taken.Add(c.clock)
		}
	}
	r.done <- nil
}

// candidate returns the clock that key offers to a pick, and the last stamp of key
// under that clock.
func (c *core) candidate(key uint32) (uint32, telem.TimeStamp) {
	ch := c.channels[key]
	if ch == nil {
		return 0, 0
	}
	clock, ok := ch.pub.Load().NewestClock()
	if !ok || !c.clockHeld(clock) {
		return clock, ch.visSpan.last
	}
	var newest *segEntry
	for _, seg := range ch.open {
		if (newest == nil || seg.visSpan.last >= newest.visSpan.last) &&
			!c.clockHeld(seg.vis.Clock) {
			newest = seg
		}
	}
	if newest == nil {
		return 0, 0
	}
	return newest.vis.Clock, newest.visSpan.last
}

// endsWithKeys reports whether the last stamp of clock is a stamp of one of keys, other
// than clock, that offer clock. Clock then holds no stamp after the samples of keys.
func (c *core) endsWithKeys(clock uint32, keys []uint32) bool {
	ch := c.channels[clock]
	if ch == nil {
		return false
	}
	for _, key := range keys {
		if key == clock {
			continue
		}
		if offered, last := c.candidate(key); offered == clock &&
			last >= ch.visSpan.last {
			return true
		}
	}
	return false
}

func (c *core) clockHeld(clock uint32) bool {
	if ch := c.channels[clock]; ch != nil {
		for _, claim := range ch.claims {
			if claim.w != nil && !claim.pinned {
				return true
			}
		}
	}
	return false
}

func (c *core) canContinue(clock uint32, start telem.TimeStamp) bool {
	ch := c.channels[clock]
	return ch != nil && len(ch.segs) > 0 && ch.visSpan.last < start &&
		!c.intents.Contains(clock) && !c.clockHeld(clock)
}
