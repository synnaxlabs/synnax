// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// ruleFrame is a frame of one input that reaches the join at the millisecond at.
type ruleFrame struct {
	at     int64
	input  int
	stamps []int64
}

// ruleOutput is an output at stamp, with the sample of each input that it holds. The
// join gave it at the time at.
type ruleOutput struct {
	at, stamp telem.TimeStamp
	samples   string
}

const ruleMilli = telem.TimeStamp(telem.Millisecond)

// ruleSample is a sample that has arrived. index is its place among all samples that
// its input sent.
type ruleSample struct {
	stamp telem.TimeStamp
	index int
}

// ruleModel gives the outputs of a live join with no primary, from the words of the
// rule. It decides each stamp once, in the order of the stamps, on the samples that
// have arrived. It looks at all samples again for each stamp.
type ruleModel struct {
	samples [][]ruleSample
	// counts is how many samples each input has sent, and next the first sample that no
	// decided stamp has counted.
	counts, next []int
	arrivals     [][]telem.TimeStamp
	// paused is the time after the last frame of each input that does not count toward
	// its stop, or 0.
	paused   []telem.TimeStamp
	oneClock bool
	decided  telem.TimeStamp
	outputs  []ruleOutput
}

func newRuleModel(inputs int, oneClock bool) *ruleModel {
	return &ruleModel{
		samples:  make([][]ruleSample, inputs),
		counts:   make([]int, inputs),
		next:     make([]int, inputs),
		arrivals: make([][]telem.TimeStamp, inputs),
		paused:   make([]telem.TimeStamp, inputs),
		oneClock: oneClock,
		decided:  -1,
	}
}

// usual returns the middle of the last 16 gaps between stamps, at least 2. Of two
// middles, it returns the mean, or the lower one.
func usual(stamps []telem.TimeStamp, lower bool) (telem.TimeSpan, bool) {
	var gaps []telem.TimeSpan
	for i := max(1, len(stamps)-16); i < len(stamps); i++ {
		gaps = append(gaps, telem.TimeSpan(stamps[i]-stamps[i-1]))
	}
	n := len(gaps)
	if n < 2 {
		return 0, false
	}
	slices.Sort(gaps)
	low, high := gaps[(n-1)/2], gaps[n/2]
	if lower {
		return low, true
	}
	return low + (high-low)/2, true
}

// stops returns when input i has stopped if it sends no other frame.
func (m *ruleModel) stops(i int) telem.TimeStamp {
	arrivals := m.arrivals[i]
	limit := 1500 * telem.Millisecond
	if gap, ok := usual(arrivals, true); ok {
		limit = max(limit, 3*gap)
	}
	return arrivals[len(arrivals)-1] + m.paused[i] + telem.TimeStamp(limit)
}

// fast returns true when input i is fast on all of its samples.
func (m *ruleModel) fast(i int) bool {
	stamps := make([]telem.TimeStamp, len(m.samples[i]))
	for k, s := range m.samples[i] {
		stamps[k] = s.stamp
	}
	median, ok := usual(stamps, false)
	return ok && median <= 750*telem.Millisecond
}

// resume ends a pause when a frame of input i arrives at now: the first time after the
// last frame of an input in which every fast input was quiet past its own limit does
// not count toward its stop.
func (m *ruleModel) resume(i int, now telem.TimeStamp) {
	if !m.fast(i) {
		return
	}
	var (
		from telem.TimeStamp
		fast []int
	)
	for k, arrivals := range m.arrivals {
		if len(arrivals) == 0 || !m.fast(k) {
			continue
		}
		if now <= m.stops(k) {
			return
		}
		from = max(from, arrivals[len(arrivals)-1])
		fast = append(fast, k)
	}
	for _, k := range fast {
		if m.paused[k] == 0 && from <= m.stops(k) {
			m.paused[k] = now - from
		}
	}
}

