// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// stepped returns s with an alignment multiple of m.
func stepped(s telem.Series, m uint32) telem.Series {
	s.AlignmentMultiple = m
	return s
}

var _ = Describe("Join", func() {
	Describe("Push", func() {
		DescribeTable(
			"Should refuse each push that Push documents as invalid",
			func(i int, data, t telem.Series, msg string) {
				j := newJoin(2, 0, 0)
				Expect(j.Push(i, data, t)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("an input that does not exist", 2, values(1), stamps(0, 1),
				"input 2 does not exist"),
			Entry("stamps that are not timestamps", 1, values(1), values(1),
				"stamps of input 1 have data type float64, not timestamp"),
			Entry("a primary whose alignment steps by more than 1", 0, values(1),
				stepped(stamps(0, 1), 2), "primary input 0 steps its alignment by 2"),
		)

		It("Should leave an input as it was when a Push fails part way", func() {
			j := newJoin(2, 0, 0)
			Expect(j.Push(1, values(10, 20, 30), stamps(0, 1, 2, 1.5))).
				To(MatchError(ContainSubstring("does not follow")))
			Expect(j.Push(1, values(40), stamps(3, 3))).To(Succeed())
			Expect(j.Push(0, values(1, 2), stamps(0, 1, 3))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{{3, 1, []float64{2, 40}}}))
			Expect(out.Missing).To(Equal([]int{1}))
		})

		It("Should refuse a primary stamp before one that Next passed", func() {
			j := newJoin(1, 0, 0)
			Expect(j.Push(0, values(1, 2), stamps(0, 1, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStamp(2*telem.Second), &out)
			Expect(j.Push(0, values(3), stamps(2, 1))).
				To(MatchError(ContainSubstring("does not follow")))
		})

		DescribeTable("Should refuse numbers that do not match the stamps",
			func(numbers ...telem.Alignment) {
				j := newJoin(2, 0, 0)
				Expect(j.PushNumbered(1, values(1, 2), stamps(0, 1, 2), numbers)).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("numbers and 2 stamps")),
					))
			},
			Entry("fewer", telem.Alignment(1)),
			Entry("more", telem.Alignment(1), telem.Alignment(2), telem.Alignment(3)),
		)
	})
})
