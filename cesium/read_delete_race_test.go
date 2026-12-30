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
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: chunk reads that hold the index across deletes and garbage "+
	"collections", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context("FS: "+fsName, func() {
			// step is a step of a case: the reader that closes, a delete of the
			// seconds from first to last, a wait for the garbage collection of the
			// file of the index that holds second 1, a read that opens after the
			// steps before it, or the reader that closes while the others read on.
			type step struct {
				close       int
				first, last int64
				gc          bool
				fresh       bool
				race        int
			}
			DescribeTable(
				"Should give each reader that stays open the rest of a domain that no "+
					"delete touched, with no error, and a new reader every sample",
				func(ctx SpecContext, readers int, steps []step) {
					fs := makeFS()
					// The cap puts each domain in its own file, so that a collection
					// can remove the file of a deleted domain.
					db := mustOpenDBOnFS(
						ctx,
						fs,
						cesium.WithGCConfig(rewrite.GCConfig{
							TryInterval: 10 * telem.Millisecond.Duration(),
							Threshold:   math.SmallestNonzeroFloat32,
						}),
						cesium.WithFileSizeCap(16*telem.Byte),
					)
					idx, a := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a}
					types := testutil.Types(withIndex(idx, a, telem.Int64T)...)
					write := func(first, last int64) {
						GinkgoHelper()
						var (
							stamps []telem.TimeStamp
							values []int64
						)
						for s := first; s <= last; s++ {
							stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
							values = append(values, s)
						}
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
						Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).
							To(Succeed())
					}
					// Two domains before the read, each in its own file.
					write(1, 2)
					first := segments(fs, idx)
					Expect(first).To(HaveLen(1))
					write(3, 5)
					write(10, 19)
					bounds := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
					read := func(iter *cesium.Iterator) []int64 {
						return int64s(iter.Value(), a)
					}
					open := func() *cesium.Iterator {
						GinkgoHelper()
						return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Bounds:        bounds,
							Channels:      []cesium.ChannelKey{a},
							AutoChunkSize: 4,
						}))
					}
					rest := func(iter *cesium.Iterator) []int64 {
						GinkgoHelper()
						// The bound makes a read that does not end fail instead of
						// hang.
						var out []int64
						for n := 0; n < 20 && iter.Next(ctx, cesium.AutoSpan); n++ {
							out = append(out, read(iter)...)
						}
						Expect(iter.Error()).To(Succeed())
						return out
					}
					iters := make([]*cesium.Iterator, readers)
					for r := range iters {
						iters[r] = open()
						Expect(iters[r].SeekFirst(ctx)).To(BeTrue())
						Expect(iters[r].Next(ctx, cesium.AutoSpan)).To(BeTrue())
						Expect(read(iters[r])).To(Equal([]int64{10, 11, 12, 13}))
					}
					closed := make([]bool, readers)
					done := make(chan struct{})
					raced := false
					for _, s := range steps {
						switch {
						case s.close > 0:
							Expect(iters[s.close-1].Close()).To(Succeed())
							closed[s.close-1] = true
						case s.last > 0:
							Expect(db.DeleteTimeRange(
								ctx,
								keys,
								nil,
								(telem.TimeStamp(s.first) * telem.SecondTS).Range(
									telem.TimeStamp(s.last+1)*telem.SecondTS,
								),
							)).To(Succeed())
						case s.gc:
							Eventually(func() []string {
								return segments(fs, idx)
							}).WithTimeout(10 * time.Second).
								ShouldNot(ContainElement(first[0]))
						case s.race > 0:
							raced, closed[s.race-1] = true, true
							go func() {
								defer GinkgoRecover()
								defer close(done)
								Expect(iters[s.race-1].Close()).To(Succeed())
							}()
						case s.fresh:
							iter := open()
							Expect(iter.SeekFirst(ctx)).To(BeTrue())
							Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
							got := append(read(iter), rest(iter)...)
							Expect(iter.Close()).To(Succeed())
							Expect(got).To(Equal(
								[]int64{10, 11, 12, 13, 14, 15, 16, 17, 18, 19},
							))
						}
					}
					for r, iter := range iters {
						if closed[r] {
							continue
						}
						Expect(rest(iter)).To(Equal([]int64{14, 15, 16, 17, 18, 19}),
							"reader %d", r+1)
						Expect(iter.Close()).To(Succeed())
					}
					if raced {
						Eventually(done).Should(BeClosed())
					}
				},
				Entry("when no other reader is open", 1, []step{
					{first: 1, last: 2}, {gc: true},
				}),
				Entry("when the other reader closes before the delete", 2, []step{
					{close: 1}, {first: 1, last: 2}, {gc: true},
				}),
				Entry("when the other reader closes after the delete", 2, []step{
					{first: 1, last: 2}, {close: 1}, {gc: true},
				}),
				Entry("when the other reader closes after the collection", 2, []step{
					{first: 1, last: 2}, {gc: true}, {close: 1},
				}),
				Entry(
					"when a second delete follows with no move between them",
					1,
					[]step{
						{first: 1, last: 2}, {first: 3, last: 5}, {gc: true},
					},
				),
				Entry("when a new read runs between two deletes", 1, []step{
					{first: 1, last: 2},
					{fresh: true},
					{first: 3, last: 5},
					{gc: true},
					{fresh: true},
				}),
				Entry("when the other reader closes while it reads on", 2, []step{
					{first: 1, last: 2}, {gc: true}, {race: 1},
				}),
				Entry("when every reader closed before a new read", 2, []step{
					{first: 1, last: 2},
					{close: 1},
					{close: 2},
					{gc: true},
					{fresh: true},
					{first: 3, last: 5},
					{fresh: true},
				}),
			)
		})
	}
})

