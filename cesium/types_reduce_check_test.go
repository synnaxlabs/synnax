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

var _ = Describe("Check: a reduced read across a change of the data type", func() {
	const (
		s                      = telem.SecondTS
		idx  cesium.ChannelKey = 1
		data cesium.ChannelKey = 2
	)
	// handOver writes before from 10 s on with one writer, and hands data, without its
	// clock, to a writer of the type of after, which writes after in the same stretch.
	handOver := func(ctx context.Context, before, after telem.Series) *cesium.DB {
		GinkgoHelper()
		db := openDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		n := telem.TimeStamp(before.Len())
		stamps := make([]telem.TimeStamp, before.Len()+after.Len())
		for i := range stamps {
			stamps[i] = (10 + telem.TimeStamp(i)) * s
		}
		first := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, before.DataType)...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    10 * s,
		}))
		MustSucceed2(first.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps[:n]), before},
		), nil))
		// The clock goes on, and the samples of data at its stamps come from next.
		skipped := telem.MakeSeries(before.DataType, int(after.Len()))
		if before.DataType == telem.StringT {
			skipped = telem.NewSeries(make([]string, after.Len()))
		}
		MustSucceed2(first.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps[n:]), skipped},
		), func(k cesium.ChannelKey) bool { return k == data }))
		MustSucceed2(first.Commit(ctx, nil))
		next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      testutil.Types(withIndex(idx, data, after.DataType)...),
			Clock:      idx,
			Channels:   []cesium.ChannelKey{data},
			Start:      (10 + n) * s,
			Inheriting: true,
		}))
		Expect(db.Handoff(ctx, idx, first, next)).To(Succeed())
		MustSucceed2(next.Write(ctx, telem.UnaryFrame(data, after), nil))
		MustSucceed2(next.Commit(ctx, nil))
		Expect(next.Close(ctx)).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())
		return db
	}
	// writeAgain writes before from 10 s on, closes, and writes after right behind it
	// with a new writer of the type of after.
	writeAgain := func(ctx context.Context, before, after telem.Series) *cesium.DB {
		GinkgoHelper()
		db := openDBOnFS(ctx, xfs.NewMem(), cesium.WithPointerLog())
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(StartRun(db.Run))
		start := 10 * s
		for _, values := range []telem.Series{before, after} {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(withIndex(idx, data, values.DataType)...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, data},
				Start:    start,
			}))
			stamps := make([]telem.TimeStamp, values.Len())
			for i := range stamps {
				stamps[i] = start
				start += s
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{telem.NewSeries(stamps), values},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		return db
	}
	forward := func(ctx context.Context, i *cesium.Iterator) bool {
		return i.SeekFirst(ctx) && i.Next(ctx, telem.TimeSpanMax)
	}
	backward := func(ctx context.Context, i *cesium.Iterator) bool {
		return i.SeekLast(ctx) && i.Prev(ctx, telem.TimeSpanMax)
	}

	DescribeTable("Should reduce each side of the change in its own type",
		func(
			ctx SpecContext,
			write func(context.Context, telem.Series, telem.Series) *cesium.DB,
			move func(context.Context, *cesium.Iterator) bool,
			before, after telem.Series,
			want ...telem.Series,
		) {
			db := write(ctx, before, after)
			i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:    (10 * s).Range(18 * s),
				Channels:  []cesium.ChannelKey{data},
				Reduction: limitTo(2, telem.AggregationAverage),
			}))
			Expect(move(ctx, i)).To(BeTrue())
			Expect(i.Error()).To(Succeed())
			got := i.Value().Get(data).Series
			Expect(got).To(HaveLen(len(want)))
			for j := range want {
				Expect(got[j].DataType).To(Equal(want[j].DataType))
				Expect(got[j].Data).To(Equal(want[j].Data))
			}
		},
		// The 8 stamps give 2 groups of 4. The change is inside the second group.
		Entry("forward, in a group, to a type of another density", handOver, forward,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV(10.0, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV(15.0),
		),
		Entry("backward, in a group, to a type of another density", handOver, backward,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV(10.0, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV(15.0),
		),
		Entry("forward, in a group, to a type of the same density", handOver, forward,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV[int32](10, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV[int32](15),
		),
		Entry("forward, on the edge of a group", handOver, forward,
			telem.NewSeriesV[float32](1, 2, 3, 4),
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV[float32](2.5), telem.NewSeriesV(25.0),
		),
		Entry("forward, from text to numbers", handOver, forward,
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV("a", "bb", "ccc", "dddd"), telem.NewSeriesV(25.0),
		),
		Entry("backward, from numbers to text", handOver, backward,
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			telem.NewSeriesV(25.0), telem.NewSeriesV("a", "bb", "ccc", "dddd"),
		),
		Entry("forward, in a group, by a writer that opens after the first closed",
			writeAgain, forward,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV(10.0, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV(15.0),
		),
	)
})
