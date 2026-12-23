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
	"math"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a long history read with one lead", func() {
	// paced returns n stamps from start, step apart.
	paced := func(start, step telem.TimeStamp, n int) []telem.TimeStamp {
		ts := make([]telem.TimeStamp, n)
		for k := range ts {
			ts[k] = start + telem.TimeStamp(k)*step
		}
		return ts
	}
	const count = 200
	var (
		fast = paced(10_000*ms, 100*ms, count)
		slow = numbered(2, 0, paced(10_030*ms, 470*ms, count/5))
		// first is the first sample index with an output number in the last 100 before
		// the end of a domain.
		first = math.MaxUint32 - count/2 -
			numberOf(map[uint32]uint64{1: 0}).SampleIndex()
	)

	DescribeTable("Should give each output that the rule gives",
		func(inputs ...leadInput) {
			want := leadReference(inputs)
			Expect(len(want)).To(BeNumerically(">", count/2))
			for _, size := range []int{1 << 15, 64, 7} {
				expectOutputs(readLead(inputs, 0, 0, size), want)
			}
		},
		Entry("beside an input on the clock of the lead that misses samples",
			numbered(1, 0, fast), slow, numbered(1, 0, slices.Delete(
				slices.Clone(fast), count/2, count/2+3,
			)),
		),
		Entry("beside an input that has other alignments at the stamps of the lead",
			numbered(1, 1000, fast), slow, func() leadInput {
				in := numbered(1, 1000, fast)
				for k := count / 2; k < count; k++ {
					in.numbers[k] -= 500
				}
				return in
			}(),
		),
		Entry("when the numbers of the outputs pass the end of their domain",
			numbered(1, telem.Alignment(first), fast), slow,
		),
	)

	It("Should hold the text of an input beside each sample of the lead", func() {
		texted := join.Input{DataType: telem.StringT}
		for _, whole := range []bool{false, true} {
			j := MustSucceed(join.New(join.Config{
				Inputs:  append(floatInputs(1), texted),
				Primary: join.Automatic,
				Whole:   whole,
			}))
			samples := make([]string, len(slow.stamps))
			for k := range samples {
				samples[k] = "text " + strconv.Itoa(k*k)
			}
			t := telem.NewSeries(slow.stamps)
			t.Clock = 2
			Expect(j.Push(1, texts(telem.StringT, samples...), t)).To(Succeed())
			numbered(1, 0, fast).push(j, 0, 0, count)
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			_, got := joinedTexts(out, 1)
			var want []string
			for _, stamp := range fast {
				if k := (stamp - slow.stamps[0]) / (470 * ms); stamp >= slow.stamps[0] {
					want = append(want, samples[min(int(k), len(samples)-1)])
				}
			}
			Expect(got).To(Equal(want))
		}
	})
})
