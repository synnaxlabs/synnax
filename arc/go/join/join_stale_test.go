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

// oneHertz returns n seconds from first on, as stamps in seconds.
func oneHertz(first float64, n int) []float64 {
	s := make([]float64, n)
	for i := range s {
		s[i] = first + float64(i)
	}
	return s
}

var _ = Describe("Output.Stale", func() {
	It("Should name an input past its hold limit, with the limit", func() {
		j := newJoin(2, 0, 0)
		held := oneHertz(0, 17)
		Expect(j.Push(1, values(held...), stamps(0, held...))).To(Succeed())
		Expect(j.Push(0, values(16, 18, 20), stamps(0, 16, 18, 20))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		// The input's intervals are 1 s, so its limit is 3 s: 16 s and 18 s hold the
		// sample at 16 s, and 20 s drops.
		Expect(out.Dropped).To(Equal(1))
		Expect(out.Stale).To(Equal([]join.Stale{{Input: 1, Limit: 3 * telem.Second}}))
	})

	It("Should hold no input that pairs every stamp", func() {
		j := newJoin(2, 0, 0)
		held := oneHertz(0, 17)
		Expect(j.Push(1, values(held...), stamps(0, held...))).To(Succeed())
		Expect(j.Push(0, values(16, 18), stamps(0, 16, 18))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Stale).To(BeEmpty())
	})

	It("Should give a limit of 0 for an input with no sample at or before the "+
		"stamp", func() {
		j := newJoin(2, 0, 0)
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Stale).To(Equal([]join.Stale{{Input: 1, Limit: 0}}))
	})

	It("Should name each input that fails a stamp once, in input order", func() {
		j := newJoin(3, 0, 0)
		held := oneHertz(0, 17)
		Expect(j.Push(1, values(held...), stamps(0, held...))).To(Succeed())
		Expect(j.Push(2, values(30), stamps(0, 30))).To(Succeed())
		Expect(j.Push(0, values(20, 21, 22), stamps(0, 20, 21, 22))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Dropped).To(Equal(3))
		Expect(out.Stale).To(Equal([]join.Stale{
			{Input: 1, Limit: 3 * telem.Second},
			{Input: 2, Limit: 0},
		}))
	})

	It("Should keep the inputs of earlier calls to Next until Reset", func() {
		j := newJoin(2, 0, 0)
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(secs(1), &out)
		Expect(j.Push(0, values(6), stamps(1, 6))).To(Succeed())
		j.Next(secs(6), &out)
		Expect(out.Stale).To(Equal([]join.Stale{{Input: 1, Limit: 0}}))
		out.Reset()
		Expect(out.Stale).To(BeEmpty())
	})

	It("Should name a primary stamp before From in no input", func() {
		j := newJoin(2, 0, secs(10))
		Expect(j.Push(1, values(5), stamps(0, 5))).To(Succeed())
		Expect(j.Push(0, values(1), stamps(0, 1))).To(Succeed())
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Stale).To(BeEmpty())
	})

	Describe("Live", func() {
		var now telem.TimeStamp

		It("Should give the arrival window of an input judged by arrival", func() {
			j := MustSucceed(join.New(join.Config{
				Inputs: floatInputs(2),
				Live:   true,
				Now:    at(&now),
			}))
			var out join.Output
			// The input sends 10 samples 100 ms apart in a frame each second, so its
			// hold limit is 300 ms and its window 3 s. It stops after its frame at 9 s,
			// and the primary's stamp at 13 s arrives 4 s after the input's last frame.
			for s := range 14 {
				now = secs(float64(s))
				if s < 10 {
					in := make([]float64, 10)
					for k := range in {
						in[k] = float64(s) + float64(k)/10
					}
					Expect(
						j.Push(1, values(in...), stamps(telem.Alignment(10*s), in...)),
					).
						To(Succeed())
				}
				Expect(
					j.Push(0, values(1), stamps(telem.Alignment(s), float64(s)+0.95)),
				).
					To(Succeed())
				out.Reset()
				j.Next(telem.TimeStampMax, &out)
			}
			Expect(out.Dropped).To(Equal(1))
			Expect(
				out.Stale,
			).To(Equal([]join.Stale{{Input: 1, Limit: 3 * telem.Second}}))
		})

		It("Should give the arrival window of an arrival-timed input", func() {
			j := MustSucceed(join.New(join.Config{
				Inputs: []join.Input{
					{DataType: telem.Float64T},
					{DataType: telem.Float64T, ArrivalTimed: true},
				},
				Live: true,
				Now:  at(&now),
			}))
			var out join.Output
			// The input arrives each second until 4 s, so its window is 3 s, and the
			// primary's frame at 8 s comes 4 s after its last.
			for s := range 9 {
				now = secs(float64(s))
				if s < 5 {
					Expect(j.Push(1, values(float64(s)), telem.Series{})).To(Succeed())
				}
				Expect(j.Push(0, values(1), stamps(telem.Alignment(s), float64(s)))).
					To(Succeed())
				out.Reset()
				j.Next(telem.TimeStampMax, &out)
			}
			Expect(
				out.Stale,
			).To(Equal([]join.Stale{{Input: 1, Limit: 3 * telem.Second}}))
		})
	})
})
