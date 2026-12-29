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
	"encoding/json/v2"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The lead vectors are for the C++ join too.
const (
	leadVectorsPath     = "../../../x/testdata/hold/lead.json"
	leadLiveVectorsPath = "../../../x/testdata/hold/lead_live.json"
)

type leadOutput struct {
	Stamp   telem.TimeStamp `json:"stamp"`
	Samples []int           `json:"samples"`
	Number  telem.Alignment `json:"number"`
}

type leadVector struct {
	Name   string `json:"name"`
	Inputs []struct {
		Stamps  []string          `json:"stamps"`
		Clocks  []uint32          `json:"clocks"`
		Numbers []telem.Alignment `json:"numbers"`
	} `json:"inputs"`
	From string `json:"from"`
	To   string `json:"to"`
	// Parts holds more bounds to read.
	Parts [][2]string `json:"parts"`
	// Series is how many series the outputs make.
	Series  int          `json:"series"`
	Outputs []leadOutput `json:"outputs"`
}

// parse returns the stamp that s holds, or 0 for none.
func parse(s string) telem.TimeStamp {
	GinkgoHelper()
	if s == "" {
		return 0
	}
	var t telem.TimeStamp
	Expect(json.Unmarshal([]byte(s), &t)).To(Succeed())
	return t
}

func parseAll(ss []string) []telem.TimeStamp {
	GinkgoHelper()
	ts := make([]telem.TimeStamp, len(ss))
	for i, s := range ss {
		ts[i] = parse(s)
	}
	return ts
}

// leadInput is the samples of one input, each with the value of its position.
type leadInput struct {
	stamps  []telem.TimeStamp
	clocks  []uint32
	numbers []telem.Alignment
}

// numbered returns an input whose alignments follow start.
func numbered(clock uint32, start telem.Alignment, stamps []telem.TimeStamp) leadInput {
	in := leadInput{stamps: stamps}
	for k := range stamps {
		in.clocks = append(in.clocks, clock)
		in.numbers = append(in.numbers, start+telem.Alignment(k))
	}
	return in
}

// pushWhole pushes the samples of in from from to to as input i of j, in a push for
// each clock.
func (in leadInput) pushWhole(j *join.Join, i, from, to int) {
	GinkgoHelper()
	for from < to {
		end := from + 1
		for end < to && in.clocks[end] == in.clocks[from] {
			end++
		}
		vs := make([]float64, end-from)
		for k := range vs {
			vs[k] = float64(from + k)
		}
		t := telem.NewSeries(in.stamps[from:end])
		t.Clock = in.clocks[from]
		var numbers telem.Alignments
		for _, number := range in.numbers[from:end] {
			numbers = numbers.Append(telem.AlignmentStretch{First: number, Count: 1})
		}
		Expect(j.PushNumbered(i, telem.NewSeries(vs), t, numbers)).To(Succeed())
		from = end
	}
}

// push pushes the samples of in from from to to as input i of j, in a push for each
// stretch of alignments on one clock.
func (in leadInput) push(j *join.Join, i, from, to int) {
	GinkgoHelper()
	in.add(j.Push, i, from, to)
}

// stretch returns the end of the first stretch of alignments on one clock among the
// samples of in from from to to.
func (in leadInput) stretch(from, to int) int {
	end := from + 1
	for end < to && in.numbers[end] == in.numbers[end-1]+1 &&
		in.clocks[end] == in.clocks[from] {
		end++
	}
	return end
}

// add adds the samples of in from from to to as input i of a join with its Push or
// Load, in a call for each stretch of alignments on one clock.
func (in leadInput) add(
	call func(i int, data, t telem.Series) error,
	i, from, to int,
) {
	GinkgoHelper()
	for from < to {
		end := in.stretch(from, to)
		vs := make([]float64, end-from)
		for k := range vs {
			vs[k] = float64(from + k)
		}
		t := telem.NewSeries(in.stamps[from:end])
		t.Alignment, t.Clock = in.numbers[from], in.clocks[from]
		Expect(call(i, telem.NewSeries(vs), t)).To(Succeed())
		from = end
	}
}

// leadOutputs returns the samples of out, and checks that the time range of each run
// spans its own samples.
func leadOutputs(out join.Output) []leadOutput {
	GinkgoHelper()
	all := []leadOutput{}
	for _, run := range out.Runs {
		stamps := times(run.Time)
		Expect(run.Time.TimeRange).To(Equal(telem.TimeRange{
			Start: stamps[0],
			End:   stamps[len(stamps)-1] + 1,
		}))
		vs := make([][]float64, len(run.Values))
		for i, v := range run.Values {
			vs[i] = floats(v)
		}
		numbers := slices.Collect(run.Numbers.All())
		for k, t := range stamps {
			o := leadOutput{
				Stamp:   t,
				Samples: make([]int, len(vs)),
				Number:  run.Time.Alignment + telem.Alignment(k),
			}
			if len(numbers) > 0 {
				o.Number = numbers[k]
			}
			for i := range vs {
				o.Samples[i] = int(vs[i][k])
			}
			all = append(all, o)
		}
	}
	return all
}

