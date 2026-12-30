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
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// expectSameFrame expects got to hold the series of want, with the same data, time
// ranges, and alignments.
func expectSameFrame(got, want cesium.Frame, trace func() string) {
	GinkgoHelper()
	Expect(got.KeysSlice()).To(Equal(want.KeysSlice()), trace)
	gotSeries, wantSeries := got.SeriesSlice(), want.SeriesSlice()
	for i, s := range wantSeries {
		Expect(gotSeries[i].DataType).To(Equal(s.DataType), trace)
		Expect(gotSeries[i].TimeRange).To(Equal(s.TimeRange), trace)
		Expect(gotSeries[i].Alignment).To(Equal(s.Alignment), trace)
		Expect(gotSeries[i].Data).To(Equal(s.Data), trace)
	}
}

// partLoadOther is a data key of partDelIndex that only writes against stored stamps
// fill.
const partLoadOther cesium.ChannelKey = 5

// partLoadClock is the clock of partDelData after a takeover.
const partLoadClock cesium.ChannelKey = 7

var errPartLoad = errors.New("part read fault of the check")

// partLoadHook sees each open and each read of a part file that exists.
type partLoadHook struct {
	fs *fstestutil.Interceptor
	// ruled is true once fs has the rule that calls the hook.
	ruled bool
	mu    sync.Mutex
	// calls is the number of calls since the last set.
	calls int
	// do is called once, by call number at, before that call reaches the disk.
	at int
	do func()
	// err fails each call.
	err error
	// failed holds the stack of each call that err failed.
	failed []string
}

// set starts a new count of the calls, and gives the hook what it does at them. The
// rule goes in with the first do or err, since a rule that no call meets fails a spec.
func (h *partLoadHook) set(at int, do func(), err error) {
	GinkgoHelper()
	if !h.ruled && (do != nil || err != nil) {
		h.ruled = true
		h.fs.Add(func(c *fstestutil.Call) bool {
			return strings.HasSuffix(c.Path, ".part") && (c.Op == fstestutil.OpReadAt ||
				c.Op == fstestutil.OpOpen && c.Flag&os.O_CREATE == 0)
		}, func(_ *fstestutil.Call, next func() error) error {
			if err := h.call(); err != nil {
				return err
			}
			return next()
		})
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls, h.at, h.do, h.err, h.failed = 0, at, do, err, nil
}

// origins returns the stack of each call that failed since the last set.
func (h *partLoadHook) origins() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failed
}

func (h *partLoadHook) call() error {
	h.mu.Lock()
	var do func()
	if h.do != nil && h.calls == h.at {
		do, h.do = h.do, nil
	}
	h.calls++
	err := h.err
	if err != nil {
		h.failed = append(h.failed, string(debug.Stack()))
	}
	h.mu.Unlock()
	if do != nil {
		do()
	}
	return err
}

// partLoadChanges holds the history changes of a DB.
type partLoadChanges struct {
	mu   sync.Mutex
	list []cesium.HistoryChange
}

func (c *partLoadChanges) add(_ context.Context, change cesium.HistoryChange) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, change)
}

// take returns the changes since the last take.
func (c *partLoadChanges) take() []cesium.HistoryChange {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.list
	c.list = nil
	return list
}

// partLoadRun is a DB with a part at each switch.
type partLoadRun struct {
	*partWorkload
	// fs is the disk of the DB, whose part reads call hook once a spec sets it.
	fs      xfs.FS
	hook    *partLoadHook
	changes *partLoadChanges
	// twin is true for the DB that reads each delete and each write back, so that a
	// change which is wrong in both DBs of a pair shows.
	twin bool
	// writers counts the open writers, from which a delete keeps samples.
	writers int
}

func newPartLoadRun(ctx context.Context, sizeCap telem.Size) *partLoadRun {
	GinkgoHelper()
	r := &partLoadRun{
		partWorkload: &partWorkload{
			disk:    MustSucceed(fault.New(fault.Config{})),
			clock:   timetestutil.NewClock(time.Unix(1_000_000, 0)),
			sizeCap: sizeCap,
		},
		changes: &partLoadChanges{},
	}
	r.hook = &partLoadHook{fs: fstestutil.Intercept(r.disk)}
	r.fs = r.hook.fs
	r.watch, r.taken = watchHeads()
	r.open(ctx)
	return r
}

func (r *partLoadRun) open(ctx context.Context) {
	GinkgoHelper()
	r.db = MustSucceed(partDelOpen(
		ctx,
		r.fs,
		r.clock,
		r.sizeCap,
		r.watch,
	))
	r.db.OnHistoryChange(r.changes.add)
	r.stop = StartRun(r.db.Run)
}

