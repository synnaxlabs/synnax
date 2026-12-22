// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join

import (
	"math/bits"

	"github.com/synnaxlabs/x/telem"
)

// pace is what the intervals of an input say about its median over a stretch: it is
// slow, or fast with a median from least to longest.
type pace struct {
	slow           bool
	least, longest telem.TimeSpan
	// start is the input's first sample in the stretch, and held the stamp before it.
	start int
	held  telem.TimeStamp
}

// settled finds a stretch of stamps, from stamp on and up to until, over which one
// input leads or none does, whatever the median of each input is at each of them. It
// returns the place of the lead, or -1 for none, and the end of the stretch, or false
// when it finds none. Only a history join has one, as it knows all samples up to until.
func (j *Join) settled(
	stamp, until telem.TimeStamp,
) (place int, end telem.TimeStamp, ok bool) {
	a := j.auto
	if j.live || a.single > 0 {
		a.single = max(0, a.single-1)
		return -1, 0, false
	}
	// Until a stretch is found, the next stamps are joined one at a time, so a join
	// that
	// has none does not pay for the search at each of them.
	a.single = intervals
	end = min(until, a.to-1)
	shared := len(j.inputs) > 1
	for i, in := range j.inputs {
		loaded := in.loaded && in.first < len(in.stamps) &&
			in.stamps[in.first] <= in.loadedTo
		if !in.full || loaded {
			return -1, 0, false
		}
		shared = shared && a.inputs[i].held.clock == a.inputs[0].held.clock
	}
	for i, in := range j.inputs {
		if end, ok = a.inputs[i].settle(in, &a.paces[i], end, a.span, shared); !ok {
			return -1, 0, false
		}
	}
	if end < stamp {
		return -1, 0, false
	}
	place = -1
	if !shared {
		if place, ok = settledLead(a.paces); !ok {
			return -1, 0, false
		}
	}
	return place, end, true
}

// settle sets p to the pace of in over the stretch up to the end that it returns, which
// is at most end and holds at most span samples of in. The stretch ends before in
// changes its pace or its clock, or repeats a stamp. It returns false when in has no
// pace at the start. With shared, no input leads, so in needs none.
func (t *timed) settle(
	in *input,
	p *pace,
	end telem.TimeStamp,
	span int,
	shared bool,
) (telem.TimeStamp, bool) {
	*p = pace{least: telem.TimeSpanMax, start: in.first, held: in.heldStamp}
	var (
		m = &t.samples
		n = m.n
		// quick has a bit for each of the last intervals, set for one of a fast input.
		quick uint16
	)
	add := func(interval telem.TimeSpan) {
		quick <<= 1
		if interval <= fastest {
			quick |= 1
		}
		p.least, p.longest = min(p.least, interval), max(p.longest, interval)
	}
	// A median is over fastest when the lower of the two middle intervals is.
	slow := func() bool { return n < 2 || bits.OnesCount16(quick) <= (n-1)/2 }
	for k := range n {
		add(m.last[(m.next+intervals-n+k)%intervals])
	}
	p.slow = slow()
	if !shared && !p.slow && p.longest > fastest {
		return end, false
	}
	fast, last := !shared && !p.slow, in.heldStamp
	for k := in.first; ; k++ {
		if k == len(in.stamps) {
			if fast {
				end = min(end, last)
			}
			return end, true
		}
		stamp := in.stamps[k]
		interval := telem.TimeSpan(stamp - last)
		stops := stamp > end || k-in.first == span || stamp == last ||
			in.clocks[k] != t.held.clock || fast && interval > fastest
		if !stops && !shared && p.slow {
			n = min(n+1, intervals)
			add(interval)
			stops = !slow()
		}
		if stops {
			end = min(end, stamp-1)
			if fast && interval > Stop {
				end = min(end, last)
			}
			return end, true
		}
		if fast {
			add(interval)
		}
		last = stamp
	}
}

// settledLead returns the place of the input that leads for each median that the paces
// allow, or -1 when all are slow. It returns false when more than one can.
func settledLead(paces []pace) (int, bool) {
	for i, p := range paces {
		if p.slow {
			continue
		}
		// p leads when its median is at most 1.4 times that of each other fast input.
		always, never := true, false
		for k, other := range paces {
			if k == i || other.slow {
				continue
			}
			always = always && 5*p.longest <= 7*other.least
			never = never || 5*p.least > 7*other.longest
		}
		if always {
			return i, true
		}
		if !never {
			return 0, false
		}
	}
	return -1, true
}

// emitSettled joins the stamps up to end, over which the input at place leads, or none
// for -1.
func (j *Join) emitSettled(place int, end telem.TimeStamp, out *Output) {
	a, n := j.auto, 0
	for ; ; n++ {
		stamp, found := end, false
		for i, in := range j.inputs {
			if (place < 0 || i == place) && in.first < len(in.stamps) &&
				in.stamps[in.first] <= stamp {
				stamp, found = in.stamps[in.first], true
			}
		}
		j.passSettled(stamp)
		if !found {
			break
		}
		j.emitHeld(j.number(place), stamp, out)
	}
	spanned := false
	for i, in := range j.inputs {
		p := &a.paces[i]
		a.inputs[i].samples.extend(p.held, true, in.stamps[p.start:in.first])
		a.passed = max(a.passed, in.heldStamp)
		spanned = spanned || in.first-p.start == a.span
	}
	if spanned {
		a.span = min(2*a.span, most)
	} else {
		a.span = window
	}
	if spanned || n >= intervals {
		a.single = 0
	}
}

// passSettled is passAll without the medians, which emitSettled adds at its end.
func (j *Join) passSettled(stamp telem.TimeStamp) {
	for i, in := range j.inputs {
		k := in.first
		for k < len(in.stamps) && in.stamps[k] <= stamp {
			k++
		}
		if k == in.first {
			continue
		}
		j.auto.inputs[i].held = sample{
			clock:     in.clocks[k-1],
			alignment: in.alignments[k-1],
		}
		in.skip(k - in.first)
	}
}
