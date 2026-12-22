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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculations while others change", func() {
	const (
		// before is the samples written before the change starts, and after the samples
		// written once it is done.
		before, after = 50, 50
		// changes is how often each change repeats.
		changes = 5
		// ahead is how many samples the writer can be ahead of the stream, so that it
		// writes during a change and the stream does not fall far behind.
		ahead = 16
		// timeout bounds each wait for the stream.
		timeout = 30 * time.Second
	)
	type env struct {
		rename func(ctx SpecContext, ch channel.Channel, name string)
		// open streams a calculation until the returned function closes the stream.
		open func(ctx SpecContext, ch channel.Channel) (
			confluence.Outlet[framer.StreamerResponse], func(),
		)
		input, doubled, average, rate, sibling, other, joined channel.Channel
		// wider holds calculations that read the input and one more channel each, so
		// the group of each also fits the calculations of the input alone.
		wider []channel.Channel
	}
	DescribeTable("Should give a stream each value of its calculations once, in order",
		func(ctx SpecContext, change func(SpecContext, env)) {
			var (
				n       = testutil.NewNode(ctx)
				cfg     = newFramerConfig(ctx, n)
				svc     = MustOpen(framer.OpenService(ctx, cfg))
				creator = calctestutil.Creator{
					DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
				}
				create = func(ch channel.Channel) channel.Channel {
					GinkgoHelper()
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
				calculate = func(
					name, expression string,
					operations ...calculation.Operation,
				) channel.Channel {
					GinkgoHelper()
					return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       name,
						Expression: "return " + expression,
						Operations: operations,
					}))
				}
			)
			StartRun(svc.Run)
			index := create(channel.Channel{
				Name: "change_time", DataType: telem.TimestampT, IsIndex: true,
			})
			input := create(channel.Channel{
				Name: "change_input", DataType: telem.Float32T,
				LocalIndex: index.LocalKey,
			})
			for _, name := range []string{"change_slow", "change_idle"} {
				create(channel.Channel{
					Name: name, DataType: telem.Float32T, Virtual: true,
				})
			}
			e := env{
				input:   input,
				doubled: calculate("change_doubled", "change_input * 2"),
				average: calculate(
					"change_average", "change_input",
					calculation.Operation{Variant: calculation.AvgOperation{}},
				),
				rate: calculate(
					"change_rate", "change_input",
					calculation.Operation{Variant: calculation.DerivativeOperation{}},
				),
				sibling: calculate("change_sibling", "change_input + 7"),
				other:   calculate("change_other", "change_slow * 3"),
				joined:  calculate("change_joined", "change_doubled + change_other"),
				wider: []channel.Channel{
					calculate("change_wide_slow", "change_input + change_slow"),
					calculate("change_wide_idle", "change_input + change_idle"),
				},
				rename: func(ctx SpecContext, ch channel.Channel, name string) {
					GinkgoHelper()
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return cfg.Channel.NewWriter(tx).
							Rename(ctx, ch.Key(), name, false)
					})).To(Succeed())
				},
			}
			stream := func(ctx SpecContext, keys ...channel.Key) (
				confluence.Outlet[framer.StreamerResponse], func(),
			) {
				GinkgoHelper()
				s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
					Keys: keys, SendOpenAck: true,
				}))
				sCtx, cancel := signal.Isolated()
				inlet, outlet := confluencetestutil.Attach(s)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				return outlet, func() {
					inlet.Close()
					confluence.Drain(outlet)
					cancel()
				}
			}
			e.open = func(ctx SpecContext, ch channel.Channel) (
				confluence.Outlet[framer.StreamerResponse], func(),
			) {
				GinkgoHelper()
				return stream(ctx, ch.Key())
			}
			_, closeOther := e.open(ctx, e.other)
			defer closeOther()
			outlet, closeStream := stream(
				ctx, e.doubled.Key(), e.average.Key(), e.rate.Key(),
			)
			defer closeStream()
			w := MustOpen(svc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{index.Key(), input.Key()},
				ControlSubject: testSubject,
			}))
			var (
				mu          sync.Mutex
				doubled     []float32
				average     []float32
				rate        []float64
				written     int
				wantDouble  []float32
				wantAverage []float32
				wantRate    []float64
				changed     atomic.Bool
				received    = func() int {
					mu.Lock()
					defer mu.Unlock()
					return min(len(doubled), len(average), len(rate))
				}
				write = func() {
					GinkgoHelper()
					written++
					Expect(w.Write(frame.NewMulti(
						channel.Keys{index.Key(), input.Key()},
						[]telem.Series{
							telem.NewSeriesV(telem.TimeStamp(written) * telem.SecondTS),
							telem.NewSeriesV(float32(written)),
						},
					))).To(BeTrue())
					wantDouble = append(wantDouble, float32(2*written))
					// The average of 1 to n is (n + 1) / 2.
					wantAverage = append(wantAverage, float32(written+1)/2)
					// The input grows by 1 each second, and the first sample has no
					// rate.
					wantRate = append(wantRate, float64(min(written-1, 1)))
					Eventually(received).WithTimeout(timeout).
						Should(BeNumerically(">=", written-ahead))
				}
			)
			// The collector ends when closeStream closes the outlet.
			go func() {
				for res := range outlet.Outlet() {
					mu.Lock()
					for _, s := range res.Frame.Get(e.doubled.Key()).Series {
						doubled = append(doubled, s.Unmarshal[float32]()...)
					}
					for _, s := range res.Frame.Get(e.average.Key()).Series {
						average = append(average, s.Unmarshal[float32]()...)
					}
					for _, s := range res.Frame.Get(e.rate.Key()).Series {
						rate = append(rate, s.Unmarshal[float64]()...)
					}
					mu.Unlock()
				}
			}()
			for range before {
				write()
			}
			go func() {
				defer GinkgoRecover()
				defer changed.Store(true)
				for range changes {
					change(ctx, e)
				}
			}()
			for !changed.Load() {
				write()
			}
			for range after {
				write()
			}
			Eventually(func(g Gomega) {
				mu.Lock()
				defer mu.Unlock()
				g.Expect(doubled).To(Equal(wantDouble))
				g.Expect(average).To(Equal(wantAverage))
				g.Expect(rate).To(Equal(wantRate))
			}).WithTimeout(timeout).Should(Succeed())
		},
		Entry("when another stream opens and closes a calculation of the same input",
			func(ctx SpecContext, e env) {
				_, closeSibling := e.open(ctx, e.sibling)
				closeSibling()
			},
		),
		Entry("when another stream joins the calculations of two groups",
			func(ctx SpecContext, e env) {
				_, closeJoined := e.open(ctx, e.joined)
				closeJoined()
			},
		),
		Entry("when a user renames calculations that fit several groups",
			func(ctx SpecContext, e env) {
				for _, ch := range e.wider {
					_, closeWider := e.open(ctx, ch)
					defer closeWider()
				}
				for _, suffix := range []string{"_renamed", ""} {
					e.rename(ctx, e.input, "change_input"+suffix)
					e.rename(ctx, e.doubled, "change_doubled"+suffix)
				}
			},
		),
	)
})
