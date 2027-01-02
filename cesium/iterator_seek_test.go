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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Seeks of an iterator", func() {
	const (
		index cesium.ChannelKey = 951
		data  cesium.ChannelKey = 952
		s                       = telem.SecondTS
		ms                      = telem.MillisecondTS
	)
	type (
		seekTo func(*cesium.Iterator, context.Context, telem.TimeStamp) bool
		step   func(*cesium.Iterator, context.Context, telem.TimeSpan) bool
	)

	// The states of an iterator before a seek.
	const (
		// fresh has made no call.
		fresh = iota
		// afterRead read all the data, and then got the bounds.
		afterRead
		// afterSeek made a SeekFirst in the bounds.
		afterSeek
	)
	var entries []TableEntry
	// add adds an entry for each state of the iterator, and for a first stretch of one
	// write and of two.
	add := func(
		name string,
		bounds telem.TimeRange,
		seek seekTo,
		at telem.TimeStamp,
		found bool,
		move step,
		span telem.TimeSpan,
		want ...int64,
	) {
		for state, before := range []string{
			fresh: "fresh", afterRead: "after a read", afterSeek: "after a seek",
		} {
			for _, writes := range []int{1, 2} {
				entries = append(entries, Entry(
					fmt.Sprintf("%s, %s, %d writes", name, before, writes),
					state, writes, bounds, seek, at, found, move, span, want,
				))
			}
		}
	}
	add("SeekGE before the bounds, then Next", (11 * s).Range(13*s),
		(*cesium.Iterator).SeekGE, 5*s, true,
		(*cesium.Iterator).Next, telem.Second, 11)
	add("SeekLE after the bounds, then Prev", (11 * s).Range(13*s),
		(*cesium.Iterator).SeekLE, 18*s, true,
		(*cesium.Iterator).Prev, telem.Second, 12)
	add("SeekLE before the bounds, in a segment, then Next", (12 * s).Range(30*s),
		(*cesium.Iterator).SeekLE, 11500*ms, false,
		(*cesium.Iterator).Next, wholeSpan, 12, 13, 14, 20, 21, 22, 23, 24)
	add("SeekGE after the bounds, in a segment, then Prev", (10 * s).Range(11500*ms),
		(*cesium.Iterator).SeekGE, 12*s, false,
		(*cesium.Iterator).Prev, wholeSpan, 10, 11)
	add("SeekLE at a sample, then Next", telem.TimeRangeMax,
		(*cesium.Iterator).SeekLE, 12*s, true,
		(*cesium.Iterator).Next, 2*telem.Second, 12, 13)
	add("SeekLE at the first sample, then Next", telem.TimeRangeMax,
		(*cesium.Iterator).SeekLE, 10*s, true,
		(*cesium.Iterator).Next, 2*telem.Second, 10, 11)
	add("SeekLE between two samples, then Next", telem.TimeRangeMax,
		(*cesium.Iterator).SeekLE, 12500*ms, true,
		(*cesium.Iterator).Next, telem.Second, 13)
	add("SeekGE between two samples, then Prev", telem.TimeRangeMax,
		(*cesium.Iterator).SeekGE, 11500*ms, true,
		(*cesium.Iterator).Prev, telem.Second, 11)
	add("SeekGE in the gap, then Next", telem.TimeRangeMax,
		(*cesium.Iterator).SeekGE, 16*s, true,
		(*cesium.Iterator).Next, telem.Second, 20)
	add("SeekLE in the gap, then Prev", telem.TimeRangeMax,
		(*cesium.Iterator).SeekLE, 17*s, true,
		(*cesium.Iterator).Prev, telem.Second, 14)
	add("SeekLE before all the data, then Prev", telem.TimeRangeMax,
		(*cesium.Iterator).SeekLE, 5*s, false,
		(*cesium.Iterator).Prev, telem.Second)
	add("SeekGE after all the data, then Next", telem.TimeRangeMax,
		(*cesium.Iterator).SeekGE, 30*s, false,
		(*cesium.Iterator).Next, telem.Second)
	add("SeekGE after all the data, then Prev", telem.TimeRangeMax,
		(*cesium.Iterator).SeekGE, 30*s, false,
		(*cesium.Iterator).Prev, wholeSpan, 10, 11, 12, 13, 14, 20, 21, 22, 23, 24)

	DescribeTable("Should find a sample in the bounds and read from the seek", func(
		ctx SpecContext,
		state, writes int,
		bounds telem.TimeRange,
		seek seekTo,
		at telem.TimeStamp,
		found bool,
		move step,
		span telem.TimeSpan,
		want []int64,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		if writes == 1 {
			store(ctx, db, index, 10, 14, data)
		} else {
			store(ctx, db, index, 10, 11, data)
			store(ctx, db, index, 12, 14, data)
		}
		store(ctx, db, index, 20, 24, data)
		cfg := cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{index, data},
			Bounds:   bounds,
		}
		if state == afterRead {
			cfg.Bounds = telem.TimeRangeMax
		}
		iter := MustOpen(db.OpenIterator(cfg))
		switch state {
		case afterRead:
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
			iter.SetBounds(bounds)
		case afterSeek:
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
		}
		Expect(seek(iter, ctx, at)).To(Equal(found))
		Expect(move(iter, ctx, span)).To(Equal(len(want) > 0))
		Expect(iter.Error()).To(Succeed())
		Expect(int64s(iter.Value(), data)).To(HaveExactElements(want))
		Expect(wholeSeconds(iter.Value(), index)).To(HaveExactElements(want))
		// Each write gives a series, so only one write gives a series for each stretch.
		if writes == 1 {
			var stretches int
			for i, value := range want {
				if i == 0 || value != want[i-1]+1 {
					stretches++
				}
			}
			Expect(iter.Value().Get(data).Series).To(HaveLen(stretches))
			Expect(iter.Value().Get(index).Series).To(HaveLen(stretches))
		}
	}, entries)

	It("Should seek back past a segment that starts in the bounds but holds no sample "+
		"there", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithFileSizeCap(1))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: map[cesium.ChannelKey]telem.DataType{
				index: telem.TimestampT, data: telem.Int64T,
			},
			Channels: []cesium.ChannelKey{index, data},
			Clock:    index,
			Start:    10 * s,
		}))
		// The second segment goes on with the samples of the first, so its time range
		// starts right after 11 s.
		for _, first := range []int64{10, 25} {
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{index, data}, []telem.Series{
					telem.NewSeriesSecondsTSV(
						telem.TimeStamp(first), telem.TimeStamp(first+1),
					),
					telem.NewSeriesV(first, first+1),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data}, Bounds: (10 * s).Range(22 * s),
		}))
		Expect(iter.SeekLast(ctx)).To(BeTrue())
		Expect(iter.Prev(ctx, telem.Second)).To(BeTrue())
		Expect(int64s(iter.Value(), data)).To(Equal([]int64{11}))
		Expect(iter.Error()).To(Succeed())
	})

	DescribeTable("Should place each channel on its own clock",
		func(
			ctx SpecContext,
			seek seekTo,
			at telem.TimeStamp,
			span telem.TimeSpan,
			want, wantOther [][]int64,
		) {
			const otherIndex, other cesium.ChannelKey = 953, 954
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			store(ctx, db, index, 10, 14, data)
			store(ctx, db, index, 20, 24, data)
			store(ctx, db, otherIndex, 12, 16, other)
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data, other},
				Bounds:   telem.TimeRangeMax,
			}))
			Expect(seek(iter, ctx, at)).To(BeTrue())
			Expect(iter.Next(ctx, span)).To(BeTrue())
			for key, series := range map[cesium.ChannelKey][][]int64{
				data: want, other: wantOther,
			} {
				got := iter.Value().Get(key).Series
				Expect(got).To(HaveLen(len(series)))
				for i, values := range series {
					Expect(got[i]).To(MatchSeriesDataV(values...))
				}
			}
		},
		Entry("SeekLE, where one starts after it",
			(*cesium.Iterator).SeekLE, 11*s, 4*telem.Second,
			[][]int64{{11, 12, 13, 14}}, [][]int64{{12, 13, 14, 15}}),
		Entry("SeekGE, and over the gap of one",
			(*cesium.Iterator).SeekGE, 14*s, 8*telem.Second,
			[][]int64{{14}, {20, 21}}, [][]int64{{14, 15, 16}}),
	)

	DescribeTable("Should keep a channel that starts after the seek", func(
		ctx SpecContext,
		reused bool,
		reduction telem.Reduction,
	) {
		const late cesium.ChannelKey = 955
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		store(ctx, db, index, 10, 21, data, late)
		Expect(db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{late}, nil, (10 * s).Range(16*s),
		)).To(Succeed())
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels:  []cesium.ChannelKey{late, data},
			Bounds:    telem.TimeRangeMax,
			Reduction: reduction,
		}))
		if reused {
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
		}
		Expect(iter.SeekLE(ctx, 10500*ms)).To(BeTrue())
		Expect(iter.Next(ctx, wholeSpan)).To(BeTrue())
		Expect(iter.Value().Get(data).Len()).To(BeNumerically(">", 0))
		Expect(iter.Value().Get(late).Len()).To(BeNumerically(">", 0))
	},
		Entry("in a plain read, fresh", false, telem.Reduction{}),
		Entry("in a plain read, after a read", true, telem.Reduction{}),
		Entry("in an averaged read, fresh",
			false, limitTo(3, telem.AggregationAverage)),
		Entry("in an averaged read, after a read",
			true, limitTo(3, telem.AggregationAverage)),
	)
})

