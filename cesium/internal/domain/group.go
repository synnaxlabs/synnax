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
// see each domain as it was before the commit until Publish or Reveal. Only one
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

// Publish makes every commit in the Group since the last Publish visible to readers,
// then reports their history changes, with those of each Reveal since.
func (g *Group) Publish() {
	g.Reveal()
	for i, r := range g.revealed {
		r.idx.report(r.change)
		g.revealed[i] = revealedChange{}
	}
	g.revealed = g.revealed[:0]
}

// Reveal makes every commit in the Group since the last Publish or Reveal visible to
// readers, as Publish does, but holds their history changes until the next Publish. A
// caller that holds a lock that a history handler may need reveals under the lock, and
// publishes once it releases the lock.
func (g *Group) Reveal() {
	g.published.Add(1)
	for i, d := range g.commits {
		if change := d.idx.revealPublished(d.start, g); change.ctx != nil {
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

// staged is what readers see of a domain that a commit in a Group changed, until the
// Group reveals the commit.
type staged struct {
	start telem.TimeStamp
	group *Group
	// publish is the count of reveals of group that makes the commit visible.
	publish uint64
	// inserted is true when the commit added the domain, so readers see no domain.
	// Otherwise readers see the domain with end and size.
	inserted bool
	end      telem.TimeStamp
	size     uint32
	// change is the history change to report once readers see the commit.
	change historyChange
}

func (s staged) visible() bool { return s.group.published.Load() >= s.publish }