// leader returns the first input that no other one beats by more than 1.4 times, or -1.
// medians holds the median of each input that runs, and 0 for each other one.
func leader(medians []telem.TimeSpan) int {
	least := telem.TimeSpanMax
	for _, m := range medians {
		if m > 0 {
			least = min(least, m)
		}
	}
	for i, m := range medians {
		if m > 0 && 5*m <= 7*least {
			return i
		}
	}
	return -1
}

// ruleInput is what the rule knows of one input at a stamp.
type ruleInput struct {
	// held is the last sample at or before the stamp. next is the position after it, or
	// 0 when there is none, and own is true when it lies at the stamp.
	held string
	next int
	own  bool
	// median is the median of the input when it runs at the stamp, and could the one
	// that it has if it sends again in time. Each is 0 when it does not.
	median, could telem.TimeSpan
}

// inputAt returns what the rule knows of input i at stamp when the time is now.
func (m *ruleModel) inputAt(i int, stamp, now telem.TimeStamp) (in ruleInput) {
	samples := m.samples[i]
	for in.next < len(samples) && samples[in.next].stamp <= stamp {
		in.next++
	}
	if in.next == 0 {
		return in
	}
	last := samples[in.next-1]
	in.held, in.own = strconv.Itoa(last.index), last.stamp == stamp
	stamps := make([]telem.TimeStamp, in.next)
	for k := range stamps {
		stamps[k] = samples[k].stamp
	}
	median, ok := usual(stamps, false)
	if !ok || median > 750*telem.Millisecond {
		return in
	}
	// A median of 0 is that of repeated stamps.
	median = max(median, 1)
	switch {
	case in.own:
		in.median = median
	case in.next < len(samples):
		if samples[in.next].stamp-last.stamp <= 1500*ruleMilli {
			in.median = median
		}
	case now <= m.stops(i):
		in.could = median
	}
	return in
}

// canChange returns true when a set of the inputs that can send again gives another
// lead than lead, the one of medians.
func canChange(inputs []ruleInput, medians []telem.TimeSpan, lead int) bool {
	for set := range 1 << len(inputs) {
		then := slices.Clone(medians)
		for i, in := range inputs {
			if set>>i&1 == 1 && in.could > 0 {
				then[i] = in.could
			}
		}
		if leader(then) != lead {
			return true
		}
	}
	return false
}

// earliest returns the first stamp that is not decided, or the maximum with none.
func (m *ruleModel) earliest() telem.TimeStamp {
	stamp := telem.TimeStampMax
	for i, samples := range m.samples {
		if m.next[i] < len(samples) {
			stamp = min(stamp, samples[m.next[i]].stamp)
		}
	}
	return stamp
}

// decide decides each stamp that it can at now.
func (m *ruleModel) decide(now telem.TimeStamp) {
	for stamp := m.earliest(); stamp != telem.TimeStampMax; stamp = m.earliest() {
		// A sample that is late counts 1 ns after the last decided stamp.
		stamp = max(stamp, m.decided+1)
		var (
			inputs  = make([]ruleInput, len(m.samples))
			held    = make([]string, len(m.samples))
			medians = make([]telem.TimeSpan, len(m.samples))
			ready   = true
		)
		for i := range inputs {
			inputs[i] = m.inputAt(i, stamp, now)
			held[i], medians[i] = inputs[i].held, inputs[i].median
			ready = ready && inputs[i].next > 0
		}
		lead := leader(medians)
		if m.oneClock {
			lead = -1
		} else if ready && canChange(inputs, medians, lead) {
			// A stamp before the first sample of an input does not wait for that.
			return
		}
		m.decided = stamp
		for i, in := range inputs {
			m.next[i] = in.next
		}
		if ready && (lead < 0 || inputs[lead].own) {
			m.outputs = append(
				m.outputs,
				ruleOutput{now, stamp, strings.Join(held, " ")},
			)
		}
	}
}

