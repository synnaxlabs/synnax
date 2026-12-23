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
	"math"
	"math/bits"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// widest is the most by which the median of an input that leads alone can change over a
// stretch.
const widest = 1e6

// band holds the intervals from low to high.
type band struct{ low, high telem.TimeSpan }

// around returns the band from middle divided by below to middle multiplied by above.
func around(middle telem.TimeSpan, below, above float64) band {
	return band{
		low:  telem.TimeSpan(math.Ceil(float64(middle) / below)),
		high: telem.TimeSpan(math.Floor(float64(middle) * above)),
	}
}

// slowest is the band of the intervals that are not fast.
var slowest = band{low: fastest + 1, high: telem.TimeSpanMax}

// pace is what the median of an input stays in over a settled stretch.
type pace struct {
	// fast is true when the input is fast over the stretch, and median is its median at
	// the start of it.
	fast   bool
	median telem.TimeSpan
	// middles holds the two middle intervals at the start of the stretch, and lower and
	// upper the band that each stays in. The two can differ a lot, as those of a
	// calculation whose inputs are out of step do.
	middles      [2]telem.TimeSpan
	lower, upper band
	// twin is true when the last stamps of the input are those of the lead. Their
	// medians then stay equal while their next stamps are.
	twin bool
	// start is the input's first sample in the stretch, and held the stamp before it.
	start int
	held  telem.TimeStamp
}

// low and high return the least and the greatest median of the bands.
func (p *pace) low() telem.TimeSpan  { return middle(p.lower.low, p.upper.low) }
func (p *pace) high() telem.TimeSpan { return middle(p.lower.high, p.upper.high) }

// watch has a bit for each of the last intervals of an input, set for one that is out
// of a band.
type watch struct{ below, above uint16 }

// add adds an interval.
func (w *watch) add(interval telem.TimeSpan, b band) {
	w.below, w.above = w.below<<1, w.above<<1
	if interval < b.low {
		w.below |= 1
	} else if interval > b.high {
		w.above |= 1
	}
}

// holds reports whether the nth of the last n intervals in order is in the band.
func (w *watch) holds(nth, n int) bool {
	return bits.OnesCount16(w.below) <= nth && bits.OnesCount16(w.above) <= n-1-nth
}

// settled finds a stretch of stamps, from stamp on and up to until, over which one
// input leads or none does, with no median at each of them. It returns the place of the
// lead, or -1 for none, and the end of the stretch, or false when it finds none. Only a
// history join has one, as it knows all samples up to until.
func (j *Join) settled(
	stamp, until telem.TimeStamp,
) (place int, end telem.TimeStamp, ok bool) {
	a := j.auto
	if j.live || a.single > 0 {
		a.single = max(0, a.single-1)
		return -1, 0, false
	}
	// After a search that finds nothing, the next stamps are joined one at a time, so a
	// join that has no stretch does not pay for a search at each of them.
	a.single = intervals
	shared := len(j.inputs) > 1
	for i, in := range j.inputs {
		loaded := in.loaded && in.first < len(in.stamps) &&
			in.stamps[in.first] <= in.loadedTo
		if !in.full || loaded {
			return -1, 0, false
		}
		shared = shared && a.inputs[i].held.clock == a.inputs[0].held.clock
	}
	if place = -1; !shared {
		place = a.band(j.inputs)
	}
	end = min(until, a.to-1)
	for i, in := range j.inputs {
		p := &a.paces[i]
		p.start, p.held = in.first, in.heldStamp
		if shared {
			// No input leads on one clock, whatever its median is.
			all := band{high: telem.TimeSpanMax}
			*p = pace{lower: all, upper: all, start: in.first, held: in.heldStamp}
		}
		end = a.inputs[i].settle(in, *p, end, a.span)
		if p.twin {
			end = min(end, in.apart(j.inputs[place], a.span)-1)
		}
	}
	return place, end, end >= stamp
}

