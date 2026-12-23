// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an input that comes in several series of one frame", func() {
	// One program writes another channel in several sessions, as after a restart, and b
	// takes its times in one frame. The Core cuts that frame where a session starts
	// after a gap. A session with no gap goes on in the same series.
	DescribeTable("Should use each sample of an input that waits",
		func(ctx SpecContext, sessions [][]float64) {
			var (
				c     = openUseCore(ctx)
				a     = c.stored(ctx, "a", telem.Float64T)
				b     = c.stored(ctx, "b", telem.Float64T)
				sum   = c.calculation(ctx, "sum", "a + b")
				from  = c.stored(ctx, "from", telem.Float64T)
				write = func(start float64, group channel.Keys, series ...telem.Series) {
					GinkgoHelper()
					w := c.openWriter(ctx, "rig", start, group)
					Expect(MustSucceed(w.Write(framed(w, series, group)))).To(BeTrue())
					MustSucceed2(w.Commit())
					Expect(w.Close()).To(Succeed())
				}
				at = func(seconds ...float64) telem.Series {
					stamps := make([]telem.TimeStamp, len(seconds))
					for i, s := range seconds {
						stamps[i] = useStamp(s)
					}
					return telem.NewSeries(stamps)
				}
				live    = c.stream(ctx, sum)
				input   = c.stream(ctx, c.named(ctx, channel.MatchKeys(b...)))
				outputs []useOutput
			)
			defer live.close()
			defer input.close()
			// Both inputs are fast from here on, so b waits for a, which can lead.
			for _, first := range []int{1, 21} {
				var (
					stamps = make([]float64, 20)
					tens   = make([]float64, 20)
					ones   = make([]float64, 20)
				)
				for i := range stamps {
					n := float64(first + i)
					stamps[i], tens[i], ones[i] = n/10, 10*n, n
				}
				write(
					stamps[0],
					b,
					at(stamps...), telem.NewSeries(tens),
				)
				input.next()
				write(
					stamps[0],
					a,
					at(stamps...), telem.NewSeries(ones),
				)
			}
			for len(outputs) == 0 || outputs[len(outputs)-1].stamp < 4 {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			var stamps []float64
			for _, session := range sessions {
				stamps = append(stamps, session...)
			}
			scaled := func(by float64) telem.Series {
				values := make([]float64, len(stamps))
				for i, stamp := range stamps {
					values[i] = math.Round(by * stamp)
				}
				return telem.NewSeries(values)
			}
			want := make([]useOutput, len(stamps))
			for i, stamp := range stamps {
				want[i] = useOutput{stamp, math.Round(110 * stamp)}
			}
			// Steps of 0.1 s, so that each later 0.4 s is a gap.
			write(3.9, from, at(3.9, 4), telem.NewSeriesV(3.9, 4))
			for _, session := range sessions {
				write(session[0], from, at(session...), telem.NewSeries(session))
			}
			w := MustSucceed(c.svc.OpenWriter(ctx, framer.WriterConfig{
				Start:          useStamp(4.1),
				Keys:           b,
				TimeOf:         from[0],
				ControlSubject: control.Subject{Name: "rig", Key: "rig"},
			}))
			Expect(MustSucceed(w.Write(frame.NewUnary(b[0], scaled(100))))).To(BeTrue())
			MustSucceed2(w.Commit())
			Expect(w.Close()).To(Succeed())
			in := input.next()
			for in.Get(b[0]).Len() == 0 {
				in = input.next()
			}
			Expect(in.Get(b[0]).Series).To(HaveLen(len(sessions)))
			write(4.1, a, at(stamps...), scaled(10))
			outputs = nil
			for len(outputs) == 0 || outputs[len(outputs)-1].stamp < stamps[len(stamps)-1] {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			stored := c.history(ctx, sum, 4.1, stamps[len(stamps)-1])
			Expect(stored).To(Equal(want))
			Expect(outputs).To(Equal(stored))
		},
		Entry("one session", [][]float64{{4.1, 4.2, 4.3}}),
		Entry("two sessions with a gap", [][]float64{{4.1}, {4.5, 4.6}}),
		Entry("three sessions with gaps", [][]float64{{4.1}, {4.5}, {4.9}}),
	)
})
