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
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Units", func() {
	const (
		s = telem.SecondTS
		// psi and bar are the keys of two units. Cesium never reads their meaning.
		psi, bar uint16 = 7, 8
	)
	// writeUnit writes values to data in unit, at a stamp for each second from start.
	writeUnit := func(
		ctx context.Context,
		db *cesium.DB,
		idx, data cesium.ChannelKey,
		unit uint16,
		start telem.TimeStamp,
		values telem.Series,
	) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, values.DataType)...),
			Units:    map[cesium.ChannelKey]uint16{idx: bar, data: unit},
			Clock:    idx,
			Channels: keys,
			Start:    start * s,
		}))
		stamps := make([]telem.TimeStamp, values.Len())
		for i := range stamps {
			stamps[i] = (start + telem.TimeStamp(i)) * s
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			keys,
			[]telem.Series{telem.NewSeries(stamps), values},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// stretch holds the values of neighboring samples that have one unit.
	type stretch struct {
		unit   uint16
		values []float64
	}
	// stretches returns the samples of data in db as stretches in time order.
	stretches := func(
		ctx context.Context,
		db *cesium.DB,
		data cesium.ChannelKey,
	) []stretch {
		GinkgoHelper()
		var out []stretch
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		for _, sr := range fr.Get(data).Series {
			if n := len(out); n == 0 || out[n-1].unit != sr.Unit {
				out = append(out, stretch{unit: sr.Unit})
			}
			last := &out[len(out)-1]
			last.values = append(last.values, sr.Unmarshal[float64]()...)
		}
		return out
	}

	// span returns the range of samples of unit at each second from start to end.
	span := func(unit uint16, start, end telem.TimeStamp) cesium.UnitRange {
		return cesium.UnitRange{
			Unit:      unit,
			TimeRange: telem.TimeRange{Start: start * s, End: (end-1)*s + 1},
		}
	}
	// goOn returns a span that starts at the end of the one before it, a second before
	// its first sample.
	goOn := func(unit uint16, start, end telem.TimeStamp) cesium.UnitRange {
		u := span(unit, start, end)
		u.TimeRange.Start = (start-1)*s + 1
		return u
	}

	Describe("On a small DB", func() {
		var (
			fs        xfs.FS
			db        *cesium.DB
			stop      func()
			idx, data cesium.ChannelKey
		)
		BeforeEach(func(ctx SpecContext) {
			fs = xfs.NewMem()
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			db = openDBOnFS(ctx, fs)
			stop = StartRun(db.Run)
			DeferCleanup(func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				fs, db, stop = nil, nil, nil
			})
		})
		write := func(
			ctx context.Context,
			unit uint16,
			start telem.TimeStamp,
			values telem.Series,
		) {
			GinkgoHelper()
			writeUnit(ctx, db, idx, data, unit, start, values)
		}

		It("Should go on with the segment of the same unit, and start a segment for a "+
			"new one", func(ctx SpecContext) {
			write(ctx, psi, 10, telem.NewSeriesV(1.0, 2))
			write(ctx, psi, 12, telem.NewSeriesV(3.0))
			Expect(segmentSizes(fs, data)).To(HaveLen(1))
			write(ctx, bar, 13, telem.NewSeriesV(4.0))
			Expect(segmentSizes(fs, data)).To(HaveLen(2))
			write(ctx, 0, 14, telem.NewSeriesV(5.0))
			Expect(segmentSizes(fs, data)).To(HaveLen(3))
			Expect(segmentSizes(fs, idx)).To(HaveLen(1), "stamps have no unit")
			write(ctx, psi, 15, telem.NewSeriesV(6.0))
			Expect(stretches(ctx, db, data)).To(Equal([]stretch{
				{psi, []float64{1, 2, 3}},
				{bar, []float64{4}},
				{0, []float64{5}},
				{psi, []float64{6}},
			}))
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx))
			Expect(fr.Get(idx).Series).To(HaveEach(HaveField("Unit", BeZero())))
		})

		It("Should give the unit of the writer to each series that a write returns",
			func(ctx SpecContext) {
				keys := []cesium.ChannelKey{idx, data}
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(withIndex(idx, data, telem.Float64T)...),
					Units:    map[cesium.ChannelKey]uint16{idx: bar, data: psi},
					Clock:    idx,
					Channels: keys,
					Start:    10 * s,
				}))
				values := telem.NewSeriesV(1.0, 2)
				values.Unit = bar
				written, _ := MustSucceed2(w.Write(ctx, telem.MultiFrame(
					keys,
					[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), values},
				), nil))
				Expect(written.Get(data).Series).
					To(ConsistOf(HaveField("Unit", Equal(psi))))
				Expect(written.Get(idx).Series).
					To(ConsistOf(HaveField("Unit", BeZero())))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			})

		DescribeTable("Should reduce each side of a change of unit alone",
			func(
				ctx SpecContext,
				backward bool,
				chunk int64,
				limit int,
				first, second []float64,
			) {
				write(ctx, psi, 10, telem.NewSeriesV(1.0, 2, 3, 4, 5, 7))
				write(ctx, bar, 16, telem.NewSeriesV(10.0, 20))
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:        (10 * s).Range(18 * s),
					Channels:      []cesium.ChannelKey{data},
					Reduction:     limitTo(uint32(limit), telem.AggregationAverage),
					AutoChunkSize: chunk,
				}))
				var got []telem.Series
				if backward {
					Expect(i.SeekLast(ctx)).To(BeTrue())
					for i.Prev(ctx, cesium.AutoSpan) {
						got = slices.Concat(i.Value().Get(data).Series, got)
					}
				} else {
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					for i.Next(ctx, cesium.AutoSpan) {
						got = append(got, i.Value().Get(data).Series...)
					}
				}
				Expect(i.Error()).To(Succeed())
				points := map[uint16][]float64{}
				for _, sr := range got {
					points[sr.Unit] = append(
						points[sr.Unit],
						sr.Unmarshal[float64]()...,
					)
				}
				Expect(points).To(Equal(map[uint16][]float64{psi: first, bar: second}))
			},
			// The 8 stamps give 2 groups of 4. The change is inside the second group.
			Entry("forward, in one read", false, int64(100), 2,
				[]float64{2.5, 6}, []float64{15}),
			Entry("backward, in one read", true, int64(100), 2,
				[]float64{2.5, 6}, []float64{15}),
			Entry("forward, in reads of one point", false, int64(1), 2,
				[]float64{2.5, 6}, []float64{15}),
			Entry("backward, in reads of one point", true, int64(1), 2,
				[]float64{2.5, 6}, []float64{15}),
		)

		It("Should give no unit to samples of a writer that names none", func(
			ctx SpecContext,
		) {
			keys := []cesium.ChannelKey{idx, data}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
				Clock:    idx,
				Channels: keys,
				Start:    10 * s,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](1),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Series).To(ConsistOf(HaveField("Unit", BeZero())))
		})

		Describe("DB.Units", func() {
			BeforeEach(func(ctx SpecContext) {
				write(ctx, psi, 10, telem.NewSeriesV(1.0, 2, 3))
				write(ctx, psi, 20, telem.NewSeriesV(4.0, 5))
				write(ctx, bar, 30, telem.NewSeriesV(6.0, 7))
				write(ctx, 0, 40, telem.NewSeriesV(8.0))
				write(ctx, psi, 50, telem.NewSeriesV(9.0))
			})

			DescribeTable("Should give the stretches of a time range in time order",
				func(ctx SpecContext, tr telem.TimeRange, want ...cesium.UnitRange) {
					Expect(db.Units(ctx, data, tr)).To(HaveExactElements(want))
				},
				Entry("over every sample", telem.TimeRangeMax,
					span(psi, 10, 22),
					span(bar, 30, 32),
					span(0, 40, 41),
					span(psi, 50, 51),
				),
				Entry("cut at both ends", (11*s).Range(31*s),
					span(psi, 11, 22),
					cesium.UnitRange{Unit: bar, TimeRange: (30 * s).Range(31 * s)},
				),
				Entry("with no sample", (32*s).Range(40*s)),
				Entry("of no length", (30*s).Range(30*s)),
			)

			It("Should give a unit between two stretches of another", func(
				ctx SpecContext,
			) {
				write(ctx, bar, 15, telem.NewSeriesV(3.5))
				Expect(db.Units(ctx, data, (0 * s).Range(25*s))).
					To(Equal([]cesium.UnitRange{
						span(psi, 10, 13),
						span(bar, 15, 16),
						span(psi, 20, 22),
					}))
			})

			It("Should give nothing for a channel with no samples", func(
				ctx SpecContext,
			) {
				Expect(db.Units(ctx, GenerateChannelKey(), telem.TimeRangeMax)).
					To(BeEmpty())
			})

			It("Should return the error of a context that ended", func(
				ctx SpecContext,
			) {
				ended, cancel := context.WithCancel(ctx)
				cancel()
				Expect(db.Units(ended, data, telem.TimeRangeMax)).Error().
					To(MatchError(context.Canceled))
			})
		})
	})

	It("Should fail DB.Units after Close", func(ctx SpecContext) {
		db := openDBOnFS(ctx, xfs.NewMem())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Units(ctx, 1, telem.TimeRangeMax)).Error().
			To(MatchError(cesium.ErrDBClosed))
	})

	Describe("In a log, a head, and parts", func() {
		const idx, data = partDelIndex, partDelData
		var r *partLoadRun
		BeforeEach(func(ctx SpecContext) {
			r = newPartLoadRun(ctx, telem.Megabyte)
			DeferCleanup(func(ctx SpecContext) { r.close(ctx); r = nil })
			writeUnit(ctx, r.db, idx, data, psi, 10, telem.NewSeriesV(1.0, 2, 3))
			writeUnit(ctx, r.db, idx, data, bar, 13, telem.NewSeriesV(4.0, 5, 6))
			writeUnit(ctx, r.db, idx, data, 0, 16, telem.NewSeriesV(7.0, 8, 9))
		})
		expect := func(ctx context.Context, want ...stretch) {
			GinkgoHelper()
			Expect(stretches(ctx, r.db, data)).To(Equal(want))
		}
		whole := []stretch{
			{
				psi,
				[]float64{1, 2, 3},
			},
			{bar, []float64{4, 5, 6}},
			{0, []float64{7, 8, 9}},
		}
		cut := []stretch{
			{psi, []float64{1, 2}}, {bar, []float64{5, 6}}, {0, []float64{7, 8, 9}},
		}
		park := func(ctx context.Context) {
			GinkgoHelper()
			r.switchHead(ctx)
			r.switchHead(ctx)
			_, parts := partedNewest(r.disk)
			Expect(parts).To(BeNumerically(">", 0))
		}
		cutBoth := func(ctx context.Context) {
			GinkgoHelper()
			Expect(r.db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				(12 * s).Range(14*s),
			)).To(Succeed())
		}

		It(
			"Should keep each unit over a reopen from the log, then from a head and its "+
				"parts",
			func(ctx SpecContext) {
				expect(ctx, whole...)
				r.reopen(ctx)
				expect(ctx, whole...)
				park(ctx)
				expect(ctx, whole...)
				r.reopen(ctx)
				expect(ctx, whole...)
			},
		)

		DescribeTable("Should keep each unit through a delete across a change",
			func(ctx SpecContext, parted bool) {
				if parted {
					park(ctx)
					r.reopen(ctx)
				}
				cutBoth(ctx)
				expect(ctx, cut...)
				r.reopen(ctx)
				expect(ctx, cut...)
				park(ctx)
				r.reopen(ctx)
				expect(ctx, cut...)
			},
			Entry("in the log", false),
			Entry("in parts", true),
		)

		It(
			"Should leave out a unit whose first sample comes after the time range",
			func(
				ctx SpecContext,
			) {
				expectUnits := func() {
					GinkgoHelper()
					Expect(r.db.Units(ctx, data, (10 * s).Range(13*s))).
						To(Equal([]cesium.UnitRange{span(psi, 10, 13)}))
					Expect(r.db.Units(ctx, data, (12*s + 1).Range(13*s))).To(BeEmpty())
				}
				expectUnits()
				park(ctx)
				r.reopen(ctx)
				expectUnits()
			},
		)

		It("Should return the error of a part that it cannot read", func(
			ctx SpecContext,
		) {
			park(ctx)
			r.reopen(ctx)
			r.hook.set(0, nil, errPartLoad)
			Expect(r.db.Units(ctx, data, telem.TimeRangeMax)).Error().To(SatisfyAll(
				MatchError(errPartLoad),
				MatchError(ContainSubstring("channel 2 in parts")),
			))
			r.hook.set(0, nil, nil)
			Expect(
				r.db.Units(ctx, data, telem.TimeRangeMax),
			).To(Equal([]cesium.UnitRange{
				span(psi, 10, 13), goOn(bar, 13, 16), goOn(0, 16, 19),
			}))
		})
	})

	It("Should keep the unit of each group over a rewrite and a reopen", func(
		ctx SpecContext,
	) {
		const (
			n   = 4 << 13
			raw = n * 8
			// far is past the span bound of a segment, so a stamp there seals it.
			far = 1 << 22
		)
		var (
			fs    = xfs.NewMem()
			lease = &clockLease{}
			a, b  = GenerateChannelKey(), GenerateChannelKey()
			db    *cesium.DB
			stop  func()
		)
		open := func() {
			GinkgoHelper()
			db = openDBOnFS(ctx, fs,
				cesium.WithClockKeys(lease.take),
				cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 30}),
				cesium.WithRewriteRoom(func() telem.Size { return math.MaxInt64 }),
			)
			db.SetRecordedClocks(nil)
			stop = StartRun(db.Run)
		}
		closeDB := func() {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		open()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{
				{Keys: []cesium.ChannelKey{a}},
				{Keys: []cesium.ChannelKey{b}},
			},
			Types: map[cesium.ChannelKey]telem.DataType{
				a: telem.Float64T,
				b: telem.Float64T,
			},
			Units: map[cesium.ChannelKey]uint16{a: psi, b: bar},
			Start: s,
		}))
		clocks := map[cesium.ChannelKey]cesium.ChannelKey{
			a: w.Clocks()[0],
			b: w.Clocks()[1],
		}
		write := func(start, count int, keys ...cesium.ChannelKey) {
			GinkgoHelper()
			var fr cesium.Frame
			for _, key := range keys {
				fr = fr.Append(
					clocks[key],
					packedSamples(count, func(i int) telem.TimeStamp {
						return telem.TimeStamp(start+i) * s
					}),
				)
				fr = fr.Append(key, packedSamples(count, func(i int) float64 {
					return float64(i / 4096)
				}))
			}
			mustWrite(ctx, w, fr)
			mustCommit(ctx, w)
		}
		write(1, n, a, b)
		write(1+n, n, b)
		write(far, 1, a, b)
		// Only a durable segment can be rewritten.
		Expect(w.Sync(ctx)).To(Succeed())
		for _, key := range []cesium.ChannelKey{a, b} {
			Eventually(func() int64 { return slices.Max(segmentSizes(fs, key)) }).
				Should(BeNumerically("<", raw/2))
		}
		Expect(w.Close(ctx)).To(Succeed())
		for range 2 {
			closeDB()
			open()
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, a, b))
			Expect(fr.Get(a).Series).To(HaveEach(HaveField("Unit", psi)))
			Expect(fr.Get(a).Len()).To(Equal(int64(n + 1)))
			Expect(fr.Get(b).Series).To(HaveEach(HaveField("Unit", bar)))
			Expect(fr.Get(b).Len()).To(Equal(int64(2*n + 1)))
		}
		closeDB()
	})

	DescribeTable("Should keep the unit of a segment that a rewrite copies",
		func(ctx SpecContext, values telem.Series, deleted int) {
			var (
				fs   = xfs.NewMem()
				errs = &errorLog{}
				n    = values.Len()
				raw  = n * int64(values.DataType.Density())
				db   *cesium.DB
				stop func()
			)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			open := func() {
				GinkgoHelper()
				db = MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs),
					heldIdentity(fs),
					cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 30}),
					cesium.WithRewriteRoom(
						func() telem.Size { return math.MaxInt64 },
					),
					errs.handler(),
				))
				stop = StartRun(db.Run)
			}
			closeDB := func() {
				GinkgoHelper()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}
			open()
			writeUnit(ctx, db, idx, data, psi, 1, values)
			// This stamp is past the span bound of a segment, so it seals the first.
			const far = 1 << 22
			last := telem.Series{
				DataType: values.DataType,
				Data:     values.Data[:values.DataType.Density()],
			}
			writeUnit(ctx, db, idx, data, psi, far, last)
			first := telem.TimeStamp(1 + deleted)
			if deleted > 0 {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					nil,
					(0 * s).Range(first*s),
				)).To(Succeed())
			}
			Eventually(func() int64 { return slices.Max(segmentSizes(fs, data)) }).
				Should(BeNumerically("<", raw/2))
			tr := (0 * s).Range((far - 1) * s)
			for range 2 {
				fr := MustSucceed(db.Read(ctx, tr, data))
				Expect(fr.Get(data).Series).To(HaveEach(HaveField("Unit", psi)))
				Expect(fr.Get(data).Len()).To(Equal(n - int64(deleted)))
				closeDB()
				open()
			}
			closeDB()
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("to pack it", packedSamples(4<<13, func(i int) float64 {
			return float64(i / 4096)
		}), 0),
		Entry("to free the bytes of a delete", noiseSamples(4<<13), 3<<13),
	)
})
