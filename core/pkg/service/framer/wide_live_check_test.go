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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// wideFillers is the most channels that a frame of the table holds beside its inputs.
const wideFillers = 2000

// Each read of a live calculation gets a frame that holds the inputs of the calculation
// beside many channels that no calculation reads. A frame that a filter reaches keeps
// its entries in place up to 128 of them, so the table takes each size near that.
var _ = Describe("Check: live calculations on wide source frames", func() {
	DescribeTable(
		"Should give each written stamp once, with the value of its samples",
		func(ctx SpecContext, place func(inputs, fillers int) int) {
			var (
				n       = testutil.NewNode(ctx)
				cfg     = newFramerConfig(ctx, n)
				svc     = MustOpen(framer.OpenService(ctx, cfg))
				creator = calctestutil.Creator{
					DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
				}
				create = func(chs ...channel.Channel) []channel.Channel {
					GinkgoHelper()
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return cfg.Channel.NewWriter(tx).CreateMany(ctx, &chs)
					})).To(Succeed())
					return chs
				}
			)
			StartRun(svc.Run)
			chs := []channel.Channel{
				{Handle: "wide_in", DataType: telem.Float32T},
				{Handle: "wide_held", DataType: telem.Float32T},
				{Handle: "wide_live", DataType: telem.Float32T, Virtual: true},
			}
			for i := range wideFillers {
				chs = append(chs, channel.Channel{
					Handle:     fmt.Sprintf("wide_filler_%d", i),
					DataType: telem.Float32T,
				})
			}
			chs = create(chs...)
			in, held, live, fillers := chs[0], chs[1], chs[2], chs[3:]
			names := make(map[channel.Key]string)
			factors := make(map[channel.Key]func(float32) float32)
			calc := func(
				name, expression string,
				primary *channel.Key,
				value func(float32) float32,
			) channel.Key {
				GinkgoHelper()
				ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name,
					DataType:   telem.Float32T,
					Expression: "return " + expression,
					Primary:    primary,
				}))
				names[ch.Key()], factors[ch.Key()] = name, value
				return ch.Key()
			}
			double := calc("wide_double", "wide_in * 2", nil,
				func(s float32) float32 { return 2 * s })
			nested := calc("wide_nested", "wide_double + 1", nil,
				func(s float32) float32 { return 2*s + 1 })
			sibling := calc("wide_sibling", "wide_in + 7", nil,
				func(s float32) float32 { return s + 7 })
			joined := calc("wide_joined", "wide_in + wide_held", new(in.Key()),
				func(s float32) float32 { return 101 * s })
			joinedCalc := calc("wide_joined_calc", "wide_double + wide_held", &double,
				func(s float32) float32 { return 102 * s })
			alone := calc("wide_alone", "wide_live * 2", nil,
				func(s float32) float32 { return 2 * s })
			aloneNested := calc("wide_alone_nested", "wide_alone + 1", nil,
				func(s float32) float32 { return 2*s + 1 })

			var (
				wrong []string
				from  = 10.0
				cases int
			)
			check := func(set channel.Keys, entries int, one bool) {
				GinkgoHelper()
				cases++
				from += 10
				label := make([]string, len(set))
				for i, key := range set {
					label[i] = strings.TrimPrefix(names[key], "wide_")
				}
				fail := func(format string, args ...any) {
					wrong = append(wrong, fmt.Sprintf(
						"[%s] %d entries: %s",
						strings.Join(label, " "), entries, fmt.Sprintf(format, args...),
					))
				}
				// The stamps of each of the two stored inputs are an entry too.
				inputs, placed := channel.Keys{in.Key(), held.Key()}, 4
				if one {
					inputs, placed = channel.Keys{live.Key()}, 1
				}
				count := entries - placed
				at := place(placed, count)
				before := channel.KeysFromChannels(fillers[:at])
				after := channel.KeysFromChannels(fillers[at:count])
				var groups []channel.Keys
				if !one {
					groups = []channel.Keys{
						slices.Concat(before, inputs[:1], after), inputs[1:],
					}
				}
				s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
					Keys: set, SendOpenAck: true,
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				inlet, outlet := confluencetestutil.Attach(s)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.TimeStamp(from * float64(telem.SecondTS)),
					Keys:           slices.Concat(before, inputs, after),
					TimeGroups:     groups,
					ControlSubject: testSubject,
				}))
				keys := slices.Clone(before)
				for _, key := range inputs {
					if !one {
						keys = append(keys, w.Clocks()[key])
					}
					keys = append(keys, key)
				}
				keys = append(keys, after...)
				Expect(keys).To(HaveLen(entries))
				var (
					stored = make([]float32, 0, 6)
					stamps = make([]telem.TimeStamp, 0, 6)
				)
				for step := range 3 {
					// Each frame holds two samples of each channel.
					var (
						times  = make([]telem.TimeStamp, 2)
						values = make([]float32, 2)
					)
					for i := range times {
						at := from + float64(2*step+i)
						times[i] = telem.TimeStamp(at * float64(telem.SecondTS))
						values[i] = float32(at)
					}
					stored, stamps = append(stored, values...), append(stamps, times...)
					series := make([]telem.Series, len(keys))
					clocks := w.Clocks()
					for i, key := range keys {
						series[i] = telem.NewSeries(values)
						if key == held.Key() {
							series[i] = telem.NewSeriesV(100*values[0], 100*values[1])
						}
						if key == clocks[in.Key()] || key == clocks[held.Key()] {
							series[i] = telem.NewSeries(times)
						}
					}
					Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
				}
				var (
					gotValues = make(map[channel.Key][]float32)
					gotStamps = make(map[channel.Key][]telem.TimeStamp)
					take      = func(fr framer.Frame) {
						for key, series := range fr.Entries() {
							for _, k := range []channel.Key{
								key, channel.Key(series.Clock),
							} {
								if k != 0 && k < 1<<20 {
									fail("the frame holds the private key %v", k)
								}
							}
						}
						for _, key := range set {
							for _, d := range fr.Get(key).Series {
								gotValues[key] = append(
									gotValues[key], d.Unmarshal[float32]()...,
								)
								bounds := d.AlignmentBounds()
								for _, t := range fr.Get(channel.Key(d.Clock)).Series {
									held := t.AlignmentBounds()
									if held.Lower <= bounds.Lower &&
										bounds.Upper <= held.Upper {
										lower := int(bounds.Lower - held.Lower)
										gotStamps[key] = append(
											gotStamps[key],
											t.Unmarshal[telem.TimeStamp]()[lower:lower+int(
												d.Len(),
											)]...,
										)
										break
									}
								}
							}
						}
					}
					whole = func() bool {
						return !slices.ContainsFunc(set, func(key channel.Key) bool {
							return len(gotValues[key]) < len(stored)
						})
					}
				)
				// After the last sample, a short wait shows a sample that comes twice.
				limit := time.After(3 * time.Second)
				for done := false; !done; {
					select {
					case res := <-outlet.Outlet():
						take(res.Frame)
						if whole() {
							limit = time.After(20 * time.Millisecond)
						}
					case <-limit:
						done = true
					}
				}
				Expect(w.Close()).To(Succeed())
				inlet.Close()
				Eventually(func() bool {
					_, ok := <-outlet.Outlet()
					return ok
				}).Should(BeFalse())
				// The stream releases its calculations after it closes its outlet. A
				// release during the next case would open its calculations again.
				Expect(sCtx.Wait()).To(Succeed())
				for _, key := range set {
					want := make([]float32, len(stored))
					for i, v := range stored {
						want[i] = factors[key](v)
					}
					if !slices.Equal(gotValues[key], want) {
						fail(
							"%s has values %v, not %v",
							names[key],
							gotValues[key],
							want,
						)
					}
					if !one && !slices.Equal(gotStamps[key], stamps) {
						fail("%s has %d stamps, not %d", names[key],
							len(gotStamps[key]), len(stamps))
					}
				}
			}
			for _, set := range []channel.Keys{
				{double},
				{nested},
				{joined},
				{joinedCalc, nested},
				{double, nested, sibling, joined, joinedCalc},
			} {
				for _, entries := range []int{
					4, 5, 100, 112, 116, 117, 118, 119, 120, 121, 122, 123, 124, 125,
					126, 127, 128, 129, 130, 300, 2000,
				} {
					check(set, entries, false)
				}
			}
			for _, set := range []channel.Keys{{alone}, {aloneNested}} {
				for _, entries := range []int{1} {
					check(set, entries, true)
				}
			}
			Expect(wrong).To(BeEmpty(), "%d faults in %d cases, the first:\n%s",
				len(wrong), cases, strings.Join(wrong[:min(len(wrong), 24)], "\n"))
		},
		Entry("with the inputs first", SpecTimeout(4*time.Minute),
			func(int, int) int { return 0 }),
		Entry("with the inputs last", SpecTimeout(4*time.Minute),
			func(_, fillers int) int { return fillers }),
		Entry("with the inputs in the middle", SpecTimeout(4*time.Minute),
			func(_, fillers int) int { return fillers / 2 }),
	)
})
