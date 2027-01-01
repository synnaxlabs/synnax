// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cover_test

import (
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/cover"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// state is what the policies say of the one channel of a world after a commit.
type state struct {
	// allows is true when a delete of the channel crosses.
	allows bool
	// changes is how many changes of a policy or a place the commits up to this one
	// made.
	changes int
}

// world plays one order of steps on a Coverage, and holds the right answer beside it.
type world struct {
	// commits holds what was delivered before the Coverage was made.
	commits cover.Commits
	// coverage is nil until it is made.
	coverage *cover.Coverage
	deletes  *engine.Deletes
	// states holds the state after each commit. The first one is before all of them.
	states []state
	// visible is the last commit that a snapshot reads, delivered the last one that was
	// delivered, and newest the commit of the newest snapshot that it read, or -1.
	visible, delivered, newest int
	// taken holds the commit of each snapshot, or -1, and isRead which ones were set.
	taken  []int
	isRead []bool
	// at is the newest commit that the Coverage can know of when a person deletes. It
	// decides the delete, and is -1 before it.
	at int
	// crosses is the right answer up to now.
	crosses bool
	played  []step
}

const only channel.Key = 1

func newWorld(states []state, snapshots int) *world {
	return &world{
		deletes: engine.NewDeletes(),
		states:  states,
		newest:  -1,
		taken:   slices.Repeat([]int{-1}, snapshots),
		isRead:  make([]bool, snapshots),
		at:      -1,
	}
}

// step is one thing that happens, and the snapshot that it is about, if any.
type step struct {
	name     string
	snapshot int
}

// next returns the steps that can come now.
func (w *world) next() []step {
	var steps []step
	if w.visible < len(w.states)-1 {
		steps = append(steps, step{name: "commit"})
	}
	if w.delivered < w.visible {
		steps = append(steps, step{name: "deliver"})
	}
	if w.coverage == nil {
		steps = append(steps, step{name: "make"})
	} else if w.at < 0 {
		steps = append(steps, step{name: "delete"})
	}
	for i, seq := range w.taken {
		if seq < 0 {
			steps = append(steps, step{name: "snapshot", snapshot: i})
			// The snapshots are alike, so the next one is not taken before this one.
			break
		}
		if !w.isRead[i] && w.coverage != nil {
			steps = append(steps, step{name: "set", snapshot: i})
		}
	}
	return steps
}

// play takes s, and returns what the Coverage says of a delete that waited.
func (w *world) play(s step) (crosses bool) {
	w.played = append(w.played, s)
	i := s.snapshot
	switch s.name {
	case "commit":
		w.visible++
	case "deliver":
		w.delivered++
		seq := uint64(w.delivered)
		changes := w.states[seq-1].changes != w.states[seq].changes
		if w.coverage == nil {
			w.commits.Deliver(seq, changes)
			return false
		}
		return w.coverage.Deliver(seq, changes)
	case "make":
		w.coverage = cover.New(w.deletes, w.commits)
		w.deletes.Track(channel.Keys{only})
		w.coverage.Track(channel.Keys{only})
	case "delete":
		w.at = max(w.delivered, w.newest)
		w.coverage.Lose(only, telem.TimeStamp(5).Range(9), 5, true)
	case "snapshot":
		w.taken[i] = w.visible
	case "set":
		w.isRead[i] = true
		w.newest = max(w.newest, w.taken[i])
		p := cover.Policies{Seq: uint64(w.taken[i]), Covered: set.New[channel.Key]()}
		if w.states[w.taken[i]].allows {
			p.Covered.Add(only)
		}
		return w.coverage.Set(p)
	}
	return false
}

// judge brings the right answer up to date. A delete crosses when the state in force at
// it allows that, once the Coverage has read this state: in a snapshot with no change
// between it and the delete, whose commits were all delivered or known at the delete.
func (w *world) judge(s step) {
	if w.crosses || w.at < 0 || w.newest < 0 {
		return
	}
	inForce, read := w.states[w.at], w.states[w.newest]
	w.crosses = inForce.allows && inForce.changes == read.changes &&
		(s.name == "delete" || w.newest <= w.delivered)
}

// wrong plays steps and returns what the Coverage did wrong, or nothing.
func (w *world) wrong(steps []step) string {
	for _, s := range steps {
		before := w.crosses
		said := w.play(s)
		w.judge(s)
		crossed := slices.ContainsFunc(w.deletes.All(), func(d engine.Delete) bool {
			return !d.Kept
		})
		if crossed != w.crosses {
			return fmt.Sprintf(
				"%v of %+v: crossed is %t", w.played, w.states, crossed,
			)
		}
		if s.name != "delete" && said != (crossed && !before) {
			return fmt.Sprintf("%v of %+v: said %t", w.played, w.states, said)
		}
	}
	return ""
}

// histories returns each way in which commits can change the state, or not.
func histories(commits int) [][]state {
	all := [][]state{{{allows: true}}, {{allows: false}}}
	for range commits {
		var longer [][]state
		for _, h := range all {
			last := h[len(h)-1]
			for _, s := range []state{
				last,
				{allows: true, changes: last.changes + 1},
				{allows: false, changes: last.changes + 1},
			} {
				longer = append(longer, append(slices.Clone(h), s))
			}
		}
		all = longer
	}
	return all
}

// orders returns each order of the steps of a world with so many commits and snapshots.
func orders(commits, snapshots int) [][]step {
	var (
		all  [][]step
		walk func(steps []step)
	)
	walk = func(steps []step) {
		w := newWorld(make([]state, commits+1), snapshots)
		for _, s := range steps {
			w.play(s)
		}
		next := w.next()
		if len(next) == 0 {
			all = append(all, steps)
		}
		for _, s := range next {
			walk(append(slices.Clone(steps), s))
		}
	}
	walk(nil)
	return all
}

var _ = Describe("Coverage in every order", func() {
	// Each commit changes a policy or the place of a channel, to a state that lets the
	// delete cross or to one that does not, or it changes neither.
	DescribeTable(
		"Should let a delete cross exactly when the policies from its moment allow it",
		func(commits, snapshots, count int) {
			all := orders(commits, snapshots)
			Expect(all).To(HaveLen(count))
			var (
				wrong   []string
				crossed int
			)
			for _, states := range histories(commits) {
				for _, steps := range all {
					w := newWorld(states, snapshots)
					if why := w.wrong(steps); why != "" {
						wrong = append(wrong, why)
					}
					if w.crosses {
						crossed++
					}
				}
			}
			Expect(wrong[:min(len(wrong), 5)]).To(BeEmpty())
			Expect(crossed).To(BeNumerically(">", 0))
		},
		Entry("of two commits and two reads", 2, 2, 13860),
		Entry("of three commits and one read", 3, 1, 5250),
	)
})
