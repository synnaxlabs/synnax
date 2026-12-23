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
	"bytes"
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// Automatic is the Primary of a join with no primary. An input is fast at a stamp when
// the median of its last 16 intervals, at least 2, is at most 750 ms. It runs at each
// of its samples, and between two that are at most Stop apart. The lead at a stamp is
// the first of the inputs that are fast and run whose median is at most 1.4 times the
// least of them. No input leads when the newest samples of all are on one clock. A
// stamp gets an output when the lead has a sample at it, or when there is no lead.
//
// The output has a clock of its own. Its alignment counts the sample of the lead, or
// with no lead the newest sample on each clock. Of the samples that inputs hold on one
// clock at one stamp, it counts the lowest alignment. Its domain index is a hash of the
// clock and the domain index of each counted sample, and, when more than one counts, of
// the clock that each input is on. Its sample index is a start from that hash plus each
// of their sample indexes. So an alignment names one stamp, and the output stays in one
// domain while the inputs do, and steps by 1 when one counted sample does. The output
// is in telem.LeadingDomain when a counted sample is.
//
// An arrival-timed input makes no output, never leads, and has no part in the
// alignment.
//
// A live join does not wait for an input that cannot change the lead. An input that can
// has stopped when no samples of it arrived for Stop, or for 3 of its usual intervals
// between arrivals if that is longer. The first time after its last push in which every
// fast input was quiet past its own limit does not count. Before the first push of an
// input, the join also waits where it would pass a loaded sample that a push can still
// bring. The first stamp that it passes does not wait so. A sample that arrives after
// the join passed its stamp counts 1 ns after the last passed stamp, or makes no output
// when the join passed it as a loaded one.
const Automatic = -1

// Stop is the longest interval between two samples over which an input leads.
const Stop = 1500 * telem.Millisecond

// LookBack is the number of samples before its first output that a join with no primary
// needs of each input: the intervals of a median and the sample that starts them.
const LookBack = intervals + 1

const (
	// fastest is the longest median interval of a fast input.
	fastest = Stop / 2
	// intervals is the number of intervals that a median is over.
	intervals = 16
	// leadingBit marks the alignment of data that is not stored.
	leadingBit = telem.Alignment(telem.LeadingDomain) << 32
	// window is the most samples that a join looks at in bulk after a short stretch.
	window = 64
	// frames is the number of usual intervals between arrivals after which a live input
	// has stopped.
	frames = 3
)

// auto is the state of a join with no primary.
type auto struct {
	inputs []timed
	// bulk is true when Next can join samples of several inputs on one clock in bulk,
	// and window is the most samples that it looks at for that at once.
	bulk   bool
	window int
	// paces holds the pace of each input over a settled stretch, span is the most
	// samples of an input that the search for one looks at, and single is the number of
	// stamps to join one at a time before the next search.
	paces        []pace
	span, single int
	to           telem.TimeStamp
	now          func() telem.TimeStamp
	// passed is the last stamp that the join passed, and until that of the last call to
	// Next. Both are before the first stamp there is until then.
	passed, until telem.TimeStamp
	// wake is when the input that the next stamp waits for has stopped, or 0 when no
	// stamp waits.
	wake telem.TimeStamp
	// running is a buffer for the fast inputs that run at a stamp, and unknown for
	// those that run at it if they send again in time.
	running, unknown []running
	// started is true once a fast input has pushed to a live join.
	started bool
	// newest is a buffer for the inputs that hold the newest sample on each clock.
	newest []int
	// counted is a buffer for the samples that the number of an output counts.
	counted []sample
	// clocks is a buffer for the clock that each input is on.
	clocks []uint32
	// domains holds each domain that the outputs of a whole join have had.
	domains set.Set[uint32]
}

// timed is the timing of an input of a join with no primary.
type timed struct {
	// samples holds the last intervals between samples, as of the held sample.
	samples median
	// arrivals holds the last intervals between pushes, and arrived the time of the
	// last push, or of the join's start before one.
	arrivals median
	arrived  telem.TimeStamp
	// quietFrom is the time from which its stop counts: arrived, moved on by the first
	// pause of the fast inputs after it.
	quietFrom telem.TimeStamp
	pushed    bool
	held      sample
}

