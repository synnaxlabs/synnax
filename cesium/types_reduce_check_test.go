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
	// writeAgain writes before from 10 s on, closes, and writes after right behind it
	// with a new writer of the type of after.
	writeAgain := func(ctx context.Context, before, after telem.Series) *cesium.DB {
		GinkgoHelper()
		db := openDBOnFS(ctx, xfs.NewMem())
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
			move func(context.Context, *cesium.Iterator) bool,
			limit int,
			before, after telem.Series,
			want ...telem.Series,
		) {
			db := writeAgain(ctx, before, after)
			i := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:    (10 * s).Range(18 * s),
				Channels:  []cesium.ChannelKey{data},
				Reduction: limitTo(uint32(limit), telem.AggregationAverage),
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
		Entry("forward, in a group, to a type of another density", forward, 2,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV(10.0, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV(15.0),
		),
		Entry("backward, in a group, to a type of another density", backward, 2,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV(10.0, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV(15.0),
		),
		Entry("forward, in a group, to a type of the same density", forward, 2,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 7),
			telem.NewSeriesV[int32](10, 20),
			telem.NewSeriesV[float32](2.5, 6), telem.NewSeriesV[int32](15),
		),
		Entry("forward, on the edge of a group", forward, 2,
			telem.NewSeriesV[float32](1, 2, 3, 4),
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV[float32](2.5), telem.NewSeriesV(25.0),
		),
		Entry("forward, from text to numbers", forward, 2,
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV("a", "bb", "ccc", "dddd"), telem.NewSeriesV(25.0),
		),
		// The 8 stamps give 4 groups of 2.
		Entry("forward, from numbers to text, under a higher limit", forward, 4,
			telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
			telem.NewSeriesV("a", "bb"),
			telem.NewSeriesV[float32](1.5, 3.5, 5.5), telem.NewSeriesV("a", "bb"),
		),
		Entry("backward, from numbers to text", backward, 2,
			telem.NewSeriesV(10.0, 20, 30, 40),
			telem.NewSeriesV("a", "bb", "ccc", "dddd"),
			telem.NewSeriesV(25.0), telem.NewSeriesV("a", "bb", "ccc", "dddd"),
		),
	)
})
