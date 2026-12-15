// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"context"
	"sync/atomic"

	"github.com/synnaxlabs/x/telem"
)

// Group makes commits of several Writers visible to readers in one step. A commit in a
// Group takes effect at once for writers, conflict checks, and persists, but readers
// see each domain as it was before the commit until Publish or Reveal. Readers see a
// commit only once they see each earlier commit to its domain, so a commit can also
// wait for another Group, whose Publish then reports its history change. Only one
// goroutine at a time may commit in a Group, publish it, or reveal it.
type Group struct {
	// published counts the calls to Reveal, which Publish makes. Readers load it.
	published atomic.Uint64
	// commits holds the domains of the commits since the last Publish or Reveal.
	commits []stagedDomain
	// revealed holds the history changes of the commits that Reveal made visible, for
	// the next Publish to report.
	revealed []revealedChange
}

// revealedChange is a history change of a domain of idx that readers see, and that
// waits for the next Publish to report it.
type revealedChange struct {
	idx    *index
	change historyChange
}

// stagedDomain is a domain that a commit in a Group changed.
type stagedDomain struct {
	idx   *index
	start telem.TimeStamp
}

// Publish makes the commits in the Group since the last Publish visible to readers,
// then reports the history changes of the commits that it and each Reveal since made
// visible.
func (g *Group) Publish() {
	g.Reveal()
	for i, r := range g.revealed {
		r.idx.report(r.change)
		g.revealed[i] = revealedChange{}
	}
	g.revealed = g.revealed[:0]
}

// Reveal makes the commits in the Group since the last Publish or Reveal visible to
// readers, as Publish does, but holds their history changes until the next Publish. A
// caller that holds a lock that a history handler may need reveals under the lock, and
// publishes once it releases the lock.
func (g *Group) Reveal() {
	g.published.Add(1)
	for i, d := range g.commits {
		if change := d.idx.revealPublished(d.start); change.ctx != nil {
			g.revealed = append(g.revealed, revealedChange{idx: d.idx, change: change})
		}
		g.commits[i] = stagedDomain{}
	}
	g.commits = g.commits[:0]
}

// historyChange is a history change that waits until readers see its commit. One with
// a nil ctx holds no change.
type historyChange struct {
	// ctx is the context of the last commit of the change.
	ctx context.Context
	tr  telem.TimeRange
}

// then returns the change that covers c and next, which follows c.
func (c historyChange) then(next historyChange) historyChange {
	if c.ctx == nil {
		return next
	}
	if next.ctx == nil {
		return c
	}
	return historyChange{
		ctx: next.ctx,
		tr:  min(c.tr.Start, next.tr.Start).Range(max(c.tr.End, next.tr.End)),
	}
}

// staged is what readers see of a domain that commits in Groups changed, until each
// Group reveals its commit. Readers see a commit only once they see every earlier one.
type staged struct {
	start telem.TimeStamp
	// inserted is true when readers see no domain. Otherwise they see the domain with
	// end and size, unless they see a commit.
	inserted bool
	end      telem.TimeStamp
	size     uint32
	// commits holds the commits to the domain that readers do not see yet, oldest
	// first.
	commits []stagedCommit
}

// seen returns the count of commits of s that readers see.
func (s staged) seen() int {
	n := 0
	for n < len(s.commits) && s.commits[n].visible() {
		n++
	}
	return n
}

// stagedCommit is a commit in a Group to a staged domain.
type stagedCommit struct {
	group *Group
	// publish is the count of reveals of group that makes the commit visible.
	publish uint64
	// end and size are those of the domain after the commit.
	end  telem.TimeStamp
	size uint32
	// change is the history change to report once readers see the commit.
	change historyChange
}

func (c stagedCommit) visible() bool { return c.group.published.Load() >= c.publish }