// reopen opens the DB again, with a part cache that holds nothing.
func (r *partLoadRun) reopen(ctx context.Context) {
	GinkgoHelper()
	r.close(ctx)
	r.open(ctx)
	r.barrier(ctx)
}

// read returns the samples of each key of the DB.
func (r *partLoadRun) read(ctx context.Context) string {
	GinkgoHelper()
	var b strings.Builder
	keys := []cesium.ChannelKey{partDelIndex, partDelData, partLoadOther}
	for _, key := range keys {
		fr := MustSucceed(r.db.Read(ctx, telem.TimeRangeMax, key))
		fmt.Fprintf(&b, "key %d:", key)
		for _, s := range fr.Get(key).Series {
			if key == partDelIndex {
				for _, t := range s.Unmarshal[telem.TimeStamp]() {
					fmt.Fprintf(&b, " %d", t/telem.SecondTS)
				}
				continue
			}
			// The bounds of a data series show which stamps its samples have.
			fmt.Fprintf(
				&b,
				" [%d-%d]%v",
				s.TimeRange.Start/telem.SecondTS,
				(s.TimeRange.End-1)/telem.SecondTS,
				s.Unmarshal[float64](),
			)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// values returns the samples of key in tr.
func (r *partLoadRun) values(
	ctx context.Context,
	key cesium.ChannelKey,
	tr telem.TimeRange,
) []float64 {
	GinkgoHelper()
	out := []float64{}
	for _, s := range MustSucceed(r.db.Read(ctx, tr, key)).Get(key).Series {
		if key != partDelIndex {
			out = append(out, s.Unmarshal[float64]()...)
			continue
		}
		for _, t := range s.Unmarshal[telem.TimeStamp]() {
			out = append(out, float64(t/telem.SecondTS))
		}
	}
	return out
}

// partLoadPlan is a change of a DB whose load step can read parts.
type partLoadPlan struct {
	kind string
	// at is the second at which the load step starts its check of the stored data.
	at int
	// ready does what comes before the load step, and returns that step, the rest of
	// the change after it, and an end of the change that leaves the load step out.
	ready func(ctx context.Context, r *partLoadRun) partLoadSteps
}

type partLoadSteps struct {
	load       func() error
	rest, drop func() error
}

func partLoadNothing() error { return nil }

func partLoadSpan(start, n int) telem.TimeRange {
	return telem.NewRangeSeconds(start, start+n)
}

// partLoadWriter is a writer of one commit of n samples.
type partLoadWriter struct {
	r        *partLoadRun
	w        *cesium.Writer
	start, n int
	value    float64
	// clock is the clock of the writer, or 0 for partDelIndex.
	clock cesium.ChannelKey
	// stored is true for a writer of partLoadOther against the stored stamps.
	stored bool
}

func (p *partLoadWriter) config(start int) cesium.WriterConfig {
	clock := cmp.Or(p.clock, partDelIndex)
	keys := []cesium.ChannelKey{clock, partDelData}
	if p.stored {
		keys = []cesium.ChannelKey{partLoadOther}
	}
	return cesium.WriterConfig{
		Channels: keys,
		Clock:    clock,
		Start:    telem.TimeStamp(start) * telem.SecondTS,
		Types: testutil.Types(
			testutil.Channel{
				Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT,
			},
			testutil.Channel{
				Key: partDelData, Index: partDelIndex, DataType: telem.Float64T,
			},
			testutil.Channel{
				Key: partLoadOther, Index: partDelIndex, DataType: telem.Float64T,
			},
			testutil.Channel{Key: partLoadClock, DataType: telem.TimestampT},
		),
	}
}

func (p *partLoadWriter) open(ctx context.Context) (err error) {
	if p.w, err = p.r.db.OpenWriter(ctx, p.config(p.start)); err == nil {
		p.r.writers++
	}
	return err
}

func (p *partLoadWriter) write(ctx context.Context, start int) error {
	stamps, values := make([]telem.TimeStamp, p.n), make([]float64, p.n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(start+i) * telem.SecondTS
		values[i] = p.value + float64(i)
	}
	series := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
	if p.stored {
		series = series[1:]
	}
	_, _, err := p.w.Write(
		ctx,
		telem.MultiFrame(p.config(start).Channels, series),
		nil,
	)
	return err
}

func (p *partLoadWriter) commit(ctx context.Context) error {
	_, _, err := p.w.Commit(ctx, nil)
	return err
}

func (p *partLoadWriter) close(ctx context.Context) error {
	if p.w == nil {
		return nil
	}
	w := p.w
	p.w = nil
	p.r.writers--
	return w.Close(ctx)
}

// takeover moves partDelData to a new writer from start on partLoadClock, whose first
// value is value.
func (p *partLoadWriter) takeover(
	ctx context.Context,
	start int,
	value float64,
) error {
	p.clock = partLoadClock
	cfg := p.config(start)
	cfg.Inheriting = true
	w, err := p.r.db.OpenWriter(ctx, cfg)
	if err != nil {
		return err
	}
	if err := p.r.db.Takeover(ctx, p.w, w, partDelData); err != nil {
		return errors.Join(err, w.Close(ctx))
	}
	err = p.close(ctx)
	p.r.writers++
	p.w, p.start, p.value = w, start, value
	return err
}

// finish writes from start, commits, and closes, when the writer is open.
func (p *partLoadWriter) finish(ctx context.Context, start int) error {
	GinkgoHelper()
	if p.w == nil {
		return nil
	}
	err := p.write(ctx, start)
	if err == nil {
		err = p.commit(ctx)
	}
	return p.end(ctx, start, err)
}

// end closes the writer after its commit from start, which gave err. The twin checks
// that it reads the samples of the commit.
func (p *partLoadWriter) end(ctx context.Context, start int, err error) error {
	GinkgoHelper()
	if err = errors.Join(err, p.close(ctx)); err == nil && p.r.twin && !p.stored {
		want := make([]float64, 0, p.n)
		for i := range p.n {
			want = append(want, p.value+float64(i))
		}
		Expect(p.r.values(ctx, partDelData, partLoadSpan(start, p.n))).
			To(Equal(want), "the samples of a commit from %d", start)
	}
	return err
}

// partLoadOpen writes n samples from start with a writer whose open is the load step.
func partLoadOpen(start, n int, value float64, stored bool) partLoadPlan {
	kind := "open"
	if stored {
		kind = "stored open"
	}
	return partLoadPlan{
		kind: kind,
		at:   start,
		ready: func(ctx context.Context, r *partLoadRun) partLoadSteps {
			p := &partLoadWriter{r: r, start: start, n: n, value: value, stored: stored}
			return partLoadSteps{
				load: func() error { return p.open(ctx) },
				rest: func() error { return p.finish(ctx, start) },
				drop: partLoadNothing,
			}
		},
	}
}

// partLoadCommit writes n samples from start, with the commit as the load step. A
// delete before start and two switches come between the open and the commit, so the
// commit reads parts that the open did not.
func partLoadCommit(start, n, cut int, value float64, stored bool) partLoadPlan {
	kind := "commit"
	if stored {
		kind = "stored commit"
	}
	return partLoadPlan{
		kind: kind,
		at:   start,
		ready: func(ctx context.Context, r *partLoadRun) partLoadSteps {
			p := &partLoadWriter{r: r, start: start, n: n, value: value, stored: stored}
			err := p.open(ctx)
			if err == nil {
				err = p.write(ctx, start)
			}
			err = errors.Join(err, r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{partDelData},
				nil,
				partLoadSpan(start-cut, cut),
			))
			r.switchHead(ctx)
			r.switchHead(ctx)
			r.barrier(ctx)
			return partLoadSteps{
				load: func() error {
					if err != nil {
						return err
					}
					return p.commit(ctx)
				},
				rest: func() error { return p.close(ctx) },
				drop: func() error { return p.close(ctx) },
			}
		},
	}
}

// partLoadTakeover writes n samples from start, moves partDelData to a writer from
// next, and writes n samples from next with that writer. The commit after the takeover
// is the load step: a takeover reads no part.
func partLoadTakeover(start, next, n int, value float64) partLoadPlan {
	return partLoadPlan{
		kind: "commit after a takeover",
		at:   next,
		ready: func(ctx context.Context, r *partLoadRun) partLoadSteps {
			p := &partLoadWriter{r: r, start: start, n: n, value: value}
			err := p.open(ctx)
			if err == nil {
				if err = p.write(ctx, start); err == nil {
					err = p.commit(ctx)
				}
			}
			if err == nil {
				err = p.takeover(ctx, next, value+100)
			}
			return partLoadSteps{
				load: func() error {
					if err == nil {
						if err = p.write(ctx, next); err == nil {
							err = p.commit(ctx)
						}
					}
					return err
				},
				rest: func() error { return p.end(ctx, next, err) },
				drop: func() error { return p.close(ctx) },
			}
		},
	}
}

func partLoadDelete(start, n int, keys ...cesium.ChannelKey) partLoadPlan {
	return partLoadPlan{
		kind: "delete",
		at:   start,
		ready: func(ctx context.Context, r *partLoadRun) partLoadSteps {
			var (
				err     error
				records bool
			)
			return partLoadSteps{
				load: func() error {
					records = r.writers > 0
					err = r.db.DeleteTimeRange(ctx, keys, nil, partLoadSpan(start, n))
					return err
				},
				rest: func() error {
					if !r.twin || records || partLoadOutcome(err) != "ok" {
						return nil
					}
					for _, key := range keys {
						Expect(r.values(ctx, key, partLoadSpan(start, n))).To(
							BeEmpty(), "key %d after a delete of %d from %d",
							key, n, start,
						)
					}
					return nil
				},
				drop: partLoadNothing,
			}
		},
	}
}

// partLoadOutcome names err without the parts of its text that the order of two changes
// can move, such as an alignment.
func partLoadOutcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, errPartLoad):
		return "disk"
	case errors.Is(err, state.ErrWriteConflict):
		return "conflict"
	default:
		text, _, _ := strings.Cut(err.Error(), " at alignment ")
		return text
	}
}

