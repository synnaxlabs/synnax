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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A channel whose type changes and then changes back can go on in its first segment, so
// that segment holds samples on both sides of the segment of the other type.
var _ = Describe("Check: a data type that changes and changes back", func() {
	const (
		s                      = telem.SecondTS
		idx  cesium.ChannelKey = 1
		data cesium.ChannelKey = 2
	)
	type part struct {
		start  telem.TimeStamp
		values telem.Series
	}
	write := func(ctx context.Context, db *cesium.DB, p part) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(withIndex(idx, data, p.values.DataType)...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    p.start * s,
		}))
		stamps := make([]telem.TimeStamp, p.values.Len())
		for i := range stamps {
			stamps[i] = (p.start + telem.TimeStamp(i)) * s
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps), p.values},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// read returns the samples of data as one series for each stretch of one type, in
	// time order.
	read := func(ctx context.Context, db *cesium.DB, back bool) []telem.Series {
		GinkgoHelper()
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		var got []telem.Series
		if back {
			for ok := i.SeekLast(ctx); ok && i.Prev(ctx, 5*telem.Second); {
				got = slices.Concat(i.Value().Get(data).Series, got)
			}
		} else {
			for ok := i.SeekFirst(ctx); ok && i.Next(ctx, 5*telem.Second); {
				got = append(got, i.Value().Get(data).Series...)
			}
		}
		Expect(i.Error()).To(Succeed())
		Expect(i.Close()).To(Succeed())
		var merged []telem.Series
		for _, sr := range got {
			if n := len(merged); n > 0 && merged[n-1].DataType == sr.DataType {
				merged[n-1].Data = slices.Concat(merged[n-1].Data, sr.Data)
				continue
			}
			merged = append(merged, telem.Series{DataType: sr.DataType, Data: sr.Data})
		}
		return merged
	}

	DescribeTable("Should read, reopen, and delete each stretch in its own type",
		func(ctx SpecContext, first, other, again, cutFirst, cutAgain telem.Series) {
			fs := xfs.NewMem()
			db := openDBOnFS(ctx, fs, cesium.WithPointerLog())
			stop := StartRun(db.Run)
			closeDB := func() {
				GinkgoHelper()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}
			DeferCleanup(func() { closeDB() })
			check := func(want ...telem.Series) {
				GinkgoHelper()
				for _, back := range []bool{false, true} {
					got := read(ctx, db, back)
					Expect(got).To(HaveLen(len(want)))
					for i := range want {
						Expect(got[i].DataType).To(Equal(want[i].DataType))
						Expect(got[i].Data).To(Equal(want[i].Data))
					}
				}
			}
			checkReopened := func(want ...telem.Series) {
				GinkgoHelper()
				check(want...)
				closeDB()
				db = openDBOnFS(ctx, fs, cesium.WithPointerLog())
				stop = StartRun(db.Run)
				check(want...)
			}
			write(ctx, db, part{start: 10, values: first})
			write(ctx, db, part{start: 20, values: other})
			write(ctx, db, part{start: 30, values: again})
			checkReopened(first, other, again)
			Expect(db.Types(ctx, data, (20 * s).Range(25*s))).
				To(Equal([]telem.DataType{other.DataType}))
			// The delete takes the last sample of first, all of other, and the first
			// sample of again.
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				(12 * s).Range(31*s),
			)).To(Succeed())
			kept := telem.Series{
				DataType: first.DataType,
				Data:     slices.Concat(cutFirst.Data, cutAgain.Data),
			}
			checkReopened(kept)
		},
		Entry("from a fixed type to one of another density",
			telem.NewSeriesV[float32](1, 2, 3), telem.NewSeriesV(4.0, 5),
			telem.NewSeriesV[float32](6, 7, 8),
			telem.NewSeriesV[float32](1, 2), telem.NewSeriesV[float32](7, 8),
		),
		Entry("from a fixed type to text",
			telem.NewSeriesV[int16](1, 2, 3), telem.NewSeriesV("dddd", "e"),
			telem.NewSeriesV[int16](6, 7, 8),
			telem.NewSeriesV[int16](1, 2), telem.NewSeriesV[int16](7, 8),
		),
		Entry("from text to a fixed type",
			telem.NewSeriesV("a", "bb", "ccc"), telem.NewSeriesV[uint8](4, 5),
			telem.NewSeriesV("ffffff", "gg", "h"),
			telem.NewSeriesV("a", "bb"), telem.NewSeriesV("gg", "h"),
		),
	)
})
