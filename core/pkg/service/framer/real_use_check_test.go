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

// slowUse is one slow input, with the seconds of its samples from before the save of
// the calculation and from after it.
type slowUse struct{ prior, live []float64 }

// use is one way that a rig feeds a calculation of a fast input and slow ones.
type use struct {
	slow []slowUse
	// period is the interval of the fast input, and perFrame its samples per frame.
	period   telem.TimeSpan
	perFrame int
	// prior and live bound the fast samples from before the save and from after it, in
	// seconds. Equal bounds hold no sample.
	prior, live [2]float64
	// openAt is when the stream opens, in seconds. Zero opens it before the first live
	// sample.
	openAt float64
	// beside keeps a second stream of the calculations open from the first live sample.
	beside bool
	// record only prints what comes out, and judges nothing.
	record bool
}

// every returns the seconds from from to to, one each step.
func every(step, from, to float64) (seconds []float64) {
	for s := from; s <= to; s += step {
		seconds = append(seconds, s)
	}
	return seconds
}

// The samples arrive at the time of their stamps. Each calculation adds the newest
// sample of each slow input to the fast one, so it should give a sample at each fast
// stamp from the first one with a slow sample before it.
var _ = Describe("Check: calculations of real rigs", func() {
	DescribeTable(
		"Should give each fast sample, live and in history",
		func(ctx SpecContext, u use) {
			const origin = 1000 * telem.SecondTS
			var (
				n       = testutil.NewNode(ctx)
				cfg     = newFramerConfig(ctx, n)
				svc     = MustOpen(framer.OpenService(ctx, cfg))
				creator = calctestutil.Creator{
					DB: n.DB, Channel: cfg.Channel, Calculation: cfg.Calculation,
				}
				create = func(name string) (index, data channel.Channel) {
					GinkgoHelper()
					index = channel.Channel{
						Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
					}
					data = channel.Channel{Name: name, DataType: telem.Float64T}
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						w := cfg.Channel.NewWriter(tx)
						if err := w.Create(ctx, &index); err != nil {
							return err
						}
						data.LocalIndex = index.LocalKey
						return w.Create(ctx, &data)
					})).To(Succeed())
					return index, data
				}
				at = func(seconds float64) telem.TimeStamp {
					return origin + telem.TimeStamp(math.Round(seconds*1e6))*1000
				}
			)
			StartRun(svc.Run)
			fastIndex, fast := create("fast")
			keys := channel.Keys{fastIndex.Key(), fast.Key()}
			slowKeys := make([]channel.Keys, len(u.slow))
			names := make([]string, len(u.slow))
			for i := range u.slow {
				names[i] = fmt.Sprintf("slow_%d", i)
				index, data := create(names[i])
				slowKeys[i] = channel.Keys{index.Key(), data.Key()}
				keys = append(keys, slowKeys[i]...)
			}
			type sample struct {
				at    telem.TimeStamp
				value float64
			}
			var (
				fastSamples []sample
				slowSamples = make([][]sample, len(u.slow))
				feed        = func(
					w *framer.Writer,
					bounds [2]float64,
					seconds func(slowUse) []float64,
					before func(at telem.TimeStamp),
					after func(),
				) {
					GinkgoHelper()
					var (
						from, to = at(bounds[0]), at(bounds[1])
						next     = make([]int, len(u.slow))
						slow     = func(until telem.TimeStamp) {
							GinkgoHelper()
							for i := range u.slow {
								all := seconds(u.slow[i])
								for ; next[i] < len(all) && at(all[next[i]]) <= until; next[i]++ {
									s := sample{
										at: at(all[next[i]]),
										value: float64(i+1) * 1e9 *
											float64(len(slowSamples[i])+1),
									}
									slowSamples[i] = append(slowSamples[i], s)
									Expect(w.Write(frame.NewMulti(
										slowKeys[i],
										[]telem.Series{
											telem.NewSeriesV(s.at),
											telem.NewSeriesV(s.value),
										},
									))).To(BeTrue())
								}
							}
						}
					)
					for from < to {
						before(from)
						var (
							stamps []telem.TimeStamp
							values []float64
						)
						for range u.perFrame {
							if from >= to {
								break
							}
							s := sample{at: from, value: float64(len(fastSamples))}
							fastSamples = append(fastSamples, s)
							stamps = append(stamps, s.at)
							values = append(values, s.value)
							from = from.Add(u.period)
						}
						slow(stamps[len(stamps)-1])
						Expect(w.Write(frame.NewMulti(
							channel.Keys{fastIndex.Key(), fast.Key()},
							[]telem.Series{
								telem.NewSeries(stamps), telem.NewSeries(values),
							},
						))).To(BeTrue())
						after()
					}
					slow(to)
				}
				openWriter = func(start telem.TimeStamp) *framer.Writer {
					GinkgoHelper()
					return MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
						Start: start, Keys: keys, ControlSubject: testSubject,
					}))
				}
				nothing = func() {}
			)
			priors := u.prior[0] < u.prior[1]
			for _, s := range u.slow {
				priors = priors || len(s.prior) > 0
			}
			if priors {
				w := openWriter(origin)
				feed(w, u.prior, func(s slowUse) []float64 { return s.prior },
					func(telem.TimeStamp) {}, nothing)
				Expect(w.Close()).To(Succeed())
			}
			firstLive := len(fastSamples)

			calculations := []struct {
				name, expression string
				key              channel.Key
			}{
				{
					name:       "fast first",
					expression: "fast + " + strings.Join(names, " + "),
				},
				{
					name:       "slow first",
					expression: strings.Join(names, " + ") + " + fast",
				},
				{name: "sentinel", expression: "fast * 1"},
			}
			outputs := make(channel.Keys, len(calculations))
			picks := make([]string, len(calculations))
			for i := range calculations {
				ch := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       strings.ReplaceAll(calculations[i].name, " ", "_"),
					Expression: "return " + calculations[i].expression,
				}))
				outputs[i], calculations[i].key = ch.Key(), ch.Key()
				primary := MustSucceed(creator.CalculationOf(ctx, ch.Key())).Primary
				picks[i] = "a slow input"
				if primary != nil && *primary == fast.Key() {
					picks[i] = "the fast input"
				}
			}
			sentinel := outputs[len(outputs)-1]

			type samples map[channel.Key][]sample
			take := func(into samples, fr framer.Frame) {
				GinkgoHelper()
				for _, key := range outputs {
					for _, d := range fr.Get(key).Series {
						if d.Len() == 0 {
							continue
						}
						bounds, found := d.AlignmentBounds(), false
						for _, t := range fr.Get(channel.Key(d.Clock)).Series {
							held := t.AlignmentBounds()
							if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
								continue
							}
							found = true
							from := int(bounds.Lower - held.Lower)
							stamps := t.Unmarshal[telem.TimeStamp]()[from:]
							for i, v := range d.Unmarshal[float64]() {
								into[key] = append(into[key], sample{stamps[i], v})
							}
							break
						}
						Expect(found).To(BeTrue(), "a series has no stamps")
					}
				}
			}
			stream := func() (confluence.Outlet[framer.StreamerResponse], func()) {
				GinkgoHelper()
				s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
					Keys: outputs, SendOpenAck: true,
				}))
				sCtx, cancel := signal.Isolated()
				inlet, outlet := confluencetestutil.Attach(s)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				return outlet, func() {
					inlet.Close()
					for range outlet.Outlet() {
					}
					Expect(sCtx.Wait()).To(Succeed())
					cancel()
				}
			}
			var (
				live   = make(samples)
				outlet confluence.Outlet[framer.StreamerResponse]
				opened = -1
				end    = nothing
				closeB = nothing
			)
			if u.beside {
				other, endOther := stream()
				done := make(chan struct{})
				go func() {
					defer close(done)
					for range other.Outlet() {
					}
				}()
				closeB = func() { endOther(); <-done }
			}
			openStream := func() {
				GinkgoHelper()
				outlet, end = stream()
				opened = len(fastSamples)
			}
			if u.openAt == 0 {
				openStream()
			}
			w := openWriter(at(u.live[0]))
			feed(w, u.live, func(s slowUse) []float64 { return s.live },
				func(next telem.TimeStamp) {
					if opened < 0 && next >= at(u.openAt) {
						// The frames before the open leave the relay first.
						time.Sleep(300 * time.Millisecond)
						openStream()
					}
				},
				func() {
					GinkgoHelper()
					if opened < 0 {
						return
					}
					limit := time.After(10 * time.Second)
					for len(live[sentinel]) < len(fastSamples)-opened {
						select {
						case res := <-outlet.Outlet():
							take(live, res.Frame)
						case <-limit:
							Fail("the sentinel stopped")
						}
					}
				},
			)
			for idle := false; !idle; {
				select {
				case res := <-outlet.Outlet():
					take(live, res.Frame)
				case <-time.After(500 * time.Millisecond):
					idle = true
				}
			}
			Expect(w.Close()).To(Succeed())
			end()
			closeB()

			history := make(samples)
			expected := fastSamples[max(opened, firstLive):]
			iter := MustSucceed(svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys: outputs,
				Bounds: telem.TimeRange{
					Start: expected[0].at, End: expected[len(expected)-1].at + 1,
				},
			}))
			for ok := iter.SeekFirst() && iter.Next(framer.IteratorAutoSpan); ok; ok = iter.Next(
				framer.IteratorAutoSpan,
			) {
				take(history, iter.Value())
			}
			Expect(iter.Error()).ToNot(HaveOccurred())
			Expect(iter.Close()).To(Succeed())

			// held returns the sum of the newest slow samples at stamp, and false when
			// a slow input has none.
			held := func(stamp telem.TimeStamp) (sum float64, ok bool) {
				for _, all := range slowSamples {
					i, exact := slices.BinarySearchFunc(all, stamp,
						func(s sample, t telem.TimeStamp) int {
							return int(max(-1, min(1, s.at-t)))
						})
					if !exact {
						i--
					}
					if i < 0 {
						return 0, false
					}
					sum += all[i].value
				}
				return sum, true
			}
			var faults []string
			title := CurrentSpecReport().LeafNodeText
			describe := func(name, kind string, got []sample) {
				var (
					want     int
					byStamp  = make(map[telem.TimeStamp][]float64, len(got))
					wrong    int
					twice    int
					none     []string
					from, to telem.TimeStamp
					seconds  = func(t telem.TimeStamp) float64 {
						return telem.TimeSpan(t - origin).Seconds()
					}
					flush = func() {
						if from != 0 {
							none = append(none, fmt.Sprintf(
								"%.3f to %.3f s", seconds(from), seconds(to),
							))
						}
						from = 0
					}
				)
				for _, s := range got {
					byStamp[s.at] = append(byStamp[s.at], s.value)
				}
				for _, s := range expected {
					sum, ok := held(s.at)
					values := byStamp[s.at]
					delete(byStamp, s.at)
					if !ok {
						if len(values) > 0 {
							wrong++
						}
						continue
					}
					want++
					switch {
					case len(values) == 0:
						if from == 0 {
							from = s.at
						}
						to = s.at
						continue
					case len(values) > 1:
						twice++
					}
					if values[0] != sum+s.value {
						wrong++
					}
					flush()
				}
				flush()
				state := "GREEN"
				if u.record {
					state = "RECORD"
				} else if len(none)+wrong+twice+len(byStamp) > 0 {
					state = "RED"
				}
				line := fmt.Sprintf(
					"%s | %s | %d of %d | %d wrong, %d twice, %d at no fast stamp | "+
						"no output in %d stretches %v",
					name, kind, len(got), want, wrong, twice, len(byStamp),
					len(none), none[:min(len(none), 4)],
				)
				println("TABLE", state, title, "|", line)
				if state == "RED" {
					faults = append(faults, line)
				}
			}
			for i, c := range calculations[:2] {
				label := c.name + ", timed by " + picks[i]
				describe(label, "live", live[c.key])
				describe(label, "history", history[c.key])
				same := slices.Equal(live[c.key], history[c.key])
				println("TABLE", title, "|", label, "| live equals history:", same)
				if !same && !u.record {
					faults = append(faults, label+": live is not history")
				}
			}
			Expect(faults).To(BeEmpty(), strings.Join(faults, "\n"))
		},
		Entry("1. a sensor each minute beside one at 1 kHz", SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: every(60, 0, 300), live: every(60, 360, 660),
				}},
				period: telem.Millisecond, perFrame: 100,
				prior: [2]float64{299, 300}, live: [2]float64{301, 700},
			}),
		Entry("2. new channels with no data at the save", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: every(60, 0, 240)}},
				period: telem.Millisecond, perFrame: 100,
				live: [2]float64{0, 250},
			}),
		Entry("3. a sensor each hour, one each two hours, and a fast one",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{
					{
						prior: every(3600, 0, 14400),
						live:  every(3600, 18000, 36000),
					},
					{
						prior: every(7200, 0, 14400),
						live:  every(7200, 21600, 36000),
					},
				},
				period: 100 * telem.Millisecond, perFrame: 100,
				prior: [2]float64{14300, 14400}, live: [2]float64{14401, 37000},
			}),
		Entry("4a. one value typed in by hand before the stream opens",
			SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{prior: []float64{50}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400},
			}),
		Entry("4b. one value typed in by hand while the stream is open",
			SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: []float64{120.5}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400},
			}),
		Entry("4c. a value typed in by hand and corrected 10 s later",
			SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: []float64{120.5, 130.5}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400},
			}),
		Entry("5a. a valve state stored at each of many changes",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: []float64{3.2, 9.7, 48.1, 49, 51.3, 97.5},
					live:  []float64{130.2, 131, 250.4},
				}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 600},
			}),
		Entry("5b. a valve that opened and closed once", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: []float64{120.5, 126.5}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400},
			}),
		Entry("5c. a valve that pulses each 5 s and then rests",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: every(5, 0, 95), live: every(5, 105, 200),
				}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400},
			}),
		Entry("6 and 7. a sensor each minute that stops and comes back",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: every(60, 0, 300),
					live:  append(every(60, 360, 600), every(60, 1200, 1500)...),
				}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{290, 300}, live: [2]float64{301, 1550},
				record: true,
			}),
		Entry("8a. a stream that opens between two slow samples",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: every(60, 0, 300), live: every(60, 360, 480),
				}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{290, 300}, live: [2]float64{301, 500}, openAt: 390,
			}),
		Entry("8b. a stream that opens between two slow samples beside another",
			SpecTimeout(4*time.Minute),
			use{
				slow: []slowUse{{
					prior: every(60, 0, 300), live: every(60, 360, 480),
				}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{290, 300}, live: [2]float64{301, 500}, openAt: 390,
				beside: true,
			}),
		Entry("a. a setpoint set once", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: []float64{120.5}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400}, record: true,
			}),
		Entry("a. a setpoint set once, stream opened later", SpecTimeout(4*time.Minute),
			use{
				slow:     []slowUse{{live: []float64{120.5}}},
				period:   10 * telem.Millisecond,
				perFrame: 10,
				prior: [2]float64{
					90,
					100,
				},
				live:   [2]float64{101, 400},
				record: true,
				openAt: 300,
			}),
		Entry("b. a setpoint set twice, 10 s apart", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: []float64{120.5, 130.5}}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400}, record: true,
			}),
		Entry(
			"b. a setpoint set twice, 10 s apart, stream opened later",
			SpecTimeout(4*time.Minute),
			use{
				slow:     []slowUse{{live: []float64{120.5, 130.5}}},
				period:   10 * telem.Millisecond,
				perFrame: 10,
				prior: [2]float64{
					90,
					100,
				},
				live:   [2]float64{101, 400},
				record: true,
				openAt: 300,
			},
		),
		Entry("c. a setpoint set 3 times, 10 s apart", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: every(10, 120.5, 140.5)}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 400}, record: true,
			}),
		Entry(
			"c. a setpoint set 3 times, 10 s apart, stream opened later",
			SpecTimeout(4*time.Minute),
			use{
				slow:     []slowUse{{live: every(10, 120.5, 140.5)}},
				period:   10 * telem.Millisecond,
				perFrame: 10,
				prior: [2]float64{
					90,
					100,
				},
				live:   [2]float64{101, 400},
				record: true,
				openAt: 300,
			},
		),
		Entry("d. a setpoint set 20 times, each 10 s", SpecTimeout(4*time.Minute),
			use{
				slow:   []slowUse{{live: every(10, 120.5, 310.5)}},
				period: 10 * telem.Millisecond, perFrame: 10,
				prior: [2]float64{90, 100}, live: [2]float64{101, 900}, record: true,
			}),
		Entry(
			"d. a setpoint set 20 times, each 10 s, stream opened later",
			SpecTimeout(4*time.Minute),
			use{
				slow:     []slowUse{{live: every(10, 120.5, 310.5)}},
				period:   10 * telem.Millisecond,
				perFrame: 10,
				prior: [2]float64{
					90,
					100,
				},
				live:   [2]float64{101, 900},
				record: true,
				openAt: 800,
			},
		),
	)
})