// whole runs each step of plan.
func (r *partLoadRun) whole(ctx context.Context, plan partLoadPlan) string {
	s := plan.ready(ctx, r)
	return partLoadOutcome(s.load()) + ", " + partLoadOutcome(s.rest())
}

// partLoadKinds is the number of kinds of changes that partLoadRandom returns.
const partLoadKinds = 7

// partLoadRandom returns a random change of kind. Each value names the change by its
// number. Most changes that write first start where fill leaves room for them.
func partLoadRandom(rng *rand.Rand, kind, number int) partLoadPlan {
	var (
		start = 100 + rng.IntN(800)
		n     = 1 + rng.IntN(12)
		cut   = 1 + rng.IntN(60)
		value = float64(number * 1000)
	)
	if rng.IntN(4) > 0 {
		switch kind {
		case 2, 4:
			start = 120 + 50*rng.IntN(16) + rng.IntN(18)
		case 3:
			start = 150 + 100*rng.IntN(8) + rng.IntN(8)
		}
	}
	next := start + n + rng.IntN(200)
	switch kind {
	case 0:
		return partLoadOpen(start, n, value, false)
	case 1:
		return partLoadOpen(start, n, value, true)
	case 2:
		return partLoadCommit(start, n, cut, value, false)
	case 3:
		return partLoadCommit(start, n, cut, value, true)
	case 4:
		return partLoadTakeover(start, next, n, value)
	case 5:
		return partLoadDelete(start, 1+rng.IntN(120), partLoadOther, partDelData)
	default:
		return partLoadDelete(
			start, 1+rng.IntN(120), partDelIndex, partDelData, partLoadOther,
		)
	}
}

