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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// timedInput is one input as the timing rule reads it: its clock and its samples, with
// stamps in milliseconds.
type timedInput struct {
	clock  int
	stamps []float64
	values []float64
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
// Of those, the first that no other beats by more than 1.4 times leads. None leads
// when all inputs are on one clock.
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
					keys[i] = append(keys[i], c.beside(ctx, keys[i][0], name))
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
			began := time.Now()
			go func() {
				defer GinkgoRecover()
				for _, f := range frames {
					time.Sleep(time.Until(began.Add(
						time.Duration(f.at / u.speed * float64(time.Millisecond)),
					)))
					stamps := make([]telem.TimeStamp, len(f.stamps))
					for k, ms := range f.stamps {
						stamps[k] = useStamp(ms / 1000)
					}
					series := []telem.Series{telem.NewSeries(stamps)}
					for range keys[f.task][1:] {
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
					Expect(w.Write(frame.NewMulti(keys[f.task], series))).To(BeTrue())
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
			end := time.After(time.Until(began.Add(
				time.Duration(
					frames[len(frames)-1].at/u.speed*float64(time.Millisecond),
				) + 4*time.Second,
			)))
			for open := true; open; {
				select {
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
			// History fills the outputs from between the two streams of a reconnect.
			after := len(want)
			if u.reconnect > 0 {
				after -= len(got) - before
				Expect(before).To(BeNumerically(">", 0))
				Expect(after).To(And(
					BeNumerically(">=", before), BeNumerically("<", len(want)),
				))
				Expect(firstDifference(got[:before], want[:before])).
					To(BeEmpty(), "before the reconnect")
				Expect(firstDifference(got[before:], want[after:])).
					To(BeEmpty(), "after the reconnect")
			} else {
				reduced.close()
				Expect(firstDifference(got, want)).To(BeEmpty(), "live")
				Expect(firstDifference(kept, everyNth(want, u.factor))).
					To(BeEmpty(), "live with a stride")
				before = len(got)
			}
			stored := c.history(ctx, output, 0, want[len(want)-1].stamp)
			Expect(firstDifference(stored, want)).To(BeEmpty(), "history")
			c.expectPagesBack(ctx, output, 0, want)
			inHistory := c.storedNumbers(ctx, output)
			Expect(slices.Equal(
				numbers,
				slices.Concat(inHistory[:before], inHistory[after:]),
			)).To(BeTrue(), "the numbers live and in history")
			for i, n := range numbers {
				if i > 0 && n.DomainIndex() != numbers[i-1].DomainIndex() {
					breaks++
				}
			}
			if u.breaks != nil {
				Expect(breaks).To(BeNumerically("<=", *u.breaks))
			}
			// The longest wait for a quiet lead is 1.5 s.
			sent := make(map[float64]time.Duration)
			for _, f := range frames {
				for _, ms := range f.stamps {
					at := time.Duration(f.at / u.speed * float64(time.Millisecond))
					sent[seconds(ms)] = max(sent[seconds(ms)], at)
				}
			}
			for i, o := range got {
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
				}), want, limit)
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
				inputs:     []int{0, 1},
				value:      func(in []float64) float64 { return in[1] },
				count:      13,
				factor:     2,
			},
		),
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

// beside creates a channel on the clock of index, and returns its key.
func (c *useCore) beside(
	ctx context.Context,
	index channel.Key,
	name string,
) channel.Key {
	GinkgoHelper()
	ch := channel.Channel{
		Name: name, DataType: telem.Float64T, LocalIndex: index.LocalKey(),
	}
	Expect(c.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.cfg.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch.Key()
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
func expectCover(got, want []useOutput, limit int) {
	GinkgoHelper()
	Expect(got).ToNot(BeEmpty())
	Expect(len(got)).To(BeNumerically("<=", len(want)))
	least, most := math.Inf(1), math.Inf(-1)
	for _, o := range want {
		least, most = min(least, o.value), max(most, o.value)
	}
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
			Expect(o.stamp).To(BeNumerically(">", got[i-1].stamp))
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
