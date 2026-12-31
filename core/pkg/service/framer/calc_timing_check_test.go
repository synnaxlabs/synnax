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
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// timedInput is one input as the timing rule reads it: its clock and its samples, with
// stamps in milliseconds. arrivals holds when each sample reached the Core.
type timedInput struct {
	clock    int
	stamps   []float64
	values   []float64
	arrivals []timedArrival
}

// timedArrival is one frame of an input as a stream of the inputs gave it. The relay
// gives every stream its frames in one order, so a calculation got them in that order
// too.
type timedArrival struct {
	// order is the number of the frame in the stream.
	order int
	// at is the milliseconds since the first frame was due.
	at float64
}

// medians returns the median of the last 16 gaps at each sample, or infinity where
// there are fewer than 2.
func (in timedInput) medians() []float64 {
	medians := make([]float64, len(in.stamps))
	for k := range in.stamps {
		var gaps []float64
		for g := max(1, k-15); g <= k; g++ {
			gaps = append(gaps, in.stamps[g]-in.stamps[g-1])
		}
		medians[k] = math.Inf(1)
		if n := len(gaps); n >= 2 {
			slices.Sort(gaps)
			medians[k] = (gaps[(n-1)/2] + gaps[n/2]) / 2
		}
	}
	return medians
}

// ruleOutputs returns the outputs of a calculation of inputs, one at each stamp where
// the lead has a sample, or where any input has one while none leads. An input is fast
// when the median of its last 16 gaps, at least 2, is at most 750 ms. It counts at a
// stamp that is one of its samples or lies between two of them at most 1500 ms apart.
// Of those, the first that no other beats by more than 1.4 times leads. None leads when
// all inputs are on one clock.
func ruleOutputs(inputs []timedInput, value func([]float64) float64) []useOutput {
	var (
		stamps    []float64
		sameClock = len(inputs) > 1
		position  = make([]int, len(inputs))
		medians   = make([][]float64, len(inputs))
	)
	for i, in := range inputs {
		stamps = append(stamps, in.stamps...)
		sameClock = sameClock && in.clock == inputs[0].clock
		position[i] = -1
		medians[i] = in.medians()
	}
	slices.Sort(stamps)
	stamps = slices.Compact(stamps)
	var outputs []useOutput
	for _, t := range stamps {
		var (
			own    = make([]bool, len(inputs))
			held   = make([]float64, len(inputs))
			ready  = true
			lead   = -1
			fast   = make([]float64, len(inputs))
			lowest = math.Inf(1)
		)
		for i, in := range inputs {
			for position[i]+1 < len(in.stamps) && in.stamps[position[i]+1] <= t {
				position[i]++
				own[i] = in.stamps[position[i]] == t
			}
			p := position[i]
			if p < 0 {
				ready = false
				continue
			}
			held[i], fast[i] = in.values[p], math.Inf(1)
			covers := in.stamps[p] == t ||
				p+1 < len(in.stamps) && in.stamps[p+1]-in.stamps[p] <= 1500
			if m := medians[i][p]; m <= 750 && covers {
				fast[i], lowest = m, min(lowest, m)
			}
		}
		if !ready {
			continue
		}
		if !sameClock {
			lead = slices.IndexFunc(fast, func(m float64) bool {
				return !math.IsInf(m, 1) && 5*m <= 7*lowest
			})
		}
		if lead < 0 || own[lead] {
			outputs = append(outputs, useOutput{seconds(t), value(held)})
		}
	}
	return outputs
}

// seconds returns the seconds that a read gives for a stamp in milliseconds.
func seconds(ms float64) float64 { return useSeconds(useStamp(ms / 1000)) }

// timedTask sends the samples of its channels from one device: one at each step, in
// frames, from start until stop. It is a person who types values when at is set.
type timedTask struct {
	channels    []string
	step, frame float64
	start, stop float64
	at          []float64
	// sessions writes each frame in a session of its own.
	sessions bool
	late     map[int]float64
	scale    float64
}

// timedFrame is one frame of task that reaches the Core at the millisecond at.
type timedFrame struct {
	at             float64
	task           int
	stamps, values []float64
}

// frames returns the frames of the task with the given index, in the order of their
// stamps. late holds how late the frame of a number reaches the Core, and each frame
// after it waits for it.
func (t timedTask) frames(index int) []timedFrame {
	if t.at != nil {
		frames := make([]timedFrame, len(t.at))
		for i, at := range t.at {
			frames[i] = timedFrame{
				at, index, []float64{at}, []float64{t.scale * float64(i+1)},
			}
		}
		return frames
	}
	var (
		frames []timedFrame
		n      = int(math.Round(t.frame / t.step))
		k      int
		last   float64
	)
	for f := 0; ; f++ {
		out := timedFrame{task: index}
		for range n {
			stamp := t.start + float64(k)*t.step
			if stamp >= t.stop {
				break
			}
			k++
			out.stamps = append(out.stamps, stamp)
			out.values = append(out.values, t.scale*float64(k))
		}
		if len(out.stamps) == 0 {
			return frames
		}
		last = max(last, out.stamps[len(out.stamps)-1]+t.step+t.late[f])
		out.at = last
		frames = append(frames, out)
	}
}

// timedDelivery is the last sample of a frame of task that a stream of the inputs gave.
type timedDelivery struct {
	task int
	last telem.TimeStamp
}

// liveOutput is an output of a live calculation. Its number is steps after the one of
// the output of history at the index from.
type liveOutput struct {
	useOutput
	from, steps int
}

// echo opens a calculation of input alone and returns a function that waits for its
// first output. It runs in one step with the other calculations of input, so they have
// then taken the first frame too. In that step they load what the store holds of their
// other inputs, and a frame sent before its end can be there.
func (c *useCore) echo(ctx context.Context, input string) func() {
	GinkgoHelper()
	output := c.calculation(ctx, "echo", input+" * 1")
	s := c.stream(ctx, output)
	return func() {
		GinkgoHelper()
		for len(outputsOf(s.next("no echo of %s", input), output, nil)) == 0 {
		}
	}
}

