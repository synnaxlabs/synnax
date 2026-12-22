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
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
)

// sumSample is a sample of input 0 or 1 of a sum.
type sumSample struct {
	input int
	useOutput
}

// sumOutputs returns the live outputs of a + b, a calculation with no primary, when the
// samples of a, input 0, and b arrive one at a time in the order of arrived. It leaves
// out the outputs that wait for an input to stop.
//
// The calculation decides each stamp once, in the order of the stamps, on the samples
// that have arrived. It waits while an input that is fast on those could change the
// lead by sending again. A stamp before the first sample of an input is decided at
// once, with no output. A sample that is late counts 1 ns after the last decided stamp.
func sumOutputs(arrived []sumSample) (outputs []useOutput) {
	const inputs = 2
	var (
		stamps  [inputs][]telem.TimeStamp
		values  [inputs][]float64
		next    [inputs]int
		decided telem.TimeStamp
	)
	// median returns that of the last 16 gaps, or 0 when there are less than 2 of them
	// or it is above 0.75 s.
	median := func(stamps []telem.TimeStamp) telem.TimeSpan {
		var gaps []telem.TimeSpan
		for k := max(1, len(stamps)-16); k < len(stamps); k++ {
			gaps = append(gaps, telem.TimeSpan(stamps[k]-stamps[k-1]))
		}
		if len(gaps) < 2 {
			return 0
		}
		slices.Sort(gaps)
		m := (gaps[(len(gaps)-1)/2] + gaps[len(gaps)/2]) / 2
		if m > 750*telem.Millisecond {
			return 0
		}
		return m
	}
	// leader returns the first input that no other one beats by more than 1.4 times.
	leader := func(medians [inputs]telem.TimeSpan) int {
		for i, m := range medians {
			if other := medians[1-i]; m > 0 && (other == 0 || 5*m <= 7*other) {
				return i
			}
		}
		return -1
	}
	decide := func() bool {
		stamp := telem.TimeStampMax
		for i := range inputs {
			if next[i] < len(stamps[i]) {
				stamp = min(stamp, stamps[i][next[i]])
			}
		}
		if stamp == telem.TimeStampMax {
			return false
		}
		stamp = max(stamp, decided+1)
		var (
			held        [inputs]int
			runs, could [inputs]telem.TimeSpan
			own         [inputs]bool
		)
		for i := range inputs {
			for held[i] < len(stamps[i]) && stamps[i][held[i]] <= stamp {
				held[i]++
			}
			if held[i] == 0 {
				continue
			}
			own[i] = stamps[i][held[i]-1] == stamp
			if m := median(stamps[i][:held[i]]); own[i] || held[i] < len(stamps[i]) {
				runs[i] = m
			} else {
				could[i] = m
			}
		}
		lead, ready := leader(runs), held[0] > 0 && held[1] > 0
		if ready {
			for i := range inputs {
				then := runs
				then[i] = max(then[i], could[i])
				if leader(then) != lead {
					return false
				}
			}
			both := [inputs]telem.TimeSpan{
				max(runs[0], could[0]), max(runs[1], could[1]),
			}
			if leader(both) != lead {
				return false
			}
		}
		decided, next = stamp, held
		if ready && (lead < 0 || own[lead]) {
			outputs = append(outputs, useOutput{
				useSeconds(stamp), values[0][held[0]-1] + values[1][held[1]-1],
			})
		}
		return true
	}
	for _, s := range arrived {
		stamps[s.input] = append(stamps[s.input], useStamp(s.stamp))
		values[s.input] = append(values[s.input], s.value)
		for decide() {
		}
	}
	return outputs
}