// sample is what the number of an output takes from a sample.
type sample struct {
	clock     uint32
	alignment telem.Alignment
}

// running is an input that is fast.
type running struct {
	place  int
	median telem.TimeSpan
	// own is true when the input has a sample at the stamp.
	own bool
}

// automate makes j a join with no primary.
func (j *Join) automate(cfg Config) error {
	if cfg.Live && cfg.Now == nil {
		return errors.Wrap(
			validate.ErrValidation,
			"a live join with no primary needs a clock",
		)
	}
	a := &auto{
		inputs:  make([]timed, len(cfg.Inputs)),
		bulk:    len(cfg.Inputs) > 1,
		window:  window,
		paces:   make([]pace, len(cfg.Inputs)),
		span:    window,
		to:      cfg.To,
		now:     cfg.Now,
		passed:  math.MinInt64,
		until:   math.MinInt64,
		domains: make(set.Set[uint32]),
	}
	if a.to == 0 {
		a.to = telem.TimeStampMax
	}
	stamped := false
	for i, in := range cfg.Inputs {
		stamped = stamped || !in.ArrivalTimed
		a.bulk = a.bulk && !in.DataType.IsVariable() && !in.ArrivalTimed
		if cfg.Live {
			a.inputs[i].arrived = cfg.Now()
			a.inputs[i].quietFrom = a.inputs[i].arrived
		}
	}
	if !stamped {
		return errors.Wrap(
			validate.ErrValidation,
			"a join with no primary needs an input that is not arrival-timed",
		)
	}
	j.auto = a
	return nil
}

// Wake returns when a live join with no primary has an output to make with no further
// push, and false when it has none. The caller then calls Next at that time.
func (j *Join) Wake() (telem.TimeStamp, bool) {
	if j.auto == nil || j.auto.wake == 0 {
		return 0, false
	}
	return j.auto.wake, true
}

// arrive records a push of input i.
func (j *Join) arrive(i int) {
	a := j.auto
	if a.now == nil {
		return
	}
	in, now := &a.inputs[i], a.now()
	if !in.pushed || now > in.arrived+telem.TimeStamp(Stop) {
		j.resume(i, now)
	}
	if in.pushed && now > in.arrived {
		in.arrivals.add(telem.TimeSpan(now - in.arrived))
	}
	in.arrived, in.pushed = max(in.arrived, now), true
	in.quietFrom = in.arrived
}

// start counts the stop time of each input that has not pushed from the first push of a
// fast one. So inputs that were all quiet since the join's start wait for each other. A
// push of a slow input, such as a button, does not start the wait again.
func (j *Join) start() {
	a := j.auto
	for i := range a.inputs {
		if !a.inputs[i].pushed || !j.fast(i) {
			continue
		}
		a.started = true
		for k := range a.inputs {
			if in := &a.inputs[k]; !in.pushed {
				in.quietFrom = max(in.quietFrom, a.inputs[i].arrived)
			}
		}
	}
}

// resume leaves the pause that a push of input i ends out of the stop times. A pause is
// the time since the last push of a fast input, when i is fast and each fast input that
// has pushed is past stopsAt. An input that stopped before the pause stays stopped. The
// stop time of an input moves only once until it pushes again. Else a dead input beside
// one that pushes in bursts would start again at each burst.
func (j *Join) resume(i int, now telem.TimeStamp) {
	if !j.fast(i) {
		return
	}
	last := telem.TimeStampMin
	for k := range j.auto.inputs {
		in := &j.auto.inputs[k]
		if !in.pushed || !j.fast(k) {
			continue
		}
		if now < in.stopsAt() {
			return
		}
		last = max(last, in.arrived)
	}
	for k := range j.auto.inputs {
		in := &j.auto.inputs[k]
		if in.pushed && in.quietFrom == in.arrived && last < in.stopsAt() && j.fast(k) {
			in.quietFrom += now - last
		}
	}
}