type timingCase struct {
	tasks      []timedTask
	expression string
	// chain holds the expression of a calculation that expression reads as "inner".
	chain string
	// inputs holds the task of each input of expression, in the order of the text, and
	// value its value from theirs.
	inputs []int
	value  func(inputs []float64) float64
	// speed is how much faster than their stamps the frames arrive. Defaults to 1.
	speed float64
	// breaks is the most changes of the stretch between two outputs, when set. A plot
	// draws no line over a change.
	breaks *int
	// reconnect closes the only stream at that millisecond, and opens it again.
	reconnect float64
	// behind is true when a sample arrives after a later output, so live gives its
	// value 1 ns after that output, and history at its own stamp.
	behind bool
	// live holds the first live outputs, for a case that expects exactly them and then
	// those of history.
	live []liveOutput
	// factor is the stride of the reduced reads and of the reduced stream. Defaults to
	// 7.
	factor int
	// count is the number of outputs, so a fault of the model shows too.
	count int
}

func timedSum(inputs []float64) (sum float64) {
	for _, v := range inputs {
		sum += v
	}
	return sum
}

// The frames reach the Core at the pace of a rig, as a live calculation waits for a
// quiet lead by the clock of the Core.
var _ = Describe("Check: the timing of a calculation of several inputs", func() {
	kilo := func(scale, start, stop float64, channels ...string) timedTask {
		return timedTask{
			channels: channels, step: 1, frame: 50, start: start, stop: stop,
			scale: scale,
		}
	}
	typed := func(channel string, scale float64, at ...float64) timedTask {
		return timedTask{channels: []string{channel}, at: at, scale: scale}
	}
	DescribeTable(
		"Should give the outputs of the rule, live and in history",
		func(ctx SpecContext, u timingCase) {
			var (
				c      = openUseCore(ctx)
				keys   = make([]channel.Keys, len(u.tasks))
				frames []timedFrame
				inputs = make([]timedInput, len(u.inputs))
				breaks int
			)
			for i, t := range u.tasks {
				keys[i] = c.stored(ctx, t.channels[0], telem.Float64T)
				for _, name := range t.channels[1:] {
					keys[i] = append(keys[i], c.stored(ctx, name, telem.Float64T)...)
				}
				sent := t.frames(i)
				frames = append(frames, sent...)
				for n, task := range u.inputs {
					if task != i {
						continue
					}
					inputs[n].clock = i
					for _, f := range sent {
						inputs[n].stamps = append(inputs[n].stamps, f.stamps...)
						inputs[n].values = append(inputs[n].values, f.values...)
					}
				}
			}
			slices.SortStableFunc(frames, func(a, b timedFrame) int {
				return cmp.Compare(a.at, b.at)
			})
			want := ruleOutputs(inputs, u.value)
			Expect(want).To(HaveLen(u.count), "the model")

			if u.chain != "" {
				c.calculation(ctx, "inner", u.chain)
			}
			output := c.calculation(ctx, "use_out", u.expression)
			if u.factor == 0 {
				u.factor = 7
			}
			s := c.stream(ctx, output)
			// The stream of a reconnect is alone, so the calculation starts again.
			var reduced useStream
			if u.reconnect == 0 {
				reduced = c.reducedStream(ctx, output, u.factor)
			}
			writers := make([]*framer.Writer, len(u.tasks))
			for i := range writers {
				if u.tasks[i].sessions {
					continue
				}
				writers[i] = c.openWriter(
					ctx,
					u.tasks[i].channels[0],
					0,
					keys[i],
				)
			}
			if u.speed == 0 {
				u.speed = 1
			}
			var (
				firsts    = make(channel.Keys, len(keys))
				reached   = make([]map[telem.TimeStamp]timedArrival, len(keys))
				allRead   = make(chan struct{})
				numInputs int
				// twice holds each input sample that the stream gave again.
				twice []telem.TimeStamp
				// delivered holds each frame that the stream gave. The next frame waits
				// for it, so two writers cannot change their order on a slow host.
				delivered = make(chan timedDelivery, 2*len(frames))
			)
			for i := range keys {
				firsts[i], reached[i] = keys[i][0], make(
					map[telem.TimeStamp]timedArrival,
				)
			}
			awaitStep := func() {}
			if slices.ContainsFunc(frames, func(f timedFrame) bool {
				return f.stamps[0] < frames[0].stamps[0]
			}) {
				awaitStep = c.echo(ctx, u.tasks[frames[0].task].channels[0])
			}
			sources, began := c.streamKeys(ctx, firsts), time.Now()
			go func() {
				defer close(allRead)
				for res := range sources.responses {
					arrival := timedArrival{
						order: numInputs,
						at:    float64(time.Since(began)) / float64(time.Millisecond),
					}
					numInputs++
					for i, key := range firsts {
						for _, d := range res.Frame.Get(key).Series {
							times := res.Frame.Get(channel.Key(d.Clock))
							for _, t := range times.Series {
								stamps := t.Unmarshal[telem.TimeStamp]()
								for _, stamp := range stamps {
									if _, ok := reached[i][stamp]; ok {
										twice = append(twice, stamp)
									}
									reached[i][stamp] = arrival
								}
								if len(stamps) == 0 {
									continue
								}
								select {
								case delivered <- timedDelivery{i, stamps[len(stamps)-1]}:
								default:
								}
							}
						}
					}
				}
			}()
			// allSent closes once the sender ends. sent then holds when it wrote each
			// sample.
			allSent, sent := make(chan struct{}), make(map[float64]time.Duration)
			go func() {
				defer close(allSent)
				defer GinkgoRecover()
				for n, f := range frames {
					time.Sleep(time.Until(began.Add(
						time.Duration(f.at / u.speed * float64(time.Millisecond)),
					)))
					stamps := make([]telem.TimeStamp, len(f.stamps))
					for k, ms := range f.stamps {
						stamps[k] = useStamp(ms / 1000)
						sent[seconds(ms)] = time.Since(began)
					}
					series := []telem.Series{telem.NewSeries(stamps)}
					for range keys[f.task] {
						series = append(series, telem.NewSeries(f.values))
					}
					w := writers[f.task]
					if w == nil {
						w = c.openWriter(
							ctx,
							u.tasks[f.task].channels[0],
							f.stamps[0]/1000,
							keys[f.task],
						)
					}
					Expect(w.Write(framed(w, series, keys[f.task]))).To(BeTrue())
					Eventually(delivered).WithTimeout(10 * time.Second).
						WithPolling(20 * time.Microsecond).
						Should(Receive(Equal(
							timedDelivery{f.task, stamps[len(stamps)-1]},
						)))
					if n == 0 {
						awaitStep()
					}
					if u.tasks[f.task].sessions {
						Expect(w.Close()).To(Succeed())
					}
				}
			}()
			var (
				got     []useOutput
				kept    []useOutput
				numbers []telem.Alignment
				arrived []time.Duration
				// before counts the outputs before the reconnect.
				before  int
				reopens <-chan time.Time
			)
			if u.reconnect > 0 {
				reopens = time.After(time.Until(began.Add(
					time.Duration(u.reconnect) * time.Millisecond,
				)))
			}
			var (
				sending <-chan struct{} = allSent
				end     <-chan time.Time
			)
			for open := true; open; {
				select {
				case <-sending:
					sending, end = nil, time.After(4*time.Second)
				case res := <-s.responses:
					expectRanges(res.Frame, output)
					got = outputsOf(res.Frame, output, got)
					numbers = numbersOf(res.Frame, output, numbers)
					for len(arrived) < len(got) {
						arrived = append(arrived, time.Since(began))
					}
				case res := <-reduced.responses:
					kept = outputsOf(res.Frame, output, kept)
				case <-reopens:
					s.close()
					before = len(got)
					s = c.stream(ctx, output)
				case <-end:
					open = false
				}
			}
			for _, w := range writers {
				if w != nil {
					Expect(w.Close()).To(Succeed())
				}
			}
			s.close()
			sources.close()
			Eventually(allRead).Should(BeClosed())
			Expect(twice).To(BeEmpty(), "the input samples that arrived twice")
			for n := range inputs {
				in := &inputs[n]
				for _, ms := range in.stamps {
					arrival, ok := reached[in.clock][useStamp(ms/1000)]
					Expect(ok).To(BeTrue(), "no input frame with %v ms", ms)
					in.arrivals = append(in.arrivals, arrival)
				}
			}
			live := liveRule{timingCase: u, inputs: inputs, want: want}
			if u.reconnect > 0 {
				// History fills the outputs from between the two streams.
				Expect(before).To(BeNumerically(">", 0))
				Expect(len(got)).To(BeNumerically(">", before))
				live.expect(got[:before], false, true)
				live.expect(got[before:], true, false)
				Expect(got[before].stamp).To(
					BeNumerically("<=", seconds(u.reconnect+500)),
				)
			} else {
				reduced.close()
				if u.live == nil {
					live.expect(got, false, false)
				}
				Expect(firstDifference(kept, everyNth(got, u.factor))).
					To(BeEmpty(), "live with a stride")
			}
			stored := c.history(ctx, output, 0, want[len(want)-1].stamp)
			Expect(firstDifference(stored, want)).To(BeEmpty(), "history")
			c.expectPagesBack(ctx, output, 0, want)
			inHistory := c.storedNumbers(ctx, output)
			Expect(inHistory).To(HaveLen(len(want)))
			if len(want) <= 20 {
				AddReportEntry(
					"the outputs and their numbers",
					fmt.Sprint(want, inHistory),
				)
			}
			Expect(live.repeated(got, numbers)).To(BeEmpty(), live.describe(got))
			if u.live != nil {
				live.expectExact(got, numbers, inHistory)
			}
			replayed := live.replay()
			for i, o := range got {
				if u.behind || u.live != nil {
					break
				}
				var (
					n         = live.at(o.stamp)
					early, ok = replayed[useStamp(o.stamp)]
					allowed   []telem.Alignment
				)
				if n >= 0 {
					allowed = append(allowed, inHistory[n])
				}
				if ok {
					// No input leads yet, so the number counts the samples of all.
					allowed = append(allowed, inHistory[0]+telem.Alignment(
						early.samples-live.samplesTo(want[0].stamp),
					))
				}
				Expect(allowed).To(
					ContainElement(numbers[i]),
					"the number at %.9f s, %s", o.stamp, live.describe(got),
				)
			}
			for i, n := range numbers {
				if i > 0 && n.DomainIndex() != numbers[i-1].DomainIndex() {
					breaks++
				}
			}
			if u.breaks != nil {
				Expect(breaks).To(BeNumerically("<=", *u.breaks))
			}
			// The longest wait for a quiet lead is 1.5 s.
			for i, o := range got {
				if live.at(o.stamp) < 0 {
					continue
				}
				Expect(arrived[i]-sent[o.stamp]).To(
					BeNumerically("<", 2*time.Second), "the output at %v s", o.stamp,
				)
			}
			Expect(firstDifference(
				c.reducedHistory(ctx, output, telem.Reduction{
					Variant: telem.StrideReduction{Factor: uint32(u.factor)},
				}),
				everyNth(want, u.factor),
			)).To(BeEmpty(), "history with a stride")
			for _, aggregation := range []telem.Aggregation{
				telem.AggregationMinMax, telem.AggregationAverage,
			} {
				limit := min(20, max(2, len(want)/2))
				expectCover(c.reducedHistory(ctx, output, telem.Reduction{
					Variant: telem.LimitReduction{
						Aggregation: aggregation, PointLimit: uint32(limit),
					},
				}), want, limit, aggregation)
			}
		},
		Entry("two channels of one task at 1 kHz", SpecTimeout(time.Minute), timingCase{
			tasks:      []timedTask{kilo(1, 0, 5000, "a", "b")},
			expression: "a - b * 3", inputs: []int{0, 0}, count: 5000,
			value: func(in []float64) float64 { return in[0] - 3*in[1] },
		}),
		Entry("two channels of one task at 1 Hz", SpecTimeout(time.Minute), timingCase{
			tasks: []timedTask{{
				channels: []string{"a", "b"}, step: 1000, frame: 1000, stop: 8000,
				scale: 1,
			}},
			expression: "a - b * 3", inputs: []int{0, 0}, count: 8,
			value: func(in []float64) float64 { return in[0] - 3*in[1] },
		}),
		Entry("two tasks at 1 kHz", SpecTimeout(time.Minute), timingCase{
			tasks: []timedTask{
				kilo(1, 0, 5000, "a"),
				kilo(10_000, 0.4, 5000, "b"),
			},
			expression: "a + b",
			inputs:     []int{0, 1},
			value:      timedSum,
			count:      5002,
		}),
		Entry("two tasks at 1 kHz with a frame that arrives 700 ms late",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					{
						channels: []string{"a"}, step: 1, frame: 50, stop: 6000,
						scale: 1, late: map[int]float64{40: 700},
					},
					{
						channels: []string{"b"}, step: 1, frame: 50, start: 0.4,
						stop: 6000, scale: 10_000, late: map[int]float64{80: 700},
					},
				},
				expression: "a + b", inputs: []int{0, 1}, value: timedSum, count: 6002,
			}),
		Entry("the first of two tasks dies", SpecTimeout(time.Minute), timingCase{
			tasks: []timedTask{
				kilo(1, 0, 2000, "a"),
				kilo(10_000, 0.4, 5000, "b"),
			},
			expression: "a + b",
			inputs:     []int{0, 1},
			value:      timedSum,
			count:      5002,
		}),
		Entry("a stream that reconnects while the lead changes",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					kilo(1, 0, 2000, "a"), kilo(10_000, 0.4, 6000, "b"),
				},
				expression: "a + b", inputs: []int{0, 1}, value: timedSum, count: 6002,
				reconnect: 2700,
			}),
		Entry("an e-stop 1 s after its task dies", SpecTimeout(time.Minute), timingCase{
			tasks: []timedTask{
				kilo(1, 0, 2000, "a"), typed("estop", 1e6, 100, 3000),
			},
			expression: "a + estop", inputs: []int{0, 1}, value: timedSum, count: 1901,
		}),
		Entry("an e-stop 1 s after two tasks die together", SpecTimeout(time.Minute),
			timingCase{
				tasks: []timedTask{
					kilo(1, 0, 2000, "a"), kilo(10_000, 0.4, 2000, "b"),
					typed("estop", 1e9, 100, 3000),
				},
				expression: "a + b + estop", inputs: []int{0, 1, 2},
				value: timedSum, count: 1902,
			}),
		Entry("a setpoint and an offset, of which only the offset moves",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					typed("setpoint", 1, 100),
					typed("offset", 1000, 200, 1500, 4000, 4300),
				},
				expression: "setpoint + offset", inputs: []int{0, 1},
				value: timedSum, count: 4,
			}),
		Entry("a calculation of a calculation and one of its inputs",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					kilo(1, 0, 5000, "a"), typed("offset", 1e6, 100, 1500, 3700),
				},
				chain: "a + offset", expression: "inner - a", inputs: []int{0, 1},
				value: func(in []float64) float64 { return in[1] }, count: 4900,
			}),
		Entry("a setpoint and an offset, each value typed in a session of its own",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					{
						channels: []string{
							"setpoint",
						},
						at:       everyMillis(10_000, 1000, 8),
						scale:    1,
						sessions: true,
					},
					{
						channels: []string{"offset"}, at: everyMillis(10_000, 6000, 8),
						scale: 1000, sessions: true,
					},
				},
				expression: "setpoint + offset", inputs: []int{0, 1},
				value: timedSum, count: 15, speed: 20, breaks: new(2),
			}),
		Entry("a setpoint and an offset, two values each, that nothing follows",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					{
						channels: []string{"setpoint"}, at: []float64{100, 6100},
						scale: 1, sessions: true,
					},
					{
						channels: []string{"offset"}, at: []float64{3100, 9100},
						scale: 1000, sessions: true,
					},
				},
				expression: "setpoint + offset", inputs: []int{0, 1},
				value: timedSum, count: 3,
			}),
		Entry(
			"a chain at 1 Hz with a stride of 2",
			SpecTimeout(time.Minute),
			timingCase{
				tasks: []timedTask{
					{
						channels: []string{"p"}, step: 1000, frame: 1000, start: 200,
						stop: 12_000, scale: 1,
					},
					typed("offset", 1000, 100, 5700),
				},
				chain:      "p + offset",
				expression: "inner - p",
				behind:     true,
				inputs:     []int{0, 1},
				value:      func(in []float64) float64 { return in[1] },
				count:      13,
				factor:     2,
			},
		),
		// The numbers go back to the stretch of the first lead when it leads again.
		Entry("two tasks at 50 Hz, of which the first stops for 2 s and comes back",
			SpecTimeout(time.Minute), timingCase{
				tasks: []timedTask{
					typed("a", 1, slices.Concat(
						everyMillis(20, 0, 75), everyMillis(20, 3500, 75),
					)...),
					typed("b", 1000, everyMillis(20, 7, 250)...),
				},
				expression: "a + b", inputs: []int{0, 1}, value: timedSum, count: 253,
			}),
		// Each a below arrives after a later stamp of b, while no input leads.
		Entry("two tasks at 50 Hz, of which the first sample of one is late",
			SpecTimeout(time.Minute), lateStart(map[int]float64{0: 15})),
		Entry("two tasks at 50 Hz, of which the second sample of one is late",
			SpecTimeout(time.Minute), lateStart(map[int]float64{1: 15})),
		Entry("two tasks at 50 Hz, of which two samples of one are late",
			SpecTimeout(time.Minute), lateStart(map[int]float64{0: 35})),
		// Below, b leads from its sample at 47 ms on, and the a of 40 ms arrives later.
		// It counts 1 ns after the last b. Once the next a arrives, a leads there with
		// no sample of its own, so there is no output.
		Entry("two tasks at 50 Hz, of which sample 3 of one is late",
			SpecTimeout(time.Minute), lateThird(
				10, liveOutput{useOutput{0.047, 3002}, 51, 2 - 49},
			)),
		Entry("two tasks at 50 Hz, of which samples 3 and 4 of one are late",
			SpecTimeout(time.Minute), lateThird(
				30,
				liveOutput{useOutput{0.047, 3002}, 51, 2 - 49},
				liveOutput{useOutput{0.067, 4002}, 51, 3 - 49},
			)),
		Entry("two valves, of which each moves alone", SpecTimeout(time.Minute),
			timingCase{
				tasks: []timedTask{
					typed("valve_a", 1, 100, 2600, 2900),
					typed("valve_b", 1000, 200, 700, 4500),
				},
				expression: "valve_a + valve_b", inputs: []int{0, 1},
				value: timedSum, count: 5,
			}),
		Entry("three tasks at 10 Hz, of which the first dies", SpecTimeout(time.Minute),
			timingCase{
				tasks: []timedTask{
					{
						channels: []string{"a"},
						step:     100,
						frame:    100,
						stop:     2000,
						scale:    1,
					},
					{
						channels: []string{"b"}, step: 100, frame: 100, start: 30,
						stop: 6000, scale: 1000,
					},
					{
						channels: []string{"d"}, step: 100, frame: 100, start: 60,
						stop: 6000, scale: 1e6,
					},
				},
				expression: "a + b + d", inputs: []int{0, 1, 2}, value: timedSum,
				count: 64,
			}),
	)
})

