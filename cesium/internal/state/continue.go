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

// ErrClockTaken asks the caller to pick again when a clock can no longer continue, or
// when the parts or kills of a key changed after the caller read its offers.
var ErrClockTaken = errors.New("clock can no longer continue")

// Offer is the record of a key in parts whose pointer ends last. A pick reads its clock
// as the clock that the key offers, unless a segment of the key in the state ends
// later. Parts and Kills are those of the published Channel of the key that the record
// comes from, and a change of either drops the offer. An Offer with a zero Clock offers
// no clock and only holds the Parts and Kills that the caller saw.
type Offer struct {
	Key   uint32
	Clock uint32
	Last  telem.TimeStamp
	Parts []Part
	Kills []Kill
}

// PickClocks selects a clock per group in one view, or zero for a group that needs a
// lease. Include explicit clocks and skipped directories in taken. For an idle writer,
// pass the open time as start and set idle: its first stamp can come before the open
// time, so it continues only a clock whose last stamp is a stamp of a key of the group.
// Pass an offer for each key with parts, in rising order of key. It returns
// ErrClockTaken when the parts or kills of a key are no longer those of its offer. Use
// Continuing at open, with the same offers, because a pick holds no claim.
func (s *State) PickClocks(
	ctx context.Context,
	groups [][]uint32,
	taken []uint32,
	offers []Offer,
	start telem.TimeStamp,
	idle bool,
) ([]uint32, error) {
	var clocks []uint32
	done := make(chan error, 1)
	err := waitFor(ctx, s, &askRequest{done: done, f: func() (err error) {
		clocks, err = s.core.pickClocks(groups, taken, offers, start, idle)
		return err
	}}, done)
	return clocks, err
}

type candidate struct {
	group int
	clock uint32
	votes int
	last  telem.TimeStamp
}

// pickClocks picks as State.PickClocks does, in one step of the owner.
func (c *core) pickClocks(
	groups [][]uint32,
	taken []uint32,
	offers []Offer,
	start telem.TimeStamp,
	idle bool,
) ([]uint32, error) {
	for _, group := range groups {
		if slices.ContainsFunc(group, func(key uint32) bool {
			return c.staleOffers(key, offers)
		}) {
			return nil, errors.Wrap(
				ErrClockTaken,
				"the parts of a key changed after its offers",
			)
		}
	}
	used := set.New(taken...)
	var choices []candidate
	for i, group := range groups {
		keys := set.New(group...)
		votes := make(map[uint32]int)
		for key := range keys {
			clock, _ := c.candidate(key, offers)
			if clock != 0 && !keys.Contains(clock) && !used.Contains(clock) {
				votes[clock]++
			}
		}
		for clock, n := range votes {
			if c.canContinue(clock, start) &&
				(!idle || c.endsWithKeys(clock, group, offers)) {
				choices = append(choices, candidate{
					group: i,
					clock: clock,
					votes: n,
					last:  c.channels[clock].last(),
				})
			}
		}
	}

	// Taking one group and its clock leaves every other pair's vote count unchanged.
	slices.SortFunc(choices, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(b.votes, a.votes), cmp.Compare(a.group, b.group),
			cmp.Compare(b.last, a.last), cmp.Compare(a.clock, b.clock))
	})
	clocks := make([]uint32, len(groups))
	for _, choice := range choices {
		if clocks[choice.group] == 0 && !used.Contains(choice.clock) {
			clocks[choice.group] = choice.clock
			used.Add(choice.clock)
		}
	}
	return clocks, nil
}

// candidate returns the clock that key offers to a pick, and the last stamp of key
// under that clock.
func (c *core) candidate(key uint32, offers []Offer) (uint32, telem.TimeStamp) {
	ch := c.channels[key]
	if ch == nil {
		return 0, 0
	}
	clock, ok := ch.pub.Load().NewestClock()
	last := ch.visSpan.last
	if o, found := ch.offer(offers); found && o.Clock != 0 && (!ok || last < o.Last) {
		clock, ok, last = o.Clock, true, o.Last
	}
	if !ok || !c.clockHeld(clock) {
		return clock, last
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
func (c *core) endsWithKeys(clock uint32, keys []uint32, offers []Offer) bool {
	ch := c.channels[clock]
	if ch == nil {
		return false
	}
	for _, key := range keys {
		if key == clock {
			continue
		}
		if offered, last := c.candidate(key, offers); offered == clock &&
			last >= ch.last() {
			return true
		}
	}
	return false
}

func (c *core) clockHeld(clock uint32) bool {
	ch := c.channels[clock]
	return ch != nil && slices.ContainsFunc(ch.claims, func(cl *claim) bool {
		return cl.w != nil && !cl.pinned
	})
}

func (c *core) canContinue(clock uint32, start telem.TimeStamp) bool {
	ch := c.channels[clock]
	return ch != nil && (len(ch.segs) > 0 || ch.next.Oldest != 0) &&
		ch.last() < start &&
		!c.intents.Contains(clock) &&
		!c.clockHeld(clock)
}

// staleOffers reports whether the parts or kills of key changed after the caller read
// offers: a key with parts needs an offer, and the offer needs the key's parts and
// kills. A head that takes a segment of key into a part after the read would otherwise
// leave the pick with neither the segment nor an offer of its clock.
func (c *core) staleOffers(key uint32, offers []Offer) bool {
	ch := c.channels[key]
	i, found := slices.BinarySearchFunc(
		offers,
		key,
		func(o Offer, key uint32) int { return cmp.Compare(o.Key, key) },
	)
	if !found {
		return ch != nil && ch.next.Oldest != 0
	}
	return ch == nil || !same(offers[i].Parts, ch.next.Parts) ||
		!same(offers[i].Kills, ch.next.Kills)
}

// offer returns the offer of offers for c, when its parts and kills are still those of
// c.
func (c *keyEntry) offer(offers []Offer) (Offer, bool) {
	i, found := slices.BinarySearchFunc(
		offers,
		c.next.Key,
		func(o Offer, key uint32) int { return cmp.Compare(o.Key, key) },
	)
	if !found || !same(offers[i].Parts, c.next.Parts) ||
		!same(offers[i].Kills, c.next.Kills) {
		return Offer{}, false
	}
	return offers[i], true
}