var _ = Describe("Empty iterator bounds", func() {
	const s = telem.SecondTS
	empty := func(ctx context.Context, i *cesium.Iterator, span telem.TimeSpan) {
		GinkgoHelper()
		Expect(i.Prev(ctx, span)).To(BeFalse())
		Expect(i.Next(ctx, span)).To(BeFalse())
		Expect(i.Valid()).To(BeFalse())
		Expect(i.Value().Empty()).To(BeTrue())
		Expect(i.Error()).To(Succeed())
	}
	check := func(ctx context.Context, i *cesium.Iterator, span telem.TimeSpan) {
		GinkgoHelper()
		Expect(i.Valid()).To(BeFalse())
		Expect(i.Value().Empty()).To(BeTrue())
		empty(ctx, i, span)
		Expect(i.SeekLast(ctx)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekFirst(ctx)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekLE(ctx, 6*s)).To(BeFalse())
		empty(ctx, i, span)
		Expect(i.SeekGE(ctx, s)).To(BeFalse())
		empty(ctx, i, span)
	}
	DescribeTable(
		"Should discard a failed seek when the bounds widen",
		func(
			ctx SpecContext,
			start telem.TimeStamp,
			seek func(*cesium.Iterator, context.Context) bool,
		) {
			db := mustOpenDBOnFS(ctx, fs.NewMem())
			createTimed(ctx, db, 12, 10)
			cfg := cesium.IteratorConfig{
				Bounds:    (10 * s).Range(22 * s),
				Channels:  []cesium.ChannelKey{timedData},
				Timed:     []cesium.ChannelKey{timedData},
				Reduction: limitTo(3, telem.AggregationAverage),
			}
			fresh := MustOpen(db.OpenIterator(cfg))
			i := MustOpen(db.OpenIterator(cfg))
			i.SetBounds(start.Range(12 * s))
			Expect(seek(i, ctx)).To(BeFalse())
			Expect(i.Error()).To(Succeed())
			i.SetBounds(cfg.Bounds)
			Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
			Expect(fresh.Prev(ctx, 10*telem.Second)).To(BeTrue())
			Expect(i.Value().Get(timedData).Series).To(Equal(
				fresh.Value().Get(timedData).Series,
			))
			stamps := func(first telem.TimeStamp) {
				GinkgoHelper()
				got := i.Value().Get(timedIdx).Series
				Expect(got).To(HaveLen(1))
				Expect(got[0].Unmarshal[telem.TimeStamp]()).To(Equal(
					[]telem.TimeStamp{first + s/2, 15*s + s/2, 19*s + s/2},
				))
			}
			stamps(11 * s)
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, wholeSpan)).To(BeTrue())
			stamps(11 * s)
			Expect(i.SeekGE(ctx, 12*s)).To(BeTrue())
			Expect(i.Next(ctx, wholeSpan)).To(BeTrue())
			stamps(12 * s)
			i.SetBounds(cfg.Bounds)
			Expect(i.Prev(ctx, 10*telem.Second)).To(BeTrue())
			stamps(11 * s)
		},
		Entry("SeekFirst on equal bounds", 12*s, (*cesium.Iterator).SeekFirst),
		Entry(
			"SeekFirst on inverted bounds",
			17*s,
			(*cesium.Iterator).SeekFirst,
		),
		Entry("SeekLast on equal bounds", 12*s, (*cesium.Iterator).SeekLast),
		Entry("SeekLast on inverted bounds", 17*s, (*cesium.Iterator).SeekLast),
	)

	entries := make([]TableEntry, 0, 40)
	for _, b := range []struct {
		name string
		tr   telem.TimeRange
	}{
		{"inverted bounds", (5 * s).Range(s)},
		{"equal bounds", s.Range(s)},
		{"equal bounds where two segments touch", (3 * s).Range(3 * s)},
		{"equal bounds inside a segment", (1500 * telem.MillisecondTS).Range(
			1500 * telem.MillisecondTS,
		)},
		{"zero bounds", telem.TimeRangeZero},
	} {
		for _, sp := range []struct {
			name string
			span telem.TimeSpan
		}{
			{"an automatic span", cesium.AutoSpan},
			{"a fixed span", 10 * telem.Second},
		} {
			name := b.name + " and " + sp.name
			entries = append(entries,
				Entry(name+", linked", b.tr, sp.span, true, false),
				Entry(name+", separate", b.tr, sp.span, false, false),
				Entry(name+", linked, limit", b.tr, sp.span, true, true),
				Entry(name+", separate, limit", b.tr, sp.span, false, true),
			)
		}
	}
	DescribeTable("Should read nothing until the bounds widen", func(
		ctx SpecContext,
		bounds telem.TimeRange,
		span telem.TimeSpan,
		linked, limited bool,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithFileSizeCap(16))
		index, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{index, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    s,
			Types:    testutil.Types(withIndex(index, data, telem.Float64T)...),
		}))
		for _, first := range []telem.TimeStamp{1, 3, 6} {
			if first > 1 && !linked {
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesV(first*s, (first+1)*s),
				telem.NewSeriesV(float64(first), float64(first+1)),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
		cfg := cesium.IteratorConfig{Channels: keys, Bounds: bounds}
		if limited {
			cfg.Reduction = limitTo(4, telem.AggregationAverage)
		}
		i := MustOpen(db.OpenIterator(cfg))
		check(ctx, i, span)
		i.SetBounds(s.Range(2 * s))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(i.Value().Get(data).Series).To(ConsistOf(
			MatchSeriesDataV[float64](1),
		))
		i.SetBounds(bounds)
		check(ctx, i, span)
		i.SetBounds((6 * s).Range(7 * s))
		Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(i.Value().Get(data).Series).To(ConsistOf(
			MatchSeriesDataV[float64](6),
		))
	}, entries)
})
