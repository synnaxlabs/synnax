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
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/claim"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// sharer is a writer of the shared channel and of a channel of its own, on a clock of
// its own. pending counts the samples of the shared channel that it did not commit.
type sharer struct {
	*cesium.Writer
	own     cesium.ChannelKey
	pending int
	ownLast int
}

// sharedGap is a gap in the shared channel from start, before the sample with the value
// before.
type sharedGap struct {
	start  telem.TimeStamp
	before int64
}

// merged returns values, which rise, with the values of each gap in filled before the
// first value that is not less than its key.
func merged(values []int64, filled map[int64][]int64) []int64 {
	var (
		all  []int64
		keys = slices.Sorted(maps.Keys(filled))
	)
	for _, v := range values {
		for len(keys) > 0 && keys[0] <= v {
			all = append(all, filled[keys[0]]...)
			keys = keys[1:]
		}
		all = append(all, v)
	}
	for _, key := range keys {
		all = append(all, filled[key]...)
	}
	return all
}

var _ = Describe("Check: a channel that comes back to a writer", func() {
	// regainDB opens a DB on fs that leases its clocks from lease.
	regainDB := func(
		ctx SpecContext,
		fs xfs.FS,
		lease *clockLease,
	) (*cesium.DB, func()) {
		GinkgoHelper()
		db := openDBOnFS(
			ctx, fs, cesium.WithClockKeys(lease.take),
		)
		db.SetRecordedClocks(nil)
		return db, StartRun(db.Run)
	}
	samples := func(
		ctx SpecContext,
		db *cesium.DB,
		key cesium.ChannelKey,
	) (got []int64) {
		GinkgoHelper()
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		return got
	}

	// The walk moves the shared channel between three writers by takeovers and closes.
	// The writers without it are silent, or write only their own channel. Between them
	// come closes that commit nothing, new writers, backfills into earlier gaps,
	// deletes,
	// and restarts.
	DescribeTable("Should store each committed sample of each writer over a walk",
		func(ctx SpecContext, drops bool) {
			var backfills [2]int
			for walk := range uint64(300) {
				var (
					rng     = rand.New(rand.NewPCG(walk, 7653))
					disk    = MustSucceed(fault.New(fault.Config{}))
					lease   = &clockLease{}
					shared  = GenerateChannelKey()
					chTypes = map[cesium.ChannelKey]telem.DataType{
						shared: telem.Int64T,
					}
					db, stop = regainDB(ctx, disk, lease)
					now      = 100 * telem.SecondTS
					next     int64
					want     []int64
					// filled holds the backfilled values by the value that they come
					// before, and gaps the stamps and the next value at each gap.
					filled  = make(map[int64][]int64)
					gaps    []sharedGap
					owns    = make(map[cesium.ChannelKey][]int64)
					writers []*sharer
					holder  *sharer
					steps   []string
					failed  = true
				)
				defer func() {
					if failed {
						GinkgoWriter.Println("walk", walk, strings.Join(steps, " | "))
					}
				}()
				note := func(format string, args ...any) {
					steps = append(steps, fmt.Sprintf(format, args...))
				}
				// open opens a writer that starts now. It takes the shared channel only
				// when no writer has it.
				open := func() *sharer {
					GinkgoHelper()
					w := &sharer{own: GenerateChannelKey()}
					chTypes[w.own] = telem.Int64T
					w.Writer = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types: chTypes, Start: now + 1, Inheriting: true,
						Groups: []cesium.Group{
							{Keys: []cesium.ChannelKey{w.own, shared}},
						},
					}))
					if holder == nil {
						holder = w
					}
					return w
				}
				commit := func(w *sharer) {
					GinkgoHelper()
					mustCommit(ctx, w.Writer)
					w.pending, w.ownLast = 0, 0
				}
				write := func(w *sharer, withShared bool) {
					GinkgoHelper()
					if withShared && w.pending == 0 && rng.IntN(3) == 0 {
						gaps = append(gaps, sharedGap{start: now + 1, before: next})
						now += 10 * telem.SecondTS
					}
					n := 1 + rng.IntN(3)
					stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
					for i := range n {
						now += telem.TimeStamp(
							1 + rng.Int64N(int64(500*telem.Millisecond)),
						)
						stamps[i], values[i] = now, next
						next++
					}
					var skip func(cesium.ChannelKey) bool
					if withShared {
						want = append(want, values...)
						w.pending += n
					} else {
						skip = func(k cesium.ChannelKey) bool { return k == shared }
					}
					owns[w.own] = append(owns[w.own], values...)
					w.ownLast += n
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{w.Clocks()[0], w.own, shared},
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
							telem.NewSeries(slices.Clone(values)),
						},
					), skip))
				}
				// closeOne closes w. A close with no commit drops what w did not
				// commit.
				closeOne := func(w *sharer, commits bool) {
					GinkgoHelper()
					if commits {
						commit(w)
					}
					want = want[:len(want)-w.pending]
					own := owns[w.own]
					owns[w.own] = own[:len(own)-w.ownLast]
					Expect(w.Close(ctx)).To(Succeed(), "walk %d", walk)
					if holder == w {
						holder = nil
					}
				}
				// backfill writes one or two samples into a gap of the shared channel
				// and closes. A gap that a writer still claims stays.
				backfill := func() {
					GinkgoHelper()
					if len(gaps) == 0 {
						return
					}
					var (
						at      = rng.IntN(len(gaps))
						gap     = gaps[at]
						bounded = holder != nil || rng.IntN(2) == 0
						own     = GenerateChannelKey()
					)
					chTypes[own] = telem.Int64T
					w, err := db.OpenWriter(ctx, cesium.WriterConfig{
						Types: chTypes, Start: gap.start, Bounded: bounded,
						Groups: []cesium.Group{
							{Keys: []cesium.ChannelKey{own, shared}},
						},
					})
					if err != nil {
						Expect(err).To(SatisfyAny(
							MatchError(claim.ErrHeld),
							MatchError(ContainSubstring("inside its stored data")),
						))
						return
					}
					note("backfill at %d, bounded %t", gap.start, bounded)
					n := 1 + rng.IntN(2)
					stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
					for i := range n {
						stamps[i] = gap.start + telem.TimeStamp(i+1)*telem.SecondTS
						values[i] = -next
						next++
					}
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{w.Clocks()[0], own, shared},
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
							telem.NewSeries(slices.Clone(values)),
						},
					), nil))
					mustCommit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed(), "walk %d", walk)
					filled[gap.before] = values
					owns[own] = values
					gaps = slices.Delete(gaps, at, at+1)
					if bounded {
						backfills[0]++
					} else {
						backfills[1]++
					}
				}
				writers = []*sharer{open(), open(), open()}
				for range 3 + walk/6 {
					i := rng.IntN(len(writers))
					w := writers[i]
					switch at := rng.IntN(24); {
					case at >= 20:
						backfill()
					case at < 9:
						if holder == nil {
							note("%d takes the free channel", i)
							holder = w
						}
						note("%d writes, holder %t", i, w == holder)
						write(w, w == holder)
						if rng.IntN(3) > 0 {
							commit(w)
							note("%d commits", i)
						}
					case at < 14:
						if holder == nil || holder == w {
							continue
						}
						note("move to %d", i)
						Expect(db.Takeover(ctx, holder.Writer, w.Writer, shared)).
							To(Succeed(), "walk %d", walk)
						// The takeover commits the samples of the writer that loses.
						holder.pending, holder.ownLast = 0, 0
						holder = w
					case at < 18:
						commits := !drops || rng.IntN(3) > 0
						note("close %d, holder %t, commits %t", i, w == holder, commits)
						early := rng.IntN(2) == 0
						var opened *sharer
						if early {
							opened = open()
						}
						closeOne(w, commits)
						if !early {
							opened = open()
						}
						note("open %d, before the close %t", i, early)
						writers[i] = opened
					case at < 19:
						for _, w := range writers {
							commit(w)
							Expect(w.Sync(ctx)).To(Succeed())
						}
						note("sync")
					default:
						for _, w := range writers {
							closeOne(w, true)
						}
						if len(want) > 4 && rng.IntN(2) == 0 {
							note("delete")
							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{shared},
								nil,
								telem.TimeRangeMax,
							)).To(Succeed())
							want, gaps = nil, nil
							clear(filled)
						}
						note("restart")
						stop()
						Expect(db.Close(ctx)).To(Succeed())
						db, stop = regainDB(ctx, disk, lease)
						// Only while no writer holds the channel can a backfill with no
						// bound take it.
						backfill()
						writers = []*sharer{open(), open(), open()}
					}
				}
				for _, w := range writers {
					commit(w)
					Expect(w.Sync(ctx)).To(Succeed(), "walk %d", walk)
				}
				check := func(db *cesium.DB, when string) {
					GinkgoHelper()
					Expect(
						slices.Equal(samples(ctx, db, shared), merged(want, filled)),
					).
						To(BeTrue(), "walk %d, shared %s", walk, when)
					for key, values := range owns {
						Expect(slices.Equal(samples(ctx, db, key), values)).
							To(BeTrue(), "walk %d, own %s", walk, when)
					}
				}
				check(db, "live")
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				for _, w := range writers {
					Expect(w.Close(ctx)).To(Succeed(), "walk %d", walk)
				}
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				db, stop = regainDB(ctx, image, lease)
				check(db, "after a crash")
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				failed = false
			}
			Expect(backfills[0]).To(BeNumerically(">", 50), "bounded")
			Expect(backfills[1]).To(BeNumerically(">", 50), "not bounded")
		},
		Entry("whose closes commit", SpecTimeout(2*time.Minute), false),
		Entry(
			"with closes that drop samples with no commit",
			SpecTimeout(2*time.Minute),
			true,
		),
	)

	// first writes from 10 s, second takes the channel and closes, and first claims it
	// again by a write. third opened at 15 s, inside the stored samples.
	DescribeTable(
		"Should leave the channel to a third writer when the writer that got "+
			"it back closes",
		func(ctx SpecContext, indexed, commits, fails bool) {
			var (
				faults  syncFaults
				lease   = &clockLease{}
				handled = &handledErrors{}
				shared  = GenerateChannelKey()
				clock   = GenerateChannelKey()
				own     = []cesium.ChannelKey{
					GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey(),
				}
				chTypes = map[cesium.ChannelKey]telem.DataType{
					shared: telem.Int64T, clock: telem.TimestampT,
				}
				db       *cesium.DB
				mem      = xfs.NewMem()
				ws       [3]*cesium.Writer
				expected []int64
			)
			db = openDBOnFS(
				ctx, syncFaultFS{FS: mem, faults: &faults},
				cesium.WithClockKeys(lease.take), cesium.WithErrorHandler(handled.add),
			)
			db.SetRecordedClocks([]cesium.ChannelKey{clock})
			stop := StartRun(db.Run)
			for _, key := range own {
				chTypes[key] = telem.Int64T
			}
			open := func(i int, start telem.TimeStamp) {
				GinkgoHelper()
				cfg := cesium.WriterConfig{
					Types: chTypes, Start: start * telem.SecondTS, Inheriting: true,
				}
				if indexed {
					cfg.Channels, cfg.Clock = []cesium.ChannelKey{clock, shared}, clock
				} else {
					cfg.Groups = []cesium.Group{
						{Keys: []cesium.ChannelKey{own[i], shared}},
					}
				}
				ws[i] = MustSucceed(db.OpenWriter(ctx, cfg))
			}
			write := func(i int, from, to telem.TimeStamp) {
				GinkgoHelper()
				var (
					stamps []telem.TimeStamp
					values []int64
				)
				for at := from; at <= to; at++ {
					stamps = append(stamps, at*telem.SecondTS)
					values = append(values, int64(at))
				}
				keys := []cesium.ChannelKey{clock, shared}
				series := []telem.Series{
					telem.NewSeries(stamps), telem.NewSeries(values),
				}
				if !indexed {
					keys = append(keys, own[i])
					keys[0] = ws[i].Clocks()[0]
					series = append(series, telem.NewSeries(slices.Clone(values)))
				}
				MustSucceed2(ws[i].Write(ctx, telem.MultiFrame(keys, series), nil))
			}
			open(0, 10)
			open(1, 10)
			open(2, 25)
			write(0, 10, 12)
			mustCommit(ctx, ws[0])
			if indexed {
				Expect(db.Handoff(ctx, clock, ws[0], ws[1])).To(Succeed())
			} else {
				Expect(db.Takeover(ctx, ws[0], ws[1], shared)).To(Succeed())
			}
			write(1, 20, 30)
			mustCommit(ctx, ws[1])
			Expect(ws[1].Close(ctx)).To(Succeed())
			write(0, 31, 32)
			for at := int64(10); at <= 30; at++ {
				if at <= 12 || at >= 20 {
					expected = append(expected, at)
				}
			}
			if commits {
				mustCommit(ctx, ws[0])
			}
			if fails {
				faults.segmentSyncs.Store(true)
				Expect(ws[0].Sync(ctx)).To(MatchError(errSyncFault))
				faults.segmentSyncs.Store(false)
				Expect(ws[0].Close(ctx)).To(MatchError(errSyncFault))
			} else {
				Expect(ws[0].Close(ctx)).To(Succeed())
				if commits {
					expected = append(expected, 31, 32)
				}
			}
			Expect(samples(ctx, db, shared)).To(Equal(expected))
			write(2, 40, 41)
			mustCommit(ctx, ws[2])
			Expect(ws[2].Close(ctx)).To(Succeed())
			expected = append(expected, 40, 41)
			Expect(samples(ctx, db, shared)).To(Equal(expected))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db, stop = regainDB(ctx, mem, lease)
			Expect(samples(ctx, db, shared)).To(Equal(expected))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("after a commit", false, true, false),
		Entry("with no commit", false, false, false),
		Entry("after a sync that failed", false, true, true),
		Entry("after a commit, on an index", true, true, false),
		Entry("with no commit, on an index", true, false, false),
		Entry("after a sync that failed, on an index", true, true, true),
	)
})