// partLoadNear returns a random delete or write that reaches the stored data around the
// load step of plan.
func partLoadNear(rng *rand.Rand, number int, plan partLoadPlan) partLoadPlan {
	start := max(1, plan.at-rng.IntN(30))
	switch rng.IntN(4) {
	case 0:
		return partLoadOpen(start, 1+rng.IntN(12), float64(number*1000), false)
	case 1:
		return partLoadDelete(start, 1+rng.IntN(60), partLoadOther, partDelData)
	default:
		return partLoadDelete(
			start, 1+rng.IntN(60), partDelIndex, partDelData, partLoadOther,
		)
	}
}

// partLoadInner is what lands in the middle of a load: changes, then switches.
type partLoadInner struct {
	plans    []partLoadPlan
	switches int
}

func (in partLoadInner) run(ctx context.Context, r *partLoadRun) (out []string) {
	GinkgoHelper()
	for _, p := range in.plans {
		out = append(out, p.kind+": "+r.whole(ctx, p))
	}
	for range in.switches {
		r.switchHead(ctx)
	}
	if in.switches > 0 {
		r.barrier(ctx)
	}
	return out
}

// partLoadPair is a DB and its twin, which does the same changes one after the other.
type partLoadPair struct{ db, twin *partLoadRun }

// interleave runs plan on the DB, with in at call number at of the part reads of its
// load step, or after plan when the step makes fewer calls. The twin then does both in
// that order. It returns whether in landed in the load.
func (p partLoadPair) interleave(
	ctx context.Context,
	plan partLoadPlan,
	in partLoadInner,
	at int,
) bool {
	GinkgoHelper()
	p.db.reopen(ctx)
	p.twin.reopen(ctx)
	var (
		got, want []string
		landed    bool
	)
	s := plan.ready(ctx, p.db)
	p.db.hook.set(at, func() {
		defer GinkgoRecover()
		landed = true
		got = in.run(ctx, p.db)
	}, nil)
	err := s.load()
	p.db.hook.set(0, nil, nil)
	got = append(got, partLoadOutcome(err), partLoadOutcome(s.rest()))
	if !landed {
		got = append(got, in.run(ctx, p.db)...)
	}

	s = plan.ready(ctx, p.twin)
	if landed {
		want = in.run(ctx, p.twin)
	}
	want = append(want, partLoadOutcome(s.load()), partLoadOutcome(s.rest()))
	if !landed {
		want = append(want, in.run(ctx, p.twin)...)
	}
	Expect(got).To(Equal(want), "%s at %d, landed %t", plan.kind, at, landed)
	p.compare(ctx)
	return landed
}

