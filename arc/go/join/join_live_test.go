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
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Join", func() {
	Describe("Live", func() {
		newLive := func(from telem.TimeStamp, arrivalTimed bool) *join.Join {
			GinkgoHelper()
			return MustSucceed(join.New(join.Config{
				Inputs: []join.Input{
					{DataType: telem.Float64T},
					{DataType: telem.Float64T, ArrivalTimed: arrivalTimed},
				},
				From: from,
				Live: true,
			}))
		}

		It("Should keep its buffers bounded while a live primary is silent", func() {
			// The primary has one sample, then its device goes quiet while another
			// input streams at 1 kHz in frames of 1000. Each frame, the live read
			// passes the newest primary stamp.
			j := MustSucceed(join.New(join.Config{
				Inputs: floatInputs(2),
				Live:   true,
			}))
			Expect(j.Push(0, values(0), rawStamps(0, 0))).To(Succeed())
			const frame = 1000
			vs := make([]float64, frame)
			ts := make([]telem.TimeStamp, frame)
			var (
				out  join.Output
				next = ms
			)
			push := func(n int) {
				GinkgoHelper()
				for range n {
					for k := range ts {
						ts[k], next = next, next+ms
					}
					Expect(j.Push(1, values(vs...), rawStamps(0, ts...))).To(Succeed())
					j.Next(0, &out)
					out.Reset()
				}
			}
			var before, after runtime.MemStats
			push(100)
			runtime.GC()
			runtime.ReadMemStats(&before)
			push(1000)
			runtime.GC()
			runtime.ReadMemStats(&after)
			runtime.KeepAlive(j)
			Expect(int64(after.HeapAlloc) - int64(before.HeapAlloc)).
				To(BeNumerically("<", 1<<20))
		})

		It("Should give no wrong value for a stamp before the samples that it keeps",
			func() {
				const most, extra = 1 << 16, 10
				at := make([]float64, most+extra)
				for k := range at {
					at[k] = float64(k)
				}
				j := newLive(0, false)
				Expect(j.Push(1, values(at...), stamps(0, at...))).To(Succeed())
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				const oldest, last = extra - 1, most + extra
				Expect(j.Push(
					0,
					values(1, 2, 3),
					stamps(0, oldest-1, oldest, last),
				)).To(Succeed())
				j.Next(secs(last), &out)
				Expect(out.Missing).To(Equal([]int{1}))
				got, _ := samples(out)
				Expect(got).To(Equal([]sample{
					{oldest, 1, []float64{2, oldest}},
					{last, 2, []float64{3, last - 1}},
				}))
			},
		)

		It("Should go on at the primary's rate when one of three sensors dies", func() {
			// Three 10 Hz inputs, each sample in its own frame. Input 2 dies after 2 s.
			j := MustSucceed(join.New(join.Config{Inputs: floatInputs(3), Live: true}))
			var out join.Output
			const n, dead = 6000, 20
			for k := range n {
				stamp := telem.TimeStamp(k) * 100 * ms
				for i := 2; i >= 0; i-- {
					if i == 2 && k >= dead {
						continue
					}
					Expect(j.Push(
						i,
						values(float64(k)),
						rawStamps(telem.Alignment(k), stamp),
					)).To(Succeed())
				}
				j.Next(stamp, &out)
			}
			got, _ := samples(out)
			Expect(got).To(HaveLen(n))
			Expect(got[n-1].values).To(Equal([]float64{n - 1, n - 1, dead - 1}))
			Expect(out.Missing).To(BeEmpty())
		})

		It("Should hold an offset that is set twice, 10 s apart", func() {
			j := newLive(0, false)
			var out join.Output
			for s := range 3600 {
				switch s {
				case 5, 15:
					Expect(j.Push(
						1,
						values(float64(s)),
						stamps(0, float64(s)),
					)).To(Succeed())
				}
				Expect(j.Push(
					0,
					values(float64(s)),
					stamps(telem.Alignment(s), float64(s)),
				)).To(Succeed())
				j.Next(secs(float64(s)), &out)
			}
			got, _ := samples(out)
			Expect(got).To(HaveLen(3595))
			Expect(got[9]).To(Equal(sample{14, 14, []float64{14, 5}}))
			Expect(got[10]).To(Equal(sample{15, 15, []float64{15, 15}}))
			Expect(got[3594]).To(Equal(sample{3599, 3599, []float64{3599, 15}}))
		})

		Describe("Load", func() {
			It("Should refuse a load of the primary after its first push "+
				"(Join.Load: none after the input's first push of samples)", func() {
				j := newLive(0, false)
				Expect(j.Push(0, values(1), stamps(0, 10))).To(Succeed())
				Expect(j.Load(0, values(2), stamps(1, 11))).
					To(MatchError(ContainSubstring(
						"input 0 loads after its first push",
					)))
			})
		})
	})
})
