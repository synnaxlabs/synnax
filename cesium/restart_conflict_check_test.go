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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: a write that claims a stamp that another writer of its data channel wrote",
	func() {
		const idx, data cesium.ChannelKey = 1, 2
		var (
			db      *cesium.DB
			mu      sync.Mutex
			handled []error
		)
		reports := func() []error {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(handled)
		}
		// create opens the database with o, and writes each session of stamps of the
		// index, in seconds, with a writer of its own.
		create := func(ctx SpecContext, sessions [][]int, o ...cesium.Option) {
			GinkgoHelper()
			mu.Lock()
			handled = nil
			mu.Unlock()
			o = append([]cesium.Option{cesium.WithErrorHandler(func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			})}, o...)
			opened := openDBOnFS(ctx, xfs.NewMem(), o...)
			DeferCleanup(func() { Expect(opened.Close()).To(Succeed()) })
			db = opened
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			for _, seconds := range sessions {
				ts := make([]telem.TimeStamp, len(seconds))
				for i, sec := range seconds {
					ts[i] = telem.TimeStamp(sec) * telem.SecondTS
				}
				c := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx},
					Clock:    idx,
					Start:    ts[0],
				}))
				// One commit per stamp, so a file size cap rolls each stamp into a file
				// and a domain of its own, which continues the domain before it.
				for _, t := range ts {
					MustSucceed2(
						c.Write(ctx, telem.UnaryFrame(idx, telem.NewSeriesV(t)), nil),
					)
					MustSucceed2(c.Commit(ctx, nil))
				}
				Expect(c.Close()).To(Succeed())
			}
		}
		// open opens a writer of the data channel alone that starts at second s.
		open := func(ctx SpecContext, s int) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{data},
				Clock:    idx,
				Start:    telem.TimeStamp(s) * telem.SecondTS,
			}))
		}
		frame := func(values ...int64) cesium.Frame {
			return telem.UnaryFrame(data, telem.NewSeriesV(values...))
		}
		// at returns the samples of the data channel that a read of the second that
		// starts at second s returns.
		at := func(ctx SpecContext, s int) []int64 {
			GinkgoHelper()
			series := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(s, s+1), data)).
				Get(data)
			out := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}

		DescribeTable("Should drop the write with one report and no error, change "+
			"nothing, and let the other writer go on", func(
			ctx SpecContext,
			sessions [][]int,
			first, start int,
			values []int64,
			o ...cesium.Option,
		) {
			create(ctx, sessions, o...)
			d := open(ctx, first)
			MustSucceed2(d.Write(ctx, frame(int64(10*first)), nil))
			e := open(ctx, start)
			MustSucceed2(e.Write(ctx, frame(values...), nil))
			for s := 10; s <= 13; s++ {
				Expect(at(ctx, s)).To(BeEmpty())
			}
			MustSucceed2(d.Write(ctx, frame(int64(10*(first+1))), nil))
			MustSucceed2(d.Commit(ctx, nil))
			for s := 10; s <= 13; s++ {
				if s == first || s == first+1 {
					Expect(at(ctx, s)).To(Equal([]int64{int64(10 * s)}))
				} else {
					Expect(at(ctx, s)).To(BeEmpty())
				}
			}
			Expect(d.Close()).To(Succeed())
			Expect(e.Close()).To(Succeed())
			Eventually(reports).Should(HaveLen(1))
			Consistently(reports, 250*time.Millisecond).Should(HaveLen(1))
			Expect(reports()).To(ConsistOf(MatchError(index.ErrDiscontinuous)))
		},
			Entry(
				"at the stamp of the first sample of the other writer",
				[][]int{{10, 11, 12, 13}},
				10,
				10,
				[]int64{110},
			),
			Entry(
				"from a stamp before the samples of the other writer into them",
				[][]int{{10, 11, 12, 13}},
				11,
				10,
				[]int64{100, 101},
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"stamp of the index",
				[][]int{{10, 11, 12, 13}},
				11,
				10,
				[]int64{100, 101, 102, 103, 104},
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"stamp of the index, with each stamp of the index in its own file",
				[][]int{{10, 11, 12, 13}},
				12,
				10,
				[]int64{100, 101, 102, 103, 104},
				cesium.WithFileSizeCap(8*telem.Byte),
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"file of a run of index files, before a later index domain",
				[][]int{{10, 11, 12, 13}, {20, 21, 22}},
				12,
				10,
				[]int64{100, 101, 102, 103, 104},
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)

		DescribeTable("Should commit the domain of the other writer up to the drop, "+
			"and return its end, when the writer whose write dropped commits", func(
			ctx SpecContext,
			sessions [][]int,
			first, start int,
			values []int64,
			o ...cesium.Option,
		) {
			create(ctx, sessions, o...)
			d := open(ctx, first)
			MustSucceed2(d.Write(ctx, frame(int64(10*first)), nil))
			e := open(ctx, start)
			MustSucceed2(e.Write(ctx, frame(values...), nil))
			By("Committing the writer whose write dropped")
			end, skipped := MustSucceed2(e.Commit(ctx, nil))
			committed := at(ctx, first)
			MustSucceed2(d.Write(ctx, frame(int64(10*(first+1))), nil))
			MustSucceed2(d.Commit(ctx, nil))
			Expect(d.Close()).To(Succeed())
			Expect(e.Close()).To(Succeed())
			Expect(skipped).To(BeFalse())
			Expect(end).To(Equal(telem.TimeStamp(first)*telem.SecondTS + 1))
			Expect(committed).To(Equal([]int64{int64(10 * first)}))
			for s := 10; s <= 13; s++ {
				if s == first || s == first+1 {
					Expect(at(ctx, s)).To(Equal([]int64{int64(10 * s)}))
				} else {
					Expect(at(ctx, s)).To(BeEmpty())
				}
			}
			Eventually(reports).Should(HaveLen(1))
			Consistently(reports, 250*time.Millisecond).Should(HaveLen(1))
			Expect(reports()).To(ConsistOf(MatchError(index.ErrDiscontinuous)))
		},
			Entry(
				"at the stamp of the first sample of the other writer",
				[][]int{{10, 11, 12, 13}},
				10,
				10,
				[]int64{110},
			),
			Entry(
				"from a stamp before the samples of the other writer into them",
				[][]int{{10, 11, 12, 13}},
				11,
				10,
				[]int64{100, 101},
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"stamp of the index",
				[][]int{{10, 11, 12, 13}},
				11,
				10,
				[]int64{100, 101, 102, 103, 104},
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"stamp of the index, with each stamp of the index in its own file",
				[][]int{{10, 11, 12, 13}},
				12,
				10,
				[]int64{100, 101, 102, 103, 104},
				cesium.WithFileSizeCap(8*telem.Byte),
			),
			Entry(
				"from a stamp before the samples of the other writer past the last "+
					"file of a run of index files, before a later index domain",
				[][]int{{10, 11, 12, 13}, {20, 21, 22}},
				12,
				10,
				[]int64{100, 101, 102, 103, 104},
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)
	},
)