// band sets the pace of each input from its median, and returns the place of the input
// that leads while each median stays in its band, or -1 for none.
func (a *auto) band(inputs []*input) int {
	least := -1
	for i := range a.inputs {
		lower, upper, ok := a.inputs[i].samples.middles()
		median := middle(lower, upper)
		a.paces[i] = pace{lower: slowest, upper: slowest}
		if !ok || median > fastest {
			continue
		}
		a.paces[i] = pace{
			fast:    true,
			median:  median,
			middles: [2]telem.TimeSpan{lower, upper},
		}
		if least < 0 || median < a.paces[least].median {
			least = i
		}
	}
	if least < 0 {
		return -1
	}
	// The input with the least median can lead, so the lead is not after it.
	lead, limit := 0, 7*a.paces[least].median
	for !a.paces[lead].fast || 5*a.paces[lead].median > limit {
		lead++
	}
	// slack is how near the medians that decide the lead are to another decision. Each
	// of two medians can change by its root.
	slack := widest * widest
	for i := range a.paces {
		p := &a.paces[i]
		if !p.fast || i == lead {
			continue
		}
		p.twin = inputs[i].heldStamp == inputs[lead].heldStamp &&
			a.inputs[i].samples.same(&a.inputs[lead].samples)
		if p.twin {
			continue
		}
		if i < lead {
			slack = min(slack, 5*float64(p.median)/float64(limit))
		} else {
			slack = min(slack, 7*float64(p.median)/(5*float64(a.paces[lead].median)))
		}
	}
	if a.widen(math.Sqrt(slack)); !a.decided(lead, least) {
		a.widen(1)
	}
	return lead
}

// widen sets the bands of each fast input from its middle intervals divided by by to
// the same multiplied by it, or by less when the median could then be too long for a
// fast input.
func (a *auto) widen(by float64) {
	for i := range a.paces {
		p := &a.paces[i]
		if !p.fast {
			continue
		}
		above := min(by, float64(fastest)/float64(p.median))
		p.lower = around(p.middles[0], by, above)
		if p.upper = around(p.middles[1], by, above); p.high() > fastest {
			p.lower = around(p.middles[0], by, 1)
			p.upper = around(p.middles[1], by, 1)
		}
	}
}

// decided reports whether the input at lead leads for all medians in the bands.
func (a *auto) decided(lead, least int) bool {
	for i, p := range a.paces {
		switch {
		case !p.fast || i == lead || p.twin:
		case i < lead && 5*p.low() <= 7*a.paces[least].high(),
			i > lead && 5*a.paces[lead].high() > 7*p.low():
			return false
		}
	}
	return true
}

// settle returns the end of the stretch, at most end, over which the median of in stays
// in the bands of p. The stretch holds at most span samples of in, and ends before in
// changes its clock, stops while it is fast, or repeats a stamp.
func (t *timed) settle(
	in *input,
	p pace,
	end telem.TimeStamp,
	span int,
) telem.TimeStamp {
	var (
		m = &t.samples
		n = m.n
		// lower and upper watch the two middle intervals.
		lower, upper watch
	)
	add := func(interval telem.TimeSpan) {
		lower.add(interval, p.lower)
		upper.add(interval, p.upper)
	}
	outside := func() bool {
		return n > 1 && (!lower.holds((n-1)/2, n) || !upper.holds(n/2, n))
	}
	for k := range n {
		add(m.last[(m.next+intervals-n+k)%intervals])
	}
	if outside() {
		return telem.TimeStampMin
	}
	last, limit := in.heldStamp, t.uniform(in, end, span)
	for k := in.first; k < len(in.stamps); k++ {
		if k < limit && lower == (watch{}) && upper == (watch{}) {
			steady := p.steady(last, in.stamps[k:limit])
			if n = min(n+steady, intervals); steady > 0 {
				k += steady
				last = in.stamps[k-1]
			}
			if k == len(in.stamps) {
				break
			}
		}
		stamp := in.stamps[k]
		interval := telem.TimeSpan(stamp - last)
		stops := p.fast && interval > Stop
		ends := stops || stamp > end || k-in.first == span || stamp == last ||
			in.clocks[k] != t.held.clock
		if !ends {
			n = min(n+1, intervals)
			add(interval)
			ends = outside()
		}
		if ends {
			if stops {
				return min(end, last)
			}
			return min(end, stamp-1)
		}
		last = stamp
	}
	if p.fast {
		return min(end, last)
	}
	return end
}

