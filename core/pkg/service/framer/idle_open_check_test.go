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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A person opens a calculation on a rig that sends nothing, and starts the rig later.
var _ = Describe("Check: a calculation opened on a quiet rig", func() {
	const (
		step      = 2 * telem.Millisecond
		frameSize = 50
	)
	// quietRig is a Core with samples of pressure and flow, and a sum of both.
	type quietRig struct {
		*useCore
		pressure, flow channel.Keys
		output, echo   channel.Channel
		w              *framer.Writer
		next           int
	}
	// at returns the stamp of a sample of an input. The samples of flow lie half a step
	// after those of pressure.
	at := func(input rune, sample int) telem.TimeStamp {
		stamp := useOrigin.Add(step * telem.TimeSpan(sample))
		if input == 'f' {
			return stamp.Add(step / 2)
		}
		return stamp
	}
	// write sends a frame of each input in order.
	write := func(r *quietRig, order string) {
		GinkgoHelper()
		for _, input := range order {
			var (
				group  = r.pressure
				stamps = make([]telem.TimeStamp, frameSize)
				values = make([]float64, frameSize)
			)
			if input == 'f' {
				group = r.flow
			}
			for i := range frameSize {
				stamps[i] = at(input, r.next+i)
				values[i] = float64(r.next + i)
			}
			Expect(r.w.Write(framed(r.w, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
			}, group))).To(BeTrue())
		}
		r.next += frameSize
	}
	// open returns a rig that sent three frames of each input. An echo, a calculation
	// of lead alone, tells which stamps a live read must have.
	open := func(ctx SpecContext, expression, lead string) *quietRig {
		GinkgoHelper()
		r := &quietRig{useCore: openUseCore(ctx)}
		r.pressure = r.stored(ctx, "pressure", telem.Float64T)
		r.flow = r.stored(ctx, "flow", telem.Float64T)
		r.output = r.calculation(ctx, "use_out", expression)
		r.echo = r.calculation(ctx, "echo", lead+" * 1")
		r.w = r.openWriter(ctx, "rig", 0, r.pressure, r.flow)
		first := r.streamKeys(ctx, r.flow)
		for range 3 {
			write(r, "pf")
		}
		MustSucceed2(r.w.Commit())
		// A commit can return before its frames pass, and a read must not get them.
		first.skip(r.flow[0], 3*frameSize)
		first.close()
		return r
	}

	// Of two equally fast inputs, the first one in the text leads. When the frame of
	// the other comes later, a live output can hold its older value.
	DescribeTable("Should give live each output of history from the start on",
		func(
			ctx SpecContext,
			expression, order string,
			quiet time.Duration,
		) {
			lead, letter := "pressure", 'p'
			if strings.HasPrefix(expression, "flow") {
				lead, letter = "flow", 'f'
			}
			r := open(ctx, expression, lead)
			opens := 4
			if quiet > time.Second {
				opens = 1
			}
			for open := range opens {
				s := r.stream(ctx, r.output, r.echo)
				time.Sleep(quiet)
				for range 5 {
					write(r, order)
					time.Sleep(20 * time.Millisecond)
				}
				last := useSeconds(at(letter, r.next-1))
				var got, echoed []useOutput
				for len(echoed) == 0 || echoed[len(echoed)-1].stamp < last ||
					len(got) == 0 || got[len(got)-1].stamp < last {
					fr := s.next("open %d: %d outputs", open, len(got))
					got = outputsOf(fr, r.output, got)
					echoed = outputsOf(fr, r.echo, echoed)
				}
				s.close()
				MustSucceed2(r.w.Commit())
				Expect(echoed).To(HaveLen(5*frameSize), "open %d", open)
				held := make(map[float64]float64, len(got))
				for _, o := range got {
					held[o.stamp] = o.value
				}
				history := r.history(ctx, r.output, echoed[0].stamp, last)
				Expect(len(history)).To(BeNumerically(">=", len(echoed)))
				var missing, wrong []useOutput
				for _, o := range history {
					value, ok := held[o.stamp]
					if !ok {
						missing = append(missing, o)
					} else if value != o.value && rune(order[1]) == letter {
						wrong = append(wrong, useOutput{o.stamp, value})
					}
				}
				Expect(missing).To(BeEmpty(), "open %d: %d of %d are not in live",
					open, len(missing), len(history))
				Expect(wrong).To(BeEmpty(), "open %d", open)
			}
			Expect(r.w.Close()).To(Succeed())
		},
		Entry("not quiet, pressure leads, flow first",
			"pressure + flow * 1000000", "fp", 20*time.Millisecond),
		Entry("not quiet, pressure leads, pressure first",
			"pressure + flow * 1000000", "pf", 20*time.Millisecond),
		Entry("quiet for 2 s, pressure leads, flow first",
			"pressure + flow * 1000000", "fp", 2*time.Second),
		Entry("quiet for 2 s, pressure leads, pressure first",
			"pressure + flow * 1000000", "pf", 2*time.Second),
		Entry("quiet for 2 s, flow leads, flow first",
			"flow * 1000000 + pressure", "fp", 2*time.Second),
		Entry("quiet for 2 s, flow leads, pressure first",
			"flow * 1000000 + pressure", "pf", 2*time.Second),
	)

	It("Should give outputs at the stamps of flow while pressure is dead", func(
		ctx SpecContext,
	) {
		r := open(ctx, "pressure + flow * 1000000", "flow")
		s := r.stream(ctx, r.output, r.echo)
		time.Sleep(2 * time.Second)
		var (
			first = r.next
			began = time.Now()
			came  time.Duration
			got   []useOutput
			done  = make(chan struct{})
		)
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for range 30 {
				write(r, "f")
				time.Sleep(100 * time.Millisecond)
			}
		}()
		last := useSeconds(at('f', first+30*frameSize-1))
		for len(got) == 0 || got[len(got)-1].stamp < last {
			got = outputsOf(s.next("%d outputs", len(got)), r.output, got)
			if came == 0 && len(got) > 0 {
				came = time.Since(began)
			}
		}
		Eventually(done).Should(BeClosed())
		s.close()
		Expect(r.w.Close()).To(Succeed())
		Expect(came).To(BeNumerically("<", 2500*time.Millisecond))
		Expect(got).To(HaveLen(r.next - first))
		for k, o := range got {
			n := first + k
			Expect(o.stamp).To(Equal(useSeconds(at('f', n))))
			Expect(o.value).To(Equal(float64(first-1) + float64(n)*1_000_000))
		}
	})
})