// arrive adds a frame at now.
func (m *ruleModel) arrive(now telem.TimeStamp, f ruleFrame) {
	for _, ms := range f.stamps {
		var (
			samples = m.samples[f.input]
			s       = ruleSample{telem.TimeStamp(ms) * ruleMilli, m.counts[f.input]}
		)
		m.counts[f.input]++
		// A sample older than the newest one of its input counts nowhere.
		if len(samples) == 0 || samples[len(samples)-1].stamp <= s.stamp {
			m.samples[f.input] = append(samples, s)
		}
	}
	m.resume(f.input, now)
	// Frames that arrive at one time have no gap between them.
	arrivals := m.arrivals[f.input]
	if len(arrivals) == 0 || arrivals[len(arrivals)-1] < now {
		m.arrivals[f.input] = append(arrivals, now)
	}
	m.paused[f.input] = 0
	m.decide(now)
}

// modelOutputs returns the outputs that the rule gives for frames.
func modelOutputs(inputs int, oneClock bool, frames []ruleFrame) []ruleOutput {
	m := newRuleModel(inputs, oneClock)
	// quiet decides what a stop decides before the time to.
	quiet := func(to telem.TimeStamp) {
		var stops []telem.TimeStamp
		for i := range m.arrivals {
			if len(m.arrivals[i]) > 0 {
				stops = append(stops, m.stops(i)+1)
			}
		}
		slices.Sort(stops)
		for _, at := range stops {
			if at < to {
				m.decide(at)
			}
		}
	}
	for _, f := range frames {
		at := telem.TimeStamp(f.at) * ruleMilli
		quiet(at)
		m.arrive(at, f)
	}
	quiet(telem.TimeStampMax)
	return m.outputs
}

// outputsAfter returns the outputs of out, which a join gave at now for frames, and the
// alignment after the last one. It fails for an output of the domain of end that starts
// below end, since an Arc drops such an output.
func outputsAfter(
	end telem.Alignment,
	now telem.TimeStamp,
	out join.Output,
	frames []ruleFrame,
) ([]ruleOutput, telem.Alignment) {
	GinkgoHelper()
	var outputs []ruleOutput
	for _, run := range out.Runs {
		first := run.Time.Alignment
		if first.DomainIndex() == end.DomainIndex() {
			Expect(first).To(BeNumerically(">=", end), "frames %v", frames)
		}
		end = run.Time.AlignmentBounds().Upper
		for k, stamp := range times(run.Time) {
			held := make([]string, len(run.Values))
			for i, v := range run.Values {
				held[i] = strconv.Itoa(int(floats(v)[k]))
			}
			outputs = append(outputs, ruleOutput{now, stamp, strings.Join(held, " ")})
		}
	}
	return outputs, end
}

// joinOutputs returns the outputs that a live join gives for frames.
func joinOutputs(inputs int, oneClock bool, frames []ruleFrame) []ruleOutput {
	GinkgoHelper()
	now := telem.TimeStamp(frames[0].at) * ruleMilli
	j := MustSucceed(join.New(join.Config{
		Inputs:  floatInputs(inputs),
		Primary: join.Automatic,
		Live:    true,
		Now:     func() telem.TimeStamp { return now },
	}))
	var (
		outputs []ruleOutput
		end     telem.Alignment
	)
	next := func() {
		GinkgoHelper()
		var (
			out join.Output
			got []ruleOutput
		)
		j.Next(telem.TimeStampMax, &out)
		if oneClock {
			// The frames give each input a domain of its own on the clock, which no
			// clock has, so the order of the outputs' alignments says nothing.
			end = 0
		}
		got, end = outputsAfter(end, now, out, frames)
		outputs = append(outputs, got...)
	}
	quiet := func(to telem.TimeStamp) {
		GinkgoHelper()
		for wake, ok := j.Wake(); ok && wake < to; wake, ok = j.Wake() {
			Expect(wake).To(BeNumerically(">", now))
			now = wake
			next()
		}
	}
	sent := make([]int, inputs)
	for _, f := range frames {
		at := telem.TimeStamp(f.at) * ruleMilli
		quiet(at)
		now = at
		values, stamps := make([]float64, len(f.stamps)), make(
			[]telem.TimeStamp,
			len(f.stamps),
		)
		for k, ms := range f.stamps {
			values[k] = float64(sent[f.input] + k)
			stamps[k] = telem.TimeStamp(ms) * ruleMilli
		}
		t := telem.NewSeries(stamps)
		t.Clock = uint32(f.input + 1)
		t.Alignment = telem.NewAlignment(uint32(f.input+1), uint32(sent[f.input]))
		if oneClock {
			t.Clock = 1
		}
		sent[f.input] += len(f.stamps)
		Expect(j.Push(f.input, telem.NewSeries(values), t)).To(Succeed())
		next()
	}
	quiet(telem.TimeStampMax)
	return outputs
}