// lateStart returns a case of two tasks at 50 Hz, where the frames of the first task
// come as late as late tells.
func lateStart(late map[int]float64) timingCase {
	return timingCase{
		tasks: []timedTask{
			{
				channels: []string{"a"}, step: 20, frame: 20, stop: 1000, scale: 1,
				late: late,
			},
			{
				channels: []string{"b"}, step: 20, frame: 20, start: 7, stop: 1000,
				scale: 1000,
			},
		},
		expression: "a + b", inputs: []int{0, 1}, value: timedSum, count: 52,
	}
}

// lateThird returns a case of lateStart where the third frame of a is late by that many
// milliseconds. live holds the live outputs after the one at 27 ms. No input leads up
// to there, so each number counts the samples of both. In history, b leads only at the
// last output, which is its sample 49, counted from 0.
func lateThird(late float64, live ...liveOutput) timingCase {
	u := lateStart(map[int]float64{2: late})
	u.live = append([]liveOutput{
		{useOutput{0.007, 1001}, 0, 0},
		{useOutput{0.02, 1002}, 0, 1},
		{useOutput{0.027, 2002}, 0, 2},
	}, live...)
	return u
}

var _ = Describe("Check: the live output of a sample that arrives late", func() {
	// Input a has the samples 1, 2, 3 at 0, 20, 40 ms, and b has 1000, 2000, 3000 at 7,
	// 27, 47 ms. The arrays hold the numbers of the frames that brought them.
	DescribeTable("Should allow only what the order of arrival gives",
		func(a, b [3]int, allowed bool, got ...useOutput) {
			input := func(start, scale float64, orders [3]int) timedInput {
				in := timedInput{clock: int(start)}
				for k, order := range orders {
					in.stamps = append(in.stamps, start+20*float64(k))
					in.values = append(in.values, scale*float64(k+1))
					in.arrivals = append(in.arrivals, timedArrival{order: order})
				}
				return in
			}
			l := liveRule{
				value:  timedSum,
				inputs: []timedInput{input(0, 1, a), input(7, 1000, b)},
			}
			_, ok := l.lateAt(l.replay(), got, len(got)-1)
			Expect(ok).To(Equal(allowed), l.describe(got))
		},
		Entry("the first sample after b", [3]int{1, 2, 4}, [3]int{0, 3, 5}, true,
			useOutput{0.007000001, 1001}),
		Entry("the first sample after b, with an output at the stamp of b",
			[3]int{1, 2, 4}, [3]int{0, 3, 5}, false,
			useOutput{0.007, 1001}, useOutput{0.007000001, 1001}),
		Entry("the first sample after b, with b twice",
			[3]int{1, 2, 4}, [3]int{0, 3, 5}, false,
			useOutput{0.007000001, 1001}, useOutput{0.007000002, 1001}),
		Entry("the first sample after b, with another value",
			[3]int{1, 2, 4}, [3]int{0, 3, 5}, false, useOutput{0.007000001, 1002}),
		Entry("b twice, in order", [3]int{0, 2, 4}, [3]int{1, 3, 5}, false,
			useOutput{0.007, 1001}, useOutput{0.007000001, 1001}),
		Entry("the first sample in the frame of b", [3]int{0, 2, 4}, [3]int{0, 3, 5},
			false, useOutput{0.007000001, 1001}),
		Entry("the first sample after two of b, 1 ns after the first",
			[3]int{2, 3, 4}, [3]int{0, 1, 5}, false, useOutput{0.007000001, 1001}),
		Entry("the first sample after two of b, 1 ns after the second",
			[3]int{2, 3, 4}, [3]int{0, 1, 5}, true, useOutput{0.027000001, 2001}),
		Entry("the second sample too", [3]int{2, 3, 4}, [3]int{0, 1, 5}, true,
			useOutput{0.027000001, 2001}, useOutput{0.027000002, 2002}),
		Entry("the second sample alone", [3]int{0, 3, 4}, [3]int{1, 2, 5}, true,
			useOutput{0.007, 1001}, useOutput{0.027, 2001},
			useOutput{0.027000001, 2002}),
		Entry("b twice before the second sample", [3]int{0, 3, 4}, [3]int{1, 2, 5},
			false, useOutput{0.007, 1001}, useOutput{0.027, 2001},
			useOutput{0.027000001, 2001}),
		Entry("the second sample after three of b", [3]int{0, 4, 5}, [3]int{1, 2, 3},
			false, useOutput{0.047, 3001}, useOutput{0.047000001, 3002}),
		Entry("the third sample", [3]int{0, 2, 5}, [3]int{1, 3, 4}, false,
			useOutput{0.047, 3002}, useOutput{0.047000001, 3003}),
	)
})

