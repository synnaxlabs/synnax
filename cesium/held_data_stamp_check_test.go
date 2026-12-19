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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Check: the stamps of data that another holder's commit stores",
	func() {
		const index, data cesium.ChannelKey = 1, 2
		var db *cesium.DB
		BeforeEach(func() {
			DeferCleanup(func() { db = nil })
		})
		create := func(ctx SpecContext, opts ...cesium.Option) {
			GinkgoHelper()
			opened := openDBOnFS(ctx, xfs.NewMem(), opts...)
			DeferCleanup(
				func(ctx SpecContext) { Expect(opened.Close(ctx)).To(Succeed()) },
			)
			StartRun(opened.Run)
			db = opened
			createWithIndex(ctx, db, index, data, telem.Int64T)
		}
		BeforeEach(func(ctx SpecContext) { create(ctx) })
		open := func(
			ctx SpecContext,
			start telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    index,
				Start:    start,
			}))
			DeferCleanup(func() { Expect(w.Close(ctx)).To(Succeed()) })
			return w
		}
		write := func(
			ctx SpecContext,
			w *cesium.Writer,
			keys []cesium.ChannelKey,
			series ...telem.Series,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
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
		both := []cesium.ChannelKey{index, data}

		It("Should read each sample of a holder at its stamp when the holder writes "+
			"several samples in one frame", func(ctx SpecContext) {
			a := open(ctx, 1*telem.SecondTS, index, data)
			b := open(ctx, 2*telem.SecondTS, index, data)
			c := open(ctx, 4*telem.SecondTS, index)
			write(
				ctx,
				a,
				both,
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
			)
			write(
				ctx,
				b,
				both,
				telem.NewSeriesSecondsTSV(2, 3),
				telem.NewSeriesV[int64](2, 3),
			)
			write(ctx, c, []cesium.ChannelKey{index}, telem.NewSeriesSecondsTSV(4))
			MustSucceed2(c.Commit(ctx, nil))
			// The commit of a ends at its own last sample, so it stores none of the
			// samples of b.
			Expect(a.Commit(ctx, nil)).To(Equal(1*telem.SecondTS + 1))
			afterA := [][]int64{at(ctx, 1), at(ctx, 2), at(ctx, 3)}
			Expect(b.Commit(ctx, nil)).To(Equal(3*telem.SecondTS + 1))
			Expect(afterA).To(Equal([][]int64{{1}, {}, {}}))
			Expect(at(ctx, 1)).To(Equal([]int64{1}))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(at(ctx, 3)).To(Equal([]int64{3}))
			Expect(at(ctx, 4)).To(BeEmpty())
		})

		It("Should read the sample of a writer of the data channel alone at its stamp",
			func(ctx SpecContext) {
				a := open(ctx, 1*telem.SecondTS, index, data)
				b := open(ctx, 2*telem.SecondTS, index, data)
				d := open(ctx, 2*telem.SecondTS, data)
				c := open(ctx, 4*telem.SecondTS, index)
				write(
					ctx,
					a,
					both,
					telem.NewSeriesSecondsTSV(1),
					telem.NewSeriesV[int64](1),
				)
				write(
					ctx,
					b,
					both,
					telem.NewSeriesSecondsTSV(2),
					telem.NewSeriesV[int64](2),
				)
				// The sample of d takes the next position of the index, which c then
				// stamps with 4 s.
				write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](40))
				write(ctx, c, []cesium.ChannelKey{index}, telem.NewSeriesSecondsTSV(4))
				MustSucceed2(c.Commit(ctx, nil))
				// Each commit ends at the last sample of its own writer, so it stores
				// none of the later samples of the other writers.
				Expect(a.Commit(ctx, nil)).To(Equal(1*telem.SecondTS + 1))
				afterA := [][]int64{at(ctx, 1), at(ctx, 2), at(ctx, 4)}
				Expect(b.Commit(ctx, nil)).To(Equal(2*telem.SecondTS + 1))
				afterB := [][]int64{at(ctx, 1), at(ctx, 2), at(ctx, 4)}
				Expect(d.Commit(ctx, nil)).To(Equal(4*telem.SecondTS + 1))
				Expect(afterA).To(Equal([][]int64{{1}, {}, {}}))
				Expect(afterB).To(Equal([][]int64{{1}, {2}, {}}))
				Expect(at(ctx, 1)).To(Equal([]int64{1}))
				Expect(at(ctx, 2)).To(Equal([]int64{2}))
				Expect(at(ctx, 3)).To(BeEmpty())
				Expect(at(ctx, 4)).To(Equal([]int64{40}))
				Expect(at(ctx, 5)).To(BeEmpty())
			})

		// stamp opens a writer of the index alone at 10 s, and commits stamps at the
		// given seconds.
		stamp := func(ctx SpecContext, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			c := open(ctx, 10*telem.SecondTS, index)
			write(
				ctx,
				c,
				[]cesium.ChannelKey{index},
				telem.NewSeriesSecondsTSV(seconds...),
			)
			MustSucceed2(c.Commit(ctx, nil))
		}

		DescribeTable("Should read the samples that two writers of the data channel "+
			"alone write at the stamps of their positions after a domain ends", func(
			ctx SpecContext,
			stampFirst bool,
		) {
			a := open(ctx, 1*telem.SecondTS, index, data)
			write(
				ctx,
				a,
				both,
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[int64](1, 2, 3),
			)
			MustSucceed2(a.Commit(ctx, nil))
			Expect(MustSucceed(a.EndDomain(ctx, nil))).To(BeFalse())
			if stampFirst {
				stamp(ctx, 10, 11)
			}
			d := open(ctx, 10*telem.SecondTS, data)
			e := open(ctx, 10*telem.SecondTS, data)
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](100))
			write(ctx, e, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](110))
			if !stampFirst {
				stamp(ctx, 10, 11)
			}
			MustSucceed2(d.Commit(ctx, nil))
			Expect(at(ctx, 10)).To(Equal([]int64{100}))
			Expect(at(ctx, 11)).To(Or(BeEmpty(), Equal([]int64{110})))
			MustSucceed2(e.Commit(ctx, nil))
			Expect(at(ctx, 3)).To(Equal([]int64{3}))
			Expect(at(ctx, 10)).To(Equal([]int64{100}))
			Expect(at(ctx, 11)).To(Equal([]int64{110}))
			Expect(at(ctx, 12)).To(BeEmpty())
		},
			Entry("when the index stamps the positions before the writes", true),
			Entry("when the index stamps the positions after the writes", false),
		)

		DescribeTable("Should read the samples that two writers of the data channel "+
			"alone write at the stamps of their positions when the first writer "+
			"writes last", func(ctx SpecContext, stampFirst bool) {
			if stampFirst {
				stamp(ctx, 10, 11, 12)
			}
			d := open(ctx, 10*telem.SecondTS, data)
			e := open(ctx, 10*telem.SecondTS, data)
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](100))
			write(ctx, e, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](110))
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](120))
			if !stampFirst {
				stamp(ctx, 10, 11, 12)
			}
			MustSucceed2(e.Commit(ctx, nil))
			Expect(at(ctx, 10)).To(Equal([]int64{100}))
			Expect(at(ctx, 11)).To(Equal([]int64{110}))
			Expect(at(ctx, 12)).To(Or(BeEmpty(), Equal([]int64{120})))
			MustSucceed2(d.Commit(ctx, nil))
			Expect(at(ctx, 10)).To(Equal([]int64{100}))
			Expect(at(ctx, 11)).To(Equal([]int64{110}))
			Expect(at(ctx, 12)).To(Equal([]int64{120}))
			Expect(at(ctx, 13)).To(BeEmpty())
		},
			Entry("when the index stamps the positions before the writes", true),
			Entry("when the index stamps the positions after the writes", false),
		)

		It("Should read the sample of a writer of the data channel alone at its stamp "+
			"after a commit rolls the file over", func(ctx SpecContext) {
			create(ctx, cesium.WithFileSizeCap(8*telem.Byte))
			a := open(ctx, 1*telem.SecondTS, index, data)
			b := open(ctx, 3*telem.SecondTS, index, data)
			d := open(ctx, 3*telem.SecondTS, data)
			c := open(ctx, 5*telem.SecondTS, index)
			write(
				ctx,
				a,
				both,
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[int64](1, 2),
			)
			MustSucceed2(a.Commit(ctx, nil))
			write(
				ctx,
				b,
				both,
				telem.NewSeriesSecondsTSV(3),
				telem.NewSeriesV[int64](3),
			)
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](40))
			write(ctx, c, []cesium.ChannelKey{index}, telem.NewSeriesSecondsTSV(5))
			MustSucceed2(c.Commit(ctx, nil))
			MustSucceed2(b.Commit(ctx, nil))
			Expect(at(ctx, 1)).To(Equal([]int64{1}))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(at(ctx, 3)).To(Equal([]int64{3}))
			Expect(at(ctx, 4)).To(BeEmpty())
			Expect(at(ctx, 5)).To(Or(BeEmpty(), Equal([]int64{40})))
			MustSucceed2(d.Commit(ctx, nil))
			Expect(at(ctx, 3)).To(Equal([]int64{3}))
			Expect(at(ctx, 5)).To(Equal([]int64{40}))
			Expect(at(ctx, 6)).To(BeEmpty())
		})
	},
)
