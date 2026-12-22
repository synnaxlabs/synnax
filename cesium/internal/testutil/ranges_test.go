// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/domain"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Source", func() {
	var (
		src   *Source
		first = Range{
			TimeRange: telem.TimeRange{Start: 1, End: 4},
			First:     1,
			Alignment: telem.NewAlignment(1, 0),
			Clock:     7,
			Location:  domain.Location{Segment: 1},
			Samples:   2,
			Data:      telem.NewSeriesV[telem.TimeStamp](1, 3).Data,
		}
		second = Range{
			TimeRange: telem.TimeRange{Start: 10, End: 13},
			First:     10,
			Alignment: telem.NewAlignment(2, 0),
			Clock:     8,
			Location:  domain.Location{Segment: 2},
			Samples:   2,
			Data:      telem.NewSeriesV[telem.TimeStamp](10, 12).Data,
		}
	)
	BeforeEach(func() { src = &Source{Ranges: []Range{first, second}} })

	It("Should move over the ranges in its bounds", func(ctx SpecContext) {
		cur := src.OpenCursor(domain.IterRange(telem.TimeRangeMax))
		Expect(cur.SeekLE(ctx, 9)).To(BeTrue())
		Expect(cur.TimeRange()).To(Equal(first.TimeRange))
		Expect(cur.First()).To(Equal(first.First))
		Expect(cur.Alignment()).To(Equal(first.Alignment))
		Expect(cur.Clock()).To(Equal(first.Clock))
		Expect(cur.Samples()).To(Equal(first.Samples))
		Expect(cur.Size()).To(Equal(telem.Size(16)))
		Expect(cur.Location()).To(Equal(first.Location))
		Expect(cur.Next()).To(BeTrue())
		Expect(cur.TimeRange()).To(Equal(second.TimeRange))
		Expect(cur.Next()).To(BeFalse())
		Expect(cur.TimeRange()).To(Equal(second.TimeRange))
		Expect(cur.SeekGE(ctx, 4)).To(BeTrue())
		Expect(cur.TimeRange()).To(Equal(second.TimeRange))
		cur.SetBounds(telem.TimeRange{Start: 5, End: 9})
		Expect(cur.SeekGE(ctx, 5)).To(BeFalse())
		Expect(cur.TimeRange()).To(Equal(telem.TimeRange{}))
		Expect(cur.Clock()).To(BeZero())
		Expect(func() { cur.Location() }).To(Panic())
		Expect(cur.Close()).To(Succeed())
		Expect(src.Cursors).To(Equal(1))
		Expect(src.Moves).To(Equal(5))
	})

	It("Should read the bytes of a range and count the reads", func(ctx SpecContext) {
		src.Reset()
		cur := src.OpenCursor(domain.IterRange(telem.TimeRangeMax))
		Expect(cur.SeekFirst(ctx)).To(BeTrue())
		r := MustSucceed(cur.OpenReader(ctx))
		b := make([]byte, 8)
		Expect(r.ReadAt(b, 8)).To(Equal(8))
		Expect(b).To(Equal(first.Data[8:]))
		Expect(src.Reads).To(Equal(1))
		Expect(src.Lowest).To(Equal(int64(8)))
		lower, upper := MustSucceed2(r.Search(2))
		Expect([]int64{lower, upper}).To(Equal([]int64{0, 1}))
		Expect(r.Close()).To(Succeed())
		Expect(src.Readers).To(Equal(1))
		src.Reset()
		Expect(*src).To(Equal(Source{Ranges: src.Ranges, Lowest: math.MaxInt64}))
	})

	It("Should fail the move, the open, and the read that it is told to", func(
		ctx SpecContext,
	) {
		src.FailMove, src.FailReader, src.FailRead = 1, 1, 1
		cur := src.OpenCursor(domain.IterRange(telem.TimeRangeMax))
		Expect(cur.SeekFirst(ctx)).To(BeFalse())
		Expect(cur.Error()).To(MatchError(ErrFault))
		Expect(cur.Close()).To(MatchError(ErrFault))
		cur.SetBounds(telem.TimeRangeMax)
		Expect(cur.SeekFirst(ctx)).To(BeTrue())
		Expect(cur.OpenReader(ctx)).Error().To(MatchError(ErrFault))
		r := MustSucceed(cur.OpenReader(ctx))
		Expect(r.ReadAt(make([]byte, 8), 0)).Error().To(MatchError(ErrFault))
	})
})
