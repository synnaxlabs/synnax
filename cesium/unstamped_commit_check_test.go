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
	"Check: a shared commit and the data samples that the index does not stamp yet",
	func() {
		const index, data cesium.ChannelKey = 1, 2
		var (
			db      *cesium.DB
			fs      xfs.FS
			opts    []cesium.Option
			writers []*cesium.Writer
		)
		closeWriters := func() {
			GinkgoHelper()
			for _, w := range writers {
				Expect(w.Close()).To(Succeed())
			}
			writers = nil
		}
		create := func(ctx SpecContext, o ...cesium.Option) {
			GinkgoHelper()
			fs, opts = xfs.NewMem(), o
			db = openDBOnFS(ctx, fs, opts...)
			DeferCleanup(func() { Expect(db.Close()).To(Succeed()) })
			DeferCleanup(closeWriters)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: index, DataType: telem.Int64T},
			)).To(Succeed())
		}
		reopen := func(ctx SpecContext) {
			GinkgoHelper()
			closeWriters()
			Expect(db.Close()).To(Succeed())
			db = openDBOnFS(ctx, fs, opts...)
		}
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
			writers = append(writers, w)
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
		read := func(ctx SpecContext, tr telem.TimeRange) []int64 {
			GinkgoHelper()
			series := MustSucceed(db.Read(ctx, tr, data)).Get(data)
			out := make([]int64, 0, series.Len())
			for _, s := range series.Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}
		// at returns the samples of the data channel that a read of the second that
		// starts at second s returns.
		at := func(ctx SpecContext, s int) []int64 {
			GinkgoHelper()
			return read(ctx, telem.NewRangeSeconds(s, s+1))
		}
		all := func(ctx SpecContext) []int64 {
			GinkgoHelper()
			return read(ctx, telem.TimeRangeMax)
		}
		// commitBeforeStamp opens a holder a of both channels, a holder d of the data
		// channel alone, and a holder c of the index alone. a writes the samples 1 and
		// 2 at 1 s and 2 s, and d writes the sample 40, which the index does not stamp
		// yet. Then a commits. It returns d and c.
		commitBeforeStamp := func(ctx SpecContext) (*cesium.Writer, *cesium.Writer) {
			GinkgoHelper()
			a := open(ctx, 1*telem.SecondTS, index, data)
			d := open(ctx, 2*telem.SecondTS, data)
			c := open(ctx, 4*telem.SecondTS, index)
			write(
				ctx,
				a,
				[]cesium.ChannelKey{index, data},
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[int64](1, 2),
			)
			write(ctx, d, []cesium.ChannelKey{data}, telem.NewSeriesV[int64](40))
			MustSucceed2(a.Commit(ctx, nil))
			Expect(at(ctx, 1)).To(Equal([]int64{1}))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
			return d, c
		}

		DescribeTable("Should store a data sample only at the stamp that the index "+
			"gives it later", func(ctx SpecContext, o ...cesium.Option) {
			create(ctx, o...)
			d, c := commitBeforeStamp(ctx)
			write(ctx, c, []cesium.ChannelKey{index}, telem.NewSeriesSecondsTSV(4))
			MustSucceed2(c.Commit(ctx, nil))
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(at(ctx, 3)).To(BeEmpty())
			Expect(at(ctx, 4)).To(Or(BeEmpty(), Equal([]int64{40})))
			MustSucceed2(d.Commit(ctx, nil))
			expect := func() {
				GinkgoHelper()
				Expect(at(ctx, 1)).To(Equal([]int64{1}))
				Expect(at(ctx, 2)).To(Equal([]int64{2}))
				Expect(at(ctx, 3)).To(BeEmpty())
				Expect(at(ctx, 4)).To(Equal([]int64{40}))
				Expect(all(ctx)).To(Equal([]int64{1, 2, 40}))
			}
			expect()
			reopen(ctx)
			expect()
		},
			Entry("in one file"),
			Entry(
				"when the commit rolls the file over",
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)

		DescribeTable("Should not store a data sample that no stamp reaches when "+
			"its writer closes without a commit", func(
			ctx SpecContext,
			o ...cesium.Option,
		) {
			create(ctx, o...)
			commitBeforeStamp(ctx)
			closeWriters()
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
			reopen(ctx)
			Expect(at(ctx, 2)).To(Equal([]int64{2}))
			Expect(all(ctx)).To(Equal([]int64{1, 2}))
		},
			Entry("in one file"),
			Entry(
				"when the commit rolls the file over",
				cesium.WithFileSizeCap(8*telem.Byte),
			),
		)
	},
)
