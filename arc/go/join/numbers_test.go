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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Numbers", func() {
	// of appends each alignment alone.
	of := func(alignments ...telem.Alignment) (n join.Numbers) {
		for _, a := range alignments {
			n = n.Append(join.Stretch{First: a, Count: 1})
		}
		return n
	}

	DescribeTable("Should hold the alignments with one step in one stretch",
		func(want join.Numbers, alignments ...telem.Alignment) {
			n := of(alignments...)
			Expect(n).To(Equal(want))
			Expect(n.Len()).To(Equal(len(alignments)))
			Expect(slices.Collect(n.All())).To(Equal(alignments))
		},
		Entry("none", join.Numbers(nil)),
		Entry("one", join.Numbers{{First: 4, Count: 1}}, telem.Alignment(4)),
		Entry("step 1", join.Numbers{{First: 4, Step: 1, Count: 3}},
			telem.Alignment(4), telem.Alignment(5), telem.Alignment(6)),
		Entry(
			"step 2, then 1",
			join.Numbers{{First: 4, Step: 2, Count: 3}, {First: 9, Count: 1}},
			telem.Alignment(
				4,
			),
			telem.Alignment(6),
			telem.Alignment(8),
			telem.Alignment(9),
		),
		Entry("a domain that is before the last one",
			join.Numbers{{
				First: telem.NewAlignment(2, 0),
				Step:  telem.NewAlignment(1, 0) - telem.NewAlignment(2, 0),
				Count: 2,
			}},
			telem.NewAlignment(2, 0), telem.NewAlignment(1, 0)),
	)

	DescribeTable("Should extend a stretch only by one with its step",
		func(s, next join.Stretch, ok bool) {
			before := slices.Collect(join.Numbers{s}.All())
			after := slices.Collect(join.Numbers{next}.All())
			Expect(s.Extend(next)).To(Equal(ok))
			if ok {
				before = append(before, after...)
			}
			Expect(slices.Collect(join.Numbers{s}.All())).To(Equal(before))
		},
		Entry("one step", join.Stretch{First: 1, Step: 2, Count: 2},
			join.Stretch{First: 5, Step: 2, Count: 3}, true),
		Entry("a single sample before", join.Stretch{First: 3, Count: 1},
			join.Stretch{First: 5, Step: 2, Count: 3}, true),
		Entry("another step", join.Stretch{First: 1, Step: 2, Count: 2},
			join.Stretch{First: 5, Step: 1, Count: 3}, false),
		Entry("a gap", join.Stretch{First: 1, Step: 2, Count: 2},
			join.Stretch{First: 6, Step: 2, Count: 3}, false),
		Entry("a single sample before another step", join.Stretch{First: 3, Count: 1},
			join.Stretch{First: 5, Step: 1, Count: 3}, false),
	)
})