var _ = Describe("Check: a read that seeks while a delete buries its segments", func() {
	It("Should unlink each buried segment once the read seeks past its use", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithFileSizeCap(64*telem.Byte),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		))
		stop := StartRun(db.Run)
		defer func() {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}()
		idx, data := cesium.ChannelKey(1), cesium.ChannelKey(2)
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		segments := func() int {
			GinkgoHelper()
			n := 0
			for _, e := range MustSucceed(fs.List("2")) {
				if strings.HasSuffix(e.Name(), ".seg") {
					n++
				}
			}
			return n
		}
		// Each commit of 8 samples fills the 64-byte cap, so each seals a segment of
		// its own, and the delete buries all of them in one publish of the state.
		const commits, per = 100, 8
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    1,
			Types:    types,
		}))
		stamps := make([]telem.TimeStamp, per)
		values := make([]int64, per)
		for c := range commits {
			for j := range per {
				stamps[j] = telem.TimeStamp(c*per + j + 1)
				values[j] = int64(c*per + j)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(segments()).To(BeNumerically(">=", commits))
		iters := make([]*cesium.Iterator, 4)
		defer func() {
			for _, iter := range iters {
				if iter != nil {
					Expect(iter.Close()).To(Succeed())
				}
			}
		}()
		for i := range iters {
			iters[i] = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iters[i].SeekFirst(ctx)).To(BeTrue())
		}
		// Each read seeks in a loop until it sees the delete, so a seek of one read
		// likely lands in the publish that buries the segments, and loads after it.
		seen := make([]chan struct{}, len(iters))
		for i, iter := range iters {
			seen[i] = make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(seen[i])
				for iter.SeekFirst(ctx) {
				}
			}()
		}
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, telem.TimeRange{
			Start: 0,
			End:   telem.TimeStamp(commits*per + 1),
		})).To(Succeed())
		for _, s := range seen {
			Eventually(s).WithTimeout(10 * time.Second).Should(BeClosed())
		}
		Eventually(func(g Gomega) int {
			for _, iter := range iters {
				g.Expect(iter.SeekFirst(ctx)).To(BeFalse())
			}
			return segments()
		}).WithTimeout(10 * time.Second).Should(BeZero())
		for _, iter := range iters {
			Expect(iter.Error()).To(Succeed())
		}
	})
})

