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

// holdState says what the live writer of a task does with the time of a group.
type holdState uint8

const (
	// holdNone means that the live writer holds no time.
	holdNone holdState = iota
	// holdPending means that the write of the first sample is in flight.
	holdPending
	// holdStored means that it stores a stretch.
	holdStored
	// holdEnded means that a full disk ended the stretch. The time after its last
	// sample stays held until the live writer stores the next one.
	holdEnded
)

// hold is the time of a group that only the live writer of its task can write: all time
// from start on, unless state is holdNone.
type hold struct {
	start telem.TimeStamp
	state holdState
}

// gaps holds the gaps of the partitions of a read task. The commit of a partition names
// its gap, so that a gap outlives the task. It is safe for concurrent use.
type gaps struct {
	// ready receives when a gap may have time that a fill can write.
	ready chan struct{}
	// mu guards open, and last, reserved, and hold of each live group.
	mu   sync.Mutex
	open map[partition]gap
}

// newGaps returns the gaps of a run whose live writer is not open yet and writes live.
func newGaps(live []*readGroup) *gaps {
	for _, grp := range live {
		grp.reserved, grp.hold = 0, hold{}
	}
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
		if grp.Virtual || len(grp.rows) == 0 || grp.hold.state == holdStored {
			continue
		}
		grp.hold = hold{start: grp.rows[0].ts, state: holdStored}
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
		switch grp.hold.state {
		case holdPending:
			grp.hold = hold{}
		case holdStored:
			grp.hold.state = holdEnded
		default:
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

// reserve returns the time from which on the live writer holds all time of grp, a live
// group. When it holds none, the task from then on skips each record of grp that is not
// after last, so that the caller can store samples up to last.
func (g *gaps) reserve(grp *readGroup, last telem.TimeStamp) telem.TimeStamp {
	g.mu.Lock()
	defer g.mu.Unlock()
	if grp.hold.state != holdNone {
		return grp.hold.start
	}
	grp.reserved = max(grp.reserved, last)
	grp.last = max(grp.last, last)
	return telem.TimeStampMax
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
