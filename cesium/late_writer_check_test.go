// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/telem"
)

// A latePartWriter commits many times within the span of earlier writes.
type latePartWriter struct {
	partLoadWriter
	// next is the second after the last commit, or the start.
	next int
}

// latePair is a DB that moves its records to parts, and a twin that has no part, since
// it never switches. Each change goes to both.
type latePair struct {
	partLoadPair
	rng *rand.Rand
	// writers holds the open writers of the DB and of the twin, in the same order.
	writers [2][]*latePartWriter
	value   float64
	// skipped holds the stretches of seconds that a writer of the clock skipped between
	// two of its commits.
	skipped [][2]int
	// seen counts the outcomes of each kind of change.
	seen map[string]int
}

// lateOutcome is partLoadOutcome, but one outcome for a start inside stored data and
// for one that reaches a claim. Where both hold, a state that has yet to load the
// stored data names the claim.
func lateOutcome(err error) string {
	out := partLoadOutcome(err)
	if strings.Contains(out, "reaches the claim of") {
		return "conflict"
	}
	return out
}

// both does change on the DB and on the twin, and expects the same outcome, which it
// returns.
func (p *latePair) both(
	kind string,
	change func(i int, r *partLoadRun) error,
) string {
	GinkgoHelper()
	dbErr, twinErr := change(0, p.db), change(1, p.twin)
	got := lateOutcome(dbErr)
	Expect(got).To(Equal(lateOutcome(twinErr)), "%s: %v, and the twin: %v", kind,
		dbErr, twinErr)
	if got != "ok" && got != "conflict" {
		got = "other"
	}
	p.seen[kind+" "+got]++
	return got
}

// compare checks that the DB and the twin hold the same samples on the same stamps, and
// that the DB gives each history change of the twin. The two may split their data in
// other series, and a read that fails must fail in both.
func (p *latePair) compare(ctx context.Context) {
	GinkgoHelper()
	Expect(lateRead(ctx, p.db)).To(Equal(lateRead(ctx, p.twin)))
	got := p.db.changes.take()
	for _, want := range p.twin.changes.take() {
		Expect(slices.ContainsFunc(got, func(c cesium.HistoryChange) bool {
			return c.Key == want.Key && c.TimeRange.ContainsRange(want.TimeRange)
		})).To(BeTrue(), "no history change %v in %v", want, got)
	}
}