// readLead reads the outputs of inputs from from to to in chunks of at most size, as a
// history read does: it gives 17 samples of each input before from, and those up to
// join.Stop past to. It checks that a whole join gives the same outputs in one run.
func readLead(
	inputs []leadInput,
	from, to telem.TimeStamp,
	size int,
) []leadOutput {
	GinkgoHelper()
	want := leadOutputs(readRuns(inputs, from, to, size, false, -1))
	whole := readRuns(inputs, from, to, size, true, -1)
	Expect(len(whole.Runs)).To(BeNumerically("<=", 1))
	expectOutputs(leadOutputs(whole), want)
	return want
}

// earliest returns the input whose newest sample before next is the earliest, and the
// stamp that all inputs have reached, or -1 when each input is at its end. An input at
// its end reaches the end of the read.
func earliest(
	inputs []leadInput,
	next, end []int,
) (input int, until telem.TimeStamp) {
	input, until = -1, telem.TimeStampMax
	for i, in := range inputs {
		if next[i] == end[i] {
			continue
		}
		// The next chunk can repeat the newest stamp of this one.
		newest := telem.TimeStamp(math.MinInt64)
		if next[i] > 0 {
			newest = in.stamps[next[i]-1] - 1
		}
		if input < 0 || newest < until {
			input, until = i, newest
		}
	}
	return input, until
}

// readRuns is readLead for a join that is Whole or not. The join also has an
// arrival-timed input of the value 70 at the position constant, or none for -1.
func readRuns(
	inputs []leadInput,
	from, to telem.TimeStamp,
	size int,
	whole bool,
	constant int,
) join.Output {
	GinkgoHelper()
	all := floatInputs(len(inputs))
	if constant >= 0 {
		all = slices.Insert(
			all,
			constant,
			join.Input{DataType: telem.Float64T, ArrivalTimed: true},
		)
	}
	j := MustSucceed(join.New(join.Config{
		Inputs:  all,
		Primary: join.Automatic,
		From:    from,
		To:      to,
		Whole:   whole,
	}))
	push := leadInput.push
	if whole {
		push = leadInput.pushWhole
	}
	if constant >= 0 {
		Expect(j.Push(constant, values(70), stamps(0, 0))).To(Succeed())
	}
	next, end := make([]int, len(inputs)), make([]int, len(inputs))
	for i, in := range inputs {
		ts := in.stamps
		at, _ := slices.BinarySearch(ts, from)
		next[i], end[i] = max(0, at-17), len(ts)
		if to != 0 {
			end[i] = sort.Search(len(ts), func(k int) bool {
				return ts[k] > to+telem.TimeStamp(join.Stop)
			})
		}
		end[i] = max(end[i], next[i])
	}
	var out join.Output
	for {
		input, until := earliest(inputs, next, end)
		if input < 0 {
			j.Next(telem.TimeStampMax, &out)
			return out
		}
		j.Next(until, &out)
		to := min(end[input], next[input]+size)
		place := input
		if constant >= 0 && place >= constant {
			place++
		}
		push(inputs[input], j, place, next[input], to)
		next[input] = to
	}
}

// streamLead gives a live join the samples of inputs in time order, each at its stamp,
// and calls Next after each stamp and at each Wake.
func streamLead(inputs []leadInput) []leadOutput {
	GinkgoHelper()
	stamps := leadStamps(inputs)
	now := stamps[0]
	j := MustSucceed(join.New(join.Config{
		Inputs:  floatInputs(len(inputs)),
		Primary: join.Automatic,
		Live:    true,
		Now:     func() telem.TimeStamp { return now },
	}))
	var out join.Output
	wakeUntil := func(t telem.TimeStamp) {
		GinkgoHelper()
		for {
			wake, ok := j.Wake()
			if !ok || wake >= t {
				return
			}
			Expect(wake).To(BeNumerically(">", now))
			now = wake
			j.Next(telem.TimeStampMax, &out)
		}
	}
	next := make([]int, len(inputs))
	for _, t := range stamps {
		wakeUntil(t)
		now = t
		for i, in := range inputs {
			to := next[i]
			for to < len(in.stamps) && in.stamps[to] == t {
				to++
			}
			in.push(j, i, next[i], to)
			next[i] = to
		}
		j.Next(telem.TimeStampMax, &out)
	}
	wakeUntil(telem.TimeStampMax)
	return leadOutputs(out)
}