// liveRule checks the live outputs of a case. A live calculation waits for no input
// that does not lead, so an output can hold a value that one frame later is not the
// newest at its stamp. It gives no output before each input has a sample.
type liveRule struct {
	timingCase
	inputs []timedInput
	want   []useOutput
}

// together is the most milliseconds after the first frame of the last input in which a
// calculation can load frames with it.
const together = 10

// at returns the index in want of the output at stamp, or -1.
func (l liveRule) at(stamp float64) int {
	n, ok := slices.BinarySearchFunc(l.want, stamp,
		func(w useOutput, stamp float64) int { return cmp.Compare(w.stamp, stamp) },
	)
	if !ok {
		return -1
	}
	return n
}

// arrival returns when the first sample at stamp reached the Core.
func (l liveRule) arrival(stamp float64) timedArrival {
	first := timedArrival{order: math.MaxInt, at: math.Inf(1)}
	for _, in := range l.inputs {
		for k, ms := range in.stamps {
			if seconds(ms) == stamp && in.arrivals[k].order < first.order {
				first = in.arrivals[k]
			}
		}
	}
	return first
}

// overtaken reports whether a sample with a later stamp arrived before the one at
// stamp.
func (l liveRule) overtaken(stamp float64) bool {
	arrival := l.arrival(stamp).order
	for _, in := range l.inputs {
		for k, ms := range in.stamps {
			if seconds(ms) > stamp && in.arrivals[k].order < arrival {
				return true
			}
		}
	}
	return false
}

