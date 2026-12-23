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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an input that comes in several series of one frame", func() {
	// A frame can hold several series of b, each with a series of its stamps.
	DescribeTable("Should use each sample of an input that waits",
		func(ctx SpecContext, parts [][]float64) {
			var (
				c     = openUseCore(ctx)
				a     = c.stored(ctx, "a", telem.Float64T)
				b     = c.stored(ctx, "b", telem.Float64T)
				sum   = c.calculation(ctx, "sum", "a + b")
				write = func(start float64, group channel.Keys, parts ...[]telem.Series) {
					GinkgoHelper()
					w := c.openWriter(ctx, "rig", start, group)
					var fr frame.Frame
					for _, part := range parts {
						fr = fr.Extend(framed(w, part, group))
					}
					Expect(MustSucceed(w.Write(fr))).To(BeTrue())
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
			for _, from := range []int{1, 21} {
				var (
					stamps = make([]float64, 20)
					tens   = make([]float64, 20)
					ones   = make([]float64, 20)
				)
				for i := range stamps {
					n := float64(from + i)
					stamps[i], tens[i], ones[i] = n/10, 10*n, n
				}
				write(
					stamps[0],
					b,
					[]telem.Series{at(stamps...), telem.NewSeries(tens)},
				)
				input.next()
				write(
					stamps[0],
					a,
					[]telem.Series{at(stamps...), telem.NewSeries(ones)},
				)
			}
			for len(outputs) == 0 || outputs[len(outputs)-1].stamp < 4 {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			var stamps []float64
			for _, part := range parts {
				stamps = append(stamps, part...)
			}
			scaled := func(by float64, stamps []float64) telem.Series {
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
			series := make([][]telem.Series, len(parts))
			for i, part := range parts {
				series[i] = []telem.Series{at(part...), scaled(100, part)}
			}
			write(4.1, b, series...)
			in := input.next()
			for in.Get(b[0]).Len() == 0 {
				in = input.next()
			}
			Expect(in.Get(b[0]).Series).To(HaveLen(len(parts)))
			write(4.1, a, []telem.Series{at(stamps...), scaled(10, stamps)})
			outputs = nil
			for len(outputs) == 0 || outputs[len(outputs)-1].stamp < stamps[len(stamps)-1] {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			stored := c.history(ctx, sum, 4.1, stamps[len(stamps)-1])
			Expect(stored).To(Equal(want))
			Expect(outputs).To(Equal(stored))
		},
		Entry("one series", [][]float64{{4.1, 4.2, 4.3}}),
		Entry("two series with a gap", [][]float64{{4.1}, {4.5, 4.6}}),
		Entry("three series with gaps", [][]float64{{4.1}, {4.5}, {4.9}}),
	)
})