// leadStamps returns the stamps of all inputs in order.
func leadStamps(inputs []leadInput) []telem.TimeStamp {
	var all []telem.TimeStamp
	for _, in := range inputs {
		all = append(all, in.stamps...)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// expectOutputs fails at the first output that differs, as a diff of all is too long.
func expectOutputs(got, want []leadOutput) {
	GinkgoHelper()
	for k := range min(len(got), len(want)) {
		Expect(got[k]).To(Equal(want[k]), "output %d", k)
	}
	Expect(got).To(HaveLen(len(want)))
}

// series returns how many series outputs make, a new one where the number does not step
// by 1.
func series(outputs []leadOutput) int {
	n := 0
	for k, o := range outputs {
		if k == 0 || o.Number != outputs[k-1].Number+1 {
			n++
		}
	}
	return n
}

func between(outputs []leadOutput, from, to telem.TimeStamp) []leadOutput {
	return slices.DeleteFunc(slices.Clone(outputs), func(o leadOutput) bool {
		return o.Stamp < from || o.Stamp >= to
	})
}

var _ = Describe("Lead vectors", func() {
	var file struct {
		Cases []leadVector `json:"cases"`
	}
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(leadVectorsPath)), &file)).
		To(Succeed())
	for _, v := range file.Cases {
		inputs := func() []leadInput {
			GinkgoHelper()
			all := make([]leadInput, len(v.Inputs))
			for i, in := range v.Inputs {
				all[i] = leadInput{
					stamps:  parseAll(in.Stamps),
					clocks:  in.Clocks,
					numbers: in.Numbers,
				}
			}
			return all
		}
		for _, size := range []int{1, 7, 1 << 15} {
			It("Should read history that "+v.Name, func() {
				got := readLead(inputs(), parse(v.From), parse(v.To), size)
				expectOutputs(got, v.Outputs)
				if v.Series > 0 {
					Expect(series(got)).To(Equal(v.Series))
				}
			})
		}
		if v.From == "" {
			It("Should stream samples in time order that "+v.Name, func() {
				expectOutputs(streamLead(inputs()), v.Outputs)
			})
		}
		for _, r := range v.Parts {
			It("Should read a part of "+v.Name, func() {
				from, to := parse(r[0]), parse(r[1])
				got := readLead(inputs(), from, to, 100)
				expectOutputs(got, between(v.Outputs, from, to))
			})
		}
	}
})

type leadLiveSamples struct {
	Input  int      `json:"input"`
	At     string   `json:"at"`
	Stamps []string `json:"stamps"`
}

type leadLiveVector struct {
	Name   string            `json:"name"`
	Starts []telem.Alignment `json:"starts"`
	Steps  []struct {
		// Push and Load add samples to an input. A load has no time.
		Push *leadLiveSamples `json:"push"`
		Load *leadLiveSamples `json:"load"`
		Next *struct {
			At      string       `json:"at"`
			Outputs []leadOutput `json:"outputs"`
			Missing []int        `json:"missing"`
			Wake    string       `json:"wake"`
		} `json:"next"`
	} `json:"steps"`
}

var _ = Describe("Live lead vectors", func() {
	var file struct {
		Cases []leadLiveVector `json:"cases"`
	}
	Expect(json.Unmarshal(MustSucceed(os.ReadFile(leadLiveVectorsPath)), &file)).
		To(Succeed())
	for _, v := range file.Cases {
		It("Should show live that it "+v.Name, func() {
			var now telem.TimeStamp
			j := MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(len(v.Starts)),
				Primary: join.Automatic,
				Live:    true,
				Now:     func() telem.TimeStamp { return now },
			}))
			pushed := make([][]telem.TimeStamp, len(v.Starts))
			for step, s := range v.Steps {
				add, p := j.Load, s.Load
				if s.Push != nil {
					add, p = j.Push, s.Push
					now = parse(p.At)
				}
				if p != nil {
					in := p.Input
					from := len(pushed[in])
					pushed[in] = append(pushed[in], parseAll(p.Stamps)...)
					numbered(
						uint32(in+1),
						v.Starts[in],
						pushed[in],
					).add(add, in, from, len(pushed[in]))
					continue
				}
				now = parse(s.Next.At)
				var out join.Output
				j.Next(telem.TimeStampMax, &out)
				Expect(leadOutputs(out)).To(Equal(s.Next.Outputs), "step %d", step)
				Expect(out.Missing).To(Equal(s.Next.Missing), "step %d", step)
				wake, ok := j.Wake()
				Expect(ok).To(Equal(s.Next.Wake != ""), "step %d", step)
				Expect(wake).To(Equal(parse(s.Next.Wake)), "step %d", step)
			}
		})
	}
})

// numberOf returns the number of an output that counts the sample of each clock.
func numberOf(counted map[uint32]uint64, clocks ...uint32) telem.Alignment {
	const prime = 1099511628211
	hash, sum, leading := uint64(14695981039346656037), uint64(0), uint64(0)
	for _, clock := range slices.Sorted(maps.Keys(counted)) {
		number := counted[clock]
		hash = ((hash^uint64(clock))*prime ^ number>>32) * prime
		sum += number % (1 << 32)
		leading |= number >> 63 << 63
	}
	if len(counted) > 1 {
		for _, clock := range clocks {
			hash = (hash ^ uint64(clock)) * prime
		}
	}
	mix := func(h uint64) uint64 {
		h = (h ^ h>>30) * 0xbf58476d1ce4e5b9
		h = (h ^ h>>27) * 0x94d049bb133111eb
		return h ^ h>>31
	}
	domain := mix(hash)
	sum += domain % (1 << 28)
	if carry := sum >> 32; carry > 0 {
		domain = mix((hash ^ carry) * prime)
	}
	return telem.Alignment(leading | domain>>33<<32 | sum%(1<<32))
}

// medianAt returns the median of the last 16 intervals up to ts[k], and false when
// there are fewer than 2 or the input is slow.
func medianAt(ts []telem.TimeStamp, k int) (telem.TimeStamp, bool) {
	if k < 2 {
		return 0, false
	}
	var gaps []telem.TimeStamp
	for g := max(1, k-15); g <= k; g++ {
		gaps = append(gaps, ts[g]-ts[g-1])
	}
	slices.Sort(gaps)
	n := len(gaps)
	m := (gaps[(n-1)/2] + gaps[n/2]) / 2
	return m, m <= 750*ms
}