// passed reports whether the sample at stamp arrived after the one of the next output.
// The live calculation had passed stamp by then, so while an input leads, the late
// sample of another gives its value to a later output and has none of its own.
func (l liveRule) passed(stamp, next float64) bool {
	return l.arrival(stamp).order > l.arrival(next).order
}

// late reports whether the sample at stamp came too late for an output of its own, when
// the next output is the one at next.
func (l liveRule) late(stamp, next float64) bool {
	return l.passed(stamp, next) || l.behind && l.overtaken(stamp)
}

// earlyOutput is an output that a live calculation gives before an input has 3 samples.
type earlyOutput struct {
	// after is the newest stamp that had arrived.
	after telem.TimeStamp
	value float64
	// samples is the number of samples that had arrived.
	samples int
	// late is true when the sample that gave the output was older than after.
	late bool
}

// replay returns the outputs that the first samples give, by stamp, when a calculation
// decides each frame before the next one arrives. No input leads before one has 3
// samples, so each sample gives an output once all inputs have one. One that arrives
// after a later stamp counts 1 ns after the last stamp decided. The replay ends at the
// first third sample, and where two samples have no order.
func (l liveRule) replay() map[telem.TimeStamp]earlyOutput {
	type sample struct {
		input, index, order int
		stamp               telem.TimeStamp
	}
	var samples []sample
	for i, in := range l.inputs {
		for k, ms := range in.stamps[:min(3, len(in.stamps))] {
			samples = append(samples, sample{
				input: i, index: k, order: in.arrivals[k].order,
				stamp: useStamp(ms / 1000),
			})
		}
	}
	slices.SortFunc(
		samples,
		func(a, b sample) int { return cmp.Compare(a.order, b.order) },
	)
	var (
		outputs = make(map[telem.TimeStamp]earlyOutput)
		values  = make([]float64, len(l.inputs))
		started = make([]bool, len(l.inputs))
		after   = telem.TimeStamp(math.MinInt64)
		decided = after
	)
	for n, s := range samples {
		if s.index == 2 || s.stamp == after ||
			n > 0 && samples[n-1].order == s.order ||
			n+1 < len(samples) && samples[n+1].order == s.order {
			break
		}
		late := s.stamp < after
		after, decided = max(after, s.stamp), max(s.stamp, decided+1)
		values[s.input], started[s.input] = l.inputs[s.input].values[s.index], true
		if !slices.Contains(started, false) {
			outputs[decided] = earlyOutput{
				after: after, value: l.value(values), samples: n + 1, late: late,
			}
		}
	}
	return outputs
}