var _ = Describe("Check: the first outputs of a calculation", func() {
	const (
		tries   = 60
		samples = 12
	)

	DescribeTable("Should give the outputs that the order of the first samples gives",
		func(ctx SpecContext, first bool) {
			c := openUseCore(ctx)
			var (
				wrong            []string
				stalled, ordered int
			)
			for try := range tries {
				var (
					keys   [2]channel.Keys
					inputs [2]channel.Channel
					w      [2]*framer.Writer
				)
				for i, name := range []string{"a", "b"} {
					name = fmt.Sprintf("%s_%d_%t", name, try, first)
					keys[i] = c.stored(ctx, name, telem.Float64T)
					inputs[i] = c.named(ctx, channel.MatchKeys(keys[i][1]))
				}
				one := c.calculation(
					ctx, "one_"+inputs[0].Name, inputs[0].Name+" * 2",
				)
				sum := c.calculation(
					ctx, "sum_"+inputs[0].Name, inputs[0].Name+" + "+inputs[1].Name,
				)
				// One queue of the relay feeds each stream, so s gets the samples of a
				// and b in the order in which the calculations get them.
				s := c.stream(ctx, one, sum, inputs[0], inputs[1])
				for i, name := range []string{"a", "b"} {
					w[i] = c.openWriter(ctx, name, 0, keys[i])
				}
				var (
					arrived    []sumSample
					ones, sums []useOutput
					got        = time.Now()
					longest    time.Duration
				)
				take := func(fr framer.Frame) {
					GinkgoHelper()
					for i, ch := range inputs {
						for _, o := range outputsOf(fr, ch, nil) {
							arrived = append(arrived, sumSample{i, o})
							longest = max(longest, time.Since(got))
							got = time.Now()
						}
					}
					ones, sums = outputsOf(fr, one, ones), outputsOf(fr, sum, sums)
				}
				// Sample n of a is at 20n ms and has the value n + 1. That of b is 7 ms
				// later and has a thousand times that value.
				write := func(i, n int) {
					GinkgoHelper()
					ms, scale := 20*n+7*i, []float64{1, 1000}[i]
					Expect(w[i].Write(frame.NewMulti(keys[i], []telem.Series{
						telem.NewSeriesV(useStamp(float64(ms) / 1000)),
						telem.NewSeriesV(scale * float64(n+1)),
					}))).To(BeTrue())
				}
				// The sum reads the stored samples of b at the first sample of a. It
				// finds none, as b has none before the output of one.
				write(0, 0)
				for len(ones) == 0 {
					take(s.next("try %d has no output of one input", try))
				}
				if first {
					write(1, 0)
					for len(sums) == 0 {
						take(s.next("try %d has no first output", try))
					}
				}
				began := time.Now()
				for n := range samples {
					for i := range w {
						if n == 0 && (i == 0 || first) {
							continue
						}
						time.Sleep(time.Until(began.Add(
							time.Duration(20*n+7*i) * time.Millisecond,
						)))
						write(i, n)
					}
				}
				end := time.After(3 * time.Second)
				for open := true; open; {
					open = len(arrived) < 2*samples || len(ones) < samples ||
						len(sums) < len(sumOutputs(arrived))
					if !open {
						break
					}
					select {
					case res := <-s.responses:
						take(res.Frame)
					case <-end:
						open = false
					}
				}
				Expect(w[0].Close()).To(Succeed())
				Expect(w[1].Close()).To(Succeed())
				s.close()
				Expect(arrived).To(HaveLen(2*samples), "try %d", try)
				// An input that is quiet for 1.5 s has stopped, which sumOutputs does
				// not know.
				if longest > time.Second {
					stalled++
					continue
				}
				want := sumOutputs(arrived)
				if slices.IsSortedFunc(arrived, func(a, b sumSample) int {
					return int(useStamp(a.stamp) - useStamp(b.stamp))
				}) {
					ordered++
					// The first samples of b, at 7 and 27 ms, come before a leads.
					Expect(want).To(HaveLen(samples+1), "try %d", try)
				}
				// Once a stops, the last sample of b gives one more.
				last := arrived[len(arrived)-1]
				for _, o := range arrived {
					if o.input == 1 {
						last = o
					}
				}
				all := append(slices.Clone(want), useOutput{
					last.stamp, last.value + samples,
				})
				if len(ones) != samples ||
					!slices.Equal(sums, want) && !slices.Equal(sums, all) {
					wrong = append(wrong, fmt.Sprintf(
						"try %d: %d outputs of one input, samples %v, sums %v, want %v",
						try, len(ones), arrived, sums, want,
					))
				}
			}
			GinkgoWriter.Printf(
				"%d of %d tries in the order of the stamps, %d stalled\n",
				ordered, tries, stalled,
			)
			Expect(wrong).To(BeEmpty(), "%d of %d tries", len(wrong), tries)
			Expect(stalled).To(BeNumerically("<", tries/2))
		},
		Entry("both inputs start together", SpecTimeout(8*time.Minute), false),
		Entry(
			"both inputs go on after the first output",
			SpecTimeout(8*time.Minute),
			true,
		),
	)
})
