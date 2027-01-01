// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cover tells which deletes on this Core go to another Core.
package cover

import (
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Policies is what the policies of a link say of deletes, as one snapshot holds it.
type Policies struct {
	// Seq is the number of the commit of the snapshot.
	Seq uint64
	// Covered holds the channels that a policy covers.
	Covered set.Set[channel.Key]
	// KeepsDeleted is true when the other Core keeps what a person deletes here.
	KeepsDeleted bool
}

// crosses reports whether p lets a delete of the channel with key cross.
func (p Policies) crosses(key channel.Key) bool {
	return !p.KeepsDeleted && p.Covered.Contains(key)
}

// Commits is what a Coverage knows of the commits that came before it. The zero value
// knows none.
type Commits struct {
	// delivered is the last commit.
	delivered uint64
	// changed is the last commit that can have changed which deletes the policies let
	// cross.
	changed uint64
}

// Deliver notes the commit with number seq, as Coverage.Deliver does.
func (c *Commits) Deliver(seq uint64, changes bool) {
	c.delivered = max(c.delivered, seq)
	if changes {
		c.changed = max(c.changed, seq)
	}
}

// Coverage puts the samples that leave this Core in the deletes of an engine. A delete
// goes to the other Core only when the policies allow that at the moment it happens:
// one covers the channel, and the other Core does not keep what is deleted here. A
// writer and a commit wait for a Coverage, so none of its methods does I/O. It is safe
// for concurrent use.
type Coverage struct {
	deletes *engine.Deletes
	mu      sync.Mutex
	// tracked holds the channels that the other Core got a copy of.
	tracked set.Set[channel.Key]
	// copying holds the channels that an engine copies now.
	copying set.Set[channel.Key]
	// policies holds what the last Set read, and is valid only while isRead is true.
	policies Policies
	isRead   bool
	// commits holds the last change. Until a Set reads it, policies is in doubt.
	commits Commits
	// undecided holds the deletes from while policies was not valid or in doubt, oldest
	// first. The other Core keeps them until decide runs.
	undecided []undecided
	// ends holds the lowest end that each channel, which no engine copies and no
	// policy covers, had after a loss.
	ends map[channel.Key]telem.TimeStamp
}

// undecided is a delete by a person whose policies the Coverage had not read.
type undecided struct {
	channel   channel.Key
	timeRange telem.TimeRange
	end       telem.TimeStamp
	// from is the last change before the delete, and until the first one after it, or
	// zero.
	from, until uint64
}

// New returns a Coverage that tracks no channel and puts what is lost in deletes.
// commits must hold each commit that Deliver does not get.
func New(deletes *engine.Deletes, commits Commits) *Coverage {
	return &Coverage{
		deletes: deletes,
		commits: Commits{delivered: commits.delivered},
		tracked: make(set.Set[channel.Key]),
		copying: make(set.Set[channel.Key]),
		ends:    make(map[channel.Key]telem.TimeStamp),
	}
}

// Track makes keys the channels that the other Core got a copy of. The caller must
// track the same ones in the deletes. Lose ignores every other channel.
func (c *Coverage) Track(keys channel.Keys) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tracked = set.New(keys...)
	maps.DeleteFunc(c.ends, func(key channel.Key, _ telem.TimeStamp) bool {
		return !c.tracked.Contains(key)
	})
	c.undecided = slices.DeleteFunc(c.undecided, func(u undecided) bool {
		return !c.tracked.Contains(u.channel)
	})
}

// Deliver notes the commit with number seq. changes is true when it can change which
// deletes the policies let cross. Commits come in order, and a commit that is left out
// must be older than any delete that Lose gets. After a change, the other Core keeps
// what is deleted here until a Set that read the commit: it can still be deleted there
// later, and what is deleted there cannot come back. Such a delete then crosses where
// that Set allows it, unless the Set also read a later change, since no Set saw the
// policies of the delete then. Deliver returns true when a delete that waited now
// crosses.
func (c *Coverage) Deliver(seq uint64, changes bool) (crosses bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.commits.Deliver(seq, changes)
	if changes {
		for i, u := range c.undecided {
			if u.from < seq && (u.until == 0 || seq < u.until) {
				c.undecided[i].until = seq
			}
		}
	}
	return c.decide()
}

// Set makes p the policies. Once the commits that p read are delivered, each delete
// that waited for them crosses where they allow that. Set returns true when one does
// now. It ignores a snapshot older than that of an earlier Set.
func (c *Coverage) Set(p Policies) (crosses bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isRead && p.Seq < c.policies.Seq {
		return false
	}
	c.policies, c.isRead = p, true
	return c.decide()
}

// decide lets each delete that waited for the policies cross, or stay there for good.
// A snapshot reads a commit before its delivery, so until then a change after a delete
// can hide in the policies. c.mu must be held.
func (c *Coverage) decide() (crosses bool) {
	p := c.policies
	if len(c.undecided) == 0 || !c.isRead || c.commits.delivered < p.Seq ||
		p.Seq < c.undecided[0].from {
		return false
	}
	waiting := c.undecided
	c.undecided = nil
	for _, u := range waiting {
		if p.Seq < u.from {
			c.undecided = append(c.undecided, u)
			continue
		}
		wasInForce := u.until == 0 || p.Seq < u.until
		if wasInForce && p.crosses(u.channel) &&
			c.deletes.Add(u.channel, u.timeRange, u.end) {
			crosses = true
		}
	}
	return crosses
}

// Forget drops the policies. Until the next Set, which can be of another link, no
// channel is covered.
func (c *Coverage) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policies, c.isRead, c.undecided = Policies{}, false, nil
}

// StartCopy notes that an engine copies the channels of copying from now on, so that
// each loss of theirs goes to the deletes. It returns what TakeEnds returns, which the
// positions of the engine must hold.
func (c *Coverage) StartCopy(
	copying set.Set[channel.Key],
) map[channel.Key]telem.TimeStamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.copying = copying
	return c.takeEnds()
}

// StopCopy notes that no engine copies any more.
func (c *Coverage) StopCopy() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.copying = make(set.Set[channel.Key])
}

// Lose notes that the samples of the channel with key in tr left this Core, which ends
// the channel at end. crosses is false when the other Core keeps them in any case.
// While the policies are in doubt, the other Core keeps them until they are read. Lose
// returns false when the other Core got no copy of the channel, and then notes nothing.
func (c *Coverage) Lose(
	key channel.Key,
	tr telem.TimeRange,
	end telem.TimeStamp,
	crosses bool,
) (noted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.tracked.Contains(key) {
		return false
	}
	if crosses {
		if !c.isRead || c.policies.Seq < c.commits.changed {
			c.undecided = append(c.undecided, undecided{
				channel: key, timeRange: tr, end: end, from: c.commits.changed,
			})
		} else if c.policies.crosses(key) {
			return c.deletes.Add(key, tr, end)
		}
	}
	switch {
	case c.policies.Covered.Contains(key) || c.copying.Contains(key):
		return c.deletes.AddKept(key, tr, end)
	default:
		if held, ok := c.ends[key]; !ok || end < held {
			c.ends[key] = end
		}
		return true
	}
}

// TakeEnds returns the lowest end that each channel, which no engine copied and no
// policy covered, got by a Lose since the last call.
func (c *Coverage) TakeEnds() map[channel.Key]telem.TimeStamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.takeEnds()
}

// takeEnds is TakeEnds with c.mu held.
func (c *Coverage) takeEnds() map[channel.Key]telem.TimeStamp {
	ends := maps.Clone(c.ends)
	clear(c.ends)
	return ends
}