// fast reports whether input i is fast at its newest sample.
func (j *Join) fast(i int) bool {
	in := j.inputs[i]
	if in.arrivalTimed {
		return false
	}
	m, ok := j.auto.inputs[i].samples.at(in, len(in.stamps))
	return ok && m <= fastest
}

// stopsAt returns the first time at which t has stopped if no samples of it arrive.
func (t *timed) stopsAt() telem.TimeStamp {
	limit := Stop
	if usual, ok := t.arrivals.low(); ok {
		limit = max(limit, frames*usual)
	}
	return t.quietFrom + telem.TimeStamp(limit) + 1
}

// nextAutomatic is Next for a join with no primary.
func (j *Join) nextAutomatic(until telem.TimeStamp, out *Output) {
	a := j.auto
	a.until, a.wake = until, 0
	if j.live && !a.started {
		j.start()
	}
	for {
		if n := j.together(until); n > 0 {
			j.emitTogether(n, out)
			continue
		}
		stamp, ok := j.earliest()
		if !ok || stamp > until {
			break
		}
		// A late sample counts after the last passed stamp.
		stamp = max(stamp, a.passed+1)
		switch {
		case stamp < j.from || stamp >= a.to:
			j.passAll(stamp)
		case j.absent(stamp, out):
			j.passAll(stamp)
			j.joined = false
		default:
			if place, end, ok := j.settled(stamp, until); ok {
				j.emitSettled(place, end, out)
				continue
			}
			lead, ok := j.lead(stamp)
			if !ok {
				j.compact()
				return
			}
			j.passAll(stamp)
			if lead.place < 0 || lead.own {
				j.emitHeld(j.number(lead.place), stamp, out)
			}
		}
	}
	j.compact()
}

// compact drops the passed samples of each input.
func (j *Join) compact() {
	for _, in := range j.inputs {
		in.compact()
	}
}

// earliest returns the stamp of the earliest pushed sample that the join has not
// passed.
func (j *Join) earliest() (telem.TimeStamp, bool) {
	var (
		stamp telem.TimeStamp
		found bool
	)
	for _, in := range j.inputs {
		k := in.first
		for in.loaded && k < len(in.stamps) && in.stamps[k] <= in.loadedTo {
			k++
		}
		if k < len(in.stamps) && (!found || in.stamps[k] < stamp) {
			stamp, found = in.stamps[k], true
		}
	}
	return stamp, found
}

// absent adds to out each input that has no sample at or before stamp, and reports
// whether there is one.
func (j *Join) absent(stamp telem.TimeStamp, out *Output) bool {
	missing := false
	for i, in := range j.inputs {
		if in.full || in.first < len(in.stamps) && in.stamps[in.first] <= stamp {
			continue
		}
		missing = true
		if !slices.Contains(out.Missing, i) {
			out.Missing = append(out.Missing, i)
		}
	}
	return missing
}

// passAll moves the held sample of each input to its last sample at or before stamp.
func (j *Join) passAll(stamp telem.TimeStamp) {
	for i, in := range j.inputs {
		k := in.first
		if k == len(in.stamps) || in.stamps[k] > stamp {
			continue
		}
		t := &j.auto.inputs[i]
		k = t.samples.through(in, stamp)
		t.held = sample{clock: in.clocks[k-1], alignment: in.alignments[k-1]}
		in.skip(k - in.first)
	}
	j.auto.passed = stamp
}

// through adds to m the intervals of in between its held sample and its last sample at
// or before stamp. It returns the position after that sample.
func (m *median) through(in *input, stamp telem.TimeStamp) int {
	k, last, full := in.first, in.heldStamp, in.full
	for ; k < len(in.stamps) && in.stamps[k] <= stamp; k++ {
		if full {
			m.add(telem.TimeSpan(in.stamps[k] - last))
		}
		last, full = in.stamps[k], true
	}
	return k
}