// uniform returns the end of the samples of in, at most span of them, that lie at or
// before end and keep the clock of the input.
func (t *timed) uniform(in *input, end telem.TimeStamp, span int) int {
	stamps := in.stamps[in.first:]
	stamps = stamps[:min(len(stamps), span)]
	n := sort.Search(len(stamps), func(k int) bool { return stamps[k] > end })
	for k, clock := range in.clocks[in.first : in.first+n] {
		if clock != t.held.clock {
			return in.first + k
		}
	}
	return in.first + n
}

// apart returns the first of the next stamps of in and other, of at most span of each,
// that only one of the two has, or telem.TimeStampMax when it finds none.
func (in *input) apart(other *input, span int) telem.TimeStamp {
	a, b := in.stamps[in.first:], other.stamps[other.first:]
	a, b = a[:min(len(a), span)], b[:min(len(b), span)]
	n := prefix(a[:min(len(a), len(b))], b)
	first := telem.TimeStampMax
	if n < len(a) {
		first = a[n]
	}
	if n < len(b) {
		first = min(first, b[n])
	}
	return first
}

// steady returns how many of stamps, from the first, each follow the one before by an
// interval that is in both bands. last is the stamp before them.
func (p *pace) steady(last telem.TimeStamp, stamps []telem.TimeStamp) int {
	low, high := max(p.lower.low, p.upper.low, 1), min(p.lower.high, p.upper.high)
	if high < low {
		return 0
	}
	width := uint64(high - low)
	for k, stamp := range stamps {
		// An interval below low wraps to one above width.
		if uint64(telem.TimeSpan(stamp-last)-low) > width {
			return k
		}
		last = stamp
	}
	return len(stamps)
}