// lateAt returns the output of replayed that got[i] is, and false when a sample that
// arrived late did not give it.
func (l liveRule) lateAt(
	replayed map[telem.TimeStamp]earlyOutput,
	got []useOutput,
	i int,
) (earlyOutput, bool) {
	at := useStamp(got[i].stamp)
	o, ok := replayed[at]
	_, follows := replayed[at-1]
	if !ok || !o.late || o.value != got[i].value ||
		follows != (i > 0 && useStamp(got[i-1].stamp) == at-1) {
		return earlyOutput{}, false
	}
	return o, true
}

// repeated returns the numbers that more than one output has, as when a calculation
// gets a frame twice. Where two inputs are on one clock, a late sample can repeat the
// number of the output 1 ns before it.
func (l liveRule) repeated(
	got []useOutput,
	numbers []telem.Alignment,
) (again []telem.Alignment) {
	oneClock := l.chain != "" || len(lo.UniqBy(l.inputs, func(in timedInput) int {
		return in.clock
	})) < len(l.inputs)
	seen := make(set.Set[telem.Alignment], len(numbers))
	for i, n := range numbers {
		if seen.Contains(n) && (!oneClock || numbers[i-1] != n ||
			useStamp(got[i].stamp) != useStamp(got[i-1].stamp)+1) {
			again = append(again, n)
		}
		seen.Add(n)
	}
	return again
}

// samplesTo returns the number of samples of all inputs up to stamp.
func (l liveRule) samplesTo(stamp float64) (n int) {
	for _, in := range l.inputs {
		n += lo.CountBy(
			in.stamps,
			func(ms float64) bool { return seconds(ms) <= stamp },
		)
	}
	return n
}

// describe returns the first outputs of got and the first arrivals of each input.
func (l liveRule) describe(got []useOutput) string {
	var b strings.Builder
	b.WriteString("the first outputs:")
	for _, o := range got[:min(5, len(got))] {
		fmt.Fprintf(&b, " %v at %.9f s,", o.value, o.stamp)
	}
	for i, in := range l.inputs {
		fmt.Fprintf(&b, " input %d:", i)
		for k, a := range in.arrivals[:min(5, len(in.arrivals))] {
			fmt.Fprintf(
				&b,
				" %v ms in frame %d at %.3f ms,",
				in.stamps[k],
				a.order,
				a.at,
			)
		}
	}
	return b.String()
}

