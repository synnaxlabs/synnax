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

// arrival is a push of the samples of an input up to position to, at a time.
type arrival struct {
	at        telem.TimeStamp
	input, to int
}

// liveInput is what has arrived of an input.
type liveInput struct {
	// arrived is the time of the last push, or of the join's start, and intervals holds
	// those between pushes.
	arrived   telem.TimeStamp
	intervals []telem.TimeStamp
	// count is how many samples have arrived, and passed how many the join passed.
	count, passed int
}

// stopsAt returns the first time at which in has stopped if nothing more arrives.
func (in liveInput) stopsAt() telem.TimeStamp {
	limit := telem.TimeStamp(join.Stop)
	if last := in.intervals[max(0, len(in.intervals)-16):]; len(last) >= 2 {
		limit = max(limit, 3*slices.Sorted(slices.Values(last))[(len(last)-1)/2])
	}
	return in.arrived + limit + 1
}

// liveReference is the rule of a live join.Automatic: it decides each stamp once, in
// the order of the stamps, on the samples that have arrived. It passes a stamp once no
// input that is fast on those samples, and that has not stopped, could change the lead
// there by sending again. While an input has no sample, a stamp gets no output. A
// sample
// that arrives after the join passed its stamp counts 1 ns after the last passed stamp.
type liveReference struct {
	inputs []leadInput
	live   []liveInput
	passed telem.TimeStamp
}

func newLiveReference(inputs []leadInput, start telem.TimeStamp) *liveReference {
	l := &liveReference{
		inputs: inputs,
		live:   make([]liveInput, len(inputs)),
		passed: telem.TimeStampMin,
	}
	for i := range l.live {
		l.live[i].arrived = start
	}
	return l
}

func (l *liveReference) push(a arrival) {
	in := &l.live[a.input]
	if in.count > 0 && a.at > in.arrived {
		in.intervals = append(in.intervals, a.at-in.arrived)
	}
	in.arrived, in.count = a.at, a.to
}

// next returns the outputs at now, and when it has more with no further push, or 0.
func (l *liveReference) next(now telem.TimeStamp) (
	outputs []leadOutput,
	wake telem.TimeStamp,
) {
	outputs = []leadOutput{}
	for {
		stamp := telem.TimeStampMax
		for i, in := range l.live {
			if in.passed < in.count {
				stamp = min(stamp, l.inputs[i].stamps[in.passed])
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
			l.live[i].passed = k + 1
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
		return -1, 0
	}
	var running, unknown []fast
	for i, in := range l.live {
		ts, k := l.inputs[i].stamps[:in.count], o.Samples[i]
		m, ok := medianAt(ts, k)
		if !ok {
			continue
		}
		f := fast{place: i, median: m}
		if _, runs := fastAt(ts, k, o.Stamp); runs {
			running = append(running, f)
		} else if k+1 == in.count && now < in.stopsAt() {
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
	return place, wake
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
		for to := 0; to < len(in.stamps); {
			to = min(len(in.stamps), to+1+r.IntN(size))
			late := telem.TimeStamp(r.Int64N(int64(delay)))
			switch r.IntN(30) {
			case 0:
				late += telem.TimeStamp(r.IntN(4000)) * ms
			case 1, 2, 3:
				late += telem.TimeStamp(r.IntN(200)) * ms
			}
			at = max(at, in.stamps[to-1]+late)
			all = append(all, arrival{at: at, input: i, to: to})
		}
	}
	slices.SortStableFunc(all, func(a, b arrival) int { return int(a.at - b.at) })
	return all
}

var _ = Describe("Live join with no primary", func() {
	for run := range uint64(400) {
		It("Should decide each stamp once, on the samples that have arrived", func() {
			var (
				r        = rand.New(rand.NewPCG(run, run^0x9e3779b97f4a7c15))
				inputs   = randomInputs(r)
				arrivals = randomArrivals(r, inputs)
				now      = arrivals[0].at
				rule     = newLiveReference(inputs, now)
				j        = MustSucceed(join.New(join.Config{
					Inputs:  floatInputs(len(inputs)),
					Primary: join.Automatic,
					Live:    true,
					Now:     func() telem.TimeStamp { return now },
				}))
				next = make([]int, len(inputs))
				out  join.Output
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
				inputs[a.input].push(j, a.input, next[a.input], a.to)
				next[a.input] = a.to
				rule.push(a)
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
		})
	}
})
