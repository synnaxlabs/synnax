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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: chunk reads that hold the index across deletes and garbage "+
	"collections", func() {
	for fsName, makeFS := range FileSystems {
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
						cesium.WithGCConfig(cesium.GCConfig{
							MaxGoroutine: 10,
							TryInterval:  10 * telem.Millisecond.Duration(),
							Threshold:    math.SmallestNonzeroFloat32,
						}),
						cesium.WithFileSizeCap(16*telem.Byte),
					)
					idx, a := GenerateChannelKey(), GenerateChannelKey()
					keys := []cesium.ChannelKey{idx, a}
					types := testutil.Types(
						testutil.Channel{
							Key:      idx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						testutil.Channel{Key: a, Index: idx, DataType: telem.Int64T},
					)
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
						w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: keys,
							Clock:    idx,
							Start:    stamps[0],
							Types:    types,
						}))
						MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						}), nil))
						MustSucceed2(w.Commit(ctx, nil))
						Expect(w.Close(ctx)).To(Succeed())
					}
					// Two domains before the read, each in its own file.
					write(1, 2)
					write(3, 5)
					write(10, 19)
					bounds := (10 * telem.SecondTS).Range(20 * telem.SecondTS)
					read := func(iter *cesium.Iterator) []int64 {
						series := iter.Value().Get(a)
						out := make([]int64, 0, series.Len())
						for _, s := range series.Series {
							out = append(out, s.Unmarshal[int64]()...)
						}
						return out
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
							first := channelKeyToPath(idx) + "/1.domain"
							Eventually(func(g Gomega) int64 {
								info, err := fs.Stat(first)
								if err != nil {
									g.Expect(fs.Exists(first)).To(BeFalse())
									return 0
								}
								return info.Size()
							}).WithTimeout(10 * time.Second).Should(BeZero())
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
