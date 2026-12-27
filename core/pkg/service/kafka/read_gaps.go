// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"

	"github.com/synnaxlabs/x/telem"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// partition is one partition of a topic.
type partition struct {
	topic string
	id    int32
}

// gap is the records of a partition from the offset from up to end, which a read task
// streamed and the Core did not save. Some of them can be saved.
type gap struct{ from, end int64 }

// gapPrefix starts the commit metadata that names a gap. Every release must read what
// a stable release wrote, so a new form needs a new prefix.
const gapPrefix = "synnax1:"

// String returns the commit metadata that names g.
func (g gap) String() string { return fmt.Sprintf("%s%d-%d", gapPrefix, g.from, g.end) }

// parseGap returns the gap that the commit metadata s names, and false when it names
// none.
func parseGap(s string) (g gap, ok bool) {
	s, ok = strings.CutPrefix(s, gapPrefix)
	from, end, cut := strings.Cut(s, "-")
	if !ok || !cut {
		return gap{}, false
	}
	var fromErr, endErr error
	g.from, fromErr = strconv.ParseInt(from, 10, 64)
	g.end, endErr = strconv.ParseInt(end, 10, 64)
	if fromErr != nil || endErr != nil || g.from < 0 || g.from >= g.end {
		return gap{}, false
	}
	return g, true
}

// hold is the time of a group that only the live writer of its task can write. The
// zero hold holds none.
type hold struct {
	// start is the first timestamp of the stretch that the live writer stores. It
	// holds all time from start on.
	start telem.TimeStamp
	// stored is false while the write of start is in flight.
	stored bool
	// ended is true once a full disk ended the stretch. The time after its last sample
	// stays held until the live writer stores the next one.
	ended bool
}

// gaps holds the gaps of the partitions of a read task. The commit of a partition names
// its gap, so that a gap outlives the task. It is safe for concurrent use.
type gaps struct {
	// ready receives when a gap may have time that a fill can write.
	ready chan struct{}
	// mu guards open, and last and hold of each group of the live side.
	mu   sync.Mutex
	open map[partition]gap
}

func newGaps() *gaps {
	return &gaps{ready: make(chan struct{}, 1), open: make(map[partition]gap)}
}

func (g *gaps) signal() {
	select {
	case g.ready <- struct{}{}:
	default:
	}
}

// saved updates the holds of groups after a write that stored their rows.
func (g *gaps) saved(groups []*readGroup) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, grp := range groups {
		if grp.Virtual || len(grp.rows) == 0 || grp.hold.stored && !grp.hold.ended {
			continue
		}
		grp.hold = hold{start: grp.rows[0].ts, stored: true}
		if len(g.open) > 0 {
			g.signal()
		}
	}
}

// unsaved adds the rows of groups to the gaps after a write that stored none of them.
func (g *gaps) unsaved(groups []*readGroup) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, grp := range groups {
		if grp.Virtual {
			continue
		}
		if grp.hold.stored {
			grp.hold.ended = true
		} else {
			grp.hold = hold{}
		}
		for _, r := range grp.rows {
			p := partition{topic: r.topic, id: r.partition}
			o, ok := g.open[p]
			if !ok {
				o.from = r.offset
			}
			g.open[p] = gap{from: min(o.from, r.offset), end: max(o.end, r.offset+1)}
		}
	}
}

// reserve returns the hold of grp, a group of the live side. When the live writer holds
// no time of it, the task from then on skips each record of grp that is not after last,
// so that the caller can store samples up to last.
func (g *gaps) reserve(grp *readGroup, last telem.TimeStamp) hold {
	g.mu.Lock()
	defer g.mu.Unlock()
	if grp.hold == (hold{}) {
		grp.last = max(grp.last, last)
	}
	return grp.hold
}

// list returns a copy of the gaps.
func (g *gaps) list() map[partition]gap {
	g.mu.Lock()
	defer g.mu.Unlock()
	return maps.Clone(g.open)
}

// advance moves the start of the gap of p up to from. It returns true when that closes
// the gap.
func (g *gaps) advance(p partition, from int64) (closed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	o, ok := g.open[p]
	if !ok || from <= o.from {
		return false
	}
	if from >= o.end {
		delete(g.open, p)
		return true
	}
	o.from = from
	g.open[p] = o
	return false
}

// forget removes the gaps of partitions, which the task no longer reads.
func (g *gaps) forget(partitions map[string][]int32) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for topic, ids := range partitions {
		for _, id := range ids {
			delete(g.open, partition{topic: topic, id: id})
		}
	}
}

// commitContext returns ctx with a hook that makes each offset commit under it name the
// gaps.
func (g *gaps) commitContext(ctx context.Context) context.Context {
	return kgo.PreCommitFnContext(ctx, g.annotate)
}

// annotate names the gap of each partition of req in its metadata. It leaves out the
// records from the committed offset on, which the task reads again.
func (g *gaps) annotate(req *kmsg.OffsetCommitRequest) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, topic := range req.Topics {
		for i := range topic.Partitions {
			p := &topic.Partitions[i]
			o := g.open[partition{topic: topic.Topic, id: p.Partition}]
			if o.end = min(o.end, p.Offset); o.from < o.end {
				p.Metadata = new(o.String())
			}
		}
	}
	return nil
}

// restore replaces the gap of each partition of res with the one that its last commit
// names.
func (g *gaps) restore(res *kmsg.OffsetFetchResponse) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, group := range res.Groups {
		for _, topic := range group.Topics {
			for _, p := range topic.Partitions {
				key := partition{topic: topic.Topic, id: p.Partition}
				delete(g.open, key)
				if p.Metadata == nil {
					continue
				}
				o, _ := parseGap(*p.Metadata)
				if o.end = min(o.end, p.Offset); o.from < o.end {
					g.open[key] = o
					g.signal()
				}
			}
		}
	}
}
