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
		// closeWriters closes every writer of the spec, then checks each close, so a
		// failed close leaves no writer for a later spec.
		closeWriters := func() {
			GinkgoHelper()
			ws := writers
			writers = nil
			errs := make([]error, 0, len(ws))
			for _, w := range ws {
				errs = append(errs, w.Close())
			}
			for _, err := range errs {
				Expect(err).ToNot(HaveOccurred())
			}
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

		DescribeTable(
			"Should commit the samples of a writer of the data channel alone, "+
				"and keep each read whole, when another writer of the channel writes "+
				"samples that the index never stamps",
			func(
				ctx SpecContext,
				stamps [][]int,
				first int,
				start telem.TimeStamp,
				values []int64,
			) {
				create(ctx)
				for _, seconds := range stamps {
					ts := make([]telem.TimeStamp, len(seconds))
					for i, s := range seconds {
						ts[i] = telem.TimeStamp(s) * telem.SecondTS
					}
					c := open(ctx, ts[0], index)
					write(ctx, c, []cesium.ChannelKey{index}, telem.NewSeries(ts))
					MustSucceed2(c.Commit(ctx, nil))
				}
				keys := []cesium.ChannelKey{data}
				d := open(ctx, telem.TimeStamp(first)*telem.SecondTS, data)
				e := open(ctx, start, data)
				write(ctx, d, keys, telem.NewSeriesV(int64(10*first)))
				write(ctx, e, keys, telem.NewSeriesV(values...))
				write(ctx, d, keys, telem.NewSeriesV(int64(10*(first+1))))
				MustSucceed2(d.Commit(ctx, nil))
				expect := func() {
					GinkgoHelper()
					Expect(at(ctx, first)).To(Equal([]int64{int64(10 * first)}))
					for s := 1; s < 30; s++ {
						at(ctx, s)
					}
					Expect(all(ctx)).To(ContainElement(int64(10 * first)))
					Expect(all(ctx)).ToNot(ContainElement(BeElementOf(values)))
				}
				expect()
				closeWriters()
				expect()
				reopen(ctx)
				expect()
			},
			Entry(
				"past the end of the index domain of its start, before a later domain",
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				10*telem.SecondTS,
				[]int64{100, 101, 102, 103, 104},
			),
			Entry(
				"from a start between two stamps",
				[][]int{{10, 11, 12, 13}},
				12,
				10*telem.SecondTS+telem.SecondTS/2,
				[]int64{105},
			),
			Entry(
				"from a start in the gap between two index domains, before the later "+
					"domain",
				[][]int{{10, 11, 12}, {20, 21, 22}},
				20,
				15*telem.SecondTS,
				[]int64{150, 151},
			),
			Entry(
				"from a start in the gap between two index domains, after the domain "+
					"of the other writer",
				[][]int{{10, 11, 12}, {20, 21, 22}},
				10,
				15*telem.SecondTS,
				[]int64{150},
			),
		)
	},
)