// lateRead returns the stamps of the clock, then each sample of each data key with its
// stamp, or the error of a read.
func lateRead(ctx context.Context, r *partLoadRun) string {
	var b strings.Builder
	for _, key := range []cesium.ChannelKey{partDelIndex, partDelData, partLoadOther} {
		fmt.Fprintf(&b, "key %d:", key)
		fr, err := r.db.Read(ctx, telem.TimeRangeMax, key)
		if err != nil {
			fmt.Fprintf(&b, " %v\n", err)
			continue
		}
		for _, s := range fr.Get(key).Series {
			if key == partDelIndex {
				for _, t := range s.Unmarshal[telem.TimeStamp]() {
					fmt.Fprintf(&b, " %d", t/telem.SecondTS)
				}
				continue
			}
			index, err := r.db.Read(ctx, s.TimeRange, partDelIndex)
			if err != nil {
				fmt.Fprintf(&b, " %v: %v", s.TimeRange, err)
				continue
			}
			stamps := index.Get(partDelIndex)
			values := s.Unmarshal[float64]()
			if stamps.Len() != int64(len(values)) {
				fmt.Fprintf(&b, " %v holds %d samples and %d stamps", s.TimeRange,
					len(values), stamps.Len())
				continue
			}
			i := 0
			for _, t := range stamps.Series {
				for _, at := range t.Unmarshal[telem.TimeStamp]() {
					fmt.Fprintf(&b, " %d=%v", at/telem.SecondTS, values[i])
					i++
				}
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// open opens a writer from start on the DB and on the twin, and returns whether it
// opened.
func (p *latePair) open(ctx context.Context, start int, bounded, stored bool) bool {
	GinkgoHelper()
	cfg := (&partLoadWriter{stored: stored}).config(start)
	cfg.Bounded = bounded
	GinkgoWriter.Println("open", start, "bounded", bounded, "stored", stored)
	var dbErr error
	return p.both("open", func(i int, r *partLoadRun) error {
		w, err := r.db.OpenWriter(ctx, cfg)
		if i == 0 {
			dbErr = err
		} else if err == nil && !stored && lateOutcome(dbErr) == "conflict" &&
			slices.ContainsFunc(p.skipped, func(s [2]int) bool {
				return start >= s[0] && start < s[1]
			}) {
			// The DB and the twin can end the files of a writer at different commits. A
			// stretch that a writer skipped is stored data only when one file holds the
			// samples on both sides of it.
			p.seen["open in a skipped stretch"]++
			Expect(w.Close(ctx)).To(Succeed())
			return dbErr
		}
		if err == nil {
			p.writers[i] = append(
				p.writers[i],
				&latePartWriter{
					partLoadWriter: partLoadWriter{
						r:      r,
						w:      w,
						start:  start,
						stored: stored,
					},
					next: start,
				},
			)
		}
		return err
	}) == "ok"
}

// commit commits n samples of writer k, skip seconds after its last commit. A writer
// whose commit fails closes.
func (p *latePair) commit(ctx context.Context, k, skip, n int) {
	GinkgoHelper()
	p.value += 100
	kind := "commit"
	if p.writers[0][k].stored {
		kind = "stored commit"
	}
	committed := p.writers[0][k].next > p.writers[0][k].start
	from := p.writers[0][k].next + skip
	GinkgoWriter.Println(kind, "of writer", k, "from", from, "of", n)
	if p.both(kind, func(i int, _ *partLoadRun) error {
		w := p.writers[i][k]
		w.n, w.value = n, p.value
		if err := w.write(ctx, w.next+skip); err != nil {
			return err
		}
		w.next += skip + n
		return w.commit(ctx)
	}) != "ok" {
		p.close(ctx, k)
	} else if kind == "commit" && skip > 0 && committed {
		p.skipped = append(p.skipped, [2]int{from - skip, from})
	}
}

func (p *latePair) close(ctx context.Context, k int) {
	GinkgoHelper()
	GinkgoWriter.Println("close writer", k)
	p.both("close", func(i int, _ *partLoadRun) error {
		w := p.writers[i][k]
		p.writers[i] = slices.Delete(p.writers[i], k, k+1)
		return w.close(ctx)
	})
}

func (p *latePair) delete(ctx context.Context, start, n int) {
	GinkgoHelper()
	keys := [][]cesium.ChannelKey{
		{partDelData},
		{partLoadOther},
		{partDelData, partLoadOther},
		{partDelData, partLoadOther, partDelIndex},
		{partDelData, partLoadOther, partDelIndex},
	}[p.rng.IntN(5)]
	GinkgoWriter.Println("delete", keys, "from", start, "of", n)
	p.both("delete", func(_ int, r *partLoadRun) error {
		return r.db.DeleteTimeRange(ctx, keys, partLoadSpan(start, n))
	})
}

var _ = Describe("Check: a writer that commits late many times", func() {
	entries := make([]any, 0, 40)
	for key := range uint64(40) {
		entries = append(entries, Entry(nil, SpecTimeout(5*time.Minute), key))
	}
	DescribeTable(
		"Should get the answers of a DB with no part, while switches and deletes "+
			"change the parts between its commits",
		append([]any{
			func(key uint64) string { return fmt.Sprintf("model %d", key) },
			func(ctx SpecContext, key uint64) {
				rng := rand.New(rand.NewPCG(key, 7762))
				p := &latePair{
					partLoadPair: newPartLoadPair(ctx, telem.Size(1+rng.IntN(600))),
					rng:          rng,
					seen:         map[string]int{},
				}
				// Each of these writers leaves its commits between those of the others,
				// so the records of a part reach across each other.
				for j := range 4 {
					if p.open(ctx, 100+25*j, false, false) {
						for range 8 {
							p.commit(ctx, 0, 80+rng.IntN(10), 3+rng.IntN(8))
							if len(p.writers[0]) == 0 {
								break
							}
						}
					}
					if len(p.writers[0]) > 0 {
						p.close(ctx, 0)
					}
					if rng.IntN(3) > 0 {
						p.db.switchHead(ctx)
					}
				}
				p.db.switchHead(ctx)
				p.db.switchHead(ctx)
				p.db.barrier(ctx)
				_, parts := partedNewest(p.db.disk)
				Expect(parts).To(BeNumerically(">", 0))

				for range 120 {
					held := len(p.writers[0])
					switch step := rng.IntN(20); {
					case held == 0 || step == 0 && held < 3:
						p.open(ctx, 60+rng.IntN(900), rng.IntN(4) > 0, rng.IntN(3) == 0)
					case step < 14:
						skip := 0
						if rng.IntN(3) == 0 {
							skip = rng.IntN(12)
						}
						p.commit(ctx, rng.IntN(held), skip, 1+rng.IntN(4))
					case step < 16:
						p.delete(ctx, 60+rng.IntN(900), 1+rng.IntN(60))
					case step < 17:
						p.close(ctx, rng.IntN(held))
					case step < 18:
						GinkgoWriter.Println("switch")
						p.db.switchHead(ctx)
						if rng.IntN(2) == 0 {
							p.db.barrier(ctx)
						}
					default:
						p.compare(ctx)
					}
				}
				for len(p.writers[0]) > 0 {
					p.close(ctx, 0)
				}
				p.compare(ctx)
				p.db.close(ctx)
				p.twin.close(ctx)
				GinkgoWriter.Println("outcomes", p.seen)
				Expect(
					p.seen["commit ok"] + p.seen["stored commit ok"],
				).To(BeNumerically(">", 10))
			},
		}, entries...)...,
	)
})
