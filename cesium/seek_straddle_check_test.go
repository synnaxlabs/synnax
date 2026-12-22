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

var _ = Describe("Seek at the edges of the bounds", func() {
	const (
		idx  cesium.ChannelKey = 951
		data cesium.ChannelKey = 952
		s                      = telem.SecondTS
		ms                     = telem.MillisecondTS
	)
	span := telem.TimeSpan(1e6) * telem.Second
	type result struct {
		found  bool
		values []int64
	}
	// open writes 1 s to 4 s in one write, or in two writes split at 3 s, then 10 s
	// and 11 s, and opens an iterator over bounds. A reused iterator reads all the
	// data before it takes bounds.
	open := func(
		ctx SpecContext,
		opts []cesium.Option,
		reused, split bool,
		bounds telem.TimeRange,
	) *cesium.Iterator {
		GinkgoHelper()
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		chs := []testutil.Channel{
			{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			{Key: data, Index: idx, DataType: telem.Int64T},
		}
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			vals := make([]int64, 0, len(seconds))
			for _, sec := range seconds {
				vals = append(vals, int64(sec))
			}
			return telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeriesV(vals...),
				},
			)
		}
		if split {
			Expect(write(ctx, db, 1*s, frame(1, 2), chs...)).To(Succeed())
			Expect(write(ctx, db, 3*s, frame(3, 4), chs...)).To(Succeed())
		} else {
			Expect(write(ctx, db, 1*s, frame(1, 2, 3, 4), chs...)).To(Succeed())
		}
		Expect(write(ctx, db, 10*s, frame(10, 11), chs...)).To(Succeed())
		if !reused {
			return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data},
				Bounds:   bounds,
			}))
		}
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data},
			Bounds:   telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, span)).To(BeTrue())
		iter.SetBounds(bounds)
		return iter
	}
	// read reads one span from the view, back when prev is true, and closes iter.
	read := func(ctx context.Context, iter *cesium.Iterator, found, prev bool) result {
		GinkgoHelper()
		if prev {
			iter.Prev(ctx, span)
		} else {
			iter.Next(ctx, span)
		}
		series := iter.Value().Get(data)
		out := make([]int64, 0, series.Len())
		for _, sr := range series.Series {
			out = append(out, sr.Unmarshal[int64]()...)
		}
		Expect(iter.Close()).To(Succeed())
		return result{found: found, values: out}
	}
	entry := func(pointerLog, reused, split bool) TableEntry {
		name, opts := "old layout", []cesium.Option(nil)
		if pointerLog {
			name, opts = "pointer log", []cesium.Option{cesium.WithPointerLog()}
		}
		if reused {
			name += ", reused"
		} else {
			name += ", fresh"
		}
		if split {
			name += ", two writes"
		} else {
			name += ", one write"
		}
		return Entry(name, opts, reused, split)
	}
	edges := []TableEntry{
		entry(false, false, false),
		entry(false, true, false),
		entry(true, false, false),
		entry(true, true, false),
		entry(true, false, true),
		entry(true, true, true),
	}

	DescribeTable(
		"Should not find a sample at or before a stamp before the bounds",
		func(ctx SpecContext, opts []cesium.Option, reused, split bool) {
			iter := open(ctx, opts, reused, split, (3 * s).Range(20*s))
			found := iter.SeekLE(ctx, 2500*ms)
			Expect(read(ctx, iter, found, false)).To(Equal(result{
				values: []int64{3, 4, 10, 11},
			}))
		},
		edges,
	)

	DescribeTable(
		"Should not find a sample at or after a stamp past the bounds",
		func(ctx SpecContext, opts []cesium.Option, reused, split bool) {
			iter := open(ctx, opts, reused, split, (1 * s).Range(2500*ms))
			found := iter.SeekGE(ctx, 3*s)
			Expect(
				read(ctx, iter, found, true),
			).To(Equal(result{values: []int64{1, 2}}))
		},
		edges,
	)

	DescribeTable(
		"Should find no sample in bounds that hold no time",
		func(ctx SpecContext, opts []cesium.Option, reused, split bool) {
			iter := open(ctx, opts, reused, split, (3 * s).Range(3*s))
			found := []bool{
				iter.SeekFirst(ctx),
				iter.SeekLast(ctx),
				iter.SeekLE(ctx, 5*s),
				iter.SeekGE(ctx, 1*s),
			}
			Expect(read(ctx, iter, false, false).values).To(BeEmpty())
			Expect(found).To(Equal([]bool{false, false, false, false}))
		},
		entry(false, false, false),
		entry(false, true, false),
		entry(false, false, true),
		entry(false, true, true),
		entry(true, false, false),
		entry(true, true, false),
		entry(true, false, true),
		entry(true, true, true),
	)
})
