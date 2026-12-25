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
	"math/rand/v2"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Deletes at the same time as writes, syncs, reads, and rewrites",
	func() {
		DescribeTable(
			"Should delete each saved sample before the newest one, and lose no "+
				"other",
			func(ctx SpecContext, derives bool) {
				// Each writer writes batches of batch samples, one sample each second
				// from
				// second 1 on, and each sample holds its second.
				const (
					batch, batches = 1 << 11, 1 << 6
					last           = batch * batches
				)
				var (
					mem           = xfs.NewMem()
					errs          errorLog
					db            = openDBOnFS(ctx, mem, errs.handler())
					stop          = StartRun(db.Run)
					idx, src, out = GenerateChannelKey(), GenerateChannelKey(),
						GenerateChannelKey()
					keys  = []cesium.ChannelKey{idx, src}
					types = testutil.Types(
						testutil.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: src, Index: idx, DataType: telem.Int64T},
						testutil.Channel{Key: out, Index: idx, DataType: telem.Int64T},
					)
					// saved is the last second that each of src and out holds durably.
					saved = map[cesium.ChannelKey]*atomic.Int64{src: {}, out: {}}
					wg    sync.WaitGroup
					ended = make(chan struct{})
				)
				// write writes batch i of w, whose stamps go in under clock, and
				// commits it. It
				// syncs each third batch.
				write := func(w *cesium.Writer, clock, key cesium.ChannelKey, i int) {
					GinkgoHelper()
					stamps, values := make(
						[]telem.TimeStamp,
						batch,
					), make(
						[]int64,
						batch,
					)
					for j := range batch {
						values[j] = int64(i*batch + j + 1)
						stamps[j] = telem.TimeStamp(values[j]) * telem.SecondTS
					}
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{clock, key},
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					if i%3 == 0 {
						Expect(w.Sync(ctx)).To(Succeed())
						saved[key].Store(int64((i + 1) * batch))
					}
				}
				// read returns the first and last second that key holds. It checks that
				// the
				// seconds between them have no gap and that each series is at its time.
				read := func(ctx context.Context, db *cesium.DB, key cesium.ChannelKey) (
					first, end int64,
				) {
					GinkgoHelper()
					for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
						Get(key).Series {
						values := s.Unmarshal[int64]()
						if key == idx {
							for i := range values {
								values[i] /= int64(telem.SecondTS)
							}
						}
						if first == 0 {
							first, end = values[0], values[0]-1
						}
						// A series can start right after the stamp before its first
						// one.
						Expect(s.TimeRange.Start).To(And(
							BeNumerically(
								">",
								telem.TimeStamp(values[0]-1)*telem.SecondTS,
							),
							BeNumerically(
								"<=",
								telem.TimeStamp(values[0])*telem.SecondTS,
							),
						))
						Expect(s.TimeRange.End).To(Equal(
							telem.TimeStamp(values[len(values)-1])*telem.SecondTS + 1,
						))
						for _, v := range values {
							if end++; v != end {
								Fail("a sample is missing or out of order")
							}
						}
					}
					return first, end
				}

				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys, Types: types, Clock: idx, Start: telem.SecondTS,
				}))
				write(w, idx, src, 0)
				var timed *cesium.Writer
				if derives {
					timed = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Groups: []cesium.Group{
							{TimeOf: src, Keys: []cesium.ChannelKey{out}},
						},
						Types: types,
						Start: telem.SecondTS,
					}))
					keys = append(keys, out)
				}
				written := make(chan int, batches)
				written <- 0
				wg.Go(func() {
					defer GinkgoRecover()
					defer close(written)
					for i := 1; i < batches; i++ {
						write(w, idx, src, i)
						written <- i
					}
				})
				wg.Go(func() {
					defer GinkgoRecover()
					defer close(ended)
					for i := range written {
						if derives {
							write(timed, timed.Clocks()[0], out, i)
						}
					}
				})
				deletes := 0
				wg.Go(func() {
					defer GinkgoRecover()
					rng := rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 1))
					for {
						select {
						case <-ended:
							return
						default:
						}
						durable := map[cesium.ChannelKey]int64{
							src: saved[src].Load(), out: saved[out].Load(),
						}
						taken, end := keys, rng.Int64N(last*5/4)
						if derives && deletes%2 == 0 {
							// The writer of out still needs the later samples of src.
							end = min(end, durable[out])
						} else if derives {
							taken = keys[2:]
						}
						Expect(db.DeleteTimeRange(
							ctx, taken, nil, telem.NewRangeSeconds(0, int(end)),
						)).To(Succeed())
						deletes++
						for _, key := range taken {
							if key != idx && durable[key] > 0 {
								first, _ := read(ctx, db, key)
								Expect(first).
									To(BeNumerically(">=", min(end, durable[key])))
							}
						}
					}
				})
				wg.Go(func() {
					defer GinkgoRecover()
					for {
						select {
						case <-ended:
							return
						default:
						}
						for _, key := range keys {
							read(ctx, db, key)
						}
					}
				})
				wg.Wait()
				Expect(deletes).To(BeNumerically(">", 1))
				if derives {
					Expect(timed.Close(ctx)).To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())

				firsts := make([]int64, 0, len(keys))
				for _, key := range keys {
					first, end := read(ctx, db, key)
					Expect(end).To(BeEquivalentTo(last))
					firsts = append(firsts, first)
				}
				if derives {
					// The stamps from the start of the writer of out on stayed.
					Expect(firsts[0]).To(BeEquivalentTo(1))
				} else {
					Expect(firsts[0]).To(Equal(firsts[1]))
				}
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				db = mustOpenDBOnFS(ctx, mem, errs.handler())
				for i, key := range keys {
					first, end := read(ctx, db, key)
					Expect([]int64{first, end}).To(Equal([]int64{firsts[i], last}))
				}
				Expect(
					db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax),
				).To(Succeed())
				Eventually(func(g Gomega) {
					for _, key := range keys {
						infos, err := mem.List(channelKeyToPath(key))
						g.Expect(err).ToNot(HaveOccurred())
						for _, info := range infos {
							g.Expect(info.Name()).ToNot(HaveSuffix(".seg"))
						}
					}
				}).Should(Succeed())
				Expect(errs.sent()).To(BeEmpty())
			},
			Entry("beside one writer", false),
			Entry("beside a writer and one timed by its channel", true),
		)
	},
)
