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
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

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
	// doubted is the last commit that changed a policy.
	doubted uint64
	// undecided holds the deletes from while policies was not valid or in doubt, oldest
	// first. The other Core keeps them until a Set decides.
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
	// from is the last commit before the delete that changed a policy, and until the
	// first one after it, or zero.
	from, until uint64
}

// New returns a Coverage that tracks no channel and puts what is lost in deletes.
func New(deletes *engine.Deletes) *Coverage {
	return &Coverage{
		deletes: deletes,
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

// Doubt notes that the commit with number seq changed a policy. Until a Set that read
// this commit, the other Core keeps what is deleted here: it can still be deleted there
// later, and what is deleted there cannot come back. That Set then decides, unless
// another commit changed a policy before it read them: no Set saw the policies of the
// delete then, so the other Core keeps the samples.
func (c *Coverage) Doubt(seq uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.doubted = max(c.doubted, seq)
	fmt.Println("TRACE", time.Now().Format("05.000"), "doubt", seq, len(c.undecided))
	for i, u := range c.undecided {
		if u.from < seq && (u.until == 0 || seq < u.until) {
			c.undecided[i].until = seq
		}
	}
}

// Set makes p the policies, and lets each delete cross that waited for them, where they
// allow that. It returns true when one does. It ignores a snapshot older than that of
// an
// earlier Set.
func (c *Coverage) Set(p Policies) (crosses bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isRead && p.Seq < c.policies.Seq {
		return false
	}
	c.policies, c.isRead = p, true
	fmt.Println(
		"TRACE",
		time.Now().Format("05.000"),
		"set",
		p.Seq,
		p.Covered,
		p.KeepsDeleted,
		fmt.Sprintf("%+v", c.undecided),
	)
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
// the channel at end. crosses is false when the other Core keeps them in any case. It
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
		if !c.isRead || c.policies.Seq < c.doubted {
			c.undecided = append(c.undecided, undecided{
				channel: key, timeRange: tr, end: end, from: c.doubted,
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
