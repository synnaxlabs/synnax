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
							time.Sleep(1600 * time.Millisecond)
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
				equal, err := Equal(stampsOf(echoed)).Match(stampsOf(got))
				Expect(err).ToNot(HaveOccurred())
				echoes := make(map[float64]bool, len(echoed))
				for _, e := range echoed {
					echoes[e.stamp] = true
				}
				var extra []float64
				for _, g := range got {
					if !echoes[g.stamp] {
						extra = append(extra, g.stamp)
					}
				}
				flowEnd := useSeconds(
					useOrigin.Add(step*telem.TimeSpan(paused) + step/2),
				)
				fmt.Printf(
					"PROOF size %d together %t open %d: old assertion holds %t, "+
						"%d live, %d echoes, extra %v, last flow sample before the pause %v\n",
					frameSize,
					together,
					open,
					equal,
					len(got),
					len(echoed),
					extra[:min(5, len(extra))],
					flowEnd,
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
