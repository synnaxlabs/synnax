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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data type changes", func() {
	const s = telem.SecondTS
	var (
		fs        xfs.FS
		db        *cesium.DB
		closeDB   func()
		idx, data cesium.ChannelKey
	)
	BeforeEach(func() { DeferCleanup(func() { fs, db, closeDB = nil, nil, nil }) })
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = openDBOnFS(ctx, fs, cesium.WithPointerLog())
		stop := StartRun(db.Run)
		closeDB = func() {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		DeferCleanup(func() {
			if closeDB != nil {
				closeDB()
			}
		})
	}
	reopen := func(ctx context.Context) {
		GinkgoHelper()
		closeDB()
		closeDB = nil
		open(ctx)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		open(ctx)
	})
	// write writes values at the stamps of seconds through one writer that opens data
	// with the type of values.
	write := func(ctx context.Context, values telem.Series, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, values.DataType)...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    seconds[0] * s,
		}))
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, sec := range seconds {
			stamps[i] = sec * s
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps), values},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	read := func(ctx context.Context, cfg cesium.IteratorConfig) []telem.Series {
		GinkgoHelper()
		if cfg.Bounds.IsZero() {
			cfg.Bounds = telem.TimeRangeMax
		}
		cfg.Channels = []cesium.ChannelKey{data}
		i := MustOpen(db.OpenIterator(cfg))
		var got []telem.Series
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		for i.Next(ctx, telem.TimeSpanMax) {
			got = append(got, i.Value().Get(data).Series...)
		}
		Expect(i.Error()).To(Succeed())
		return got
	}
	typesOf := func(series []telem.Series) []telem.DataType {
		types := make([]telem.DataType, len(series))
		for i, sr := range series {
			types[i] = sr.DataType
		}
		return types
	}

	It("Should open a writer of a new type on a key with stored segments, read each "+
		"segment in its stored type, and delete across the type change",
		func(ctx SpecContext) {
			write(ctx, telem.NewSeriesV[float32](1.5, 2.5, 3.5), 10, 11, 12)
			write(ctx, telem.NewSeriesV(4.25, 5.25), 20, 21)
			write(ctx, telem.NewSeriesV("a", "bb"), 30, 31)
			check := func(want ...telem.Series) {
				GinkgoHelper()
				got := read(ctx, cesium.IteratorConfig{})
				Expect(typesOf(got)).To(Equal(typesOf(want)))
				for i := range want {
					Expect(got[i].Data).To(Equal(want[i].Data))
				}
			}
			check(
				telem.NewSeriesV[float32](1.5, 2.5, 3.5),
				telem.NewSeriesV(4.25, 5.25),
				telem.NewSeriesV("a", "bb"),
			)
			reopen(ctx)
			check(
				telem.NewSeriesV[float32](1.5, 2.5, 3.5),
				telem.NewSeriesV(4.25, 5.25),
				telem.NewSeriesV("a", "bb"),
			)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				(12 * s).Range(31*s),
			)).To(Succeed())
			want := []telem.Series{
				telem.NewSeriesV[float32](1.5, 2.5),
				telem.NewSeriesV("bb"),
			}
			check(want...)
			reopen(ctx)
			check(want...)
		})

	DescribeTable("Should delete across a type change and keep exactly the samples "+
		"outside the range",
		func(ctx SpecContext, before, after, keptBefore, keptAfter telem.Series) {
			write(ctx, before, 10, 11, 12, 13)
			write(ctx, after, 14, 15, 16, 17)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				(12 * s).Range(16*s),
			)).To(Succeed())
			check := func() {
				GinkgoHelper()
				got := read(ctx, cesium.IteratorConfig{})
				Expect(got).To(HaveLen(2))
				Expect(got[0].DataType).To(Equal(keptBefore.DataType))
				Expect(got[0].Data).To(Equal(keptBefore.Data))
				Expect(got[1].DataType).To(Equal(keptAfter.DataType))
				Expect(got[1].Data).To(Equal(keptAfter.Data))
			}
			check()
			reopen(ctx)
			check()
		},
		Entry("from a fixed type to one of another density",
			telem.NewSeriesV[float32](1, 2, 3, 4),
			telem.NewSeriesV(5.0, 6, 7, 8),
			telem.NewSeriesV[float32](1, 2),
			telem.NewSeriesV(7.0, 8),
		),
		Entry("from a narrower to a wider type",
			telem.NewSeriesV[int8](1, 2, 3, 4),
			telem.NewSeriesV[int64](5, 6, 7, 8),
			telem.NewSeriesV[int8](1, 2),
			telem.NewSeriesV[int64](7, 8),
		),
		Entry("from a wider to a narrower type",
			telem.NewSeriesV(1.0, 2, 3, 4),
			telem.NewSeriesV[int8](5, 6, 7, 8),
			telem.NewSeriesV(1.0, 2),
			telem.NewSeriesV[int8](7, 8),
		),
		Entry("from a fixed type to a variable type",
			telem.NewSeriesV[int16](1, 2, 3, 4),
			telem.NewSeriesV("e", "ff", "ggg", "hhhh"),
			telem.NewSeriesV[int16](1, 2),
			telem.NewSeriesV("ggg", "hhhh"),
		),
		Entry("from a variable type to a fixed type",
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			telem.NewSeriesV[uint32](5, 6, 7, 8),
			telem.NewSeriesV("a", "bb"),
			telem.NewSeriesV[uint32](7, 8),
		),
	)

	DescribeTable("Should hand a channel to a writer of another type, and read each "+
		"writer's samples in its own type",
		func(ctx SpecContext, whole bool, after telem.Series) {
			before := telem.NewSeriesV[float32](1.5, 2.5)
			first := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(withIndex(idx, data, telem.Float32T)...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, data},
				Start:    10 * s,
			}))
			MustSucceed2(first.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{telem.NewSeriesSecondsTSV(10, 11), before},
			), nil))
			if !whole {
				MustSucceed2(first.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(20),
						telem.NewSeriesV[float32](0),
					},
				), func(k cesium.ChannelKey) bool { return k == data }))
			}
			MustSucceed2(first.Commit(ctx, nil))
			// Without the clock, next starts at the stamp of its first sample.
			keys, start := []cesium.ChannelKey{data}, 20*s
			if whole {
				keys, start = []cesium.ChannelKey{idx, data}, 11*s+1
			}
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      testutil.Types(withIndex(idx, data, after.DataType)...),
				Clock:      idx,
				Channels:   keys,
				Start:      start,
				Inheriting: true,
			}))
			Expect(db.Handoff(ctx, idx, first, next)).To(Succeed())
			if whole {
				Expect(first.Close(ctx)).To(Succeed())
				MustSucceed2(next.Write(ctx, telem.MultiFrame(
					keys,
					[]telem.Series{telem.NewSeriesSecondsTSV(20), after},
				), nil))
			} else {
				MustSucceed2(next.Write(ctx, telem.UnaryFrame(data, after), nil))
			}
			MustSucceed2(next.Commit(ctx, nil))
			Expect(next.Close(ctx)).To(Succeed())
			if !whole {
				Expect(first.Close(ctx)).To(Succeed())
			}
			check := func() {
				GinkgoHelper()
				got := read(ctx, cesium.IteratorConfig{})
				Expect(typesOf(got)).To(Equal([]telem.DataType{
					telem.Float32T,
					after.DataType,
				}))
				Expect(got[0].Data).To(Equal(before.Data))
				Expect(got[1].Data).To(Equal(after.Data))
			}
			check()
			reopen(ctx)
			check()
		},
		Entry("with the clock, to a fixed type of another density",
			true,
			telem.NewSeriesV(4.25),
		),
		Entry("with the clock, to a variable type", true, telem.NewSeriesV("ccc")),
		Entry("without the clock, to a fixed type of another density",
			false,
			telem.NewSeriesV(4.25),
		),
		Entry("without the clock, to a variable type",
			false,
			telem.NewSeriesV("ccc"),
		),
	)

	It("Should reduce the number segments under a point limit, and keep the text "+
		"segment whole", func(ctx SpecContext) {
		write(ctx, telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6), 10, 11, 12, 13, 14, 15)
		write(ctx, telem.NewSeriesV("a", "bb"), 16, 17)
		got := read(ctx, cesium.IteratorConfig{
			Bounds:    (10 * s).Range(18 * s),
			Reduction: limitTo(4, telem.AggregationAverage),
		})
		Expect(typesOf(got)).To(Equal([]telem.DataType{telem.Float32T, telem.StringT}))
		Expect(got[0].Data).To(Equal(telem.NewSeriesV[float32](1.5, 3.5, 5.5).Data))
		Expect(got[1].Data).To(Equal(telem.NewSeriesV("a", "bb").Data))
	})

	Describe("Inside one reduction group", func() {
		// writeAcross writes before from 10 s on, and after at the next stamps of the
		// same clock domain.
		writeAcross := func(ctx context.Context, before, after telem.Series) {
			GinkgoHelper()
			seconds := make([]telem.TimeStamp, before.Len()+after.Len())
			for i := range seconds {
				seconds[i] = 10 + telem.TimeStamp(i)
			}
			write(ctx, before, seconds[:before.Len()]...)
			write(ctx, after, seconds[before.Len():]...)
		}

		// readTimed reads the data channel and its stamps over bounds in one call.
		readTimed := func(
			ctx context.Context,
			bounds telem.TimeRange,
			limit uint32,
			backward bool,
		) (got, stamps []telem.Series) {
			GinkgoHelper()
			i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:    bounds,
				Channels:  []cesium.ChannelKey{data},
				Timed:     []cesium.ChannelKey{data},
				Reduction: limitTo(limit, telem.AggregationMinMax),
			}))
			if backward {
				Expect(i.SeekLast(ctx)).To(BeTrue())
				Expect(i.Prev(ctx, telem.TimeSpanMax)).To(BeTrue())
			} else {
				Expect(i.SeekFirst(ctx)).To(BeTrue())
				Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			}
			got = i.Value().Get(data).Series
			Expect(typesOf(got)).To(
				Equal([]telem.DataType{telem.Float32T, telem.Float64T}),
			)
			return got, i.Value().Get(idx).Series
		}

		DescribeTable("Should give each series of a timed read its own stamps",
			func(ctx SpecContext, backward bool) {
				writeAcross(
					ctx,
					telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
					telem.NewSeriesV(7.0, 8, 9, 10, 11, 12),
				)
				// Three groups of 4 samples. The change is inside the second.
				got, stamps := readTimed(ctx, (10 * s).Range(22*s), 6, backward)
				Expect(stamps).To(HaveLen(2))
				want := []telem.Series{
					telem.NewSeriesSecondsTSV(10, 13, 14, 17),
					telem.NewSeriesSecondsTSV(14, 17, 18, 21),
				}
				for j := range got {
					Expect(stamps[j].AlignmentBounds()).
						To(Equal(got[j].AlignmentBounds()))
					Expect(stamps[j].Data).To(Equal(want[j].Data))
				}
			},
			Entry("forward", false),
			Entry("backward", true),
		)

		DescribeTable("Should hold the stamps once when one group covers both series",
			func(ctx SpecContext, bounds telem.TimeRange, backward bool) {
				writeAcross(
					ctx,
					telem.NewSeriesV[float32](1, 2, 3, 4),
					telem.NewSeriesV(5.0, 6, 7, 8),
				)
				got, stamps := readTimed(ctx, bounds, 1, backward)
				Expect(stamps).To(HaveLen(1))
				for _, sr := range got {
					Expect(stamps[0].AlignmentBounds()).To(Equal(sr.AlignmentBounds()))
				}
				Expect(stamps[0].Data).To(Equal(telem.NewSeriesV(
					bounds.Start,
					bounds.End-s,
				).Data))
			},
			Entry("forward, over the whole group", (10*s).Range(18*s), false),
			Entry("backward, over the whole group", (10*s).Range(18*s), true),
			Entry("forward, in bounds that cut both ends of the group",
				(11*s).Range(17*s), false,
			),
			Entry("backward, in bounds that cut both ends of the group",
				(11*s).Range(17*s), true,
			),
		)

		DescribeTable("Should read each sample once in chunks that end at the change",
			func(ctx SpecContext, before, after, points telem.Series, backward bool) {
				writeAcross(ctx, before, after)
				i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
					Bounds:        (10 * s).Range(18 * s),
					Channels:      []cesium.ChannelKey{data},
					Reduction:     limitTo(4, telem.AggregationMinMax),
					AutoChunkSize: 1,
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
				for _, want := range []telem.Series{before, points} {
					var merged []byte
					for _, sr := range got {
						if sr.DataType == want.DataType {
							merged = append(merged, sr.Data...)
						}
					}
					Expect(merged).To(Equal(want.Data))
				}
			},
			Entry("forward, from numbers to text",
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesV("a", "bb", "ccc", "d", "ee", "fff"),
				telem.NewSeriesV("a", "bb", "ccc", "d", "ee", "fff"),
				false,
			),
			Entry("backward, from numbers to text",
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesV("a", "bb", "ccc", "d", "ee", "fff"),
				telem.NewSeriesV("a", "bb", "ccc", "d", "ee", "fff"),
				true,
			),
			Entry("backward, from text to numbers that start inside a group",
				telem.NewSeriesV("a", "bb"),
				telem.NewSeriesV(3.0, 4, 5, 6, 7, 8),
				telem.NewSeriesV(3.0, 4, 5, 8),
				true,
			),
			Entry("forward, to a type of another density",
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesV(3.0, 4, 5, 6, 7, 8),
				telem.NewSeriesV(3.0, 4, 5, 8),
				false,
			),
			Entry("backward, to a type of another density",
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesV(3.0, 4, 5, 6, 7, 8),
				telem.NewSeriesV(3.0, 4, 5, 8),
				true,
			),
		)
	})

	Describe("Types", func() {
		BeforeEach(func(ctx SpecContext) {
			write(ctx, telem.NewSeriesV[float32](1, 2, 3), 10, 11, 12)
			write(ctx, telem.NewSeriesV(4.0, 5), 20, 21)
			write(ctx, telem.NewSeriesV("a", "bb"), 30, 31)
			write(ctx, telem.NewSeriesV[float32](6), 40)
		})

		DescribeTable("Should give the type of each segment in a time range, once",
			func(ctx SpecContext, tr telem.TimeRange, want []telem.DataType) {
				Expect(db.Types(ctx, data, tr)).To(Equal(want))
				reopen(ctx)
				Expect(db.Types(ctx, data, tr)).To(Equal(want))
			},
			Entry("over every segment",
				telem.TimeRangeMax,
				[]telem.DataType{telem.Float32T, telem.Float64T, telem.StringT},
			),
			Entry("over the segments that hold a stamp in the range",
				(21*s).Range(30*s+1),
				[]telem.DataType{telem.Float64T, telem.StringT},
			),
			Entry("over a range between segments",
				(13*s).Range(20*s),
				[]telem.DataType{},
			),
			Entry("over an empty range", (20*s).Range(20*s), []telem.DataType(nil)),
		)

		It("Should give no type for a key with no segments", func(ctx SpecContext) {
			Expect(
				db.Types(ctx, GenerateChannelKey(), telem.TimeRangeMax),
			).To(BeEmpty())
		})

		It("Should refuse a time range whose start is after its end",
			func(ctx SpecContext) {
				Expect(db.Types(ctx, data, telem.TimeRange{Start: 2 * s, End: s})).
					Error().To(MatchError(validate.ErrValidation))
			})

		It("Should return ErrDBClosed after Close", func(ctx SpecContext) {
			closeDB()
			closeDB = nil
			Expect(db.Types(ctx, data, telem.TimeRangeMax)).
				Error().To(MatchError(cesium.ErrDBClosed))
		})
	})
})