// fastAt returns the median up to ts[k], the last sample at or before t, and false when
// the input is slow or does not run at t.
func fastAt(ts []telem.TimeStamp, k int, t telem.TimeStamp) (telem.TimeStamp, bool) {
	m, ok := medianAt(ts, k)
	return m, ok && (ts[k] == t ||
		k+1 < len(ts) && ts[k+1]-ts[k] <= telem.TimeStamp(join.Stop))
}

// fast is a fast input that runs at a stamp.
type fast struct {
	place  int
	median telem.TimeStamp
}

// leadOf returns the place of the input of running that leads, or -1 for none.
func leadOf(running []fast) int {
	if len(running) == 0 {
		return -1
	}
	least := slices.MinFunc(running, func(a, b fast) int {
		return int(a.median - b.median)
	}).median
	return running[slices.IndexFunc(running, func(f fast) bool {
		return 5*f.median <= 7*least
	})].place
}

// numberAt returns the number of the output of samples that the input at place leads,
// or of one with no lead for -1. clocks is the number of clocks that samples are on.
func numberAt(
	inputs []leadInput,
	samples []int,
	place int,
) (number telem.Alignment, clocks int) {
	// newest holds the newest sample on each clock, and of those at one stamp the one
	// with the lowest number.
	type held struct {
		stamp  telem.TimeStamp
		number telem.Alignment
	}
	newest, each := map[uint32]held{}, make([]uint32, len(inputs))
	for i, in := range inputs {
		k := samples[i]
		h := held{stamp: in.stamps[k], number: in.numbers[k]}
		other, ok := newest[in.clocks[k]]
		if !ok || h.stamp > other.stamp ||
			h.stamp == other.stamp && h.number < other.number {
			newest[in.clocks[k]] = h
		}
		each[i] = in.clocks[k]
	}
	if place >= 0 {
		clock := inputs[place].clocks[samples[place]]
		return numberOf(
			map[uint32]uint64{clock: uint64(newest[clock].number)},
		), len(newest)
	}
	counted := map[uint32]uint64{}
	for clock, h := range newest {
		counted[clock] = uint64(h.number)
	}
	return numberOf(counted, each...), len(newest)
}

// leadReference is the rule of join.Automatic as a function of all stamps.
func leadReference(
	inputs []leadInput,
) []leadOutput {
	var out []leadOutput
	for _, t := range leadStamps(inputs) {
		o := leadOutput{Stamp: t, Samples: make([]int, len(inputs))}
		var running []fast
		for i, in := range inputs {
			ts := in.stamps
			k := sort.Search(len(ts), func(k int) bool { return ts[k] > t }) - 1
			o.Samples[i] = k
			if m, ok := fastAt(ts, k, t); ok {
				running = append(running, fast{place: i, median: m})
			}
		}
		if slices.Contains(o.Samples, -1) {
			continue
		}
		place := leadOf(running)
		_, clocks := numberAt(inputs, o.Samples, -1)
		switch {
		case clocks == 1 && len(inputs) > 1:
			place = -1
		case place >= 0 && inputs[place].stamps[o.Samples[place]] != t:
			continue
		}
		o.Number, _ = numberAt(inputs, o.Samples, place)
		out = append(out, o)
	}
	return out
}

// random returns an input of 50 to 250 samples about step apart: intervals on both
// sides of the bounds of the rule, on a grid that makes inputs share stamps, with stops
// on both sides of join.Stop, repeated stamps, some of them in long stretches, and new
// domains. The intervals of some inputs are short and long in turn, as those of a
// calculation of two inputs out of step are.
func random(r *rand.Rand, clock uint32, step telem.TimeStamp) leadInput {
	var (
		in leadInput
		t  = telem.TimeStamp(10+r.IntN(20)) * 100 * ms
		a  = telem.Alignment(r.Uint64())
		// swing is how much the intervals are below and above step in turn.
		swing telem.TimeStamp
		// still is how many more samples repeat the last stamp.
		still int
	)
	if r.IntN(3) == 0 {
		swing = step * telem.TimeStamp(1+r.IntN(4)) / 5
	}
	for range 50 + r.IntN(200) {
		swing = -swing
		d := step + swing
		switch r.IntN(14) {
		case 0:
			d = telem.TimeStamp(r.Int64N(int64(2*d))) + 1
		case 1:
			if r.IntN(8) == 0 {
				d += telem.TimeStamp(1000+r.IntN(12)*100) * ms
			}
		case 2:
			if r.IntN(4) == 0 {
				d = 0
			}
		case 3:
			if r.IntN(8) == 0 {
				a += telem.NewAlignment(1, 0)
			}
		case 4:
			if r.IntN(16) == 0 {
				still = 15 + r.IntN(60)
			}
		}
		if still > 0 {
			d, still = 0, still-1
		}
		t, a = t+d, a+1
		in.stamps = append(in.stamps, t)
		in.clocks = append(in.clocks, clock)
		in.numbers = append(in.numbers, a)
	}
	return in
}

