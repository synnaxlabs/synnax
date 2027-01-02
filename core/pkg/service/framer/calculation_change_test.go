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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculations while others change", func() {
	const (
		// before is the samples written before the change starts, and after the samples
		// written once it is done.
		before, after = 50, 50
		// ahead is how many samples the writer can be ahead of the streams, so that it
		// writes during a change and the streams do not fall far behind.
		ahead = 16
		// timeout bounds each wait for the streams.
		timeout = 30 * time.Second
	)
	// env is a Core with the calculations of these specs, by the name that each has at
	// first.
	type env struct {
		*useCore
		calculations map[string]channel.Channel
		// written returns the number of samples written to each input.
		written func() int
	}
	// open streams calculations and reads nothing.
	open := func(ctx SpecContext, e env, names ...string) useStream {
		GinkgoHelper()
		calculations := make([]channel.Channel, len(names))
		for i, name := range names {
			calculations[i] = e.calculations[name]
		}
		return e.stream(ctx, calculations...)
	}
	// read streams calculations and reads each frame until the returned function closes
	// the stream.
	read := func(ctx SpecContext, e env, names ...string) func() {
		GinkgoHelper()
		s := open(ctx, e, names...)
		go func() {
			for range s.responses {
			}
		}()
		return s.close
	}
	rename := func(ctx SpecContext, e env, key channel.Key, name string) {
		GinkgoHelper()
		Expect(e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return e.cfg.Channel.NewWriter(tx).ChangeHandle(ctx, key, name, false)
		})).To(Succeed())
	}
	edit := func(ctx SpecContext, e env, name, expression string) {
		GinkgoHelper()
		Expect(e.creator.Apply(
			ctx,
			e.calculations[name].Key(),
			calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
				Expression: "return " + expression,
			}),
		)).To(Succeed())
	}
	DescribeTable(
		"Should give each stream each value of its calculations once, in order",
		func(ctx SpecContext, change func(SpecContext, env)) {
			var (
				mu      sync.Mutex
				written int
				got     = make(map[string][]useOutput)
				e       = env{
					useCore:      openUseCore(ctx),
					calculations: make(map[string]channel.Channel),
					written: func() int {
						mu.Lock()
						defer mu.Unlock()
						return written
					},
				}
				one = e.stored(ctx, "one", telem.Float32T)
				two = e.stored(ctx, "two", telem.Float64T)
			)
			for _, name := range []string{"slow", "idle"} {
				e.create(ctx, channel.Channel{
					Handle: name, DataType: telem.Float32T, Virtual: true,
				})
			}
			average := []calculation.Operation{{Variant: calculation.AvgOperation{}}}
			for _, c := range []calctestutil.Calculation{
				{Handle: "one_double", Expression: "one * 2"},
				{Handle: "one_mean", Expression: "one * 1", Operations: average},
				{
					Handle: "one_rate", Expression: "one * 1",
					Operations: []calculation.Operation{
						{Variant: calculation.DerivativeOperation{}},
					},
				},
				{Handle: "one_nested", Expression: "one_double + 1"},
				{Handle: "two_double", Expression: "two * 2"},
				{Handle: "two_mean", Expression: "two * 1", Operations: average},
				{Handle: "two_nested", Expression: "two_double + 1"},
				{Handle: "one_other", Expression: "one + 7"},
				{Handle: "one_third", Expression: "one + 9"},
				{Handle: "two_other", Expression: "two + 7"},
				{Handle: "two_third", Expression: "two + 9"},
				{Handle: "both", Expression: "f64(one_double) + two_double"},
				{Handle: "slow_other", Expression: "slow * 3"},
				{Handle: "one_slow_other", Expression: "one_double + slow_other"},
				// Each of these reads one and one more channel, so the group of each
				// also fits the calculations of one alone.
				{Handle: "one_slow", Expression: "one + slow"},
				{Handle: "one_idle", Expression: "one + idle"},
			} {
				c.Expression = "return " + c.Expression
				e.calculations[c.Handle] = MustSucceed(e.creator.Create(ctx, c))
			}
			// Sample k, from 1, is at second k. Its value is k in one and 10k in two.
			want := map[string]func(k float64) float64{
				"one_double": func(k float64) float64 { return 2 * k },
				"one_mean":   func(k float64) float64 { return (k + 1) / 2 },
				// The first sample has no rate.
				"one_rate":   func(k float64) float64 { return min(k-1, 1) },
				"one_nested": func(k float64) float64 { return 2*k + 1 },
				"two_double": func(k float64) float64 { return 20 * k },
				"two_mean":   func(k float64) float64 { return 5 * (k + 1) },
				"two_nested": func(k float64) float64 { return 20*k + 1 },
			}
			// The group of slow is open the whole time, so that one_slow_other joins
			// two open groups.
			open(ctx, e, "slow_other")
			for _, s := range []useStream{
				open(ctx, e, "one_double", "one_mean", "one_rate", "one_nested"),
				open(ctx, e, "two_double", "two_mean", "two_nested"),
			} {
				collect := func(fr framer.Frame) {
					mu.Lock()
					defer mu.Unlock()
					for name := range want {
						got[name] = outputsOf(fr, e.calculations[name], got[name])
					}
				}
				go func() {
					defer GinkgoRecover()
					for res := range s.responses {
						collect(res.Frame)
					}
				}()
			}
			var (
				w        = e.openWriter(ctx, "rig", 1, one, two)
				received = func() int {
					mu.Lock()
					defer mu.Unlock()
					least := math.MaxInt
					for name := range want {
						least = min(least, len(got[name]))
					}
					return least
				}
				faults = func() (faults []string) {
					mu.Lock()
					defer mu.Unlock()
					for name, value := range want {
						outputs := make([]useOutput, written)
						for i := range outputs {
							k := float64(i + 1)
							outputs[i] = useOutput{k, value(k)}
						}
						if fault := firstDifference(got[name], outputs); fault != "" {
							faults = append(faults, name+": "+fault)
						}
					}
					return faults
				}
				write = func() {
					GinkgoHelper()
					mu.Lock()
					written++
					k := float64(written)
					mu.Unlock()
					Expect(w.Write(framed(w, []telem.Series{
						telem.NewSeriesV(useStamp(k)), telem.NewSeriesV(float32(k)),
						telem.NewSeriesV(useStamp(k)), telem.NewSeriesV(10 * k),
					}, one, two))).To(BeTrue())
					Eventually(received).WithTimeout(timeout).
						WithPolling(100*time.Microsecond).
						Should(BeNumerically(">=", k-ahead), func() string {
							return fmt.Sprint(faults())
						})
				}
				changed, stopped = make(chan struct{}), make(chan struct{})
			)
			for range before {
				write()
			}
			go func() {
				defer GinkgoRecover()
				defer close(stopped)
				for {
					select {
					case <-changed:
						return
					default:
						write()
					}
				}
			}()
			func() {
				// A change that fails must stop the writer before the Core closes.
				defer func() {
					close(changed)
					Eventually(stopped).WithTimeout(timeout).Should(BeClosed())
				}()
				change(ctx, e)
			}()
			for range after {
				write()
			}
			Eventually(faults).WithTimeout(timeout).Should(BeEmpty())
			// A value that comes twice can come late.
			Consistently(faults).WithTimeout(2 * time.Second).
				WithPolling(100 * time.Millisecond).Should(BeEmpty())
			Expect(w.Close()).To(Succeed())
		},
		Entry("when nothing changes", SpecTimeout(time.Minute),
			func(SpecContext, env) {}),
		Entry("when streams of others open and close many times",
			SpecTimeout(time.Minute), func(ctx SpecContext, e env) {
				for range 10 {
					closeOne := read(ctx, e, "one_other")
					closeTwo := read(ctx, e, "two_other", "two_third")
					closeOne()
					read(ctx, e, "one_third")()
					closeTwo()
				}
			}),
		Entry("when a stream joins the two groups and closes",
			SpecTimeout(time.Minute), func(ctx SpecContext, e env) {
				for range 5 {
					read(ctx, e, "both")()
				}
			}),
		Entry("when a stream joins a group with the group of an input with no samples",
			SpecTimeout(time.Minute), func(ctx SpecContext, e env) {
				for range 5 {
					read(ctx, e, "one_slow_other")()
				}
			}),
		Entry("when others are renamed", SpecTimeout(time.Minute),
			func(ctx SpecContext, e env) {
				closeOthers := read(ctx, e, "one_other", "two_other")
				for i := range 6 {
					for _, name := range []string{"one_other", "two_other"} {
						rename(
							ctx, e, e.calculations[name].Key(),
							fmt.Sprintf("%s_%d", name, i),
						)
					}
				}
				closeOthers()
			}),
		Entry("when an input and a streamed calculation that fit several groups are "+
			"renamed", SpecTimeout(time.Minute), func(ctx SpecContext, e env) {
			one := e.named(ctx, channel.MatchHandles("one")).Key()
			for range 5 {
				closeSlow := read(ctx, e, "one_slow")
				closeIdle := read(ctx, e, "one_idle")
				for _, suffix := range []string{"_renamed", ""} {
					rename(ctx, e, one, "one"+suffix)
					rename(
						ctx, e, e.calculations["one_double"].Key(), "one_double"+suffix,
					)
				}
				closeIdle()
				closeSlow()
			}
		}),
		Entry("when the expression of another changes", SpecTimeout(time.Minute),
			func(ctx SpecContext, e env) {
				closeOthers := read(ctx, e, "one_other", "two_other")
				for i := range 6 {
					edit(ctx, e, "one_other", fmt.Sprintf("one + %d", i))
					edit(ctx, e, "two_other", fmt.Sprintf("f64(one) + two + %d", i))
					edit(ctx, e, "two_other", fmt.Sprintf("two + %d", i))
				}
				closeOthers()
			}),
		Entry("when another stream reads nothing", SpecTimeout(time.Minute),
			func(ctx SpecContext, e env) {
				stalled := open(ctx, e, "one_other", "two_other", "both")
				Eventually(e.written).WithTimeout(timeout).
					Should(BeNumerically(">=", e.written()+1000))
				read(ctx, e, "one_third")()
				stalled.close()
			}),
	)
})