var _ = Describe("Check: a read that a delete and a rewrite race", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context("FS: "+fsName, func() {
			untimed := func(channels []cesium.ChannelKey) cesium.IteratorConfig {
				return cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: channels,
				}
			}
			timed := func(channels []cesium.ChannelKey) cesium.IteratorConfig {
				return cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: channels,
					Timed:    channels,
				}
			}
			DescribeTable(
				"Should give each channel its old samples up to an instant and then only "+
					"new samples after it, and store the rewrite",
				func(
					ctx SpecContext,
					config func(channels []cesium.ChannelKey) cesium.IteratorConfig,
					holdClock bool,
					opts ...cesium.Option,
				) {
					disk := fstestutil.Intercept(makeFS())
					db := mustOpenDBOnFS(ctx, disk, opts...)
					idx, a, b := GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a, b}
					types := testutil.Types(
						testutil.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: a, Index: idx, DataType: telem.Int64T},
						testutil.Channel{Key: b, Index: idx, DataType: telem.Int64T},
					)
					values := func(n int, base int64) []int64 {
						v := make([]int64, n)
						for i := range v {
							v[i] = base + int64(i)
						}
						return v
					}
					write := func(step telem.TimeSpan, n int, base int64) {
						GinkgoHelper()
						stamps := make([]telem.TimeStamp, n)
						for i := range stamps {
							stamps[i] = 10*telem.SecondTS + telem.TimeStamp(i)*
								telem.TimeStamp(step)
						}
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values(n, base)),
							telem.NewSeries(values(n, 2*base)),
						})
						Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).
							To(Succeed())
					}
					write(telem.Second, 10, 0)
					cfg := config([]cesium.ChannelKey{a, b})
					iter := MustSucceed(db.OpenIterator(cfg))
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					next, done := make(chan bool, 1), make(chan struct{})
					DeferCleanup(func() {
						Eventually(done).Should(BeClosed())
						Expect(iter.Close()).To(Succeed())
					})
					held := a
					if holdClock {
						held = idx
					}
					dir := channelKeyToPath(held) + "/"
					gate := disk.Hold(nth(1, func(c *fstestutil.Call) bool {
						return c.Op == fstestutil.OpReadAt &&
							strings.HasPrefix(c.Path, dir)
					}))
					go func() {
						defer close(done)
						next <- iter.Next(ctx, telem.TimeSpanMax)
					}()
					By(
						"Holding the read inside its first file read of the held channel",
					)
					Eventually(gate.Held).Should(BeClosed())
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						nil,
						(10 * telem.SecondTS).Range(20*telem.SecondTS),
					)).To(Succeed())
					write(500*telem.Millisecond, 21, 1000)
					gate.Release()
					By("Giving each channel the samples of one version")
					Eventually(next).Should(Receive(BeTrue()))
					fr := iter.Value()
					Expect(iter.Error()).To(Succeed())
					version := func(key cesium.ChannelKey) []int64 {
						GinkgoHelper()
						v := make([]int64, 0, 21)
						for _, s := range fr.Get(key).Series {
							v = append(v, s.Unmarshal[int64]()...)
						}
						return v
					}
					// The old sample v is at 10+v s, and the new sample base+j is at
					// 10+j/2 s, so the values give each sample's instant.
					oneVersion := func(v []int64, base int64) {
						GinkgoHelper()
						old := 0
						for old < min(len(v), 10) && v[old] == int64(old) {
							old++
						}
						Expect(old).To(
							BeNumerically(">", 0),
							"the read starts with the old sample at 10 s",
						)
						tail := v[old:]
						if len(tail) == 0 {
							return
						}
						first := tail[0] - base
						Expect(first).To(
							BeNumerically(">=", 2*old-1),
							"each new sample is after the last old instant",
						)
						Expect(tail).To(Equal(values(len(tail), tail[0])))
						Expect(first + int64(len(tail))).To(BeNumerically("<=", 21))
					}
					oneVersion(version(a), 1000)
					oneVersion(version(b), 2000)
					// stampsOf returns the stamps of the samples of s, from the series
					// of
					// the clock in fr that covers the alignment bounds of s.
					stampsOf := func(s telem.Series) []telem.TimeStamp {
						GinkgoHelper()
						sb := s.AlignmentBounds()
						for _, c := range fr.Get(idx).Series {
							cb := c.AlignmentBounds()
							if cb.Lower.DomainIndex() != sb.Lower.DomainIndex() ||
								sb.Lower < cb.Lower || sb.Upper > cb.Upper {
								continue
							}
							from := int(sb.Lower - cb.Lower)
							return c.Unmarshal[telem.TimeStamp]()[from : from+int(s.Len())]
						}
						Fail(
							"no series of the clock covers the alignment bounds of a series",
						)
						return nil
					}
					instants := func(s telem.Series, base int64) []telem.TimeStamp {
						v := s.Unmarshal[int64]()
						out := make([]telem.TimeStamp, len(v))
						for i, x := range v {
							out[i] = telem.TimeStamp(10+x) * telem.SecondTS
							if x >= base {
								out[i] = 10*telem.SecondTS +
									telem.TimeStamp(
										x-base,
									)*telem.TimeStamp(
										500*telem.Millisecond,
									)
							}
						}
						return out
					}
					if len(cfg.Timed) > 0 {
						By("Stamping each sample with the instant of its own version")
						for key, base := range map[cesium.ChannelKey]int64{a: 1000, b: 2000} {
							for _, s := range fr.Get(key).Series {
								Expect(stampsOf(s)).To(Equal(instants(s, base)))
							}
						}
					}
					Expect(iter.Close()).To(Succeed())
					By("Storing the rewrite")
					stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a, b))
					Expect(stored.Get(a).Series).To(HaveLen(1))
					Expect(stored.Get(a).Series[0].Unmarshal[int64]()).
						To(Equal(values(21, 1000)))
					Expect(stored.Get(b).Series).To(HaveLen(1))
					Expect(stored.Get(b).Series[0].Unmarshal[int64]()).
						To(Equal(values(21, 2000)))
				},
				Entry("a read with no clock", untimed, false),
				Entry("a read that holds the stamps of each channel", timed, false),
				Entry(
					"a read that holds the stamps of each channel, held in its first "+
						"read of the clock",
					timed,
					true,
				),
			)

			DescribeTable(
				"Should give each instant of a rewritten domain that crosses the "+
					"position of a read at most once in each direction, in time order, "+
					"with no error",
				func(ctx SpecContext, step telem.TimeSpan, forward, turns bool) {
					db := mustOpenDBOnFS(ctx, makeFS())
					idx, a := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a}
					types := testutil.Types(withIndex(idx, a, telem.Int64T)...)
					// write writes one domain with a sample at each second from first
					// to last, with the value base at first and one more at each
					// second after it.
					write := func(first, last int, base int64) {
						GinkgoHelper()
						stamps := make([]telem.TimeStamp, 0, last-first+1)
						values := make([]int64, 0, last-first+1)
						for s := first; s <= last; s++ {
							stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
							values = append(values, base+int64(s-first))
						}
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
						Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).
							To(Succeed())
					}
					// span returns the values from first to last, one more at each
					// step.
					span := func(first, last int64) []int64 {
						out := make([]int64, 0, last-first+1)
						for v := first; v <= last; v++ {
							out = append(out, v)
						}
						return out
					}
					iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{a},
					}))
					DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
					move := func(forward bool) bool {
						if forward {
							return iter.Next(ctx, step)
						}
						return iter.Prev(ctx, step)
					}
					read := func() []int64 {
						return int64s(iter.Value(), a)
					}
					// drain moves the read in one direction until it finds nothing, and
					// returns the values of each move.
					drain := func(forward bool) [][]int64 {
						GinkgoHelper()
						var moves [][]int64
						for move(forward) {
							moves = append(moves, read())
						}
						Expect(iter.Error()).To(Succeed())
						return moves
					}
					// The old domain holds 0 to 9 at 10 s to 19 s for a forward read,
					// or at 20 s to 29 s for a backward read. The rewrite holds 100 to
					// 119 at 10 s to 29 s.
					old, ahead, behind := 10, span(110, 119), span(100, 109)
					if forward {
						write(10, 19, 0)
						Expect(iter.SeekFirst(ctx)).To(BeTrue())
					} else {
						old, ahead, behind = 20, behind, ahead
						write(20, 29, 0)
						Expect(iter.SeekLast(ctx)).To(BeTrue())
					}
					Expect(move(forward)).To(BeTrue())
					Expect(read()).To(Equal(span(0, 9)))
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						nil,
						telem.NewRangeSeconds(old, old+10),
					)).To(Succeed())
					write(10, 29, 100)
					if !turns {
						Expect(drain(forward)).To(Equal([][]int64{ahead}))
						return
					}
					Expect(move(forward)).To(BeTrue())
					Expect(read()).To(Equal(ahead))
					By("Turning back")
					Expect(drain(!forward)).To(Equal([][]int64{behind}))
				},
				Entry(
					"when the read moves forward by 10 s",
					10*telem.Second,
					true,
					false,
				),
				Entry(
					"when the read moves backward by 10 s",
					10*telem.Second,
					false,
					false,
				),
				Entry(
					"when the read moves forward by 10 s, then back",
					10*telem.Second,
					true,
					true,
				),
				Entry(
					"when the read moves backward by 10 s, then forward",
					10*telem.Second,
					false,
					true,
				),
				Entry(
					"when the read moves forward by chunks",
					cesium.AutoSpan,
					true,
					false,
				),
				Entry(
					"when the read moves backward by chunks",
					cesium.AutoSpan,
					false,
					false,
				),
				Entry(
					"when the read moves forward by chunks, then back",
					cesium.AutoSpan,
					true,
					true,
				),
				Entry(
					"when the read moves backward by chunks, then forward",
					cesium.AutoSpan,
					false,
					true,
				),
			)

			// In the checks of a chunk read that stops inside a domain, a value is its
			// version times 1e6 plus the milliseconds of its stamp, so each value names
			// its instant. Version 0 is the old domain, at 10 s to 19 s.
			type rewrite struct {
				version, first, last, step int64
			}
			ms := func(m int64) telem.TimeStamp { return telem.TimeStamp(m) * telem.MillisecondTS }
			DescribeTable(
				"Should give the data that a delete and a rewrite leave past the "+
					"position of a chunk read, each instant once and in time order, with "+
					"no error, when they replace the domain that the read stopped inside",
				func(ctx SpecContext, writes []rewrite, want []int64) {
					db := mustOpenDBOnFS(ctx, makeFS())
					idx, a := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a}
					types := testutil.Types(withIndex(idx, a, telem.Int64T)...)
					write := func(r rewrite) {
						GinkgoHelper()
						var (
							stamps []telem.TimeStamp
							values []int64
						)
						for m := r.first; m <= r.last; m += r.step {
							stamps = append(stamps, ms(m))
							values = append(values, r.version*1_000_000+m)
						}
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
						Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).
							To(Succeed())
					}
					write(rewrite{first: 10_000, last: 19_000, step: 1_000})
					for _, r := range writes {
						if r.version == 0 {
							write(r)
						}
					}
					iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{a},
						AutoChunkSize: 5,
					}))
					DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
					read := func() []int64 {
						return int64s(iter.Value(), a)
					}
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(
						read(),
					).To(Equal([]int64{10_000, 11_000, 12_000, 13_000, 14_000}))
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						nil,
						(10 * telem.SecondTS).Range(20*telem.SecondTS),
					)).To(Succeed())
					for _, r := range writes {
						if r.version != 0 {
							write(r)
						}
					}
					// The bound makes a read that does not end fail instead of hang.
					var after []int64
					for n := 0; n < 20 && iter.Next(ctx, cesium.AutoSpan); n++ {
						after = append(after, read()...)
					}
					Expect(iter.Error()).To(Succeed())
					Expect(after).To(Equal(want))
				},
				Entry(
					"when the rewrite has fewer stamps before the position of the read",
					[]rewrite{{version: 1, first: 10_000, last: 28_000, step: 2_000}},
					[]int64{
						1_016_000, 1_018_000, 1_020_000, 1_022_000, 1_024_000,
						1_026_000, 1_028_000,
					},
				),
				Entry(
					"when the rewrite starts after the domain started",
					[]rewrite{{version: 1, first: 12_000, last: 29_000, step: 1_000}},
					[]int64{
						1_015_000, 1_016_000, 1_017_000, 1_018_000, 1_019_000,
						1_020_000, 1_021_000, 1_022_000, 1_023_000, 1_024_000,
						1_025_000, 1_026_000, 1_027_000, 1_028_000, 1_029_000,
					},
				),
				Entry(
					"when the delete has no rewrite, and a later domain follows",
					[]rewrite{{first: 30_000, last: 34_000, step: 1_000}},
					[]int64{30_000, 31_000, 32_000, 33_000, 34_000},
				),
			)

			It("Should give the rewritten data past the position of the read once, in "+
				"time order, with no error, when a delete and a rewrite with the same "+
				"stamps and shorter strings replace the domain that a chunk read "+
				"stopped inside",
				func(ctx SpecContext) {
					db := mustOpenDBOnFS(ctx, makeFS())
					idx, str := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, str}
					types := testutil.Types(withIndex(idx, str, telem.StringT)...)
					// write writes one domain at 10 s to 19 s. Each value is "v",
					// the version, pad underscores, "@", and the milliseconds of its
					// stamp.
					write := func(version, pad int) {
						GinkgoHelper()
						var (
							stamps []telem.TimeStamp
							values []string
						)
						for m := int64(10_000); m <= 19_000; m += 1_000 {
							stamps = append(stamps, ms(m))
							values = append(values, "v"+strconv.Itoa(version)+
								strings.Repeat("_", pad)+"@"+strconv.FormatInt(m, 10))
						}
						fr := telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						})
						Expect(commitOn(ctx, db, idx, stamps[0], types, fr)).
							To(Succeed())
					}
					write(0, 12)
					iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Bounds:        telem.TimeRangeMax,
						Channels:      []cesium.ChannelKey{str},
						AutoChunkSize: 4,
					}))
					DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
					read := func() []string {
						var out []string
						for _, s := range iter.Value().Get(str).Series {
							for _, v := range s.Unmarshal[string]() {
								out = append(out, strings.ReplaceAll(v, "_", ""))
							}
						}
						return out
					}
					Expect(iter.SeekFirst(ctx)).To(BeTrue())
					Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
					Expect(read()).To(Equal([]string{
						"v0@10000", "v0@11000", "v0@12000", "v0@13000",
					}))
					Expect(db.DeleteTimeRange(
						ctx,
						keys,
						nil,
						(10 * telem.SecondTS).Range(20*telem.SecondTS),
					)).To(Succeed())
					write(1, 0)
					// The bound makes a read that does not end fail instead of hang.
					var after []string
					for n := 0; n < 20 && iter.Next(ctx, cesium.AutoSpan); n++ {
						after = append(after, read()...)
					}
					Expect(iter.Error()).To(Succeed())
					Expect(after).To(Equal([]string{
						"v1@14000", "v1@15000", "v1@16000",
						"v1@17000", "v1@18000", "v1@19000",
					}))
				},
			)
		})
	}
})
