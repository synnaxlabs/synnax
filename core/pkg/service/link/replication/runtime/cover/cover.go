// Copyright 2026 Synnax Labs, Inc.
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

// Coverage puts the samples that leave this Core in the deletes of an engine. A delete
// goes to the other Core only when the policies allow that at the moment it happens:
// one
// covers the channel, and the other Core does not keep what is deleted here. A writer
// and a commit wait for a Coverage, so none of its methods does I/O. It is safe for
// concurrent use.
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
	// ends holds the lowest end that each channel, which no engine copies and no
	// policy covers, had after a loss.
	ends map[channel.Key]telem.TimeStamp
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
}

// Doubt notes that the commit with number seq changed a policy. Until a Set that read
// this commit, the other Core keeps what is deleted here: it can still be deleted there
// later, and what is deleted there cannot come back.
func (c *Coverage) Doubt(seq uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.doubted = max(c.doubted, seq)
}

// Set makes p the policies. It ignores a snapshot older than that of an earlier Set.
func (c *Coverage) Set(p Policies) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isRead && p.Seq < c.policies.Seq {
		return
	}
	c.policies, c.isRead = p, true
}

// Forget drops the policies. Until the next Set, which can be of another link, no
// channel is covered.
func (c *Coverage) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policies, c.isRead = Policies{}, false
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
	covers := c.policies.Covered.Contains(key)
	isCurrent := c.isRead && c.doubted <= c.policies.Seq
	switch {
	case covers && crosses && isCurrent && !c.policies.KeepsDeleted:
		return c.deletes.Add(key, tr, end)
	case covers || c.copying.Contains(key):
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