// beside returns an input on the clock of other, which can miss samples of it.
func beside(r *rand.Rand, other leadInput, clock uint32) leadInput {
	var (
		in     leadInput
		last   = telem.TimeStampMin
		misses = r.IntN(2) == 0
		// The input can also have the stamps of the other on a clock of its own, as a
		// calculation that the other leads does.
		alone = r.IntN(2) == 0
		// The input can also give each repeat of a stamp 1 ns after the one before, as
		// a calculation that names the other as primary does.
		apart = r.IntN(2) == 0
	)
	for k, t := range other.stamps {
		if misses && k > 0 && r.IntN(4) == 0 {
			continue
		}
		if apart {
			t = max(t, last+1)
		}
		last = t
		in.stamps = append(in.stamps, t)
		if alone {
			in.clocks = append(in.clocks, clock)
			in.numbers = append(in.numbers, telem.NewAlignment(clock+19, uint32(k)))
			continue
		}
		in.clocks = append(in.clocks, other.clocks[k])
		in.numbers = append(in.numbers, other.numbers[k])
	}
	return in
}

// randomInputs returns 1 to 4 random inputs, some of them on the clock of another.
func randomInputs(r *rand.Rand) []leadInput {
	inputs := make([]leadInput, 1+r.IntN(4))
	steps := []telem.TimeStamp{10, 14, 15, 100, 150, 500, 750, 760, 1000, 5000}
	for i := range inputs {
		if i > 0 && r.IntN(2) == 0 {
			inputs[i] = beside(r, inputs[r.IntN(i)], uint32(i+1))
		} else {
			inputs[i] = random(r, uint32(i+1), steps[r.IntN(len(steps))]*ms)
		}
		if r.IntN(3) == 0 {
			// The input leaves its clock, and can come back.
			in := &inputs[i]
			from := r.IntN(len(in.stamps))
			for k := from; k < min(len(in.stamps), from+1+r.IntN(80)); k++ {
				in.clocks[k] = 9
			}
		}
	}
	// Clock 9 counts the stamps of all inputs, so each of its numbers has one.
	all := leadStamps(inputs)
	for _, in := range inputs {
		for k, clock := range in.clocks {
			if clock == 9 {
				at, _ := slices.BinarySearch(all, in.stamps[k])
				in.numbers[k] = telem.NewAlignment(4, uint32(at))
			}
		}
	}
	return inputs
}

