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

		DescribeTable("Should refuse numbers that do not match the stamps",
			func(count int) {
				j := newJoin(2, 0, 0)
				numbers := telem.Alignments{{First: 1, Step: 1, Count: count}}
				Expect(j.PushNumbered(1, values(1, 2), stamps(0, 1, 2), numbers)).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("numbers and 2 stamps")),
					))
			},
			Entry("fewer", 1),
			Entry("more", 3),
		)
	})
})