// together returns how many of the next samples Next can join in bulk: each input has a
// sample at each of their stamps, with one alignment and on one clock.
func (j *Join) together(until telem.TimeStamp) int {
	a, first := j.auto, j.inputs[0]
	if !a.bulk || first.first == len(first.stamps) {
		return 0
	}
	stamps, alignments := first.stamps[first.first:], first.alignments[first.first:]
	clocks, others := first.clocks[first.first:], j.inputs[1:]
	if stamps[0] <= a.passed || stamps[0] < j.from {
		return 0
	}
	n := min(len(stamps), a.window)
	for _, in := range j.inputs {
		k := in.first
		if k == len(in.stamps) || in.stamps[k] != stamps[0] ||
			in.alignments[k] != alignments[0] || in.clocks[k] != clocks[0] ||
			in.loaded && stamps[0] <= in.loadedTo {
			return 0
		}
		n = min(n, len(in.stamps)-k)
	}
	whole := n
	if end := min(until, a.to-1); stamps[n-1] > end {
		n = sort.Search(n, func(k int) bool { return stamps[k] > end })
	}
	n = contiguous(alignments[:n], 0)
	if n > 1 {
		n = 1 + prefix(clocks[1:n], clocks)
	}
	for _, in := range others {
		n = prefix(in.stamps[in.first:in.first+n], stamps)
		n = prefix(in.alignments[in.first:in.first+n], alignments)
		n = prefix(in.clocks[in.first:in.first+n], clocks)
	}
	// Of the samples of an input at one stamp only the last counts, so the stretch ends
	// before a repeat.
	for k := 1; k < n; k++ {
		if stamps[k] == stamps[k-1] {
			n = k - 1
		}
	}
	for _, in := range j.inputs {
		if end := in.first + n; n > 0 && end < len(in.stamps) &&
			in.stamps[end] == in.stamps[end-1] {
			n--
		}
	}
	if n == whole {
		a.window = min(2*a.window, most)
	} else {
		a.window = window
	}
	return n
}

// prefix returns how many elements of a, from the first, equal those of b, which is at
// least as long.
func prefix[T types.Sized](a, b []T) int {
	// A comparison of the bytes is several times as fast as one of the elements.
	if bytes.Equal(
		unsafe.CastSlice[T, byte](a),
		unsafe.CastSlice[T, byte](b[:len(a)]),
	) {
		return len(a)
	}
	n := 0
	for a[n] == b[n] {
		n++
	}
	return n
}

// emitTogether joins the next n samples of the inputs, which together counted.
func (j *Join) emitTogether(n int, out *Output) {
	a, first := j.auto, j.inputs[0]
	a.counted = append(a.counted[:0], sample{
		clock:     first.clocks[first.first],
		alignment: first.alignments[first.first],
	})
	alignment := numberOf(a.counted, nil)
	// The samples past the last sample index of the domain are for the next call.
	n = int(min(int64(n), 1<<32-int64(alignment.SampleIndex())))
	stamps := first.stamps[first.first : first.first+n]
	run := j.runAt(out, alignment, stamps[0])
	j.record(run, telem.AlignmentStretch{First: alignment, Step: 1, Count: n})
	run.Time.Data = append(
		run.Time.Data,
		unsafe.CastSlice[telem.TimeStamp, byte](stamps)...,
	)
	run.Time.TimeRange.End = after(stamps[n-1])
	for i, in := range j.inputs {
		values := &run.Values[i]
		start := in.first * in.density
		values.Data = append(values.Data, in.data[start:start+n*in.density]...)
		t := &a.inputs[i]
		t.samples.extend(in.heldStamp, in.full, stamps)
		t.held = sample{
			clock:     in.clocks[in.first+n-1],
			alignment: in.alignments[in.first+n-1],
		}
		in.skip(n)
	}
	a.passed = first.heldStamp
	j.last, j.joined = alignment+telem.Alignment(n-1), true
}

