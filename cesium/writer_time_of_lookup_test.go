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
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The time of each sample of a writer timed by a source", func() {
	const second = telem.SecondTS
	var (
		db              *cesium.DB
		idx, src, other cesium.ChannelKey
		a               cesium.ChannelKey
		chs             []testutil.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		idx, src, other = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		a = GenerateChannelKey()
		chs = []testutil.Channel{
			{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			{Key: src, Index: idx, DataType: telem.Int64T},
			{Key: other, Index: idx, DataType: telem.Int64T},
			{Key: a, Index: idx, DataType: telem.Int64T},
		}
		db = mustOpenDBOnFS(
			ctx, xfs.NewMem(), cesium.WithClockKeys((&clockLease{}).take),
		)
	})
	// stamps returns the seconds of s.
	stamps := func(s ...telem.TimeStamp) []telem.TimeStamp {
		out := make([]telem.TimeStamp, len(s))
		for i, t := range s {
			out[i] = t * second
		}
		return out
	}
	// open opens a writer of key on idx from the second at.
	open := func(
		ctx context.Context,
		at telem.TimeStamp,
		key cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, key},
			Start:    at * second,
		}))
	}
	// write writes one sample of key at each of times, which holds the time under
	// clock. The value of a sample is its time.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		key cesium.ChannelKey,
		times ...telem.TimeStamp,
	) error {
		GinkgoHelper()
		v := make([]int64, len(times))
		for i, t := range times {
			v[i] = int64(t)
		}
		_, _, err := w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], key},
			[]telem.Series{telem.NewSeriesV(times...), telem.NewSeriesV(v...)},
		), nil)
		return err
	}
	// store commits a sample of key at each of times in one session.
	store := func(
		ctx context.Context,
		key cesium.ChannelKey,
		times ...telem.TimeStamp,
	) {
		GinkgoHelper()
		w := open(ctx, times[0]/second, key)
		Expect(write(ctx, w, key, times...)).To(Succeed())
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	openTimeOf := func(ctx context.Context, at telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{a}}},
			Start:  at * second,
		}))
	}
	// expectStored checks that each stored sample of a has the time that it was sent
	// with, and that those times are times.
	expectStored := func(ctx context.Context, times ...telem.TimeStamp) {
		GinkgoHelper()
		values := make([]int64, 0, len(times))
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, a)).
			Get(a).Series {
			values = append(values, unsafe.CastSlice[byte, int64](s.Data)...)
		}
		want := make([]int64, len(times))
		for i, t := range times {
			want[i] = int64(t)
			at := MustSucceed(db.Read(ctx, t.Range(t+1), a)).Get(a).Series
			Expect(at).To(HaveLen(1), "at %v", t)
			Expect(at[0]).To(MatchSeriesDataV(int64(t)))
		}
		if len(want) == 0 {
			Expect(values).To(BeEmpty())
		} else {
			Expect(values).To(Equal(want))
		}
	}
	finish := func(ctx context.Context, w *cesium.Writer) {
		GinkgoHelper()
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// noSample matches the refusal of a sample whose time the source does not hold.
	noSample := func(t telem.TimeStamp) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel <%d>", a)),
			MatchError(ContainSubstring("channel <%d>", src)),
			MatchError(ContainSubstring("has no stored sample at %v", t)),
		)
	}

	It("Should store each sample at the sample of the source with its time", func(
		ctx SpecContext,
	) {
		store(ctx, src, stamps(10, 11, 12, 13)...)
		w := openTimeOf(ctx, 11)
		Expect(write(ctx, w, a, stamps(11, 12)...)).To(Succeed())
		Expect(write(ctx, w, a, stamps(13)...)).To(Succeed())
		finish(ctx, w)
		expectStored(ctx, stamps(11, 12, 13)...)
	})

	DescribeTable("Should refuse the whole write for one time with no sample of the "+
		"source, and stay open", func(ctx SpecContext, bad telem.TimeStamp) {
		store(ctx, src, stamps(10, 11, 12)...)
		store(ctx, other, stamps(20)...)
		store(ctx, src, stamps(30)...)
		w := openTimeOf(ctx, 10)
		Expect(write(ctx, w, a, 10*second, 11*second, bad)).To(noSample(bad))
		MustSucceed2(w.Commit(ctx, nil))
		expectStored(ctx)
		Expect(write(ctx, w, a, stamps(10, 11)...)).To(Succeed())
		finish(ctx, w)
		expectStored(ctx, stamps(10, 11)...)
	},
		Entry("1 ns after a sample", 11*second+1),
		Entry("1 ns before a sample", 12*second-1),
		Entry("between two stretches of the source", 15*second),
		Entry("at a stamp of the clock that times another channel", 20*second),
		Entry("after the last sample", 31*second),
	)

	It("Should refuse a sample that the source did not store yet, and store it once "+
		"it did", func(ctx SpecContext) {
		source := open(ctx, 10, src)
		Expect(write(ctx, source, src, stamps(10)...)).To(Succeed())
		MustSucceed2(source.Commit(ctx, nil))
		w := openTimeOf(ctx, 10)
		Expect(write(ctx, w, a, stamps(10)...)).To(Succeed())
		Expect(write(ctx, source, src, stamps(11)...)).To(Succeed())
		Expect(write(ctx, w, a, stamps(11)...)).To(noSample(11 * second))
		MustSucceed2(source.Commit(ctx, nil))
		Expect(write(ctx, w, a, stamps(11)...)).To(Succeed())
		Expect(source.Close(ctx)).To(Succeed())
		finish(ctx, w)
		expectStored(ctx, stamps(10, 11)...)
	})

	It("Should place nothing for a write with no samples", func(ctx SpecContext) {
		store(ctx, src, stamps(10, 11)...)
		w := openTimeOf(ctx, 10)
		Expect(write(ctx, w, a)).To(Succeed())
		Expect(write(ctx, w, a, stamps(10)...)).To(Succeed())
		finish(ctx, w)
		expectStored(ctx, stamps(10)...)
	})

	DescribeTable("Should refuse a time that does not go forward, and name it", func(
		ctx SpecContext,
		first, next []telem.TimeStamp,
		bad telem.TimeStamp,
	) {
		store(ctx, src, stamps(10, 11, 12, 13)...)
		w := openTimeOf(ctx, 11)
		if len(first) > 0 {
			Expect(write(ctx, w, a, stamps(first...)...)).To(Succeed())
		}
		Expect(write(ctx, w, a, stamps(next...)...)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel <%d>", a)),
			MatchError(ContainSubstring("%v", bad*second)),
		))
		finish(ctx, w)
		expectStored(ctx, stamps(first...)...)
	},
		Entry("twice in one write",
			nil, []telem.TimeStamp{11, 12, 12}, telem.TimeStamp(12)),
		Entry("back in one write",
			nil, []telem.TimeStamp{12, 11}, telem.TimeStamp(11)),
		Entry("twice over two writes",
			[]telem.TimeStamp{11, 12}, []telem.TimeStamp{12, 13}, telem.TimeStamp(12)),
		Entry("back over two writes",
			[]telem.TimeStamp{12}, []telem.TimeStamp{11}, telem.TimeStamp(11)),
		Entry("before the start of the writer",
			nil, []telem.TimeStamp{10, 11}, telem.TimeStamp(10)),
	)

	DescribeTable("Should store the same for samples left out in one write and in "+
		"many", func(ctx SpecContext, writes ...[]telem.TimeStamp) {
		store(ctx, src, stamps(10, 11, 12, 13, 14)...)
		store(ctx, src, stamps(20, 21, 22)...)
		w := openTimeOf(ctx, 10)
		for _, times := range writes {
			Expect(write(ctx, w, a, stamps(times...)...)).To(Succeed())
		}
		finish(ctx, w)
		expectStored(ctx, stamps(11, 13, 14, 21)...)
	},
		Entry("in one write", []telem.TimeStamp{11, 13, 14, 21}),
		Entry("in two writes", []telem.TimeStamp{11}, []telem.TimeStamp{13, 14, 21}),
		Entry("in a write for each sample",
			[]telem.TimeStamp{11},
			[]telem.TimeStamp{13},
			[]telem.TimeStamp{14},
			[]telem.TimeStamp{21},
		),
	)

	It("Should store a sample at its time when the source loses its sample between "+
		"the write and the commit", func(ctx SpecContext) {
		store(ctx, src, stamps(10, 11, 12)...)
		w := openTimeOf(ctx, 10)
		Expect(write(ctx, w, a, stamps(10, 11)...)).To(Succeed())
		Expect(db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{src}, nil, (11 * second).Range(12*second),
		)).To(Succeed())
		finish(ctx, w)
		expectStored(ctx, stamps(10, 11)...)
	})

	// oldData opens a converted 0.62 image whose clock holds 10 20 30 30 30 40 50, with
	// src on the pointers.
	oldData := func(
		ctx context.Context,
		pointers []oldlayout.Pointer,
		files map[uint16][]byte,
	) {
		GinkgoHelper()
		disk := xfs.NewMem()
		times := telem.NewSeriesV[telem.TimeStamp](10, 20, 30, 30, 30, 40, 50)
		old := func(key, index uint32, dt telem.DataType) oldlayout.Channel {
			return oldlayout.Channel{
				Name:     "old",
				Key:      key,
				Index:    index,
				IsIndex:  index == 0,
				DataType: dt,
				Version:  3,
			}
		}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel:  old(1, 0, telem.TimestampT),
			Counter:  1,
			Pointers: []oldlayout.Pointer{{Start: 10, End: 51, File: 1, Size: 56}},
			Files:    map[uint16][]byte{1: times.Data},
		}, oldlayout.Key{
			Channel:  old(2, 1, telem.Uint8T),
			Counter:  uint32(len(files)),
			Pointers: pointers,
			Files:    files,
		})).To(Succeed())
		db, _ = openConverted(ctx, disk)
		src = 2
	}
	// expectValues checks the values of a in time order.
	expectValues := func(ctx context.Context, want ...int64) {
		GinkgoHelper()
		values := make([]int64, 0, len(want))
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, a)).
			Get(a).Series {
			values = append(values, unsafe.CastSlice[byte, int64](s.Data)...)
		}
		Expect(values).To(Equal(want))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRange{Start: 40, End: 41}, a)).
			Get(a).Series).To(ConsistOf(MatchSeriesDataV[int64](40)))
	}
	openAt20 := func(ctx context.Context) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{a}}},
			Start:  20,
		}))
	}

	It("Should take equal times in one write as often as the source holds them", func(
		ctx SpecContext,
	) {
		oldData(
			ctx,
			[]oldlayout.Pointer{{Start: 10, End: 51, File: 1, Size: 7}},
			map[uint16][]byte{1: {1, 2, 3, 4, 5, 6, 7}},
		)
		w := openAt20(ctx)
		Expect(write(ctx, w, a, 20, 30, 30, 30, 30)).To(noSample(30))
		Expect(write(ctx, w, a, 20, 30, 30)).To(Succeed())
		Expect(write(ctx, w, a, 30)).To(MatchError(validate.ErrValidation))
		Expect(write(ctx, w, a, 40)).To(Succeed())
		finish(ctx, w)
		expectValues(ctx, 20, 30, 30, 40)
	})

	It(
		"Should take an equal time once when the source ends a pointer inside the equal "+
			"stamps of its clock",
		func(ctx SpecContext) {
			// File 2 goes on with the other two 30s, which the conversion cuts.
			oldData(
				ctx,
				[]oldlayout.Pointer{
					{Start: 10, End: 31, File: 1, Size: 3},
					{Start: 31, End: 51, File: 2, Size: 4},
				},
				map[uint16][]byte{1: {1, 2, 3}, 2: {4, 5, 6, 7}},
			)
			w := openAt20(ctx)
			Expect(write(ctx, w, a, 20, 30, 30, 40)).To(noSample(30))
			Expect(write(ctx, w, a, 20, 30, 40)).To(Succeed())
			finish(ctx, w)
			expectValues(ctx, 20, 30, 40)
		},
	)
})
