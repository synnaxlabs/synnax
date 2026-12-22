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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a writer against a clock whose first handoff goes to a start in stored "+
		"data, or is refused",
	func() {
		const clock, own, other cesium.ChannelKey = 1, 2, 3
		var db *cesium.DB
		BeforeEach(func() {
			DeferCleanup(func() { db = nil })
		})
		stored := func(ctx SpecContext, key cesium.ChannelKey) (values []int64) {
			GinkgoHelper()
			frame := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
			for _, s := range frame.Get(key).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			return values
		}
		write := func(ctx SpecContext, w *cesium.Writer, stamps ...telem.TimeStamp) {
			GinkgoHelper()
			values := make([]int64, len(stamps))
			for i, t := range stamps {
				values[i] = int64(t)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{clock, own},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(stamps...),
					telem.NewSeriesV(values...),
				},
			), nil))
		}

		DescribeTable(
			"Should keep every sample at its stamp",
			func(ctx SpecContext, bounded bool, opens string) {
				db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
				types := testutil.Types(
					testutil.Channel{
						Key:      clock,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					testutil.Channel{Key: own, Index: clock, DataType: telem.Int64T},
					testutil.Channel{Key: other, Index: clock, DataType: telem.Int64T},
				)
				config := cesium.WriterConfig{
					Channels: []cesium.ChannelKey{clock, own},
					Clock:    clock,
					Start:    30 * telem.SecondTS,
					Types:    types,
				}
				last := MustOpenContext(db.OpenWriter(ctx, config))
				write(ctx, last, 30, 31)
				MustSucceed2(last.Commit(ctx, nil))
				Expect(last.Close(ctx)).To(Succeed())
				config.Start, config.Bounded = 10*telem.SecondTS, bounded
				from := MustOpenContext(db.OpenWriter(ctx, config))
				config.Bounded = false
				live := from

				// The other writer stores one sample for each visible stamp that it has
				// not written yet.
				var d *cesium.Writer
				written := 0
				stamps := []int64{10, 11, 12, 20, 21}
				follow := func(at string, visible int) {
					GinkgoHelper()
					if d == nil && at != opens {
						return
					}
					if d == nil {
						d = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
							Groups: []cesium.Group{{
								Index: clock,
								Keys:  []cesium.ChannelKey{other},
								SyncClock: func(ctx context.Context) error {
									return live.Sync(ctx)
								},
							}},
							Start: 10 * telem.SecondTS,
							Types: types,
						}))
					}
					MustSucceed2(d.Write(ctx, telem.UnaryFrame(
						other, telem.NewSeriesV(stamps[written:visible]...),
					), nil))
					written = visible
					MustSucceed2(d.Commit(ctx, nil))
					Expect(stored(ctx, other)).To(Equal(stamps[:visible]), at)
				}

				write(ctx, from, 10, 11)
				MustSucceed2(from.Commit(ctx, skipping(own)))
				follow("before the first handoff", 2)

				config.Inheriting = true
				if bounded {
					config.Start = 20 * telem.SecondTS
					refused := MustOpenContext(db.OpenWriter(ctx, config))
					Expect(db.Handoff(ctx, clock, from, refused)).To(SatisfyAll(
						MatchError(ContainSubstring("is bounded")),
						beMarked(cesium.ErrHandoffRefused),
					))
					Expect(refused.Close(ctx)).To(Succeed())
				} else {
					config.Start = 30 * telem.SecondTS
					next := MustOpenContext(db.OpenWriter(ctx, config))
					Expect(db.Handoff(ctx, clock, from, next)).To(Succeed())
					Expect(from.Close(ctx)).To(Succeed())
					from, live = next, next
				}
				// The handoff first commits the samples that the last commit held back.
				Expect(stored(ctx, own)).To(Equal([]int64{10, 11, 30, 31}))

				write(ctx, from, 12)
				MustSucceed2(from.Commit(ctx, nil))
				Expect(stored(ctx, own)).To(Equal([]int64{10, 11, 12, 30, 31}))
				follow("after the first handoff", 3)

				config.Start = 20 * telem.SecondTS
				to := MustOpenContext(db.OpenWriter(ctx, config))
				if bounded {
					Expect(from.Close(ctx)).To(Succeed())
				} else {
					Expect(db.Handoff(ctx, clock, from, to)).To(Succeed())
				}
				live = to
				write(ctx, to, 20, 21)
				MustSucceed2(to.Commit(ctx, nil))
				follow("after the last writer starts", 5)

				Expect(stored(ctx, own)).To(Equal([]int64{10, 11, 12, 20, 21, 30, 31}))
				Expect(stored(ctx, other)).To(Equal(stamps))
			},
			Entry(
				"when it opens before the first handoff, to a start in stored data",
				false,
				"before the first handoff",
			),
			Entry(
				"when it opens after the first handoff, to a start in stored data",
				false,
				"after the first handoff",
			),
			Entry(
				"when it opens after the last writer starts, to a start in stored data",
				false,
				"after the last writer starts",
			),
			Entry(
				"when it opens before the first handoff, that is refused",
				true,
				"before the first handoff",
			),
			Entry(
				"when it opens after the first handoff, that is refused",
				true,
				"after the first handoff",
			),
			Entry(
				"when it opens after the last writer starts, that is refused",
				true,
				"after the last writer starts",
			),
		)
	},
)