// lead returns the input that leads at stamp, with place -1 when none does. It returns
// false when that depends on samples that the join does not have yet.
func (j *Join) lead(stamp telem.TimeStamp) (running, bool) {
	a := j.auto
	if j.onOneClock(stamp) {
		return running{place: -1}, !j.unsent(stamp)
	}
	a.running, a.unknown = a.running[:0], a.unknown[:0]
	for i, in := range j.inputs {
		if in.arrivalTimed {
			continue
		}
		k, last := in.first, in.heldStamp
		for ; k < len(in.stamps) && in.stamps[k] <= stamp; k++ {
			last = in.stamps[k]
		}
		m, ok := a.inputs[i].samples.at(in, k)
		if !ok || m > fastest {
			continue
		}
		r := running{place: i, median: m, own: last == stamp}
		switch {
		case in.loaded && !in.pushed && j.waits(i):
			a.unknown = append(a.unknown, r)
		case r.own:
			a.running = append(a.running, r)
		case k < len(in.stamps):
			if telem.TimeSpan(in.stamps[k]-last) <= Stop {
				a.running = append(a.running, r)
			}
		case !j.live:
			if telem.TimeSpan(a.until-last) < Stop {
				a.unknown = append(a.unknown, r)
			}
		case j.waits(i):
			a.unknown = append(a.unknown, r)
		}
	}
	least := telem.TimeSpanMax
	for _, r := range a.running {
		least = min(least, r.median)
	}
	lead, known := first(a.running, least), true
	for _, u := range a.unknown {
		// Several unknown inputs together change the lead only if one alone does.
		if !u.changes(lead, least) {
			continue
		}
		known = false
		if j.live {
			a.wakeFor(u.place)
		}
	}
	return lead, known && (lead.place >= 0 || !j.unsent(stamp))
}

// waits reports whether a live join waits for samples of input i: the input has not
// stopped, and no input keeps more pushed samples than a live join may.
func (j *Join) waits(i int) bool {
	return j.live && j.auto.now() < j.auto.inputs[i].stopsAt() &&
		!slices.ContainsFunc(j.inputs, func(in *input) bool {
			return in.pushed && in.over()
		})
}

// unsent reports whether an input has a loaded sample between the last passed stamp and
// stamp that its first push can still bring. With no lead, that sample makes an output.
// It sets wake to when that input has stopped.
func (j *Join) unsent(stamp telem.TimeStamp) bool {
	passed, found := j.auto.passed, false
	for i, in := range j.inputs {
		if !in.loaded || in.pushed || passed == math.MinInt64 {
			continue
		}
		next := in.stamps[in.first:]
		k := sort.Search(len(next), func(k int) bool { return next[k] > passed })
		if k < len(next) && next[k] < stamp && j.waits(i) {
			j.auto.wakeFor(i)
			found = true
		}
	}
	return found
}

// wakeFor sets wake to when input i has stopped, unless it is earlier.
func (a *auto) wakeFor(i int) {
	if at := a.inputs[i].stopsAt(); a.wake == 0 || at < a.wake {
		a.wake = at
	}
}

// onOneClock reports whether there are several inputs that are not arrival-timed, and
// the last sample of each at or before stamp is on one clock.
func (j *Join) onOneClock(stamp telem.TimeStamp) bool {
	var (
		shared uint32
		n      int
	)
	for i, in := range j.inputs {
		if in.arrivalTimed {
			continue
		}
		clock := j.auto.inputs[i].held.clock
		for k := in.first; k < len(in.stamps) && in.stamps[k] <= stamp; k++ {
			clock = in.clocks[k]
		}
		if n > 0 && clock != shared {
			return false
		}
		shared = clock
		n++
	}
	return n > 1
}

// leads reports whether r can lead beside an input whose median is least.
func (r running) leads(least telem.TimeSpan) bool { return 5*r.median <= 7*least }

// changes reports whether lead, the first of the running inputs whose least median is
// least, is another one when r runs too.
func (r running) changes(lead running, least telem.TimeSpan) bool {
	if lead.place < 0 {
		return r.leads(min(least, r.median))
	}
	return r.place < lead.place && r.leads(min(least, r.median)) ||
		!lead.leads(r.median)
}