var _ = Describe("Join with no primary", func() {
	It("Should leave out a sample of a read whose stamp is before the newest one",
		func() {
			j := MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(1),
				Primary: join.Automatic,
			}))
			Expect(j.Push(0, values(1, 2, 3), stamps(0, 5, 4, 6))).To(Succeed())
			Expect(j.Push(0, values(4, 5), stamps(3, 5.5, 7))).To(Succeed())
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			got := make([]telem.TimeStamp, 0, 4)
			vs := make([]float64, 0, 4)
			for _, run := range out.Runs {
				got = append(got, times(run.Time)...)
				vs = append(vs, floats(run.Values[0])...)
			}
			Expect(got).To(Equal(times(stamps(0, 5, 6, 7))))
			Expect(vs).To(Equal([]float64{1, 3, 5}))
		},
	)

	It("Should wait for a lead however many samples of an input share a stamp", func() {
		var now telem.TimeStamp
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return now },
		}))
		lead := numbered(1, 0, []telem.TimeStamp{100 * ms, 200 * ms, 300 * ms})
		still := make([]telem.TimeStamp, 100_000)
		for k := range still {
			still[k] = 350 * ms
		}
		// The sample at 320 ms waits, as input 0 leads if it goes on.
		still[0], still[1] = 50*ms, 320*ms
		other := numbered(2, 0, still)
		other.push(j, 1, 0, 1)
		now = 300 * ms
		lead.push(j, 0, 0, 3)
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		out.Reset()
		now = 350 * ms
		for from := 1; from < len(still); from += 1000 {
			other.push(j, 1, from, min(len(still), from+1000))
			j.Next(telem.TimeStampMax, &out)
		}
		Expect(leadOutputs(out)).To(BeEmpty())
		now = MustBeOK(j.Wake())
		j.Next(telem.TimeStampMax, &out)
		got := leadOutputs(out)
		Expect(got).To(HaveLen(2))
		Expect(got[0].Stamp).To(Equal(320 * ms))
		Expect(got[0].Samples).To(Equal([]int{2, 1}))
		Expect(got[1].Stamp).To(Equal(350 * ms))
		Expect(got[1].Samples).To(Equal([]int{2, len(still) - 1}))
	})

	for run := range uint64(200) {
		It("Should read, read in part, and stream what the rule says", func() {
			r := rand.New(rand.NewPCG(run, run^0x9e3779b97f4a7c15))
			inputs := randomInputs(r)
			want := leadReference(inputs)
			if len(want) == 0 {
				return
			}
			// The numbers of a domain rise, so each of them names one stamp.
			newest := map[uint32]telem.Alignment{}
			for k, o := range want {
				domain := o.Number.DomainIndex()
				if n, ok := newest[domain]; ok {
					Expect(o.Number).To(BeNumerically(">", n), "output %d", k)
				}
				newest[domain] = o.Number
			}
			// A stream joins one stamp at a time, and a read in large chunks in
			// stretches.
			expectOutputs(readLead(inputs, 0, 0, 1+r.IntN(40)), want)
			expectOutputs(readLead(inputs, 0, 0, 1+r.IntN(400)), want)
			expectOutputs(streamLead(inputs), want)
			first, last := want[0].Stamp, want[len(want)-1].Stamp
			for range 8 {
				from := first + telem.TimeStamp(r.Int64N(int64(last-first)+1))
				to := from + 1 + telem.TimeStamp(r.Int64N(int64(last-from)+1))
				expectOutputs(
					readLead(inputs, from, to, 1+r.IntN(40)),
					between(want, from, to),
				)
				expectOutputs(
					readLead(inputs, from, to, 1+r.IntN(400)),
					between(want, from, to),
				)
			}
		})
	}

	It(
		"Should start a new domain at sample 0 where the numbers of inputs on one clock "+
			"pass the last sample index",
		func() {
			stamps := make([]telem.TimeStamp, 2000)
			for k := range stamps {
				stamps[k] = telem.TimeStamp(k+1) * ms
			}
			first := numberOf(map[uint32]uint64{1: 7 << 32})
			start := telem.NewAlignment(7, -first.SampleIndex()-1000)
			in := numbered(1, start, stamps)
			inputs := []leadInput{in, in}
			got := readLead(inputs, 0, 0, 1<<15)
			expectOutputs(got, leadReference(inputs))
			Expect(series(got)).To(Equal(2))
			Expect(got[999].Number.SampleIndex()).To(Equal(uint32(math.MaxUint32)))
			Expect(got[1000].Number.SampleIndex()).To(BeZero())
		},
	)

	It("Should read an input that sends more than 65,536 samples while it waits for "+
		"a lead that stopped", func() {
		const interval = 10 * telem.TimeStamp(telem.Microsecond)
		stamps := make([][]telem.TimeStamp, 2)
		for k := range telem.TimeStamp(200_000) {
			t := telem.TimeStamp(telem.Second) + k*interval
			if k < 1000 {
				stamps[0] = append(stamps[0], t)
			}
			stamps[1] = append(stamps[1], t+1)
		}
		inputs := []leadInput{
			numbered(1, 0, stamps[0]),
			numbered(2, telem.NewAlignment(1, 0), stamps[1]),
		}
		expectOutputs(readLead(inputs, 0, 0, 1<<15), leadReference(inputs))
	})

	It("Should not hold more than 65,536 samples of a live input behind a lead that "+
		"stopped", func() {
		now := telem.TimeStamp(telem.Second)
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return now },
		}))
		stamps := make([][]telem.TimeStamp, 2)
		for k := range telem.TimeStamp(100_000) {
			t := now + k*1000
			if k < 1000 {
				stamps[0] = append(stamps[0], t)
			}
			stamps[1] = append(stamps[1], t+1)
		}
		lead, other := numbered(1, 0, stamps[0]), numbered(2, 0, stamps[1])
		lead.push(j, 0, 0, 1000)
		other.push(j, 1, 0, 1000)
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		// The first input leads from its third sample on, and before that each sample
		// of both from the first of the second input on makes an output.
		Expect(leadOutputs(out)).To(HaveLen(3 + 998))
		out.Reset()
		other.push(j, 1, 1000, 60_000)
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Runs).To(BeEmpty())
		other.push(j, 1, 60_000, 100_000)
		j.Next(telem.TimeStampMax, &out)
		Expect(len(leadOutputs(out))).To(BeNumerically(">", 100_000-1000-1<<16-2))
	})

	It("Should give the newest value of an arrival-timed input, which makes no output",
		func() {
			now := telem.TimeStamp(telem.Second)
			inputs := floatInputs(3)
			inputs[1].ArrivalTimed = true
			j := MustSucceed(join.New(join.Config{
				Inputs:  inputs,
				Primary: join.Automatic,
				Live:    true,
				Now:     func() telem.TimeStamp { return now },
			}))
			in := numbered(4, telem.NewAlignment(1, 0), []telem.TimeStamp{now, now + 1})
			in.push(j, 0, 0, 1)
			in.push(j, 2, 0, 1)
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(BeEmpty())
			Expect(out.Missing).To(Equal([]int{1}))
			out.Reset()
			Expect(j.Push(1, values(70), stamps(0, 0))).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			Expect(out.Runs).To(BeEmpty())
			in.push(j, 0, 1, 2)
			in.push(j, 2, 1, 2)
			j.Next(telem.TimeStampMax, &out)
			Expect(leadOutputs(out)).To(Equal([]leadOutput{{
				Stamp:   now + 1,
				Samples: []int{1, 70, 1},
				Number:  numberOf(map[uint32]uint64{4: 1<<32 + 1}),
			}}))
		},
	)

	It("Should give no output to a stored sample that loads after a push", func() {
		const s = telem.SecondTS
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return 10 * s },
		}))
		in := numbered(2, 0, []telem.TimeStamp{5 * s, 7 * s, 10 * s})
		in.push(j, 1, 2, 3)
		Expect(j.Load(1, values(0, 1), telem.NewSeries(in.stamps[:2]))).To(Succeed())
		numbered(1, 0, []telem.TimeStamp{6 * s, 11 * s}).push(j, 0, 0, 2)
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		outputs := leadOutputs(out)
		got := make([]leadOutput, 0, len(outputs))
		for _, o := range outputs {
			got = append(got, leadOutput{Stamp: o.Stamp, Samples: o.Samples})
		}
		Expect(got).To(Equal([]leadOutput{
			{Stamp: 6 * s, Samples: []int{0, 0}},
			{Stamp: 10 * s, Samples: []int{0, 2}},
			{Stamp: 11 * s, Samples: []int{1, 2}},
		}))
	})

	DescribeTable(
		"Should give an output to each sample that a push repeats after its load",
		func(stored []telem.TimeStamp, loaded int, passed bool, expected []leadOutput) {
			const s = telem.SecondTS
			now := 10 * s
			j := MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(2),
				Primary: join.Automatic,
				Live:    true,
				Now:     func() telem.TimeStamp { return now },
			}))
			first := numbered(1, 0, []telem.TimeStamp{6 * s, 8 * s, 12 * s})
			second := numbered(2, 0, stored)
			var (
				out  join.Output
				got  []leadOutput
				next = func() {
					out.Reset()
					j.Next(telem.TimeStampMax, &out)
					for _, o := range leadOutputs(out) {
						got = append(
							got,
							leadOutput{Stamp: o.Stamp, Samples: o.Samples},
						)
					}
				}
			)
			first.push(j, 0, 0, 1)
			Expect(j.Load(
				1,
				values([]float64{0, 1, 2}[:loaded]...),
				telem.NewSeries(stored[:loaded]),
			)).To(Succeed())
			next()
			if passed {
				first.push(j, 0, 1, 2)
				next()
				// The join waits for the loaded samples until input 1 has stopped.
				now = MustBeOK(j.Wake())
				next()
			}
			second.push(j, 1, 1, 2)
			second.push(j, 1, 2, 4)
			next()
			first.push(j, 0, 2, 3)
			next()
			Expect(got).To(Equal(expected))
		},
		Entry(
			"when the join did not pass it",
			[]telem.TimeStamp{
				5 * telem.SecondTS, 7 * telem.SecondTS,
				9 * telem.SecondTS, 11 * telem.SecondTS,
			},
			3,
			false,
			[]leadOutput{
				{Stamp: 6 * telem.SecondTS, Samples: []int{0, 0}},
				{Stamp: 7 * telem.SecondTS, Samples: []int{0, 1}},
				{Stamp: 9 * telem.SecondTS, Samples: []int{0, 2}},
				{Stamp: 11 * telem.SecondTS, Samples: []int{0, 3}},
				{Stamp: 12 * telem.SecondTS, Samples: []int{2, 3}},
			},
		),
		Entry(
			"but not to one that an output already held",
			[]telem.TimeStamp{
				5 * telem.SecondTS, 7 * telem.SecondTS,
				9 * telem.SecondTS, 11 * telem.SecondTS,
			},
			3,
			true,
			[]leadOutput{
				{Stamp: 6 * telem.SecondTS, Samples: []int{0, 0}},
				{Stamp: 8 * telem.SecondTS, Samples: []int{1, 1}},
				{Stamp: 9 * telem.SecondTS, Samples: []int{1, 2}},
				{Stamp: 11 * telem.SecondTS, Samples: []int{1, 3}},
				{Stamp: 12 * telem.SecondTS, Samples: []int{2, 3}},
			},
		),
		Entry(
			"once for two samples at one stamp",
			[]telem.TimeStamp{
				5 * telem.SecondTS, 7 * telem.SecondTS,
				7 * telem.SecondTS, 11 * telem.SecondTS,
			},
			3,
			false,
			[]leadOutput{
				{Stamp: 6 * telem.SecondTS, Samples: []int{0, 0}},
				{Stamp: 7 * telem.SecondTS, Samples: []int{0, 2}},
				{Stamp: 11 * telem.SecondTS, Samples: []int{0, 3}},
				{Stamp: 12 * telem.SecondTS, Samples: []int{2, 3}},
			},
		),
		Entry(
			"and one output to a late sample that the load did not have",
			[]telem.TimeStamp{
				5 * telem.SecondTS, 7 * telem.SecondTS,
				15 * telem.SecondTS / 2, 11 * telem.SecondTS,
			},
			2,
			true,
			[]leadOutput{
				{Stamp: 6 * telem.SecondTS, Samples: []int{0, 0}},
				{Stamp: 8 * telem.SecondTS, Samples: []int{1, 1}},
				{Stamp: 8*telem.SecondTS + 1, Samples: []int{1, 2}},
				{Stamp: 11 * telem.SecondTS, Samples: []int{1, 3}},
				{Stamp: 12 * telem.SecondTS, Samples: []int{2, 3}},
			},
		),
	)

	It("Should give one output for each stamp of two live inputs of one task", func() {
		var now telem.TimeStamp
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return now },
		}))
		in := numbered(1, 0, make([]telem.TimeStamp, 400))
		for k := range in.stamps {
			in.stamps[k] = telem.TimeStamp(1+k) * telem.MillisecondTS
		}
		var out join.Output
		for from := 0; from < len(in.stamps); from += 40 {
			now = in.stamps[from+39]
			in.push(j, 0, from, from+40)
			in.push(j, 1, from, from+40)
			j.Next(telem.TimeStampMax, &out)
		}
		got := leadOutputs(out)
		Expect(got).To(HaveLen(len(in.stamps)))
		for k, o := range got {
			Expect(o.Stamp).To(Equal(in.stamps[k]))
			Expect(o.Samples).To(Equal([]int{k, k}))
		}
	})

	for run := range uint64(20) {
		It("Should take the median of the last 16 random intervals", func() {
			// The first input leads while its median is at most 140 ms, 1.4 times that
			// of the second, and its intervals are on both sides of that.
			r := rand.New(rand.NewPCG(run, 16))
			uneven := make([]telem.TimeStamp, 300)
			even := make([]telem.TimeStamp, 420)
			t := telem.SecondTS
			for k := range uneven {
				uneven[k] = t
				t += 100*ms + telem.TimeStamp(r.Int64N(int64(80*ms)))
			}
			for k := range even {
				even[k] = telem.SecondTS + 1 + telem.TimeStamp(k)*100*ms
			}
			inputs := []leadInput{numbered(1, 0, uneven), numbered(2, 0, even)}
			want := leadReference(inputs)
			Expect(want).ToNot(BeEmpty())
			expectOutputs(readLead(inputs, 0, 0, 1+r.IntN(40)), want)
			expectOutputs(streamLead(inputs), want)
		})
	}

	It("Should put parts that load after a push in their order before it", func() {
		const s = telem.SecondTS
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return 10 * s },
		}))
		in := numbered(2, 0, []telem.TimeStamp{s, 3 * s / 2, 2 * s, 5 * s / 2, 3 * s})
		in.push(j, 1, 4, 5)
		Expect(j.Load(1, values(0, 1), telem.NewSeries(in.stamps[:2]))).To(Succeed())
		Expect(j.Load(1, values(2, 3), telem.NewSeries(in.stamps[2:4]))).To(Succeed())
		numbered(1, 0, []telem.TimeStamp{11 * s / 4}).push(j, 0, 0, 1)
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		outputs := leadOutputs(out)
		got := make([]leadOutput, 0, len(outputs))
		for _, o := range outputs {
			got = append(got, leadOutput{Stamp: o.Stamp, Samples: o.Samples})
		}
		// The intervals of one part are too few for input 1 to lead at 2.75 s.
		Expect(got).To(Equal([]leadOutput{{Stamp: 3 * s, Samples: []int{0, 4}}}))
	})

	It("Should count the last sample at a stamp that two loads repeat", func() {
		const s = telem.SecondTS
		inputs := []leadInput{
			numbered(1, 0, []telem.TimeStamp{11 * s / 2}),
			numbered(2, 0, []telem.TimeStamp{5 * s, 5 * s, 5 * s, 8 * s}),
		}
		j := MustSucceed(join.New(join.Config{
			Inputs:  floatInputs(2),
			Primary: join.Automatic,
			Live:    true,
			Now:     func() telem.TimeStamp { return 10 * s },
		}))
		stamps := inputs[1].stamps
		Expect(j.Load(1, values(0, 1), telem.NewSeries(stamps[:2]))).To(Succeed())
		Expect(j.Load(1, values(2), telem.NewSeries(stamps[2:3]))).To(Succeed())
		inputs[0].push(j, 0, 0, 1)
		inputs[1].push(j, 1, 3, 4)
		var out join.Output
		j.Next(telem.TimeStampMax, &out)
		samples := func(outputs []leadOutput) [][]int {
			return lo.Map(outputs, func(o leadOutput, _ int) []int { return o.Samples })
		}
		want := [][]int{{0, 2}, {0, 3}}
		Expect(samples(leadOutputs(out))).To(Equal(want))
		Expect(samples(readLead(inputs, 0, 0, 1))).To(Equal(want))
	})

	It("Should wait for a loaded sample between two stamps of an input on its clock",
		func() {
			var now telem.TimeStamp
			j := MustSucceed(join.New(join.Config{
				Inputs:  floatInputs(2),
				Primary: join.Automatic,
				Live:    true,
				Now:     func() telem.TimeStamp { return now },
			}))
			first := numbered(1, 100, times(stamps(0, 18.1, 18.3, 18.5)))
			stored := numbered(1, 97, times(stamps(0, 17.8, 17.9, 18, 18.2, 18.4)))
			sent := numbered(1, 100, times(stamps(0, 18.2, 18.4)))
			first.push(j, 0, 0, 3)
			stored.add(j.Load, 1, 0, 5)
			var out join.Output
			j.Next(telem.TimeStampMax, &out)
			Expect(leadOutputs(out)).To(HaveLen(1))
			Expect(MustBeOK(j.Wake())).To(Equal(telem.TimeStamp(join.Stop) + 1))
			out.Reset()
			sent.push(j, 1, 0, 2)
			j.Next(telem.TimeStampMax, &out)
			got := lo.Map(leadOutputs(out), func(o leadOutput, _ int) telem.TimeStamp {
				return o.Stamp
			})
			Expect(got).To(Equal(times(stamps(0, 18.2, 18.3, 18.4, 18.5))))
		},
	)

	DescribeTable("Refused configurations", func(cfg join.Config, message string) {
		cfg.Primary = join.Automatic
		Expect(join.New(cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		))
	},
		Entry("live with no clock", join.Config{
			Inputs: floatInputs(2), Live: true,
		}, "needs a clock"),
		Entry("only arrival-timed inputs", join.Config{
			Inputs: []join.Input{{DataType: telem.Float64T, ArrivalTimed: true}},
			Live:   true,
			Now:    telem.Now,
		}, "needs an input that is not arrival-timed"),
	)
})
