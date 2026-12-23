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
	"math/rand/v2"
	"slices"
	"sort"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// arrival is a push of the samples of an input from from to to, at a time.
type arrival struct {
	at              telem.TimeStamp
	input, from, to int
}

// liveInput is what has arrived of an input.
type liveInput struct {
	// arrived is the time of the last push, or of the join's start, and intervals holds
	// those between pushes.
	arrived   telem.TimeStamp
	intervals []telem.TimeStamp
	// quiet is arrived, moved on by the first pause of the fast inputs after it.
	quiet telem.TimeStamp
	// The samples from from to count have arrived, loaded ones included, and the join
	// passed those before passed.
	from, count, passed int
	// loaded is true while each sample is a loaded one, which gets no output.
	loaded bool
	pushed bool
}

// next returns the position of the first sample that can get an output, and false when
// none has arrived.
func (in liveInput) next() (int, bool) {
	return in.passed, !in.loaded && in.passed < in.count
}

// stopsAt returns the first time at which in has stopped if nothing more arrives.
func (in liveInput) stopsAt() telem.TimeStamp {
	limit := telem.TimeStamp(join.Stop)
	if last := in.intervals[max(0, len(in.intervals)-16):]; len(last) >= 2 {
		limit = max(limit, 3*slices.Sorted(slices.Values(last))[(len(last)-1)/2])
	}
	return in.quiet + limit + 1
}

// liveReference is the rule of a live join.Automatic: it decides each stamp once, in
// the order of the stamps, on the samples that have arrived. It passes a stamp once no
// input that is fast on those samples, and that has not stopped, could change the lead
// there by sending again. It passes a stamp before the first sample of an input at
// once, with no output. A sample that arrives after the join passed its stamp counts 1
// ns after the last passed stamp. An input stops by the time it was quiet, without the
// first time after its last push in which each fast input was quiet past its limit.
// Before the first push of an input, a stamp also waits for a loaded sample that the
// push can still bring, but the first stamp does not. The first push of a fast input
// starts the stop time of each input that has not pushed again.
type liveReference struct {
	inputs []leadInput
	live   []liveInput
	passed telem.TimeStamp
	// begun is the time of the first push of a fast input, or 0.
	begun telem.TimeStamp
}

func newLiveReference(inputs []leadInput, start telem.TimeStamp) *liveReference {
	l := &liveReference{
		inputs: inputs,
		live:   make([]liveInput, len(inputs)),
		passed: telem.TimeStampMin,
	}
	for i := range l.live {
		l.live[i].arrived, l.live[i].quiet = start, start
	}
	return l
}

func (l *liveReference) push(a arrival) {
	in := &l.live[a.input]
	// The first series of a frame says whether the frame ends a pause.
	arrived := *in
	arrived.count = max(in.passed, l.inputs[a.input].stretch(a.from, a.to))
	if arrived.fast(l.inputs[a.input]) {
		l.resume(a.input, a.at)
	}
	if in.pushed && a.at > in.arrived {
		in.intervals = append(in.intervals, a.at-in.arrived)
	}
	if !in.pushed {
		// The push takes the place of the loaded samples from its first one on.
		in.passed = max(in.passed, a.from)
	}
	in.arrived, in.quiet, in.count = a.at, a.at, max(in.passed, a.to)
	in.pushed, in.loaded = true, false
}

// fast reports whether the newest sample of in, whose samples are those of all, is of a
// fast input.
func (in liveInput) fast(all leadInput) bool {
	_, ok := medianAt(all.stamps[in.from:in.count], in.count-in.from-1)
	return ok
}

// resume moves on the stop times by the pause that a push of the fast input sender ends
// at now, if there was one.
func (l *liveReference) resume(sender int, now telem.TimeStamp) {
	var fast []int
	last := telem.TimeStampMin
	for i, in := range l.live {
		if in.pushed && (i == sender || in.fast(l.inputs[i])) {
			fast, last = append(fast, i), max(last, in.arrived)
		}
	}
	for _, i := range fast {
		if now < l.live[i].stopsAt() {
			return
		}
	}
	for _, i := range fast {
		if in := &l.live[i]; in.quiet == in.arrived && last < in.stopsAt() {
			in.quiet += now - last
		}
	}
}

// load gives input i the stored samples from from to to.
func (l *liveReference) load(i, from, to int) {
	in := &l.live[i]
	in.from = from
	if in.pushed {
		return
	}
	in.count, in.passed, in.loaded = to, from, from < to
}