// first returns the first of rs that can lead beside an input whose median is least, or
// one with place -1.
func first(rs []running, least telem.TimeSpan) running {
	for _, r := range rs {
		if r.leads(least) {
			return r
		}
	}
	return running{place: -1}
}

// number returns the alignment of an output of the held samples that the input at place
// leads, or of one with no lead for -1.
func (j *Join) number(place int) telem.Alignment {
	a := j.auto
	a.newest, a.counted, a.clocks = a.newest[:0], a.counted[:0], a.clocks[:0]
	for i, in := range j.inputs {
		if in.arrivalTimed {
			continue
		}
		held := a.inputs[i].held
		a.clocks = append(a.clocks, held.clock)
		if place >= 0 && held.clock != a.inputs[place].held.clock {
			continue
		}
		at, found := a.newestOn(held.clock)
		if !found {
			a.newest = slices.Insert(a.newest, at, i)
			continue
		}
		// Samples that repeat a stamp are 1 ns apart in a calculation that one of them
		// leads, so its output of the first is beside the last of an input.
		other := a.newest[at]
		if cmp.Or(
			cmp.Compare(in.heldStamp, j.inputs[other].heldStamp),
			cmp.Compare(a.inputs[other].held.alignment, held.alignment),
		) > 0 {
			a.newest[at] = i
		}
	}
	for _, i := range a.newest {
		a.counted = append(a.counted, a.inputs[i].held)
	}
	return numberOf(a.counted, a.clocks)
}

// newestOn returns the position in newest of the input on clock, and true when newest
// holds one.
func (a *auto) newestOn(clock uint32) (int, bool) {
	return slices.BinarySearchFunc(a.newest, clock, func(i int, clock uint32) int {
		return cmp.Compare(a.inputs[i].held.clock, clock)
	})
}

// numberOf returns the alignment of an output that counted makes, in the order of their
// clocks. clocks holds the clock of each input. The domain is a hash of the clocks and
// domains of counted, so it changes when one of them does, and its sample index steps
// with each of theirs. With more than one counted, the domain also changes when an
// input moves to another clock, as the sum of their sample indexes can fall.
func numberOf(counted []sample, clocks []uint32) telem.Alignment {
	var (
		hash    uint64 = 14695981039346656037
		samples uint64
		leading telem.Alignment
	)
	// FNV-1a over 32 bit words.
	add := func(word uint32) { hash = (hash ^ uint64(word)) * 1099511628211 }
	for _, s := range counted {
		add(s.clock)
		add(s.alignment.DomainIndex())
		samples += uint64(s.alignment.SampleIndex())
		leading |= s.alignment & leadingBit
	}
	if len(counted) > 1 {
		for _, clock := range clocks {
			add(clock)
		}
	}
	domain := mix(hash)
	samples += domain & (1<<28 - 1)
	// Past the last sample index, a new domain starts at index 0.
	if carry := uint32(samples >> 32); carry > 0 {
		add(carry)
		domain = mix(hash)
	}
	return leading | telem.NewAlignment(uint32(domain>>33), uint32(samples))
}

// mix returns h with each of its bits spread over all of them, by the last steps of
// splitmix64: keys that are near give hashes that are near without it.
func mix(h uint64) uint64 {
	h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
	h = (h ^ h>>27) * 0x94d049bb133111eb
	return h ^ h>>31
}

// median holds the last intervals.
type median struct {
	// last holds the intervals, the oldest at next once it is full, and sorted the same
	// ones in order, unless stale is true.
	last, sorted [intervals]telem.TimeSpan
	n, next      int
	stale        bool
}