// fault runs plan on the DB with a disk that fails each part read of its load step, and
// then again with a whole disk. The twin ends plan before its load step, and then runs
// it. It returns what the fault did to the step, or "" when no read met it. A commit
// that cannot read whether later samples exist goes on, and says that the history
// changed.
func (p partLoadPair) fault(ctx context.Context, plan partLoadPlan) string {
	GinkgoHelper()
	p.db.reopen(ctx)
	p.twin.reopen(ctx)
	s := plan.ready(ctx, p.db)
	p.db.hook.set(0, nil, errPartLoad)
	err := s.load()
	origins := p.db.hook.origins()
	p.db.hook.set(0, nil, nil)
	t := plan.ready(ctx, p.twin)
	did := ""
	switch {
	case len(origins) > 0 && errors.Is(err, errPartLoad):
		did = "fault"
	case len(origins) > 0:
		did = "went on"
		// The checks of a writer open also go on: they give the fault to the error
		// handler. The open can then fail for a reason that the twin has too.
		Expect(origins).To(
			HaveEach(SatisfyAny(
				SatisfyAll(
					ContainSubstring("(*Engine).PartAfter"),
					ContainSubstring("(*groupWriter).commitRanges"),
				),
				ContainSubstring("write.readChannels"),
			)), "%s goes on, and gives %v", plan.kind, err,
		)
	}
	if did != "fault" {
		Expect(partLoadOutcome(err)).To(Equal(partLoadOutcome(t.load())), plan.kind)
		Expect(
			partLoadOutcome(s.rest()),
		).To(Equal(partLoadOutcome(t.rest())), plan.kind)
		p.compare(ctx)
		return did
	}
	Expect(partLoadOutcome(s.drop())).To(BeElementOf("ok", "disk"), plan.kind)
	Expect(partLoadOutcome(t.drop())).To(Equal("ok"), plan.kind)
	p.compare(ctx)
	Expect(p.db.whole(ctx, plan)).To(Equal(p.twin.whole(ctx, plan)), plan.kind)
	p.compare(ctx)
	return did
}

// compare compares the samples of the pair, and the history changes of each since the
// last compare. The DB can give one that changed nothing, but must not leave one out.
func (p partLoadPair) compare(ctx context.Context) {
	GinkgoHelper()
	Expect(p.db.read(ctx)).To(Equal(p.twin.read(ctx)))
	got := p.db.changes.take()
	for _, want := range p.twin.changes.take() {
		Expect(slices.ContainsFunc(got, func(c cesium.HistoryChange) bool {
			return c.Key == want.Key && c.Kind == want.Kind &&
				c.TimeRange.ContainsRange(want.TimeRange)
		})).To(BeTrue(), "no history change %v in %v", want, got)
	}
}

// finish compares the pair after a reopen, and the number of files that each keeps.
func (p partLoadPair) finish(ctx context.Context) {
	GinkgoHelper()
	var counts [2]map[string]int
	for _, r := range []*partLoadRun{p.db, p.twin} {
		r.switchHead(ctx)
		r.switchHead(ctx)
		r.switchHead(ctx)
		r.barrier(ctx)
		r.reopen(ctx)
	}
	p.compare(ctx)
	for i, r := range []*partLoadRun{p.db, p.twin} {
		r.close(ctx)
		counts[i] = map[string]int{}
		for _, f := range MustSucceed(partIterFiles(r.disk)) {
			counts[i][f[strings.LastIndex(f, ".")+1:]]++
		}
	}
	Expect(counts[0]).To(Equal(counts[1]))
}

func newPartLoadPair(ctx context.Context, sizeCap telem.Size) partLoadPair {
	GinkgoHelper()
	p := partLoadPair{
		db:   newPartLoadRun(ctx, sizeCap),
		twin: newPartLoadRun(ctx, sizeCap),
	}
	p.twin.twin = true
	return p
}

