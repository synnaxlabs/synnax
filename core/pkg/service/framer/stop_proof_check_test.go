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
	"os"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Proof: a pause of the writer", func() {
	DescribeTable("Proof: the old assertion",
		func(ctx SpecContext, frameSize int, step telem.TimeSpan, together bool) {
			c := openUseCore(ctx)
			var (
				pressure = c.stored(ctx, "pressure", telem.Float64T)
				flow     = c.stored(ctx, "flow", telem.Float64T)
				keys     = slices.Concat(pressure, flow)
				output   = c.calculation(ctx, "use_out", "pressure + flow * 1000000")
				echo     = c.calculation(ctx, "echo", "pressure * 1")
				w        = c.openWriter(ctx, "rig", 0, keys)
				next     int
			)
			// write sends one frame. The samples of flow lie half a step after those
			// of pressure.
			write := func() {
				GinkgoHelper()
				var (
					stamps = make([]telem.TimeStamp, 0, frameSize)
					late   = make([]telem.TimeStamp, 0, frameSize)
					values = make([]float64, 0, frameSize)
				)
				for range frameSize {
					at := useOrigin.Add(step * telem.TimeSpan(next))
					stamps = append(stamps, at)
					late = append(late, at.Add(step/2))
					values = append(values, float64(next))
					next++
				}
				a := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
				b := []telem.Series{telem.NewSeries(late), telem.NewSeries(values)}
				if together {
					Expect(w.Write(frame.NewMulti(keys, slices.Concat(a, b)))).
						To(BeTrue())
					return
				}
				Expect(w.Write(frame.NewMulti(flow, b))).To(BeTrue())
				Expect(w.Write(frame.NewMulti(pressure, a))).To(BeTrue())
			}
			for range 3 {
				write()
			}
			for open := range 5 {
				// The frames of the writer go on while the read opens.
				var (
					stop  = make(chan struct{})
					done  = make(chan struct{})
					pause = make(chan chan int)
				)
				go func() {
					defer GinkgoRecover()
					defer close(done)
					for {
						select {
						case <-stop:
							return
						case sent := <-pause:
							sent <- next - 1
							time.Sleep(3200 * time.Millisecond)
						default:
							write()
							time.Sleep(2 * time.Millisecond)
						}
					}
				}()
				s := c.stream(ctx, output, echo)
				var got, echoed []useOutput
				take := func() {
					GinkgoHelper()
					fr := s.next(
						"open %d: %d outputs, %d echoes",
						open,
						len(got),
						len(echoed),
					)
					got = outputsOf(fr, output, got)
					echoed = outputsOf(fr, echo, echoed)
				}
				for len(echoed) < 4*frameSize {
					take()
				}
				paused := -1
				if os.Getenv("PROOF_PAUSE") != "" {
					sent := make(chan int)
					pause <- sent
					paused = <-sent
					end := useSeconds(useOrigin.Add(step * telem.TimeSpan(paused)))
					for echoed[len(echoed)-1].stamp <= end {
						take()
					}
				}
				close(stop)
				Eventually(done).Should(BeClosed())
				last := useSeconds(useOrigin.Add(step * telem.TimeSpan(next-1)))
				for len(echoed) == 0 || echoed[len(echoed)-1].stamp < last ||
					len(got) < len(echoed) {
					take()
				}
				s.close()
				MustSucceed2(w.Commit())
				right := c.history(ctx, output, got[0].stamp, last)
				// pair shows an output as its stamp and the samples that it used.
				pair := func(o useOutput) string {
					flow := math.Floor(o.value / 1000000)
					return fmt.Sprintf("%.3f p%d f%d",
						o.stamp, int(o.value-flow*1000000), int(flow))
				}
				only := func(a, b []useOutput) (alone []useOutput, other int) {
					held := make(map[float64]float64, len(b))
					for _, o := range b {
						held[o.stamp] = o.value
					}
					for _, o := range a {
						if v, ok := held[o.stamp]; !ok {
							alone = append(alone, o)
						} else if v != o.value {
							other++
						}
					}
					return alone, other
				}
				extra, wrong := only(got, right)
				missing, _ := only(right, got)
				show := func(outputs []useOutput) (shown []string) {
					for i, o := range outputs {
						if i < 3 || i >= len(outputs)-2 {
							shown = append(shown, pair(o))
						}
					}
					return shown
				}
				fmt.Printf(
					"\nVALUES size %d together %t open %d: live %d, history %d, "+
						"only live %d %v, only history %d %v, other value %d, "+
						"last sample before the pause p%d\n",
					frameSize,
					together,
					open,
					len(got),
					len(right),
					len(extra),
					show(extra),
					len(missing),
					show(missing),
					wrong,
					paused,
				)
			}
			Expect(w.Close()).To(Succeed())
		},
		Entry("1000 samples per frame, both inputs in one frame",
			1000, telem.Millisecond*2, true),
		Entry("1000 samples per frame, each input in its own frame",
			1000, telem.Millisecond*2, false),
		Entry("20,000 samples per frame, both inputs in one frame",
			20_000, telem.Millisecond*2, true),
		Entry("one sample per frame", 1, telem.Millisecond*10, true),
	)
})
