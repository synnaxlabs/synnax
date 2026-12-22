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
	"fmt"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: an input that comes in several series of one frame", func() {
	// One program writes the timestamps of b in several sessions, as after a restart,
	// and another writes the values of b in one frame. The Core cuts that frame where a
	// session starts after a gap. A session with no gap goes on in the same series.
	DescribeTable("Should use each sample of an input that waits",
		func(ctx SpecContext, sessions [][]float64) {
			var (
				c     = openUseCore(ctx)
				a     = c.stored(ctx, "a", telem.Float64T)
				b     = c.stored(ctx, "b", telem.Float64T)
				sum   = c.calculation(ctx, "sum", "a + b")
				write = func(start float64, keys channel.Keys, series ...telem.Series) {
					GinkgoHelper()
					w := c.openWriter(ctx, "rig", start, keys)
					Expect(MustSucceed(w.Write(frame.NewMulti(keys, series)))).
						To(BeTrue())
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
			)
			Expect(c.primaryOf(ctx, sum)).To(Equal("a"))
			var (
				live    = c.stream(ctx, sum)
				input   = c.stream(ctx, c.named(ctx, channel.MatchKeys(b[1])))
				outputs []useOutput
			)
			defer live.close()
			defer input.close()
			write(1, b, at(1, 2, 3), telem.NewSeriesV[float64](10, 20, 30))
			write(1, a, at(1, 2, 3), telem.NewSeriesV[float64](1, 2, 3))
			for len(outputs) < 3 {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			Expect(outputs).To(Equal([]useOutput{{1, 11}, {2, 22}, {3, 33}}))
			input.next()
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
				want[i] = useOutput{stamp, math.Round(11 * stamp)}
			}
			for _, session := range sessions {
				write(session[0], b[:1], at(session...))
			}
			write(4, b[1:], scaled(10))
			in := input.next()
			for in.Get(b[1]).Len() == 0 {
				in = input.next()
			}
			fmt.Printf("SPLIT %d sessions: %d series of b in one live frame\n",
				len(sessions), len(in.Get(b[1]).Series))
			Expect(in.Get(b[1]).Series).To(HaveLen(len(sessions)))
			write(4, a, at(stamps...), scaled(1))
			outputs = nil
			for len(outputs) < len(want) {
				outputs = outputsOf(live.next(), sum, outputs)
			}
			stored := c.history(ctx, sum, 4, stamps[len(stamps)-1])
			fmt.Printf("SPLIT %d sessions: live %v, history %v\n",
				len(sessions), outputs, stored)
			Expect(stored).To(Equal(want))
			Expect(outputs).To(Equal(want))
		},
		Entry("one session", [][]float64{{4, 5, 6}}),
		Entry("two sessions with a gap", [][]float64{{4}, {8, 9}}),
		Entry("three sessions with gaps", [][]float64{{4}, {8}, {12}}),
	)

	It("Should give a calculation of slow inputs as one series a frame", func(
		ctx SpecContext,
	) {
		var (
			c     = openUseCore(ctx)
			x     = c.stored(ctx, "x", telem.Float64T)
			y     = c.stored(ctx, "y", telem.Float64T)
			inner = c.calculation(ctx, "inner", "x + y")
			live  = c.stream(ctx, inner)
			got   []useOutput
		)
		defer live.close()
		for _, keys := range []channel.Keys{y, x} {
			w := c.openWriter(ctx, "rig", 1, keys)
			Expect(MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(useStamp(1), useStamp(3), useStamp(5), useStamp(7)),
				telem.NewSeriesV[float64](1, 2, 3, 4),
			})))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		for len(got) < 4 {
			fr := live.next()
			fmt.Printf("CHAIN %d series of the output in one live frame\n",
				len(fr.Get(inner.Key()).Series))
			Expect(len(fr.Get(inner.Key()).Series)).To(BeNumerically("<=", 1))
			got = outputsOf(fr, inner, got)
		}
	})
})
