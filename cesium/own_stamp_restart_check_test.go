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
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a write of the index and a data channel after an unstamped "+
	"sample of another writer of the data channel", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			const idx, data cesium.ChannelKey = 1, 2
			var (
				fs      xfs.FS
				db      *cesium.DB
				stopRun func()
				mu      sync.Mutex
				handled []error
			)
			BeforeEach(func() {
				DeferCleanup(func() { fs, db = nil, nil })
			})
			handle := cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			})
			reports := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(handled)
			}
			BeforeEach(func(ctx SpecContext) {
				mu.Lock()
				handled = nil
				mu.Unlock()
				fs = openFS()
				db = openDBOnFS(ctx, fs, handle)
				DeferCleanup(
					func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) },
				)
				stopRun = StartRun(db.Run)
				createWithIndex(ctx, db, idx, data, telem.Int64T)
			})
			reopen := func(ctx SpecContext) {
				GinkgoHelper()
				stopRun()
				Expect(db.Close(ctx)).To(Succeed())
				db = openDBOnFS(ctx, fs, handle)
				stopRun = StartRun(db.Run)
			}
			read := func(
				ctx SpecContext,
				tr telem.TimeRange,
				key cesium.ChannelKey,
			) []int64 {
				GinkgoHelper()
				series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
				out := make([]int64, 0, series.Len())
				for _, s := range series.Series {
					out = append(out, s.Unmarshal[int64]()...)
				}
				return out
			}
			// openBoth opens a writer of the data channel alone at 5 s that writes 50
			// and does not commit. Then it opens a writer of the index and the data
			// channel at 1 ns. The caller registers the Close of the second writer.
			openBoth := func(ctx SpecContext) (a, b *cesium.Writer) {
				GinkgoHelper()
				a = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{data},
					Clock:    idx,
					Start:    5 * telem.SecondTS,
				}))
				MustSucceed2(a.Write(
					ctx,
					telem.UnaryFrame(data, telem.NewSeriesV[int64](50)),
					nil,
				))
				b = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, data},
					Clock:    idx,
					Start:    1,
				}))
				return a, b
			}
			// stampedAt returns a frame of the stamp s and the value 7.
			stampedAt := func(s telem.TimeStamp) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeries([]telem.TimeStamp{s}),
						telem.NewSeriesV[int64](7),
					},
				)
			}

			DescribeTable(
				"Should store the write at its own stamp, with no error and no report",
				func(ctx SpecContext, s telem.TimeStamp) {
					a, b := openBoth(ctx)
					DeferCloseContext(b)
					MustSucceed2(b.Write(ctx, stampedAt(s), nil))
					Expect(MustSucceed2(b.Commit(ctx, nil))).To(Equal(s + 1))
					check := func(when string) {
						GinkgoHelper()
						Expect(read(ctx, s.SpanRange(1), data)).
							To(Equal([]int64{7}), when)
						Expect(read(ctx, telem.TimeRangeMax, data)).
							To(Equal([]int64{7}), when)
						Expect(read(ctx, telem.TimeRangeMax, idx)).
							To(Equal([]int64{int64(s)}), when)
					}
					check("while open")
					Expect(reports()).To(BeEmpty())
					Expect(a.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
					check("after both Closes")
					Consistently(reports, 250*time.Millisecond).Should(BeEmpty())
					reopen(ctx)
					check("after a reopen")
					Expect(reports()).To(BeEmpty())
				},
				Entry("at 0 ns", telem.TimeStamp(0)),
				Entry("at 1 ns", telem.TimeStamp(1)),
				Entry("at 1 s", 1*telem.SecondTS),
				Entry("at 4 s", 4*telem.SecondTS),
				Entry("at 6 s", 6*telem.SecondTS),
			)

			It(
				"Should refuse a write whose stamp falls on the unstamped sample of the "+
					"other writer at the write, its commit, and its Close, and store no "+
					"sample there",
				func(
					ctx SpecContext,
				) {
					a, b := openBoth(ctx)
					DeferCleanup(func() {
						Expect(b.Close(ctx)).To(MatchError(index.ErrDiscontinuous))
					})
					Expect(b.Write(ctx, stampedAt(5*telem.SecondTS), nil)).
						Error().To(MatchError(index.ErrDiscontinuous))
					Expect(b.Commit(ctx, nil)).
						Error().To(MatchError(index.ErrDiscontinuous))
					check := func(when string) {
						GinkgoHelper()
						Expect(read(ctx, telem.TimeRangeMax, data)).To(BeEmpty(), when)
						Expect(read(ctx, telem.TimeRangeMax, idx)).To(BeEmpty(), when)
					}
					check("while open")
					Expect(a.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(MatchError(index.ErrDiscontinuous))
					check("after both Closes")
					reopen(ctx)
					check("after a reopen")
				},
			)
		})
	}
})
