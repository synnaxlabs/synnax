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
)

var _ = Describe("Check: a stamp that repeats at any place of a long read", func() {
	// The join takes many samples in one step, so the place of the repeat decides
	// whether it lies inside a step or at the end of one.
	It("Should hold the value before the repeat for a sample that the input on the "+
		"same clock does not have", func() {
		for n := 2; n <= 300; n++ {
			// The primary has the stamps 1 to n, and n again. The other input has each
			// of them but the first n.
			rising := every(1, float64(n), 1)
			j := newJoin(2, 0, 0)
			Expect(j.Push(0, values(append(rising, -1)...), stamps(
				0, append(every(1, float64(n), 1), float64(n))...,
			))).To(Succeed())
			Expect(j.Push(
				1, values(rising[:n-1]...), stamps(0, rising[:n-1]...),
			)).To(Succeed())
			Expect(j.Push(
				1, values(-1), stamps(telem.Alignment(n), float64(n)),
			)).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(HaveLen(n+1), "the repeat at sample %d", n)
			Expect(got[n-2:]).To(Equal([]sample{
				{float64(n - 1), telem.Alignment(n - 2), []float64{
					float64(n - 1), float64(n - 1),
				}},
				{float64(n), telem.Alignment(n - 1), []float64{
					float64(n), float64(n - 1),
				}},
				{float64(n), telem.Alignment(n), []float64{-1, -1}},
			}), "the repeat at sample %d", n)
		}
	})
})
