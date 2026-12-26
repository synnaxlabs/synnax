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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Stream-only alignment checks", func() {
	var (
		db          *cesium.DB
		index, a, b cesium.ChannelKey
		// streamed holds, per channel, the alignments of the series that each write
		// returned, in write order.
		streamed map[cesium.ChannelKey][]telem.AlignmentBounds
		types    map[cesium.ChannelKey]telem.DataType
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { db, streamed = nil, nil }) })
	setup := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, fs.NewMem(), opts...)
		index, a, b = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		types = testutil.Types(
			testutil.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: a, Index: index, DataType: telem.Int64T},
			testutil.Channel{Key: b, Index: index, DataType: telem.Int64T},
		)
		streamed = map[cesium.ChannelKey][]telem.AlignmentBounds{}
	}
	open := func(
		ctx context.Context,
		unstored bool,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    index,
			Start:    start,
			Unstored: unstored,
			Types:    types,
		}))
	}
	// write writes the stamps through w, with their seconds as the values of each data
	// channel in data. It expects each data series at the alignment of the clock
	// series, and records the alignments.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		data []cesium.ChannelKey,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		keys := append([]cesium.ChannelKey{index}, data...)
		series := make([]telem.Series, 0, 1+len(data))
		series = append(series, telem.NewSeriesSecondsTSV(seconds...))
		for range data {
			series = append(series, telem.NewSeriesV(values...))
		}
		fr, _ := MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
		clock := fr.Get(index).Series[0]
		streamed[index] = append(streamed[index], clock.AlignmentBounds())
		for _, k := range data {
			s := fr.Get(k).Series[0]
			Expect(s.Alignment).To(Equal(clock.Alignment))
			streamed[k] = append(streamed[k], s.AlignmentBounds())
		}
	}
	expectUnique := func() {
		GinkgoHelper()
		for k, bounds := range streamed {
			for i, x := range bounds {
				for j, p := range bounds[:i] {
					Expect(x.Lower < p.Upper && p.Lower < x.Upper).To(
						BeFalse(),
						"channel %d: write %d at %v repeats the alignments of "+
							"write %d at %v",
						k, i, x, j, p,
					)
				}
			}
		}
	}
	// storedTurns holds the values of the turns of the writer that stores, in specs
	// where it writes 10 to 12, 16 to 18, and 22 to 24.
	storedTurns := []int64{10, 11, 12, 16, 17, 18, 22, 23, 24}
	// onlyA returns the data channel a alone. The keys exist only after setup.
	onlyA := func() []cesium.ChannelKey { return []cesium.ChannelKey{a} }
	stored := func(ctx context.Context, k cesium.ChannelKey) []int64 {
		GinkgoHelper()
		read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, k)).Get(k)
		values := make([]int64, 0, read.Len())
		for _, s := range read.Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	DescribeTable(
		"Should give each write its own alignments over five turns of two writers",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s := open(ctx, false, 10*telem.SecondTS, index, a)
			u := open(ctx, true, 10*telem.SecondTS, index, a)
			write(ctx, s, onlyA(), 10, 11, 12)
			write(ctx, u, onlyA(), 13, 14, 15)
			write(ctx, s, onlyA(), 16, 17, 18)
			write(ctx, u, onlyA(), 19, 20, 21)
			write(ctx, s, onlyA(), 22, 23, 24)
			expectUnique()
			Expect(mustCommit(ctx, s)).To(Equal(24*telem.SecondTS + 1))
			Expect(stored(ctx, a)).To(Equal(storedTurns))
		},
		Entry("on the pointer log"),
	)

	It("Should stream over the clock that a group names, beside its stored writer",
		func(ctx SpecContext) {
			setup(ctx)
			s := open(ctx, false, 10*telem.SecondTS, index, a)
			write(ctx, s, onlyA(), 10, 11, 12)
			u := MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Keys:  []cesium.ChannelKey{a},
					Clock: index,
				}},
				Start:    10 * telem.SecondTS,
				Unstored: true,
				Types:    map[cesium.ChannelKey]telem.DataType{a: telem.Int64T},
			}))
			Expect(u.Clocks()).To(Equal([]cesium.ChannelKey{index}))
			write(ctx, u, onlyA(), 13, 14, 15)
			write(ctx, s, onlyA(), 16, 17, 18)
			expectUnique()
			Expect(mustCommit(ctx, s)).To(Equal(18*telem.SecondTS + 1))
			Expect(stored(ctx, a)).To(Equal([]int64{10, 11, 12, 16, 17, 18}))
		})

	DescribeTable("Should refuse a group that names its clock",
		func(ctx SpecContext, unstored bool, timeOf func() cesium.ChannelKey) {
			setup(ctx)
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Keys:   []cesium.ChannelKey{a},
					Clock:  index,
					TimeOf: timeOf(),
				}},
				Start:    10 * telem.SecondTS,
				Unstored: unstored,
				Types:    types,
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"groups.0.clock: needs an unstored writer and no time_of",
				)),
			))
		},
		Entry("in a writer that stores", false,
			func() cesium.ChannelKey { return 0 }),
		Entry("and is a time_of", true, func() cesium.ChannelKey { return b }),
	)

	DescribeTable(
		"Should give each write its own alignments with two stream-only writers",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s := open(ctx, false, 10*telem.SecondTS, index, a)
			u1 := open(ctx, true, 10*telem.SecondTS, index, a)
			u2 := open(ctx, true, 10*telem.SecondTS, index, a)
			write(ctx, s, onlyA(), 10, 11, 12)
			write(ctx, u1, onlyA(), 13, 14, 15)
			write(ctx, u2, onlyA(), 16, 17, 18)
			write(ctx, s, onlyA(), 19, 20, 21)
			write(ctx, u1, onlyA(), 22, 23, 24)
			write(ctx, u2, onlyA(), 25, 26, 27)
			expectUnique()
		},
		Entry("on the pointer log"),
	)

	DescribeTable(
		"Should give each write its own alignments when a stream-only writer reopens",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s := open(ctx, false, 10*telem.SecondTS, index, a)
			u1 := open(ctx, true, 10*telem.SecondTS, index, a)
			write(ctx, s, onlyA(), 10, 11, 12)
			write(ctx, u1, onlyA(), 13, 14, 15)
			Expect(u1.Close(ctx)).To(Succeed())
			write(ctx, s, onlyA(), 16, 17, 18)
			u2 := open(ctx, true, 19*telem.SecondTS, index, a)
			write(ctx, u2, onlyA(), 19, 20, 21)
			write(ctx, s, onlyA(), 22, 23, 24)
			expectUnique()
		},
		Entry("on the pointer log"),
	)

	DescribeTable(
		"Should give each write of two data channels its own alignments",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			ab := []cesium.ChannelKey{a, b}
			s := open(ctx, false, 10*telem.SecondTS, index, a, b)
			u := open(ctx, true, 10*telem.SecondTS, index, a, b)
			write(ctx, s, ab, 10, 11, 12)
			write(ctx, u, ab, 13, 14, 15)
			write(ctx, s, ab, 16, 17, 18)
			write(ctx, u, ab, 19, 20, 21)
			write(ctx, s, ab, 22, 23, 24)
			expectUnique()
			Expect(mustCommit(ctx, s)).To(Equal(24*telem.SecondTS + 1))
			Expect(stored(ctx, b)).To(Equal(storedTurns))
		},
		Entry("on the pointer log"),
	)

	DescribeTable(
		"Should give each write its own alignments when a stored writer reopens",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, opts...)
			s1 := open(ctx, false, 10*telem.SecondTS, index, a)
			u := open(ctx, true, 10*telem.SecondTS, index, a)
			write(ctx, s1, onlyA(), 10, 11, 12)
			Expect(mustCommit(ctx, s1)).To(Equal(12*telem.SecondTS + 1))
			Expect(s1.Close(ctx)).To(Succeed())
			write(ctx, u, onlyA(), 13, 14, 15)
			s2 := open(ctx, false, 16*telem.SecondTS, index, a)
			write(ctx, s2, onlyA(), 16, 17, 18)
			write(ctx, u, onlyA(), 19, 20, 21)
			write(ctx, s2, onlyA(), 22, 23, 24)
			expectUnique()
			Expect(mustCommit(ctx, s2)).To(Equal(24*telem.SecondTS + 1))
			Expect(stored(ctx, a)).To(Equal(storedTurns))
		},
		Entry("on the pointer log"),
	)

	DescribeTable(
		"Should give each write its own alignments when a stored writer rolls its file",
		func(ctx SpecContext, opts ...cesium.Option) {
			setup(ctx, append(opts, cesium.WithFileSizeCap(1))...)
			s := open(ctx, false, 10*telem.SecondTS, index, a)
			u := open(ctx, true, 10*telem.SecondTS, index, a)
			write(ctx, s, onlyA(), 10, 11, 12)
			Expect(mustCommit(ctx, s)).To(Equal(12*telem.SecondTS + 1))
			write(ctx, u, onlyA(), 13, 14, 15)
			write(ctx, s, onlyA(), 16, 17, 18)
			Expect(mustCommit(ctx, s)).To(Equal(18*telem.SecondTS + 1))
			write(ctx, u, onlyA(), 19, 20, 21)
			write(ctx, s, onlyA(), 22, 23, 24)
			Expect(mustCommit(ctx, s)).To(Equal(24*telem.SecondTS + 1))
			write(ctx, u, onlyA(), 25, 26, 27)
			expectUnique()
			Expect(stored(ctx, a)).To(Equal(storedTurns))
		},
		Entry("on the pointer log"),
	)
})