// bounds returns the least and the most value of an output at stamp: each input holds a
// sample at or before stamp, and not one older than the newest that had arrived. An
// input also holds its samples up to known.
func (l liveRule) bounds(stamp, known float64) (least, most float64) {
	var (
		arrival = l.arrival(stamp).order
		held    = make([][2]float64, len(l.inputs))
	)
	for i, in := range l.inputs {
		low, high := 0, 0
		for k, ms := range in.stamps {
			at := seconds(ms)
			if at > stamp {
				break
			}
			high = k
			if in.arrivals[k].order <= arrival || at == stamp || at <= known {
				low = k
			}
		}
		held[i] = [2]float64{in.values[low], in.values[high]}
	}
	least, most = math.Inf(1), math.Inf(-1)
	values := make([]float64, len(held))
	for pick := range 1 << len(held) {
		for i, h := range held {
			values[i] = h[pick>>i&1]
		}
		v := l.value(values)
		least, most = min(least, v), max(most, v)
	}
	return least, most
}

// expect checks got, the outputs of one stream. resumed is true for a stream that opens
// while the inputs send, and cut for one that closes while they do.
func (l liveRule) expect(got []useOutput, resumed, cut bool) {
	GinkgoHelper()
	Expect(got).ToNot(BeEmpty())
	var ready float64
	for _, in := range l.inputs {
		ready = max(ready, in.arrivals[0].at)
	}
	// next is the index in want after the last output found, and stamp its stamp. A
	// calculation can load the samples of the first frames together, so an output there
	// can hold the value of a sample before it that has no output. known is the last
	// such stamp.
	next, stamp, known := 0, 0.0, math.Inf(-1)
	replayed := l.replay()
	for i, o := range got {
		if i > 0 {
			Expect(o.stamp).To(BeNumerically(">", got[i-1].stamp))
		}
		if late, ok := l.lateAt(replayed, got, i); ok && !resumed {
			next = max(next, l.at(useSeconds(late.after))+1)
			// The next late sample counts after this one.
			if _, more := replayed[useStamp(o.stamp)+1]; more && !cut {
				Expect(i+1).To(BeNumerically("<", len(got)), l.describe(got))
				Expect(useStamp(got[i+1].stamp)).To(
					Equal(useStamp(o.stamp)+1), l.describe(got),
				)
			}
			continue
		}
		n := l.at(o.stamp)
		if n < 0 {
			l.expectLateValue(got, i)
		} else {
			for _, w := range l.want[next:n] {
				first := !resumed && l.arrival(w.stamp).at <= ready+together
				switch {
				case first && i > 0:
					known = w.stamp
				case !first && (i > 0 || !resumed):
					l.expectLate(got, i, w.stamp)
				}
			}
			next, stamp = n+1, o.stamp
		}
		l.expectBounded(o, stamp, known)
	}
	if cut {
		return
	}
	for _, w := range l.want[next:] {
		Expect(l.behind && l.overtaken(w.stamp)).
			To(BeTrue(), "no output at %v s", w.stamp)
	}
	Expect(
		got[len(got)-1].value,
	).To(Equal(l.want[len(l.want)-1].value), "the last value")
}

// expectBounded checks that the value of o is in the bounds at stamp and known.
func (l liveRule) expectBounded(o useOutput, stamp, known float64) {
	GinkgoHelper()
	least, most := l.bounds(stamp, known)
	if o.value < least || o.value > most {
		Fail(fmt.Sprintf(
			"%v at %v s, which is not from %v to %v", o.value, o.stamp, least, most,
		))
	}
}

// expectLateValue checks output i of got, at a stamp with no output: a calculation that
// is behind sends the output of a late value just after the one before it.
func (l liveRule) expectLateValue(got []useOutput, i int) {
	GinkgoHelper()
	Expect(l.behind).To(
		BeTrue(), "an output at %.9f s, which has none, %s",
		got[i].stamp, l.describe(got[max(0, i-2):]),
	)
	Expect(i).To(BeNumerically(">", 0))
	Expect(useStamp(got[i].stamp)).To(
		Equal(useStamp(got[i-1].stamp)+1), "the output of a late value",
	)
}

// expectLate checks that the output at stamp, which got does not hold, was late for
// output i of got.
func (l liveRule) expectLate(got []useOutput, i int, stamp float64) {
	GinkgoHelper()
	o := got[i]
	if l.late(stamp, o.stamp) {
		return
	}
	Fail(fmt.Sprintf(
		"no output at %v s, arrived %+v: output %d is %v, arrived %+v, the first are %v",
		stamp,
		l.arrival(stamp),
		i,
		o,
		l.arrival(o.stamp),
		got[:min(5, len(got))],
	))
}

// expectExact expects got and numbers to be those of l.live, and then those of history
// after its last stamp, with none missing and no other.
func (l liveRule) expectExact(got []useOutput, numbers, inHistory []telem.Alignment) {
	GinkgoHelper()
	var (
		want        []useOutput
		wantNumbers []telem.Alignment
	)
	for _, o := range l.live {
		want = append(want, o.useOutput)
		wantNumbers = append(
			wantNumbers, inHistory[o.from]+telem.Alignment(o.steps),
		)
	}
	last := want[len(want)-1].stamp
	for n, o := range l.want {
		if o.stamp > last {
			want = append(want, o)
			wantNumbers = append(wantNumbers, inHistory[n])
		}
	}
	Expect(firstDifference(got, want)).To(BeEmpty(), l.describe(got))
	Expect(numbers).To(Equal(wantNumbers), l.describe(got))
}

// firstDifference describes the first output where got and want differ, or returns "".
func firstDifference(got, want []useOutput) string {
	for i := range max(len(got), len(want)) {
		if i < len(got) && i < len(want) && got[i] == want[i] {
			continue
		}
		return fmt.Sprintf(
			"output %d of %d, and %d wanted: got %v, want %v",
			i, len(got), len(want),
			got[min(i, len(got)):min(i+3, len(got))],
			want[min(i, len(want)):min(i+3, len(want))],
		)
	}
	return ""
}

// everyNth returns each factor-th of outputs, from the first.
func everyNth(outputs []useOutput, factor int) (kept []useOutput) {
	for i := 0; i < len(outputs); i += factor {
		kept = append(kept, outputs[i])
	}
	return kept
}