// next returns the outputs at now, and when it has more with no further push, or 0.
func (l *liveReference) next(now telem.TimeStamp) (
	outputs []leadOutput,
	wake telem.TimeStamp,
) {
	outputs = []leadOutput{}
	l.begin()
	for {
		stamp := telem.TimeStampMax
		for i, in := range l.live {
			if k, ok := in.next(); ok {
				stamp = min(stamp, l.inputs[i].stamps[k])
			}
		}
		if stamp == telem.TimeStampMax {
			return outputs, 0
		}
		stamp = max(stamp, l.passed+1)
		o := leadOutput{Stamp: stamp, Samples: make([]int, len(l.inputs))}
		for i, in := range l.live {
			ts := l.inputs[i].stamps[:in.count]
			o.Samples[i] = sort.Search(len(ts), func(k int) bool {
				return ts[k] > stamp
			}) - 1
			if o.Samples[i] < in.from {
				o.Samples[i] = -1
			}
		}
		if !slices.Contains(o.Samples, -1) {
			place, waits := l.lead(o, now)
			if waits != 0 {
				return outputs, waits
			}
			if place < 0 || l.inputs[place].stamps[o.Samples[place]] == stamp {
				o.Number, _ = numberAt(l.inputs, o.Samples, place)
				outputs = append(outputs, o)
			}
		}
		l.passed = stamp
		for i, k := range o.Samples {
			l.live[i].passed = max(l.live[i].passed, k+1)
		}
	}
}

// begin starts the stop times again at the first push of a fast input.
func (l *liveReference) begin() {
	if l.begun != 0 {
		return
	}
	for i, in := range l.live {
		if in.pushed && in.fast(l.inputs[i]) {
			l.begun = max(l.begun, in.arrived)
		}
	}
	for i := range l.live {
		if in := &l.live[i]; !in.pushed {
			in.quiet = max(in.quiet, l.begun)
		}
	}
}

// lead returns the place of the input that leads at o, or -1 for none. It returns when
// the first input whose next sample can change that has stopped, or 0 when none can.
func (l *liveReference) lead(o leadOutput, now telem.TimeStamp) (int, telem.TimeStamp) {
	if _, clocks := numberAt(
		l.inputs,
		o.Samples,
		-1,
	); clocks == 1 &&
		len(l.inputs) > 1 {
		return -1, l.unsent(o.Stamp, now)
	}
	var running, unknown []fast
	for i, in := range l.live {
		ts, k := l.inputs[i].stamps[in.from:in.count], o.Samples[i]-in.from
		m, ok := medianAt(ts, k)
		if !ok {
			continue
		}
		f := fast{place: i, median: m}
		_, runs := fastAt(ts, k, o.Stamp)
		waits := now < in.stopsAt()
		switch {
		case in.loaded && waits:
			unknown = append(unknown, f)
		case runs:
			running = append(running, f)
		case k+1 == len(ts) && waits:
			unknown = append(unknown, f)
		}
	}
	place, wake := leadOf(running), telem.TimeStamp(0)
	for _, u := range unknown {
		with := append(slices.Clone(running), u)
		slices.SortFunc(with, func(a, b fast) int { return a.place - b.place })
		if leadOf(with) == place {
			continue
		}
		if at := l.live[u.place].stopsAt(); wake == 0 || at < wake {
			wake = at
		}
	}
	if place < 0 && wake == 0 {
		wake = l.unsent(o.Stamp, now)
	}
	return place, wake
}

// unsent returns when the first input with a loaded sample between the last passed
// stamp and stamp has stopped, or 0 for none.
func (l *liveReference) unsent(stamp, now telem.TimeStamp) telem.TimeStamp {
	wake := telem.TimeStamp(0)
	if l.passed == telem.TimeStampMin {
		return wake
	}
	for i, in := range l.live {
		at := in.stopsAt()
		if in.loaded && now < at && slices.ContainsFunc(
			l.inputs[i].stamps[in.from:in.count],
			func(t telem.TimeStamp) bool { return l.passed < t && t < stamp },
		) && (wake == 0 || at < wake) {
			wake = at
		}
	}
	return wake
}

// rising returns in with no repeated stamp.
func (in leadInput) rising() leadInput {
	var out leadInput
	for k, t := range in.stamps {
		if k > 0 && t == in.stamps[k-1] {
			continue
		}
		out.stamps = append(out.stamps, t)
		out.clocks = append(out.clocks, in.clocks[k])
		out.numbers = append(out.numbers, in.numbers[k])
	}
	return out
}

