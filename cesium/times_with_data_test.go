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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("TimesWithData", func() {
	const s = telem.SecondTS
	var idx, data cesium.ChannelKey
	BeforeEach(func() { idx, data = GenerateChannelKey(), GenerateChannelKey() })

	// held is the time range of samples from the second first to the second last.
	held := func(first, last telem.TimeStamp) telem.TimeRange {
		return (first * s).Range(last*s + 1)
	}
	openWriter := func(
		ctx context.Context,
		db *cesium.DB,
		start telem.TimeStamp,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    start * s,
		}))
	}
	// commit writes a sample of data at each of seconds, and commits every channel
	// except those of skipped.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		skipped []cesium.ChannelKey,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		values := make([]int64, len(seconds))
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(seconds...), telem.NewSeries(values),
			},
		))
		MustSucceed2(w.Commit(ctx, skipping(skipped...)))
	}

	Describe("One recording", func() {
		var (
			db *cesium.DB
			w  *cesium.Writer
		)
		BeforeEach(func(ctx SpecContext) {
			db = mustOpenDBOnFS(ctx, xfs.NewMem())
			w = openWriter(ctx, db, 10)
			DeferCleanup(func(ctx SpecContext) { Expect(w.Close(ctx)).To(Succeed()) })
		})

		It("Should give one time range for a domain with a pause in it", func(
			ctx SpecContext,
		) {
			commit(ctx, w, nil, 10, 11)
			commit(ctx, w, nil, 50, 51)
			Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
				Equal([]telem.TimeRange{held(10, 51)}),
			)
			Expect(db.TimesWithData(ctx, idx, telem.TimeRangeMax)).To(
				Equal([]telem.TimeRange{held(10, 51)}),
			)
		})

		It("Should start a time range at the first sample after the end of a domain",
			func(ctx SpecContext) {
				commit(ctx, w, nil, 10, 11)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				commit(ctx, w, nil, 50, 51)
				Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
					Equal([]telem.TimeRange{held(10, 11), held(50, 51)}),
				)
			})

		It("Should leave out the samples of a commit that skipped the channel", func(
			ctx SpecContext,
		) {
			commit(ctx, w, nil, 10, 11)
			commit(ctx, w, []cesium.ChannelKey{data}, 12, 13)
			Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
				Equal([]telem.TimeRange{held(10, 11)}),
			)
			Expect(db.TimesWithData(ctx, idx, telem.TimeRangeMax)).To(
				Equal([]telem.TimeRange{held(10, 13)}),
			)
		})

		It("Should leave out a deleted time range", func(ctx SpecContext) {
			commit(ctx, w, nil, 10, 11, 12, 13, 14, 15)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{data}, nil, (12 * s).Range(14*s),
			)).To(Succeed())
			Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
				Equal([]telem.TimeRange{held(10, 11), held(14, 15)}),
			)
		})

		DescribeTable("End should tell which samples the DB reports as late",
			func(ctx SpecContext, deleted telem.TimeRange, want telem.TimeStamp) {
				Expect(db.End(data)).To(BeZero())
				commit(ctx, w, nil, 10, 11, 12)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				commit(ctx, w, nil, 40)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{data}, nil, deleted,
				)).To(Succeed())
				end := db.End(data)
				Expect(end).To(Equal(want))
				var late []telem.TimeRange
				DeferCleanup(db.OnHistoryChange(func(
					_ context.Context, c cesium.HistoryChange,
				) {
					if c.Key == data && c.Kind == cesium.HistoryAdded {
						late = append(late, c.TimeRange)
					}
				}))
				w = openWriter(ctx, db, 20)
				commit(ctx, w, nil, 20)
				Expect(w.Close(ctx)).To(Succeed())
				if end > 20*s {
					Expect(late).To(Equal([]telem.TimeRange{held(20, 20)}))
				} else {
					Expect(late).To(BeEmpty())
				}
			},
			Entry("with newer samples left", (11*s).Range(13*s), 40*s+1),
			Entry("with only older samples left", (30*s).Range(50*s), 12*s+1),
			Entry("with none left", (1*s).Range(50*s), telem.TimeStamp(0)),
		)

		It("Should give no time ranges before the first commit", func(ctx SpecContext) {
			Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(BeEmpty())
		})

		DescribeTable("Should cut the time ranges to the time range of the call",
			func(ctx SpecContext, tr telem.TimeRange, want ...telem.TimeRange) {
				commit(ctx, w, nil, 10, 20)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				commit(ctx, w, nil, 30, 40)
				Expect(db.TimesWithData(ctx, data, tr)).To(Equal(want))
			},
			Entry("inside one", (12*s).Range(15*s), (12*s).Range(15*s)),
			Entry("over the end of one and the start of the next", (15*s).Range(35*s),
				(15*s).Range(20*s+1), (30*s).Range(35*s)),
			Entry("up to the first sample of one", (12*s).Range(30*s),
				(12*s).Range(20*s+1)),
			Entry("one past the first sample of one", (12*s).Range(30*s+1),
				(12*s).Range(20*s+1), (30*s).Range(30*s+1)),
		)

		DescribeTable("Should give no time ranges where the channel holds nothing",
			func(ctx SpecContext, tr telem.TimeRange) {
				commit(ctx, w, nil, 10, 20)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				commit(ctx, w, nil, 30, 40)
				Expect(db.TimesWithData(ctx, data, tr)).To(BeEmpty())
			},
			Entry("before the first sample", (1*s).Range(10*s)),
			Entry("between two domains", (21*s).Range(29*s)),
			Entry("after the last sample", (41*s).Range(50*s)),
			Entry("in an empty time range", (15*s).Range(15*s)),
		)
	})

	It("Should join the segments of one domain", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithFileSizeCap(64))
		w := openWriter(ctx, db, 10)
		for sec := telem.TimeStamp(10); sec < 100; sec++ {
			commit(ctx, w, nil, sec)
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
			Equal([]telem.TimeRange{held(10, 99)}),
		)
	})

	It("Should give a time range for each of two writers, in time order", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		for _, start := range []telem.TimeStamp{50, 10} {
			w := openWriter(ctx, db, start)
			commit(ctx, w, nil, start, start+1)
			Expect(w.Close(ctx)).To(Succeed())
		}
		Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
			Equal([]telem.TimeRange{held(10, 11), held(50, 51)}),
		)
	})

	It("Should read the segments of an old root", func(ctx SpecContext) {
		fs := xfs.NewMem()
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
		tr := held(1, 3)
		Expect(oldlayout.Write(
			fs,
			oldKey(oldlayout.Channel{
				Key: idx, Index: idx, IsIndex: true, DataType: telem.TimestampT,
			}, tr, stamps),
			oldKey(oldlayout.Channel{
				Key: data, Index: idx, DataType: telem.Int64T,
			}, tr, telem.NewSeriesV[int64](1, 2, 3)),
		)).To(Succeed())
		db := mustOpenDBOnFS(ctx, fs)
		Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(
			Equal([]telem.TimeRange{tr}),
		)
	})

	It("Should give no time ranges for a key that holds nothing", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).To(BeEmpty())
	})

	It("Should refuse a time range that ends before it starts", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		Expect(db.TimesWithData(ctx, data, (2 * s).Range(1*s))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot be after")),
		))
	})

	It("Should return ErrDBClosed after Close", func(ctx SpecContext) {
		db := openDBOnFS(ctx, xfs.NewMem())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.TimesWithData(ctx, data, telem.TimeRangeMax)).Error().To(
			MatchError(cesium.ErrDBClosed),
		)
	})

	It("Should return the error of a context that ended", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem())
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.TimesWithData(ended, data, telem.TimeRangeMax)).Error().To(
			MatchError(context.Canceled),
		)
	})

	Describe("Parts", func() {
		const domains = 1000
		var r *partLoadRun
		BeforeEach(func(ctx SpecContext) {
			r = newPartLoadRun(ctx, telem.Megabyte)
			DeferCleanup(func(ctx SpecContext) { r.close(ctx) })
			idx, data = partDelIndex, partDelData
			w := openWriter(ctx, r.db, 10)
			for i := range telem.TimeStamp(domains) {
				commit(ctx, w, nil, 10+10*i, 11+10*i)
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			}
			Expect(w.Close(ctx)).To(Succeed())
			r.switchHead(ctx)
			r.switchHead(ctx)
			_, parts := partedNewest(r.disk)
			Expect(parts).To(BeNumerically(">", 0))
			r.reopen(ctx)
		})

		It("Should give a time range for each of many short domains in parts", func(
			ctx SpecContext,
		) {
			got := MustSucceed(r.db.TimesWithData(ctx, data, telem.TimeRangeMax))
			Expect(got).To(HaveLen(domains))
			Expect(got[0]).To(Equal(held(10, 11)))
			Expect(got[domains-1]).To(Equal(held(10*domains, 10*domains+1)))
			Expect(r.db.TimesWithData(ctx, data, (100 * s).Range(111*s))).To(
				Equal([]telem.TimeRange{held(100, 101), (110 * s).Range(111 * s)}),
			)
		})

		It("Should return the error of a part that it cannot read", func(
			ctx SpecContext,
		) {
			r.hook.set(0, nil, errPartLoad)
			DeferCleanup(func() { r.hook.set(0, nil, nil) })
			Expect(r.db.TimesWithData(ctx, data, telem.TimeRangeMax)).Error().To(
				SatisfyAll(
					MatchError(errPartLoad),
					MatchError(ContainSubstring(
						"failed to read the time ranges of channel 2",
					)),
				),
			)
		})
	})
})