// emitSettled joins the stamps up to end, over which the input at place leads, or none
// for -1.
func (j *Join) emitSettled(place int, end telem.TimeStamp, out *Output) {
	a := j.auto
	n := j.emitEqual(place, end, out)
	// size doubles with each full block, so a short one never pays for a long search.
	for size := 2; ; {
		if place >= 0 {
			joined := j.emitLed(place, end, size, out)
			n += joined
			if joined == size {
				size *= 2
				continue
			}
			size = 2
		}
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
		n++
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

// emitEqual joins the next stamps up to end in bulk while each input has a sample at
// each of them, and returns how many. The input at place leads, or none for -1.
func (j *Join) emitEqual(place int, end telem.TimeStamp, out *Output) int {
	first := j.inputs[0]
	stamps := first.stamps[first.first:]
	n := sort.Search(len(stamps), func(k int) bool { return stamps[k] > end })
	for _, in := range j.inputs {
		if in.density == 0 || n == 0 {
			return 0
		}
		n = min(n, len(in.stamps)-in.first)
		n = prefix(in.stamps[in.first:in.first+n], stamps)
	}
	for _, in := range j.inputs {
		n = even(in.alignments[in.first : in.first+n])
	}
	// One sample has no step.
	if n < 2 {
		return 0
	}
	j.passSettled(stamps[0])
	number := j.number(place)
	// The number of an output steps by the steps of the samples that it counts.
	var step telem.Alignment
	for _, i := range j.auto.newest {
		in := j.inputs[i]
		step += in.alignments[in.first] - in.alignments[in.first-1]
	}
	if !j.whole && step != 1 || j.countedChanges() ||
		uint64(number.SampleIndex())+uint64(step)*uint64(n-1) > math.MaxUint32 {
		j.emitHeld(number, stamps[0], out)
		return 1
	}
	run := j.runAt(out, number, stamps[0])
	for i, in := range j.inputs {
		from, to := in.first-1, in.first-1+n
		values := &run.Values[i]
		values.Data = append(
			values.Data,
			in.data[from*in.density:to*in.density]...,
		)
		j.auto.inputs[i].held.alignment = in.alignments[to-1]
		in.skip(n - 1)
	}
	j.record(run, telem.AlignmentStretch{First: number, Step: step, Count: n})
	run.Time.Data = append(
		run.Time.Data,
		unsafe.CastSlice[telem.TimeStamp, byte](stamps[:n])...,
	)
	run.Time.TimeRange.End = after(stamps[n-1])
	j.last, j.joined = number+telem.Alignment(n-1)*step, true
	return n
}

// emitLed joins the next size samples of the input at place in bulk, or fewer up to
// end, and returns how many. That input leads. It returns 0 when the next sample needs
// a join
// of its own, as it does unless each other input on the clock of the lead has the
// samples of the lead.
func (j *Join) emitLed(place int, end telem.TimeStamp, size int, out *Output) int {
	lead := j.inputs[place]
	first := lead.first
	size = min(size, len(lead.stamps)-first)
	stamps := lead.stamps[first : first+size]
	n := sort.Search(size, func(k int) bool { return stamps[k] > end })
	n = even(lead.alignments[first : first+n])
	for i, in := range j.inputs {
		if in.density == 0 {
			return 0
		}
		if i != place &&
			j.auto.inputs[i].held.clock == j.auto.inputs[place].held.clock {
			n = prefix(in.stamps[in.first:min(in.first+n, len(in.stamps))], stamps)
			n = prefix(in.alignments[in.first:in.first+n], lead.alignments[first:])
		}
	}
	if n < 2 {
		return 0
	}
	stamps = stamps[:n]
	j.passSettled(stamps[0])
	number := j.number(place)
	step := lead.alignments[first+1] - lead.alignments[first]
	if !j.whole && step != 1 ||
		uint64(number.SampleIndex())+uint64(step)*uint64(n-1) > math.MaxUint32 {
		j.emitHeld(number, stamps[0], out)
		return 1
	}
	run := j.runAt(out, number, stamps[0])
	for i, in := range j.inputs {
		run.Values[i].Data = in.appendAt(run.Values[i].Data, stamps)
	}
	j.passSettled(stamps[n-1])
	j.record(run, telem.AlignmentStretch{First: number, Step: step, Count: n})
	run.Time.Data = append(
		run.Time.Data,
		unsafe.CastSlice[telem.TimeStamp, byte](stamps)...,
	)
	run.Time.TimeRange.End = after(stamps[n-1])
	j.last, j.joined = number+telem.Alignment(n-1)*step, true
	return n
}

// appendAt appends to data the last sample of in at or before each of stamps, which are
// at or after the held one.
func (in *input) appendAt(data []byte, stamps []telem.TimeStamp) []byte {
	data = slices.Grow(data, len(stamps)*in.density)
	held, k := in.held, in.first
	for _, stamp := range stamps {
		if k < len(in.stamps) && in.stamps[k] <= stamp {
			for k < len(in.stamps) && in.stamps[k] <= stamp {
				k++
			}
			held = in.data[(k-1)*in.density : k*in.density]
		}
		data = append(data, held...)
	}
	return data
}

// countedChanges reports whether two inputs on a counted clock hold samples of other
// alignments at one stamp, or step by other alignments. The input that the number of an
// output counts can then change from one output to the next.
func (j *Join) countedChanges() bool {
	for i, in := range j.inputs {
		at, found := j.auto.newestOn(j.auto.inputs[i].held.clock)
		if !found {
			continue
		}
		counted := j.inputs[j.auto.newest[at]]
		if in.alignments[in.first-1] != counted.alignments[counted.first-1] ||
			in.alignments[in.first] != counted.alignments[counted.first] {
			return true
		}
	}
	return false
}

// even returns how many alignments of a, from the first, are in one domain and rise by
// one step.
func even(a []telem.Alignment) int {
	if len(a) < 2 {
		return len(a)
	}
	step, n := a[1]-a[0], 1
	for n < len(a) && a[n] > a[n-1] && a[n]-a[n-1] == step &&
		a[n].DomainIndex() == a[0].DomainIndex() {
		n++
	}
	return n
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