// randomArrivals cuts each input into frames that arrive in their order, some of them
// late, on both sides of the time after which an input has stopped.
func randomArrivals(r *rand.Rand, inputs []leadInput) []arrival {
	var all []arrival
	for i, in := range inputs {
		var (
			size  = 1 + r.IntN(1+r.IntN(20))
			delay = telem.TimeStamp(1+r.IntN(40)) * ms
			at    telem.TimeStamp
		)
		for from := 0; from < len(in.stamps); {
			to := min(len(in.stamps), from+1+r.IntN(size))
			late := telem.TimeStamp(r.Int64N(int64(delay)))
			switch r.IntN(30) {
			case 0:
				late += telem.TimeStamp(r.IntN(4000)) * ms
			case 1, 2, 3:
				late += telem.TimeStamp(r.IntN(200)) * ms
			}
			at = max(at, in.stamps[to-1]+late)
			all = append(all, arrival{at: at, input: i, from: from, to: to})
			from = to
		}
	}
	slices.SortStableFunc(all, func(a, b arrival) int { return int(a.at - b.at) })
	// In half of the orders, all of the inputs pause up to three times, as in a drop of
	// the network that keeps the frames.
	if r.IntN(2) == 0 {
		for range 1 + r.IntN(3) {
			pause := telem.TimeStamp(1000+r.IntN(5000)) * ms
			for k := r.IntN(len(all)); k < len(all); k++ {
				all[k].at += pause
			}
		}
	}
	return all
}

var _ = Describe("Live join with no primary", func() {
	// expectRule compares a join with the rule after each of arrivals and at each wake.
	// With stored, it opens in the middle of the stream, and loads what is stored.
	expectRule := func(r *rand.Rand, stored bool) {
		GinkgoHelper()
		var (
			inputs   = randomInputs(r)
			arrivals = randomArrivals(r, inputs)
			// ends holds how many samples of each input are stored at the open.
			ends = make([]int, len(inputs))
			out  join.Output
		)
		if stored {
			for i := range inputs {
				inputs[i] = inputs[i].rising()
			}
			arrivals = randomArrivals(r, inputs)
			open := r.IntN(len(arrivals))
			// The store can be ahead of the stream.
			ahead := r.IntN(min(len(arrivals)-open, 8))
			for _, a := range arrivals[:open+ahead] {
				ends[a.input] = a.to
			}
			arrivals = arrivals[open:]
		}
		var (
			now  = arrivals[0].at - telem.TimeStamp(r.IntN(2000))*ms
			rule = newLiveReference(inputs, now)
			j    = MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(len(inputs)),
				Primary: join.Automatic,
				Live:    true,
				Now:     func() telem.TimeStamp { return now },
			}))
		)
		// step compares the outputs at now, and returns the next time to call it.
		step := func() telem.TimeStamp {
			GinkgoHelper()
			out.Reset()
			j.Next(telem.TimeStampMax, &out)
			want, wake := rule.next(now)
			expectOutputs(leadOutputs(out), want)
			at, ok := j.Wake()
			Expect(ok).To(Equal(wake != 0), "the wake at %v", now)
			Expect(at).To(Equal(wake), "the wake at %v", now)
			return wake
		}
		var wake telem.TimeStamp
		for k, a := range arrivals {
			for wake != 0 && wake < a.at {
				now = wake
				wake = step()
			}
			now = a.at
			inputs[a.input].push(j, a.input, a.from, a.to)
			rule.push(a)
			if stored && k == 0 {
				for i, in := range inputs {
					end := ends[i]
					if i == a.input {
						end = a.from
					}
					after := sort.Search(end, func(k int) bool {
						return in.stamps[k] > inputs[a.input].stamps[a.from]
					})
					from := max(0, after-join.LookBack)
					in.add(j.Load, i, from, end)
					rule.load(i, from, end)
				}
			}
			// Pushes at one time can come before one call.
			if k+1 < len(arrivals) && arrivals[k+1].at == a.at && r.IntN(2) == 0 {
				continue
			}
			wake = step()
		}
		for wake != 0 {
			now = wake
			wake = step()
		}
	}

	for run := range uint64(400) {
		It("Should decide each stamp once, on the samples that have arrived", func() {
			expectRule(rand.New(rand.NewPCG(run, run^0x9e3779b97f4a7c15)), false)
		})

		It(
			"Should decide each stamp once, on the stored and the arrived samples",
			func() {
				expectRule(rand.New(rand.NewPCG(run, run^0x517cc1b727220a95)), true)
			},
		)
	}
})