// add adds an interval, in place of the oldest one when m is full.
func (m *median) add(interval telem.TimeSpan) {
	m.sort()
	if m.n == intervals && m.last[m.next] == interval {
		m.next = (m.next + 1) % intervals
		return
	}
	sorted := m.sorted[:m.n]
	if m.n == intervals {
		at, _ := slices.BinarySearch(sorted, m.last[m.next])
		copy(sorted[at:], sorted[at+1:])
		sorted = sorted[:m.n-1]
	} else {
		m.n++
	}
	at, _ := slices.BinarySearch(sorted, interval)
	copy(m.sorted[at+1:m.n], m.sorted[at:])
	m.sorted[at] = interval
	m.last[m.next] = interval
	m.next = (m.next + 1) % intervals
}

// extend adds the intervals between stamps, and the one from last to the first of them
// when full is true. It leaves the order for the next use.
func (m *median) extend(last telem.TimeStamp, full bool, stamps []telem.TimeStamp) {
	for k := max(0, len(stamps)-intervals); k < len(stamps); k++ {
		if k > 0 {
			last = stamps[k-1]
		} else if !full {
			continue
		}
		m.last[m.next] = telem.TimeSpan(stamps[k] - last)
		m.next = (m.next + 1) % intervals
		m.n = min(m.n+1, intervals)
		m.stale = true
	}
}

// same reports whether m and other hold the same intervals in the same order.
func (m *median) same(other *median) bool {
	if m.n != other.n {
		return false
	}
	for k := range m.n {
		if m.last[(m.next+intervals-1-k)%intervals] !=
			other.last[(other.next+intervals-1-k)%intervals] {
			return false
		}
	}
	return true
}

// sort puts the intervals in order when they are stale.
func (m *median) sort() {
	if !m.stale {
		return
	}
	m.sorted = m.last
	slices.Sort(m.sorted[:m.n])
	m.stale = false
}

// low returns the lower of the two middle intervals, so that one long pause among two
// intervals does not count, and false for fewer than 2.
func (m *median) low() (telem.TimeSpan, bool) {
	if m.n < 2 {
		return 0, false
	}
	m.sort()
	return m.sorted[(m.n-1)/2], true
}

// of returns the median of the intervals, rounded down, and false for fewer than 2.
func (m *median) of() (telem.TimeSpan, bool) {
	lower, upper, ok := m.middles()
	return middle(lower, upper), ok
}

// middles returns the two middle intervals, which are the same one when their number is
// odd, and false for fewer than 2.
func (m *median) middles() (lower, upper telem.TimeSpan, ok bool) {
	if m.n < 2 {
		return 0, 0, false
	}
	m.sort()
	return m.sorted[(m.n-1)/2], m.sorted[m.n/2], true
}

// at returns what of does once the join passes the samples of in before position k. It
// adds none of them, as pushes can still add samples before the last of them.
func (m *median) at(in *input, k int) (telem.TimeSpan, bool) {
	switch added := k - in.first; {
	case added == 0 || added == 1 && !in.full:
		return m.of()
	case added == 1:
		return m.with(telem.TimeSpan(in.stamps[in.first] - in.heldStamp))
	}
	next := *m
	next.through(in, in.stamps[k-1])
	return next.of()
}

// with returns what of does once interval is added, without a copy of the intervals.
func (m *median) with(interval telem.TimeSpan) (telem.TimeSpan, bool) {
	m.sort()
	n, dropped := m.n+1, m.n
	if m.n == intervals {
		n = intervals
		dropped, _ = slices.BinarySearch(m.sorted[:], m.last[m.next])
	}
	if n < 2 {
		return 0, false
	}
	// place is the position of interval among the others that stay.
	place, _ := slices.BinarySearch(m.sorted[:m.n], interval)
	if place > dropped {
		place--
	}
	nth := func(k int) telem.TimeSpan {
		if k == place {
			return interval
		}
		if k > place {
			k--
		}
		if k >= dropped {
			k++
		}
		return m.sorted[k]
	}
	return middle(nth((n-1)/2), nth(n/2)), true
}

// middle returns the mean of low and high, rounded down.
func middle(low, high telem.TimeSpan) telem.TimeSpan { return low + (high-low)/2 }