// randomFrames returns the frames of inputs that each send with a period of their own.
// An input can change its period, pause, repeat a stamp, or send an older one. Each
// frame arrives late by a time of its own, and never before one that its input sent
// earlier.
func randomFrames(r *rand.Rand, inputs, frames int) []ruleFrame {
	var (
		all     = make([]ruleFrame, 0, inputs*frames)
		periods = []int64{10, 13, 20, 27, 50, 100, 400, 700, 740, 800, 1000, 1600, 3000}
		delays  = []int64{0, 0, 0, 1, 3, 8, 25, 300, 1400, 1600, 2500}
	)
	for i := range inputs {
		var (
			period  = periods[r.IntN(len(periods))]
			stamp   = 10_000 + r.Int64N(period+1)
			size    = 1 + r.IntN(4)
			arrived int64
			late    = r.IntN(3)
		)
		for range 1 + r.IntN(frames) {
			f := ruleFrame{input: i}
			for range 1 + r.IntN(size) {
				f.stamps = append(f.stamps, stamp)
				switch r.IntN(40) {
				case 0:
				case 1:
					stamp -= period / 2
				case 2:
					stamp += 1000 + r.Int64N(4000)
				case 3:
					period = periods[r.IntN(len(periods))]
					stamp += period
				default:
					stamp += period
				}
			}
			arrived = max(arrived, slices.Max(f.stamps))
			if late > 0 {
				arrived += delays[r.IntN(len(delays))] / int64(3-late)
			}
			f.at = arrived
			all = append(all, f)
		}
	}
	slices.SortStableFunc(all, func(a, b ruleFrame) int { return int(a.at - b.at) })
	return all
}

var _ = Describe("Check: the outputs of a live join with no primary", func() {
	DescribeTable("Should give what the rule gives for any order of the frames",
		func(inputs, frames, tries int, oneClock bool) {
			outputs := 0
			for try := range uint64(tries) {
				var (
					r    = rand.New(rand.NewPCG(8204, try))
					sent = randomFrames(r, inputs, frames)
					want = modelOutputs(inputs, oneClock, sent)
					got  = joinOutputs(inputs, oneClock, sent)
				)
				outputs += len(want)
				if slices.Equal(got, want) {
					continue
				}
				k := 0
				for k < min(len(got), len(want)) && got[k] == want[k] {
					k++
				}
				Fail(fmt.Sprintf(
					"try %d, output %d of %d, and %d wanted\nframes %v\ngot  %v\nwant %v",
					try,
					k,
					len(got),
					len(want),
					sent[:min(40, len(sent))],
					got[max(0, k-2):min(k+3, len(got))],
					want[max(0, k-2):min(k+3, len(want))],
				))
			}
			Expect(outputs).To(BeNumerically(">", tries))
		},
		Entry("two inputs, a few frames", 2, 5, 40_000, false),
		Entry("two inputs, many frames", 2, 60, 2_000, false),
		Entry("three inputs, a few frames", 3, 5, 40_000, false),
		Entry("three inputs, many frames", 3, 60, 2_000, false),
		Entry("two inputs on one clock", 2, 12, 5_000, true),
	)
})
