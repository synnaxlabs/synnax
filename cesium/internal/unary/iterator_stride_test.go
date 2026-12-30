// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"math"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
)

// corruptPrefixLength is the payload size that a corrupt length prefix claims. A read
// that takes the prefix at its word shows in the bytes that it allocates.
const corruptPrefixLength = 1 << 30

var _ = Describe("Strided iteration", func() {
	var clock, data *store
	BeforeEach(func() {
		clock = newClock(1)
		data = newData(2, telem.Int64T, clock)
	})
	write := func(start telem.TimeStamp, count int) {
		GinkgoHelper()
		stamps := seconds(start, count)
		clock.write(stamps, telem.NewSeries(stamps))
		data.write(stamps, counted(1, count))
	}
	read := func(ctx SpecContext, s *store, factor uint32) []telem.Series {
		GinkgoHelper()
		i := MustOpen(s.OpenIterator(unary.IteratorConfig{
			Bounds:    telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: factor}},
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, 1e6*telem.Second)).To(BeTrue())
		return i.Value().SeriesSlice()
	}

	DescribeTable("Should keep the samples of a stride",
		func(ctx SpecContext, count int, factor uint32, expected []int64) {
			write(telem.SecondTS, count)
			series := read(ctx, data, factor)
			Expect(series).To(HaveLen(1))
			Expect(series[0].Unmarshal[int64]()).To(Equal(expected))
			Expect(series[0].Multiple()).To(Equal(max(factor, 1)))
		},
		Entry("every other sample", 8, uint32(2), []int64{1, 3, 5, 7}),
		Entry("every third sample", 9, uint32(3), []int64{1, 4, 7}),
		Entry("a factor of one", 4, uint32(1), []int64{1, 2, 3, 4}),
		Entry("no factor", 4, uint32(0), []int64{1, 2, 3, 4}),
		Entry("a factor past the count", 4, uint32(10), []int64{1}),
		Entry("the largest factor", 4, uint32(math.MaxUint32), []int64{1}),
		Entry(
			"a stride past the read buffer",
			20_000,
			uint32(9000),
			[]int64{1, 9001, 18_001},
		),
	)

	It("Should restart the stride at each range of the clock", func(ctx SpecContext) {
		write(telem.SecondTS, 4)
		write(100*telem.SecondTS, 4)
		series := read(ctx, data, 3)
		Expect(series).To(HaveLen(2))
		Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{1, 4}))
		Expect(series[1].Unmarshal[int64]()).To(Equal([]int64{1, 4}))
	})

	It("Should keep every other sample of a string channel", func(ctx SpecContext) {
		stamps := seconds(telem.SecondTS, 5)
		clock.write(stamps, telem.NewSeries(stamps))
		str := newData(3, telem.StringT, clock)
		str.write(stamps, telem.NewSeriesV("a", "bcd", "", "ef", "ghi"))
		series := read(ctx, str, 2)
		Expect(series).To(HaveLen(1))
		Expect(series[0].Unmarshal[string]()).To(Equal([]string{"a", "", "ghi"}))
	})

	It("Should refuse samples that need the ones before them", func(
		ctx SpecContext,
	) {
		stamps := seconds(telem.SecondTS, 3)
		clock.write(stamps, telem.NewSeries(stamps))
		video := newData(3, telem.VideoT, clock)
		frames := telem.Series{
			DataType: telem.VideoT,
			Data:     telem.NewSeriesV("a", "b", "c").Data,
		}
		video.write(stamps, frames)
		Expect(read(ctx, video, 1)).To(HaveExactElements(
			HaveField("Data", frames.Data),
		))
		i := MustSucceed(video.OpenIterator(unary.IteratorConfig{
			Bounds:    telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: 2}},
		}))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, 1e6*telem.Second)).To(BeFalse())
		Expect(i.Close()).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a stride cannot read video samples")),
		))
	})

	It("Should stop at a length prefix that claims more than the range holds", func(
		ctx SpecContext,
	) {
		stamps := seconds(telem.SecondTS, 3)
		clock.write(stamps, telem.NewSeries(stamps))
		ins, logs := ObservedInstrumentation(zapcore.ErrorLevel)
		str := newStore(
			ins,
			channel.Channel{Key: 3, DataType: telem.StringT, Index: 1},
			clock,
		)
		corrupt := telem.ByteOrder.AppendUint32(
			telem.NewSeriesV("ab", "cd").Data,
			corruptPrefixLength,
		)
		str.write(stamps, telem.Series{Data: append(corrupt, "ef"...)})
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		series := read(ctx, str, 2)
		runtime.ReadMemStats(&after)
		Expect(series).To(HaveLen(1))
		Expect(series[0].Unmarshal[string]()).To(Equal([]string{"ab"}))
		Expect(after.TotalAlloc - before.TotalAlloc).
			To(BeNumerically("<", uint64(corruptPrefixLength)))
		Expect(logs.FilterMessageSnippet("stopped short").All()).ToNot(BeEmpty())
	})
})
