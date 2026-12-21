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

var _ = Describe("Check: the bounds of a seek and the move after it", func() {
	const (
		key cesium.ChannelKey = 961
		s                     = telem.SecondTS
	)
	DescribeTable("Should read in the bounds and on the seek's side on the move after "+
		"a seek, also after a seek that fails",
		func(
			ctx SpecContext,
			bounds telem.TimeRange,
			seek func(*cesium.Iterator, context.Context, telem.TimeStamp) bool,
			ts telem.TimeStamp,
			move func(*cesium.Iterator, context.Context, telem.TimeSpan) bool,
			read []telem.TimeStamp,
		) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			ch := testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT}
			for _, start := range []telem.TimeStamp{10, 20} {
				Expect(write(ctx, db, start*s, telem.UnaryFrame(
					key,
					telem.NewSeriesSecondsTSV(
						start,
						start+1,
						start+2,
						start+3,
						start+4,
					),
				), ch)).To(Succeed())
			}
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{key},
			}))
			iter.SetBounds(bounds)
			// The iterator holds the first segment, so a seek that fails must not read
			// from it.
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			seek(iter, ctx, ts)
			move(iter, ctx, telem.Second)
			Expect(iter.Error()).To(Succeed())
			series := iter.Value().Get(key).Series
			stamps := make([]telem.TimeStamp, 0, len(series))
			for _, held := range series {
				stamps = append(stamps, held.Unmarshal[telem.TimeStamp]()...)
			}
			Expect(stamps).To(Equal(read))
		},
		Entry(
			"SeekGE before the bounds, in a segment, then Next",
			(11*s).Range(13*s),
			(*cesium.Iterator).SeekGE,
			5*s,
			(*cesium.Iterator).Next,
			[]telem.TimeStamp{11 * s},
		),
		Entry(
			"SeekLE after the bounds, in a segment, then Prev",
			(11*s).Range(13*s),
			(*cesium.Iterator).SeekLE,
			18*s,
			(*cesium.Iterator).Prev,
			[]telem.TimeStamp{12 * s},
		),
		Entry(
			"SeekLE inside a segment, then Next",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekLE,
			12*s+500*telem.MillisecondTS,
			(*cesium.Iterator).Next,
			[]telem.TimeStamp{13 * s},
		),
		Entry(
			"SeekGE inside a segment, then Prev",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekGE,
			11*s+500*telem.MillisecondTS,
			(*cesium.Iterator).Prev,
			[]telem.TimeStamp{11 * s},
		),
		Entry(
			"SeekGE in the gap between segments, then Next",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekGE,
			16*s,
			(*cesium.Iterator).Next,
			[]telem.TimeStamp{20 * s},
		),
		Entry(
			"SeekLE in the gap between segments, then Prev",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekLE,
			17*s,
			(*cesium.Iterator).Prev,
			[]telem.TimeStamp{14 * s},
		),
		Entry(
			"SeekLE before every segment, then Prev",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekLE,
			5*s,
			(*cesium.Iterator).Prev,
			[]telem.TimeStamp{},
		),
		Entry(
			"SeekGE after every segment, then Next",
			telem.TimeRangeMax,
			(*cesium.Iterator).SeekGE,
			30*s,
			(*cesium.Iterator).Next,
			[]telem.TimeStamp{},
		),
	)
})
