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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/unary"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Fit", func() {
	const second = telem.SecondTS
	var (
		clock, str *store
		first      = seconds(10*second, 4)
		second2    = seconds(20*second, 3)
	)
	// Each sample takes 10 bytes with its length.
	texts := func(n int) telem.Series {
		values := make([]string, n)
		for i := range values {
			values[i] = strings.Repeat("a", 6)
		}
		return telem.NewSeries(values)
	}
	BeforeEach(func() {
		clock = newClock(1)
		clock.write(first, telem.NewSeries(first))
		clock.write(second2, telem.NewSeries(second2))
		str = newData(2, telem.StringT, clock)
		str.write(first, texts(4))
		str.write(second2, texts(3))
	})
	// seekable gives the ranges the offsets of their samples, as a range with trailers
	// has.
	seekable := func(on bool) {
		if !on {
			return
		}
		for i := range str.src.Ranges {
			r := &str.src.Ranges[i]
			for n := range r.Samples {
				r.Offsets = append(r.Offsets, n*10)
			}
		}
	}
	open := func(cfg unary.IteratorConfig) *unary.Iterator {
		GinkgoHelper()
		cfg.Bounds = telem.TimeRangeMax
		return MustSucceed(str.OpenIterator(cfg))
	}

	for _, trailers := range []bool{true, false} {
		name := "a scan"
		if trailers {
			name = "the storage"
		}
		Context("with positions from "+name, func() {
			BeforeEach(func() { seekable(trailers) })

			DescribeTable("FitAuto should count the samples that fit",
				func(
					ctx SpecContext,
					size telem.Size,
					prev bool,
					chunk, expected int64,
				) {
					i := MustOpen(open(unary.IteratorConfig{AutoChunkSize: chunk}), nil)
					if prev {
						Expect(i.SeekLast(ctx)).To(BeTrue())
					} else {
						Expect(i.SeekFirst(ctx)).To(BeTrue())
					}
					view := i.View()
					Expect(i.FitAuto(ctx, size, prev)).To(Equal(expected))
					Expect(i.View()).To(Equal(view))
					Expect(i.Error()).To(Succeed())
				},
				Entry("in the first range", 25*telem.Byte, false, int64(50), int64(2)),
				Entry("exactly", 30*telem.Byte, false, int64(50), int64(3)),
				Entry("over two ranges", 55*telem.Byte, false, int64(50), int64(5)),
				Entry("none", 5*telem.Byte, false, int64(50), int64(1)),
				Entry("all", 70*telem.Byte, false, int64(50), int64(50)),
				Entry("past the chunk size", 25*telem.Byte, false, int64(2), int64(2)),
				Entry("back in the last range", 25*telem.Byte, true, int64(50),
					int64(2)),
				Entry("back over two ranges", 55*telem.Byte, true, int64(50), int64(5)),
				Entry("back, none", 5*telem.Byte, true, int64(50), int64(1)),
				Entry("back, all", 70*telem.Byte, true, int64(50), int64(50)),
			)

			DescribeTable("EndWithin should end the range before the next sample",
				func(ctx SpecContext, size telem.Size, end, expected telem.TimeStamp) {
					i := MustOpen(open(unary.IteratorConfig{}), nil)
					Expect(i.SeekFirst(ctx)).To(BeTrue())
					Expect(i.EndWithin(ctx, end, size)).To(Equal(expected))
				},
				Entry("in the first range", 25*telem.Byte, 30*second, 12*second),
				Entry("over two ranges", 55*telem.Byte, 30*second, 21*second),
				Entry("with no byte left at a range", 40*telem.Byte, 30*second,
					20*second),
				Entry("after a first sample too large", 5*telem.Byte, 30*second,
					10*second+1),
				Entry("not when all fit", 70*telem.Byte, 30*second, 30*second),
				Entry("not when the range ends first", 25*telem.Byte, 12*second,
					12*second),
			)
		})
	}

	It("Should hold a first sample too large that starts after the view", func(
		ctx SpecContext,
	) {
		i := MustOpen(open(unary.IteratorConfig{}), nil)
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, 5*telem.Second)).To(BeTrue())
		Expect(i.EndWithin(ctx, 30*second, 5*telem.Byte)).To(Equal(20*second + 1))
	})

	It("Should keep the samples of one stamp together", func(ctx SpecContext) {
		clock = newClock(1)
		stamps := []telem.TimeStamp{second, second, second, 2 * second}
		clock.write(stamps, telem.NewSeries(stamps))
		str = newData(2, telem.StringT, clock)
		str.write(stamps, texts(4))
		i := MustOpen(open(unary.IteratorConfig{}), nil)
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.EndWithin(ctx, 5*second, 10*telem.Byte)).To(Equal(second + 1))
	})

	It("Should not count the bytes of a fixed type", func(ctx SpecContext) {
		str = newData(2, telem.Int64T, clock)
		str.write(first, counted(1, 4))
		i := MustOpen(open(unary.IteratorConfig{}), nil)
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.FitAuto(ctx, telem.Byte, false)).To(BeNumerically(">", 4))
		Expect(i.EndWithin(ctx, 30*second, telem.Byte)).To(Equal(30 * second))
	})

	It("Should keep the error of a failed read", func(ctx SpecContext) {
		i := open(unary.IteratorConfig{})
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		str.src.Reset()
		str.src.FailReader = 1
		i.EndWithin(ctx, 30*second, 25*telem.Byte)
		Expect(i.Error()).To(MatchError(fstestutil.ErrFault))
		str.src.Reset()
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Error()).To(Succeed())
		str.src.FailReader = 1
		i.FitAuto(ctx, 25*telem.Byte, false)
		Expect(i.Error()).To(MatchError(fstestutil.ErrFault))
		Expect(i.Close()).To(MatchError(fstestutil.ErrFault))
	})

	It("CapAuto should cap the chunks of AutoSpan until the next cap", func(
		ctx SpecContext,
	) {
		i := MustOpen(open(unary.IteratorConfig{AutoChunkSize: 3}), nil)
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		next := func() int64 {
			GinkgoHelper()
			Expect(i.Next(ctx, unary.AutoSpan)).To(BeTrue())
			return i.Value().Get(2).Len()
		}
		i.CapAuto(1)
		Expect(next()).To(Equal(int64(1)))
		Expect(next()).To(Equal(int64(1)))
		i.CapAuto(math.MaxInt64)
		Expect(next()).To(Equal(int64(3)))
		i.CapAuto(0)
		Expect(next()).To(Equal(int64(2)))
	})
})
