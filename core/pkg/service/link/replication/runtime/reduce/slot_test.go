// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package reduce_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/reduce"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Slot", func() {
	DescribeTable("Should have the length that the rate gives",
		func(rate telem.Rate, points int, expected telem.TimeSpan) {
			Expect(MustBeOK(reduce.NewSlot(rate, points))).
				To(Equal(reduce.Slot(expected)))
		},
		Entry("for one point", telem.Rate(10), 1, 100*telem.Millisecond),
		Entry("for two points", telem.Rate(10), 2, 200*telem.Millisecond),
		Entry("rounded down", telem.Rate(3), 1, telem.TimeSpan(333333333)),
		Entry("for one sample an hour", telem.Rate(1.0/3600), 1, telem.Hour),
		Entry("for the highest rate", telem.Rate(1e9), 1, telem.TimeSpan(1)),
	)

	It("Should lose no nanosecond to the rounding of a rate", func() {
		for seconds := 1; seconds <= 100000; seconds++ {
			slot := MustBeOK(reduce.NewSlot(telem.Rate(1/float64(seconds)), 1))
			Expect(slot).To(Equal(reduce.Slot(seconds * int(telem.Second))))
		}
	})

	DescribeTable("Should refuse a rate that no length fits",
		func(rate float64) {
			_, ok := reduce.NewSlot(telem.Rate(rate), 1)
			Expect(ok).To(BeFalse())
		},
		Entry("zero", 0.0),
		Entry("below zero", -1.0),
		Entry("no number", math.NaN()),
		Entry("without an end", math.Inf(1)),
		Entry("above one a nanosecond", 1.1e9),
		Entry("with slots that are too long", 1e-10),
	)

	It("Should start at a whole number of lengths from the epoch", func() {
		slot := reduce.Slot(10)
		Expect(slot.Start(25)).To(BeEquivalentTo(20))
		Expect(slot.Start(20)).To(BeEquivalentTo(20))
		Expect(slot.Start(-1)).To(BeEquivalentTo(-10))
		Expect(slot.End(20)).To(BeEquivalentTo(30))
		Expect(slot.End(-1)).To(BeEquivalentTo(0))
		Expect(slot.End(telem.TimeStampMax)).To(Equal(telem.TimeStampMax))
		Expect(slot.RoundUp(20)).To(BeEquivalentTo(20))
		Expect(slot.RoundUp(21)).To(BeEquivalentTo(30))
		Expect(slot.Around(telem.TimeRange{Start: 15, End: 30})).
			To(Equal(telem.TimeRange{Start: 10, End: 30}))
		Expect(slot.Around(telem.TimeRange{Start: 15, End: 31})).
			To(Equal(telem.TimeRange{Start: 10, End: 40}))
	})

	It("Should change no time for a copy of every sample", func() {
		every, tr := reduce.Slot(0), telem.TimeRange{Start: 15, End: 31}
		Expect(every.Start(21)).To(BeEquivalentTo(21))
		Expect(every.End(21)).To(BeEquivalentTo(22))
		Expect(every.RoundUp(21)).To(BeEquivalentTo(21))
		Expect(every.Around(tr)).To(Equal(tr))
	})
})
