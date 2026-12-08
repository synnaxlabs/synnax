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
		BeforeEach(func(ctx SpecContext) {
			db = openDBOnFS(ctx, xfs.NewMem())
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
		})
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
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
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
			MustSucceed2(a.Commit(ctx, nil))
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
				MustSucceed2(a.Commit(ctx, nil))
				Expect(at(ctx, 1)).To(Equal([]int64{1}))
				Expect(at(ctx, 2)).To(Equal([]int64{2}))
				Expect(at(ctx, 3)).To(BeEmpty())
				// The commit of a may or may not store the sample of d, which d has not
				// committed, but a read finds it only at its stamp.
				Expect(at(ctx, 4)).To(Or(BeEmpty(), Equal([]int64{40})))
				Expect(at(ctx, 5)).To(BeEmpty())
			})
	},
)