// fill writes 20 samples at each 50 s from 100 s on, half of them with ten samples of
// partLoadOther, in four parts that each take the next four of order.
func (p partLoadPair) fill(ctx context.Context, order []int) {
	GinkgoHelper()
	for _, r := range []*partLoadRun{p.db, p.twin} {
		for i, slot := range order {
			start, value := 100+50*slot, float64(slot*100)
			Expect(r.whole(ctx, partLoadOpen(start, 20, value, false))).
				To(Equal("ok, ok"))
			if slot%2 == 0 {
				Expect(r.whole(ctx, partLoadOpen(start, 10, value, true))).
					To(Equal("ok, ok"))
			}
			if i%4 == 3 {
				r.switchHead(ctx)
			}
		}
		r.switchHead(ctx)
		r.barrier(ctx)
	}
	p.compare(ctx)
}

// partLoadFlip changes each byte of b, the bytes of a part, after its header sector.
func partLoadFlip(b []byte) {
	for i := 4096; i < len(b); i++ {
		b[i] ^= 0xFF
	}
}

func partLoadZero(b []byte) { clear(b) }

var _ = Describe("Reads over parts and over the state", func() {
	DescribeTable("Should give the same frames with and without parts",
		func(ctx SpecContext, random uint64) {
			r := rand.New(rand.NewPCG(random, 7724))
			parted, whole := openPartedDB(ctx, true), openPartedDB(ctx, false)
			both := func(f func(d *partedDB)) {
				GinkgoHelper()
				f(parted)
				f(whole)
			}
			writeBoth := func(
				start telem.TimeStamp,
				fr cesium.Frame,
				chs ...testutil.Channel,
			) {
				GinkgoHelper()
				both(func(d *partedDB) {
					GinkgoHelper()
					Expect(write(ctx, d.DB, start, fr, chs...)).To(Succeed())
				})
			}
			slots := 30
			// writeSlot writes each key of keys on clock in slot i, and now and then
			// only the last samples of the first data key, against the stored stamps.
			writeSlot := func(i int, clock cesium.ChannelKey, data ...cesium.ChannelKey) {
				GinkgoHelper()
				fr := slotFrame(r, i, 5+r.IntN(70), clock, data...)
				chs := slotChannels(clock, data...)
				if len(data) == 2 && r.IntN(2) == 0 {
					n := 1 + r.IntN(4)
					start, rest := tail(fr, clock, data[0], n)
					writeBoth(slot(i), fr.ExcludeKeys(data[:1]), chs...)
					writeBoth(start, rest, chs...)
					return
				}
				writeBoth(slot(i), fr, chs...)
			}
			for _, i := range r.Perm(8) {
				writeSlot(i, clock2, data1)
				if r.IntN(2) == 0 {
					writeSlot(i, clock1, data2)
				}
			}
			// The writes after the reopen time data1 on clock1.
			both(func(d *partedDB) {
				GinkgoHelper()
				d.switchHead()
				d.reopen(ctx)
			})
			order := r.Perm(slots - 8)
			for len(order) > 4 {
				n := min(3+r.IntN(4), len(order)-4)
				for _, i := range order[:n] {
					switch r.IntN(4) {
					case 0:
						writeSlot(8+i, clock1, data2)
					default:
						writeSlot(8+i, clock1, data1, data2)
					}
				}
				if r.IntN(2) == 0 {
					writeSlot(8+slots+len(order), clock2)
				}
				order = order[n:]
				both(func(d *partedDB) { GinkgoHelper(); d.switchHead() })
			}
			both(func(d *partedDB) { GinkgoHelper(); d.reopen(ctx) })
			Expect(len(parted.parts())).To(BeNumerically(">=", 3))
			for _, i := range order {
				writeSlot(8+i, clock1, data1, data2)
			}

			stamp := func() telem.TimeStamp {
				return telem.TimeStamp(r.Int64N(int64(slot(slots + 1))))
			}
			bounds := func() telem.TimeRange {
				if r.IntN(4) == 0 {
					return telem.TimeRangeMax
				}
				start := stamp()
				return start.SpanRange(telem.TimeSpan(r.IntN(900)) * telem.Second)
			}
			next := slots + 20
			for iteration := range 24 {
				keys := [][]cesium.ChannelKey{
					{data1}, {data2}, {data1, data2}, {clock1, data1}, {clock2, data1, data2},
				}[r.IntN(5)]
				cfg := cesium.IteratorConfig{
					Channels:      keys,
					Bounds:        bounds(),
					AutoChunkSize: int64(1 + r.IntN(80)),
				}
				switch r.IntN(4) {
				case 0:
					cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
						PointLimit:  uint32(4 + r.IntN(40)),
					}}
				case 1:
					if !slices.Contains(keys, clock1) &&
						!slices.Contains(keys, clock2) {
						cfg.Timed = keys
					}
				}
				got := MustSucceed(parted.OpenIterator(cfg))
				want := MustSucceed(whole.OpenIterator(cfg))
				var steps []string
				// step runs f on both iterators, and expects the same result, error,
				// and frame.
				step := func(name string, f func(*cesium.Iterator) bool) {
					GinkgoHelper()
					steps = append(steps, name)
					ok := f(want)
					trace := func() string {
						return fmt.Sprintf(
							"iteration %d: %+v: %v",
							iteration,
							cfg,
							steps,
						)
					}
					Expect(f(got)).To(Equal(ok), trace)
					Expect(got.Error() == nil).To(Equal(want.Error() == nil), trace)
				}
				for range 12 {
					switch r.IntN(9) {
					case 0:
						tr := bounds()
						step(
							fmt.Sprintf("SetBounds %v", tr),
							func(i *cesium.Iterator) bool {
								i.SetBounds(tr)
								return true
							},
						)
						step(
							"SeekFirst",
							func(i *cesium.Iterator) bool { return i.SeekFirst(ctx) },
						)
					case 1:
						step(
							"SeekFirst",
							func(i *cesium.Iterator) bool { return i.SeekFirst(ctx) },
						)
					case 2:
						step(
							"SeekLast",
							func(i *cesium.Iterator) bool { return i.SeekLast(ctx) },
						)
					case 3:
						t := stamp()
						step(
							fmt.Sprintf("SeekLE %d", t),
							func(i *cesium.Iterator) bool {
								return i.SeekLE(ctx, t)
							},
						)
					case 4:
						t := stamp()
						step(
							fmt.Sprintf("SeekGE %d", t),
							func(i *cesium.Iterator) bool {
								return i.SeekGE(ctx, t)
							},
						)
					case 5:
						if iteration >= 12 && r.IntN(2) == 0 {
							writeSlot(next, clock1, data1, data2)
							steps = append(steps, fmt.Sprintf("write of slot %d", next))
							next++
							if r.IntN(2) == 0 {
								both(
									func(d *partedDB) { GinkgoHelper(); d.switchHead() },
								)
								steps = append(steps, "switch")
							}
						}
						fallthrough
					default:
						span := cesium.AutoSpan
						if r.IntN(2) == 0 {
							span = telem.TimeSpan(1+r.IntN(400)) * telem.Second
						}
						var gotFrame, wantFrame cesium.Frame
						move := func(i *cesium.Iterator) bool { return i.Next(ctx, span) }
						name := fmt.Sprintf("Next %v", span)
						if r.IntN(3) == 0 {
							move = func(i *cesium.Iterator) bool { return i.Prev(ctx, span) }
							name = fmt.Sprintf("Prev %v", span)
						}
						step(name, func(i *cesium.Iterator) bool {
							ok := move(i)
							if i == got {
								gotFrame = i.Value()
							} else {
								wantFrame = i.Value()
							}
							return ok
						})
						expectSameFrame(gotFrame, wantFrame, func() string {
							return fmt.Sprintf(
								"iteration %d: %+v: %v",
								iteration,
								cfg,
								steps,
							)
						})
					}
				}
				Expect(got.Close() == nil).To(Equal(want.Close() == nil))
			}
		},
		Entry("in case 0", uint64(0)),
		Entry("in case 1", uint64(1)),
		Entry("in case 2", uint64(2)),
		Entry("in case 3", uint64(3)),
		Entry("in case 4", uint64(4)),
		Entry("in case 5", uint64(5)),
	)
})