// reducedStream streams ch with a stride of factor.
func (c *useCore) reducedStream(
	ctx context.Context,
	ch channel.Channel,
	factor int,
) useStream {
	GinkgoHelper()
	s := MustSucceed(c.svc.NewStreamer(ctx, framer.StreamerConfig{
		Keys: useRequest(ch), SendOpenAck: true, DownsampleFactor: uint32(factor),
	}))
	sCtx, cancel := signal.Isolated()
	inlet, outlet := confluencetestutil.Attach[
		framer.StreamerRequest,
		framer.StreamerResponse,
	](s)
	s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	Eventually(outlet.Outlet()).Should(Receive())
	return useStream{responses: outlet.Outlet(), close: func() {
		inlet.Close()
		for range outlet.Outlet() {
		}
		cancel()
	}}
}

func (c *useCore) reducedHistory(
	ctx context.Context,
	ch channel.Channel,
	reduction telem.Reduction,
) (outputs []useOutput) {
	GinkgoHelper()
	it := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
		Keys: useRequest(ch), Bounds: telem.TimeRangeMax, Reduction: reduction,
	}))
	for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; {
		outputs = outputsOf(it.Value(), ch, outputs)
		ok = it.Next(framer.IteratorAutoSpan)
	}
	Expect(it.Error()).To(Succeed())
	Expect(it.Close()).To(Succeed())
	return outputs
}

// expectCover asserts that got, which a limit of points reduced from want, has a sample
// near each output of want, and no value that want does not span.
func expectCover(got, want []useOutput, limit int, aggregation telem.Aggregation) {
	GinkgoHelper()
	Expect(got).ToNot(BeEmpty())
	Expect(len(got)).To(BeNumerically("<=", len(want)))
	least, most := math.Inf(1), math.Inf(-1)
	for _, o := range want {
		least, most = min(least, o.value), max(most, o.value)
	}
	// The mean of equal samples can differ from them by rounding.
	rounding := 1e-12 * max(math.Abs(least), math.Abs(most))
	least, most = least-rounding, most+rounding
	// A group of samples gives one or two points, so 4 groups are a clear hole.
	var (
		hole = 4 * (len(want) + limit - 1) / limit
		last int
	)
	for i, o := range got {
		Expect(o.value).To(And(
			BeNumerically(">=", least), BeNumerically("<=", most),
		))
		if i > 0 {
			// A group of one sample gives its minimum and its maximum at one stamp.
			order := ">"
			if aggregation == telem.AggregationMinMax {
				order = ">="
			}
			Expect(o.stamp).To(BeNumerically(order, got[i-1].stamp))
		}
		next, _ := slices.BinarySearchFunc(want, o.stamp,
			func(w useOutput, stamp float64) int { return cmp.Compare(w.stamp, stamp) },
		)
		Expect(next-last).To(BeNumerically("<=", hole), "outputs before %v s", o.stamp)
		last = next
	}
	Expect(len(want)-last).To(BeNumerically("<=", hole), "outputs at the end")
}

// expectRanges asserts that the time range of each series of ch in fr spans its own
// samples only.
func expectRanges(fr framer.Frame, ch channel.Channel) {
	GinkgoHelper()
	outputs := outputsOf(fr, ch, nil)
	for _, d := range fr.Get(ch.Key()).Series {
		if d.Len() == 0 {
			continue
		}
		own := outputs[:d.Len()]
		outputs = outputs[d.Len():]
		Expect(d.TimeRange).To(Equal(telem.TimeRange{
			Start: useStamp(own[0].stamp),
			End:   useStamp(own[len(own)-1].stamp) + 1,
		}))
	}
}

// everyMillis returns n stamps in milliseconds from from, step apart.
func everyMillis(step, from float64, n int) []float64 {
	stamps := make([]float64, n)
	for i := range stamps {
		stamps[i] = from + float64(i)*step
	}
	return stamps
}

// numbersOf appends the number of each sample of ch in fr to numbers.
func numbersOf(
	fr framer.Frame,
	ch channel.Channel,
	numbers []telem.Alignment,
) []telem.Alignment {
	for _, d := range fr.Get(ch.Key()).Series {
		for i := range d.Len() {
			numbers = append(numbers, d.Alignment.AddSamples(uint32(i)))
		}
	}
	return numbers
}

// storedNumbers returns the number of each sample of a history read of ch.
func (c *useCore) storedNumbers(
	ctx context.Context,
	ch channel.Channel,
) []telem.Alignment {
	GinkgoHelper()
	it := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
		Keys: useRequest(ch), Bounds: telem.TimeRangeMax,
	}))
	var numbers []telem.Alignment
	for ok := it.SeekFirst() && it.Next(framer.IteratorAutoSpan); ok; {
		expectRanges(it.Value(), ch)
		numbers = numbersOf(it.Value(), ch, numbers)
		ok = it.Next(framer.IteratorAutoSpan)
	}
	Expect(it.Error()).To(Succeed())
	Expect(it.Close()).To(Succeed())
	return numbers
}

// expectPagesBack asserts that a read back of ch from the last of want gives want, the
// outputs from the second from on, in pages of the chunk size of the read.
func (c *useCore) expectPagesBack(
	ctx context.Context,
	ch channel.Channel,
	from float64,
	want []useOutput,
) {
	GinkgoHelper()
	bounds := telem.TimeRange{
		Start: useStamp(from),
		End:   useStamp(want[len(want)-1].stamp) + 1,
	}
	for _, page := range []int{1, 10, len(want)/10 + 1} {
		iter := MustSucceed(c.svc.OpenIterator(ctx, framer.IteratorConfig{
			Keys: useRequest(ch), Bounds: bounds, ChunkSize: int64(page),
		}))
		// A small page takes many steps, so only the largest one reads all of want.
		pages, left := 3, want
		if page > len(want)/10 {
			pages = len(want)
		}
		Expect(iter.SeekLast()).To(BeTrue())
		for i := 0; i < pages && len(left) > 0; i++ {
			Expect(iter.Prev(framer.IteratorAutoSpan)).
				To(BeTrue(), "page %d of %d outputs", i, page)
			cut := max(0, len(left)-page)
			Expect(firstDifference(outputsOf(iter.Value(), ch, nil), left[cut:])).
				To(BeEmpty(), "page %d of %d outputs", i, page)
			left = left[:cut]
		}
		if len(left) == 0 {
			Expect(iter.Prev(framer.IteratorAutoSpan)).
				To(BeFalse(), "after the first output")
		}
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	}
}
