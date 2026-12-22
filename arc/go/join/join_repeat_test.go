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
	. "github.com/synnaxlabs/x/testutil"
)

// tens returns 10, 20, and so on, n values in all.
func tens(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = float64(i+1) * 10
	}
	return out
}

var _ = Describe("Stamps that repeat or fall", func() {
	// The value of the primary's sample at alignment k is k, and the values of the
	// other input are 10, 20, and so on. Each case also runs in chunks, where Next
	// passes no stamp that a later chunk can still bring.
	for _, chunk := range []int{1, 2, 3, 100} {
		DescribeTable(
			"Should join each sample of the primary",
			func(primary []float64, at telem.Alignment, other []float64, want []sample) {
				inputs := []struct {
					at      telem.Alignment
					seconds []float64
					values  []float64
				}{
					{seconds: primary, values: every(0, float64(len(primary)-1), 1)},
					{at: at, seconds: other, values: tens(len(other))},
				}
				// newest returns the newest stamp of the samples up to k, as Next
				// orders them.
				newest := func(seconds []float64, k int) float64 {
					out := seconds[0]
					for _, s := range seconds[:k+1] {
						out = max(out, s)
					}
					return out
				}
				j := newJoin(2, 0, 0)
				var (
					out join.Output
					pos [2]int
				)
				for pos[0] < len(primary) || pos[1] < len(other) {
					until := telem.TimeStampMax
					for i, in := range inputs {
						lo, hi := pos[i], min(pos[i]+chunk, len(in.seconds))
						Expect(j.Push(
							i,
							values(in.values[lo:hi]...),
							stamps(in.at+telem.Alignment(lo), in.seconds[lo:hi]...),
						)).To(Succeed())
						if pos[i] = hi; hi < len(in.seconds) {
							next := newest(in.seconds, hi)
							until = min(
								until,
								telem.TimeStamp(next*float64(telem.Second))-1,
							)
						}
					}
					j.Next(until, &out)
				}
				got, _ := samples(out)
				Expect(got).To(Equal(want))
			},
			Entry("when only the primary repeats a stamp",
				[]float64{4, 5, 5, 5, 8}, telem.Alignment(100), []float64{3},
				[]sample{
					{4, 0, []float64{0, 10}},
					{5, 1, []float64{1, 10}},
					{5, 2, []float64{2, 10}},
					{5, 3, []float64{3, 10}},
					{8, 4, []float64{4, 10}},
				}),
			Entry("when only the other input repeats one",
				[]float64{4, 5, 6}, telem.Alignment(100), []float64{3, 5, 5, 5},
				[]sample{
					{4, 0, []float64{0, 10}},
					{5, 1, []float64{1, 40}},
					{6, 2, []float64{2, 40}},
				}),
			Entry("when both repeat one, on two clocks",
				[]float64{5, 5, 6}, telem.Alignment(100), []float64{5, 5, 5},
				[]sample{
					{5, 0, []float64{0, 30}},
					{5, 1, []float64{1, 30}},
					{6, 2, []float64{2, 30}},
				}),
			Entry("when both repeat one, on one clock",
				[]float64{4, 5, 5, 5, 6}, telem.Alignment(0), []float64{4, 5, 5, 5, 6},
				[]sample{
					{4, 0, []float64{0, 10}},
					{5, 1, []float64{1, 20}},
					{5, 2, []float64{2, 30}},
					{5, 3, []float64{3, 40}},
					{6, 4, []float64{4, 50}},
				}),
			Entry("when an input on the primary's clock has no sample at a repeat",
				[]float64{4, 5, 5, 6}, telem.Alignment(2), []float64{5, 6},
				[]sample{
					{5, 2, []float64{2, 10}},
					{6, 3, []float64{3, 20}},
				}),
			Entry("when another clock has the primary's alignments but not its stamps",
				[]float64{5, 6, 7}, telem.Alignment(0), []float64{5, 5, 5},
				[]sample{
					{5, 0, []float64{0, 30}},
					{6, 1, []float64{1, 30}},
					{7, 2, []float64{2, 30}},
				}),
			Entry("when the primary falls",
				[]float64{3, 5, 4, 6}, telem.Alignment(100), []float64{1, 4.5, 5.5},
				[]sample{
					{3, 0, []float64{0, 10}},
					{5, 1, []float64{1, 20}},
					{6, 3, []float64{3, 30}},
				}),
			Entry("when the primary falls, then goes on from its newest stamp",
				[]float64{1, 2, 3, 5, 4, 6}, telem.Alignment(100), []float64{1, 3, 5.5},
				[]sample{
					{1, 0, []float64{0, 10}},
					{2, 1, []float64{1, 10}},
					{3, 2, []float64{2, 20}},
					{5, 3, []float64{3, 20}},
					{6, 5, []float64{5, 30}},
				}),
			Entry("when the primary falls over more samples than a chunk",
				[]float64{5, 1, 2, 3, 4, 6}, telem.Alignment(100), []float64{5, 6},
				[]sample{
					{5, 0, []float64{0, 10}},
					{6, 5, []float64{5, 20}},
				}),
			Entry("when the other input falls",
				[]float64{5, 5.5, 6}, telem.Alignment(100), []float64{5, 4, 6},
				[]sample{
					{5, 0, []float64{0, 10}},
					{5.5, 1, []float64{1, 10}},
					{6, 2, []float64{2, 30}},
				}),
			Entry("when the other input falls, then repeats its newest stamp",
				[]float64{5, 6, 7}, telem.Alignment(100), []float64{5, 4, 5, 7},
				[]sample{
					{5, 0, []float64{0, 30}},
					{6, 1, []float64{1, 30}},
					{7, 2, []float64{2, 40}},
				}),
			Entry("when both fall, on one clock",
				[]float64{1, 2, 3, 5, 4, 6}, telem.Alignment(0),
				[]float64{1, 2, 3, 5, 4, 6},
				[]sample{
					{1, 0, []float64{0, 10}},
					{2, 1, []float64{1, 20}},
					{3, 2, []float64{2, 30}},
					{5, 3, []float64{3, 40}},
					{6, 5, []float64{5, 60}},
				}),
			Entry("when both fall, then repeat their newest stamp, on one clock",
				[]float64{5, 4, 5, 6}, telem.Alignment(0), []float64{5, 4, 5, 6},
				[]sample{
					{5, 0, []float64{0, 10}},
					{5, 2, []float64{2, 30}},
					{6, 3, []float64{3, 40}},
				}),
		)
	}

	It("Should pair the samples of a repeated stamp on one clock when the alignments "+
		"after them fall", func() {
		// New data in an earlier gap has a higher domain than the data after it.
		j := newJoin(2, 0, 0)
		var out join.Output
		for i, vs := range [][]float64{{1, 2, 3, 4}, {10, 20, 30, 40}} {
			Expect(
				j.Push(i, values(vs[:2]...), stamps(telem.NewAlignment(2, 0), 5, 5)),
			).To(Succeed())
			Expect(
				j.Push(i, values(vs[2]), stamps(telem.NewAlignment(9, 0), 6)),
			).To(Succeed())
			Expect(
				j.Push(i, values(vs[3]), stamps(telem.NewAlignment(8, 0), 7)),
			).To(Succeed())
		}
		j.Next(telem.TimeStampMax, &out)
		got, _ := samples(out)
		Expect(got).To(Equal([]sample{
			{5, telem.NewAlignment(2, 0), []float64{1, 10}},
			{5, telem.NewAlignment(2, 1), []float64{2, 20}},
			{6, telem.NewAlignment(9, 0), []float64{3, 30}},
			{7, telem.NewAlignment(8, 0), []float64{4, 40}},
		}))
	})

	DescribeTable(
		"Should pair the samples of a repeated stamp of an earlier gap on one "+
			"clock",
		func(domains []uint32, at []float64) {
			j := newJoin(2, 0, 0)
			want := make([]sample, len(at))
			next := make(map[uint32]uint32)
			for d, domain := range domains {
				a := telem.NewAlignment(domain, next[domain])
				next[domain]++
				want[d] = sample{at[d], a, []float64{float64(d), float64(10 * d)}}
				for i, v := range want[d].values {
					Expect(j.Push(i, values(v), stamps(a, at[d]))).To(Succeed())
				}
			}
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal(want))
		},
		Entry("with more samples after it than it has",
			[]uint32{9, 9, 9, 8, 8, 8, 8}, []float64{5, 5, 5, 6, 7, 8, 9}),
		Entry("when the next sample is at the same stamp",
			[]uint32{9, 9, 8, 8}, []float64{5, 5, 5, 6}),
	)

	It("Should give the last text at a repeated stamp", func() {
		j := MustSucceed(join.New(join.Config{
			Inputs: inputsOf([]telem.DataType{telem.Float64T, telem.StringT}),
		}))
		Expect(j.Push(1, telem.NewSeriesV("a", "bb", "ccc"), stamps(9, 1, 2, 2))).
			To(Succeed())
		Expect(j.Push(0, values(1, 2), stamps(0, 1, 2))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Runs).To(HaveLen(1))
		Expect(out.Runs[0].Values[1].Data).To(Equal(telem.NewSeriesV("a", "ccc").Data))
	})

	It(
		"Should report that the primary waits until Next has passed its samples",
		func() {
			j := newJoin(1, 0, 0)
			Expect(j.Waits()).To(BeFalse())
			Expect(j.Push(0, values(1, 2), stamps(0, 1, 2))).To(Succeed())
			var out join.Output
			j.Next(telem.SecondTS, &out)
			Expect(j.Waits()).To(BeTrue())
			j.Next(2*telem.SecondTS, &out)
			Expect(j.Waits()).To(BeFalse())
		},
	)

	It("Should report that the primary waits for its newest stamp when its last one "+
		"falls below it", func() {
		j := newJoin(1, 0, 0)
		Expect(j.Push(0, values(1, 2, 3), stamps(0, 1, 5, 2))).To(Succeed())
		var out join.Output
		j.Next(3*telem.SecondTS, &out)
		Expect(j.Waits()).To(BeTrue())
		j.Next(5*telem.SecondTS, &out)
		got, _ := samples(out)
		Expect(got).To(Equal([]sample{{1, 0, []float64{1}}, {5, 1, []float64{2}}}))
		Expect(j.Waits()).To(BeFalse())
	})
})
