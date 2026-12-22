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
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// movedWriter is one writer of the walk, whose clock is off by its offset.
type movedWriter struct {
	*cesium.Writer
	clock  cesium.ChannelKey
	offset telem.TimeSpan
	sent   telem.TimeStamp
}

// Each entry walks one data channel at random through writers whose clocks differ by up
// to 5 s. Control moves by a handoff, a takeover, or a close, also twice in a row and
// back to a writer that held the channel before. The model is exact: a sample is stored
// at the later of its own stamp and the last stored stamp plus 1 ns.
var _ = Describe("Check: moved stamps over a walk of handoffs", func() {
	DescribeTable("Should store each sample once, at the stamp of the model",
		func(ctx SpecContext, picked bool) {
			for walk := range uint64(200) {
				var (
					rng     = rand.New(rand.NewPCG(walk, 8169))
					disk    = MustSucceed(fault.New(fault.Config{}))
					clock   = GenerateChannelKey()
					data    = GenerateChannelKey()
					chTypes = map[cesium.ChannelKey]telem.DataType{
						clock: telem.TimestampT, data: telem.Int64T,
					}
					lease = &clockLease{}
					db    = openDBOnFS(
						ctx, disk, cesium.WithPointerLog(),
						cesium.WithClockKeys(lease.take),
					)
				)
				db.SetRecordedClocks([]cesium.ChannelKey{clock})
				stop := StartRun(db.Run)
				var steps []string
				failed := true
				defer func() {
					if failed {
						AddReportEntry(
							fmt.Sprintf("walk %d", walk),
							strings.Join(steps, "\n"),
						)
						println("DUMP walk", walk, strings.Join(steps, " | "))
					}
				}()
				open := func() *movedWriter {
					GinkgoHelper()
					w := &movedWriter{
						clock: clock,
						offset: telem.TimeSpan(
							rng.Int64N(int64(10*telem.Second)),
						) - 5*telem.Second,
					}
					cfg := cesium.WriterConfig{
						Types: chTypes, Start: telem.SecondTS, Inheriting: true,
					}
					if picked {
						cfg.Groups = []cesium.Group{{Keys: []cesium.ChannelKey{data}}}
					} else {
						cfg.Channels = []cesium.ChannelKey{clock, data}
						cfg.Clock = clock
					}
					w.Writer = MustSucceed(db.OpenWriter(ctx, cfg))
					if picked {
						w.clock = w.Clocks()[0]
					}
					return w
				}
				writers := []*movedWriter{open(), open(), open()}
				var (
					holder      = writers[0]
					free        bool
					now         = 100 * telem.SecondTS
					last        telem.TimeStamp
					next        int64
					synced      int
					values      []int64
					stamps      = make(map[cesium.ChannelKey][]telem.TimeStamp)
					moved       uint64
					largest     telem.TimeSpan
					wantMoved   uint64
					wantLargest telem.TimeSpan
				)
				take := func(w *movedWriter) {
					GinkgoHelper()
					all, _ := w.TakeMoved()
					for _, m := range all {
						Expect(m.Key).To(Equal(data))
						moved += m.Count
						largest = max(largest, m.Largest)
					}
				}
				for range 2 + walk/5 {
					// After its holder closes, the next writer claims the channel by a
					// write,
					// before an open can take it.
					switch at := rng.IntN(10); {
					case free || at < 6:
						free = false
						n := 1 + rng.IntN(3)
						sent, vs := make([]telem.TimeStamp, n), make([]int64, n)
						for i := range n {
							now += telem.TimeStamp(
								1 + rng.Int64N(int64(500*telem.Millisecond)),
							)
							sent[i] = now + telem.TimeStamp(holder.offset)
							vs[i] = next
							next++
							stored := max(sent[i], last+1)
							if stored != sent[i] {
								wantMoved++
								wantLargest = max(
									wantLargest,
									telem.TimeSpan(stored-sent[i]),
								)
							}
							last = stored
							stamps[holder.clock] = append(stamps[holder.clock], stored)
						}
						steps = append(
							steps,
							fmt.Sprintf("write %v, last stored %v", sent, last),
						)
						values = append(values, vs...)
						MustSucceed2(holder.Write(ctx, telem.MultiFrame(
							[]cesium.ChannelKey{holder.clock, data},
							[]telem.Series{telem.NewSeries(sent), telem.NewSeries(vs)},
						), nil))
						if rng.IntN(3) > 0 {
							mustCommit(ctx, holder.Writer)
						}
						if rng.IntN(5) == 0 {
							mustCommit(ctx, holder.Writer)
							Expect(holder.Sync(ctx)).To(Succeed())
							synced = len(values)
						}
					case at < 9:
						t := rng.IntN(len(writers))
						to := writers[t]
						if to == holder {
							continue
						}
						steps = append(steps, fmt.Sprintf("move to %d", t))
						if picked {
							Expect(db.Takeover(ctx, holder.Writer, to.Writer, data)).
								To(Succeed(), "walk %d", walk)
						} else {
							Expect(db.Handoff(ctx, clock, holder.Writer, to.Writer)).
								To(Succeed(), "walk %d", walk)
						}
						take(holder)
						holder = to
					default:
						i := rng.IntN(len(writers))
						closed := writers[i]
						steps = append(
							steps,
							fmt.Sprintf("close %d, holder %t", i, closed == holder),
						)
						// A writer that opens after the close takes no channel over.
						opened := open()
						mustCommit(ctx, closed.Writer)
						take(closed)
						Expect(closed.Close(ctx)).To(Succeed(), "walk %d", walk)
						writers[i] = opened
						if closed == holder {
							holder = writers[(i+1)%len(writers)]
							free = true
							synced = len(values)
						}
					}
				}
				mustCommit(ctx, holder.Writer)
				read := func(db *cesium.DB) (got []int64) {
					GinkgoHelper()
					for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
						Get(data).Series {
						got = append(got, s.Unmarshal[int64]()...)
					}
					return got
				}
				Expect(read(db)).To(Equal(values), "walk %d", walk)
				for key, want := range stamps {
					var got []telem.TimeStamp
					for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
						Get(key).Series {
						got = append(got, s.Unmarshal[telem.TimeStamp]()...)
					}
					Expect(got).To(Equal(want), "walk %d, clock %d", walk, key)
				}
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				for _, w := range writers {
					take(w)
					Expect(w.Close(ctx)).To(Succeed())
				}
				Expect(moved).To(Equal(wantMoved), "walk %d", walk)
				Expect(largest).To(Equal(wantLargest), "walk %d", walk)
				stop()
				Expect(db.Close(ctx)).To(Succeed())

				db = openDBOnFS(
					ctx, image, cesium.WithPointerLog(),
					cesium.WithClockKeys(lease.take),
				)
				db.SetRecordedClocks([]cesium.ChannelKey{clock})
				stop = StartRun(db.Run)
				got := read(db)
				Expect(len(got)).To(BeNumerically(">=", synced), "walk %d", walk)
				// A crash before the first sync can leave no sample.
				Expect(
					slices.Equal(got, values[:len(got)]),
				).To(BeTrue(), "walk %d", walk)
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				failed = false
			}
		},
		Entry("of a whole clock", SpecTimeout(time.Minute), false),
		Entry("between two clocks", SpecTimeout(time.Minute), true),
	)
})