var _ = Describe("Check: a step that loads the records of parts", func() {
	It(
		"Should give the answers of the changes one after the other when another change "+
			"or a switch lands in its load",
		func(ctx SpecContext) {
			landed := map[string]int{}
			for key := range Sweep(24, 60) {
				rng := rand.New(rand.NewPCG(uint64(key), 183))
				p := newPartLoadPair(ctx, telem.Size(1+rng.IntN(300)))
				// In half the cases, each part covers a separate time span. A step can
				// then need a part that no earlier step loaded.
				order := rng.Perm(16)
				if key%2 == 0 {
					slices.Sort(order)
				}
				p.fill(ctx, order)
				number := 100
				next := func(kind int) partLoadPlan {
					number++
					return partLoadRandom(rng, kind, number)
				}
				for _, kind := range rng.Perm(2 * partLoadKinds) {
					plan := next(kind % partLoadKinds)
					if kind >= partLoadKinds {
						if did := p.fault(ctx, plan); did != "" {
							landed[did+", "+plan.kind]++
						}
						continue
					}
					in := partLoadInner{switches: rng.IntN(4)}
					for range rng.IntN(3) {
						number++
						in.plans = append(in.plans, partLoadNear(rng, number, plan))
					}
					if p.interleave(ctx, plan, in, rng.IntN(8)) {
						landed[plan.kind]++
					}
				}
				p.finish(ctx)
			}
			AddReportEntry("landed", fmt.Sprint(landed))
			for _, kind := range []string{
				"open", "stored open", "commit", "stored commit",
				"commit after a takeover", "delete",
			} {
				Expect(landed[kind]+landed["fault, "+kind]).
					To(BeNumerically(">", 2), "%s: %v", kind, landed)
			}
		},
		SpecTimeout(10*time.Minute),
	)

	DescribeTable(
		"Should give a takeover a start after the stored data, and keep that data, when "+
			"no part has whole bytes",
		func(ctx SpecContext, damage func(b []byte), next int, result types.GomegaMatcher) {
			r := newPartLoadRun(ctx, telem.Kilobyte)
			Expect(r.whole(ctx, partLoadOpen(100, 20, 0, false))).To(Equal("ok, ok"))
			r.switchHead(ctx)
			r.switchHead(ctx)
			r.barrier(ctx)
			stored := r.values(ctx, partDelData, telem.TimeRangeMax)
			Expect(stored).To(HaveLen(20))

			r.close(ctx)
			parts := map[string][]byte{}
			for _, name := range MustSucceed(partIterFiles(r.disk)) {
				if !strings.HasSuffix(name, ".part") {
					continue
				}
				f := MustSucceed(r.disk.Open(name, os.O_RDWR))
				b := make([]byte, MustSucceed(f.Stat()).Size())
				MustSucceed(f.ReadAt(b, 0))
				parts[name] = slices.Clone(b)
				damage(b)
				MustSucceed(f.WriteAt(b, 0))
				Expect(f.Close()).To(Succeed())
			}
			Expect(parts).ToNot(BeEmpty())
			r.open(ctx)

			p := &partLoadWriter{r: r, start: 1000, n: 3}
			Expect(p.open(ctx)).To(Succeed())
			Expect(p.takeover(ctx, next, 500)).To(Succeed())
			err := p.write(ctx, next)
			if err == nil {
				err = p.commit(ctx)
			}
			Expect(errors.Join(err, p.close(ctx))).To(result)
			if err == nil {
				stored = append(stored, 500, 501, 502)
			}

			r.close(ctx)
			for name, b := range parts {
				f := MustSucceed(r.disk.Open(name, os.O_RDWR))
				MustSucceed(f.WriteAt(b, 0))
				Expect(f.Close()).To(Succeed())
			}
			r.open(ctx)
			Expect(r.values(ctx, partDelData, telem.TimeRangeMax)).To(Equal(stored))
			r.close(ctx)
		},
		Entry("changed records, a commit inside the data", partLoadFlip, 105,
			MatchError(place.ErrCorrupt)),
		Entry("changed records, a commit at the last sample", partLoadFlip, 119,
			MatchError(place.ErrCorrupt)),
		Entry("changed records, a commit just after the data", partLoadFlip, 120,
			Succeed()),
		Entry("only zeros, a commit inside the data", partLoadZero, 105,
			MatchError(place.ErrCorrupt)),
		Entry("only zeros, a commit just after the data", partLoadZero, 120,
			Succeed()),
	)
})

var _ = Describe("Check: a delete of an index and its data with a part fault", func() {
	DescribeTable("Should", func(
		ctx SpecContext,
		length int,
		landed types.GomegaMatcher,
	) {
		p := newPartLoadPair(ctx, 1)
		p.fill(ctx, rand.New(rand.NewPCG(1, 183)).Perm(16))
		faults := map[string]int{}
		for start := 100; start < 900; start += 37 {
			faults[p.fault(ctx, partLoadDelete(
				start, length, partDelIndex, partDelData, partLoadOther,
			))]++
		}
		p.finish(ctx)
		Expect(faults).To(landed)
	},
		Entry("fail with the fault of the part", 47,
			HaveKeyWithValue("fault", BeNumerically(">", 0))),
		Entry("read no part and change nothing when the delete is empty", 0,
			SatisfyAll(HaveLen(1), HaveKey(""))),
	)
})
