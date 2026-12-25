// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package join pairs the inputs of a calculation by sample time. The output takes the
// stamps and alignments of a primary input, or, with Automatic, of the inputs that lead
// at each stamp, with alignments of its own. Each other input holds its last sample at
// or before each stamp until its next sample, however long that takes. A live join
// waits for no input, except that with Automatic it waits for a lead until it stops,
// and at an open for loaded samples that a push can still bring.
package join

import (
	"slices"
	"sort"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// Input configures one input of a Join.
type Input struct {
	// DataType is the data type of the input's samples. It must have a fixed density or
	// be variable, as for strings.
	//
	// [REQUIRED]
	DataType telem.DataType
	// ArrivalTimed marks an input whose stamps do not time its samples, as for a
	// channel with no index. It holds its newest pushed sample, and Push ignores its
	// stamps. Only a live join takes one, and never as its primary.
	//
	// [OPTIONAL] - Defaults to false.
	ArrivalTimed bool
}

// Config configures a Join.
type Config struct {
	// Inputs holds the inputs, in input order.
	//
	// [REQUIRED]
	Inputs []Input
	// Primary is the index of the input whose stamps time the output, or Automatic.
	//
	// [OPTIONAL] - Defaults to 0.
	Primary int
	// From is the first stamp that gets an output. The samples before it only fill the
	// held samples.
	//
	// [OPTIONAL] - Defaults to 0.
	From telem.TimeStamp
	// To is the stamp from which on no sample gets an output. A read with no primary
	// pushes the samples up to Stop past it, as they decide which samples before it get
	// one. Only a join with no primary uses it.
	//
	// [OPTIONAL] - Defaults to telem.TimeStampMax.
	To telem.TimeStamp
	// Now returns the time at which samples arrive, by which a live join with no
	// primary finds that an input stopped.
	//
	// [REQUIRED] - for a live join with no primary.
	Now func() telem.TimeStamp
	// Live makes the join skip repeated samples. A live join drops the oldest samples
	// of an input past 65,536, or past 64 MiB of a variable-density input, so a silent
	// primary leaves memory bounded.
	//
	// [OPTIONAL] - Defaults to false.
	Live bool
	// Whole makes the outputs of all calls to Next until a Reset one run, with the
	// alignment of each output in its Numbers. Only a history join with no primary uses
	// it.
	//
	// [OPTIONAL] - Defaults to false, for a new run after each gap in the numbers.
	Whole bool
}

// Run is a stretch of joined samples whose alignments touch, or any joined samples of a
// Whole join.
type Run struct {
	// Values holds one series per input, in input order, with one sample per stamp of
	// Time.
	Values []telem.Series
	// Time holds the stamps of the samples, with the run's alignment and time range.
	Time telem.Series
	// Numbers holds the alignments of the samples in a Whole join, and is empty in
	// another one.
	Numbers telem.Alignments
	// Domains holds each domain of Numbers that the join did not give before.
	Domains []Domain
}

// Domain is a domain of the alignments of a join with no primary.
type Domain struct {
	// Index is the index of the domain.
	Index uint32
	// Sources holds the samples that the alignments count: an alignment steps by the
	// sum of the steps of its sources.
	Sources []Source
}

// Source is a domain of the samples of one clock.
type Source struct{ Clock, Domain uint32 }

// Output holds the samples that calls to Next join. Reset keeps its buffers, so an
// Output that is reset and reused allocates only when a run outgrows them or a gap
// starts a run.
type Output struct {
	// Runs holds the joined samples, a new run after each gap.
	Runs []Run
	// Missing holds the index of each input that left a stamp from From on with no
	// output, because it had no sample at or before the stamp. It holds an input once,
	// in the order the join found them.
	Missing []int
}

// Reset empties o and keeps its buffers.
func (o *Output) Reset() {
	o.Runs = o.Runs[:0]
	o.Missing = o.Missing[:0]
}

// Join pairs the samples of its inputs by sample time. It is not safe for concurrent
// use.
type Join struct {
	inputs  []*input
	primary int
	from    telem.TimeStamp
	live    bool
	whole   bool
	// last is the alignment of the last primary sample that got an output, and joined
	// is false when no sample did or a dropped stamp came after it.
	last   telem.Alignment
	joined bool
	// auto is nil when the join has a primary.
	auto *auto
	// numbered is a buffer for the alignments of a numbered push.
	numbered []telem.Alignment
}

type input struct {
	dataType telem.DataType
	// density is the size of each sample, or 0 for a variable-density input.
	density      int
	arrivalTimed bool
	// data, stamps, and alignments hold the added samples that Next has not passed,
	// from first on. Only an input that is aligned keeps alignments: the primary, or
	// each input of a history join and of a join with no primary.
	data       []byte
	stamps     []telem.TimeStamp
	alignments []telem.Alignment
	// clocks holds the clock of each added sample, from first on, with no primary.
	clocks  []uint32
	aligned bool
	first   int
	// last is the last stamp added to the input, and added is false before the first.
	last  telem.TimeStamp
	added bool
	// loadedTo is the last stamp that Load added, and loaded is false when Load added
	// none. pushedFrom is the first stamp that a push added, and pushed is false before
	// it.
	loadedTo   telem.TimeStamp
	loaded     bool
	pushedFrom telem.TimeStamp
	pushed     bool
	// held is the last sample at or before the last stamp that Next passed, and full is
	// false before there is one.
	held      []byte
	heldStamp telem.TimeStamp
	full      bool
	// offsets holds the byte of data where each sample of a variable-density input
	// starts, with its length prefix, from first on.
	offsets []int
}

// New returns a Join of cfg.
func New(cfg Config) (*Join, error) {
	if len(cfg.Inputs) == 0 {
		return nil, errors.Wrap(validate.ErrValidation, "join needs at least one input")
	}
	if cfg.Primary != Automatic &&
		(cfg.Primary < 0 || cfg.Primary >= len(cfg.Inputs)) {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"primary input %d is not one of the %d inputs",
			cfg.Primary,
			len(cfg.Inputs),
		)
	}
	j := &Join{
		inputs:  make([]*input, len(cfg.Inputs)),
		primary: cfg.Primary,
		from:    cfg.From,
		live:    cfg.Live,
		whole:   cfg.Whole,
	}
	if cfg.Whole && (cfg.Live || cfg.Primary != Automatic) {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"only a history join with no primary gives whole runs",
		)
	}
	for i, in := range cfg.Inputs {
		if err := validateInput(cfg, i); err != nil {
			return nil, err
		}
		density := int(in.DataType.Density())
		j.inputs[i] = &input{
			dataType:     in.DataType,
			density:      density,
			arrivalTimed: in.ArrivalTimed,
			held:         make([]byte, density),
			aligned:      !cfg.Live || i == cfg.Primary || cfg.Primary == Automatic,
		}
	}
	if cfg.Primary == Automatic {
		if err := j.automate(cfg); err != nil {
			return nil, err
		}
	}
	return j, nil
}

// validateInput returns why cfg cannot take its input i, or nil.
func validateInput(cfg Config, i int) error {
	in := cfg.Inputs[i]
	switch {
	case !in.DataType.IsVariable() && in.DataType.Density() == 0:
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d has data type %q, which has no known density",
			i,
			in.DataType,
		)
	case in.ArrivalTimed && i == cfg.Primary:
		return errors.Wrapf(
			validate.ErrValidation,
			"primary input %d cannot pair by arrival",
			i,
		)
	case in.ArrivalTimed && !cfg.Live:
		return errors.Wrap(validate.ErrValidation, "only a live join pairs by arrival")
	}
	return nil
}

// Load adds stored samples of input i, with their stamps in t, that the pushes do not
// bring. They fill the input's held sample, and never get an output. A live join skips
// each sample whose stamp is before the newest one. After the first push of an input
// other than the primary, it takes only the samples from before that push, and none
// once it has passed a sample of the input. A history join refuses a load after the
// input's first push. Each join refuses a load of the primary after its first push, and
// any load of an arrival-timed input.
func (j *Join) Load(i int, data, t telem.Series) error {
	if err := j.validate(i, data, t); err != nil {
		return err
	}
	in := j.inputs[i]
	switch {
	case in.arrivalTimed:
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d is arrival-timed, so it loads no samples",
			i,
		)
	case in.pushed && (!j.live || i == j.primary):
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d loads after its first push",
			i,
		)
	case in.pushed:
		j.loadBefore(i, data, t)
		return nil
	}
	j.add(i, data, t, nil, true)
	if in.added {
		in.loadedTo, in.loaded = in.last, true
	}
	return nil
}

// loadBefore puts the samples of data after the loaded samples of input i, which is not
// the primary, and before its first pushed one. It leaves out those that do not come
// between them.
func (j *Join) loadBefore(i int, data, t telem.Series) {
	in := j.inputs[i]
	if in.full && in.heldStamp >= in.pushedFrom {
		return
	}
	// The pushed samples wait aside while add appends the loaded ones.
	at, _ := slices.BinarySearch(in.stamps, in.pushedFrom)
	cut := in.size(at)
	last := in.last
	stamps, bytes := slices.Clone(in.stamps[at:]), slices.Clone(in.data[cut:])
	var offsets []int
	if in.density == 0 {
		offsets = slices.Clone(in.offsets[at:])
	}
	var (
		alignments []telem.Alignment
		clocks     []uint32
	)
	if j.auto != nil {
		alignments = slices.Clone(in.alignments[at:])
		clocks = slices.Clone(in.clocks[at:])
	}
	in.truncate(at)
	j.add(i, data, t, nil, true)
	n, _ := slices.BinarySearch(in.stamps, in.pushedFrom)
	if n > in.first {
		in.loadedTo, in.loaded = in.stamps[n-1], true
	}
	size := in.size(n)
	in.stamps = append(in.stamps[:n], stamps...)
	in.data = append(in.data[:size], bytes...)
	if in.density == 0 {
		in.offsets = in.offsets[:n]
		for _, offset := range offsets {
			in.offsets = append(in.offsets, size+offset-cut)
		}
	}
	if j.auto != nil {
		in.alignments = append(in.alignments[:n], alignments...)
		in.clocks = append(in.clocks[:n], clocks...)
	}
	in.last, in.added = last, true
}

// truncate drops the added samples of in from sample at on, none of which Next has
// passed.
func (in *input) truncate(at int) {
	in.data = in.data[:in.size(at)]
	in.stamps = in.stamps[:at]
	in.offsets = in.offsets[:min(at, len(in.offsets))]
	in.alignments = in.alignments[:min(at, len(in.alignments))]
	in.clocks = in.clocks[:min(at, len(in.clocks))]
	in.last, in.added = in.heldStamp, in.full
	if at > in.first {
		in.last, in.added = in.stamps[at-1], true
	}
}

// trim keeps at most LookBack of the added samples at the newest stamp of in, the last
// one among them. Only the last one counts, and the intervals of a median between the
// others are all 0, so a longer stretch gives the same outputs.
func (in *input) trim() {
	n := len(in.stamps)
	from := n
	for from > in.first && in.stamps[from-1] == in.last {
		from--
	}
	keep := from + LookBack - 1
	if n <= keep+1 {
		return
	}
	at := in.size(keep)
	in.data = append(in.data[:at], in.data[in.size(n-1):]...)
	in.stamps = in.stamps[:keep+1]
	in.alignments = append(in.alignments[:keep], in.alignments[n-1])
	in.clocks = append(in.clocks[:keep], in.clocks[n-1])
	if in.density == 0 {
		in.offsets = in.offsets[:keep+1]
	}
}

// unload drops the loaded samples of in from stamp on that Next has not passed.
func (in *input) unload(stamp telem.TimeStamp) {
	at, _ := slices.BinarySearch(in.stamps[in.first:], stamp)
	in.truncate(in.first + at)
	in.loadedTo, in.loaded = in.last, in.added
}

// Push adds the samples of input i, with their stamps in t. The samples take the
// alignment and clock of t, not of data. It leaves out each sample whose stamp is
// before the input's newest one. A live join also skips one whose stamp repeats the
// newest, as a stream can repeat the samples that Load added.
//
// A history join takes stamps that repeat, which a store of an older release can hold.
// Each sample of the primary gets an output at its own stamp. At a stamp that the
// primary repeats, an input with the same stamps and alignments, as one on the
// primary's clock, gives the sample of the same alignment. Each other input gives its
// last sample at the stamp. A history join holds every sample that Next has not passed,
// so the pace of the read bounds its memory.
//
// With no primary, a live sample can also repeat the last stamp of a push, and the last
// of the samples at a stamp counts. The first push of a live input then takes the place
// of the loaded samples from its first stamp on that Next has not passed, so each of
// its samples can get an output.
//
// An arrival-timed input keeps only its newest sample, and Push ignores t.
func (j *Join) Push(i int, data, t telem.Series) error {
	return j.PushNumbered(i, data, t, nil)
}

// PushNumbered is Push for samples whose alignments do not follow each other: numbers
// holds their alignments. With no numbers, the alignment of t gives them.
func (j *Join) PushNumbered(
	i int,
	data, t telem.Series,
	numbers telem.Alignments,
) error {
	if err := j.validate(i, data, t); err != nil {
		return err
	}
	if len(numbers) > 0 && int64(numbers.Len()) != t.Len() {
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d has %d numbers and %d stamps",
			i,
			numbers.Len(),
			t.Len(),
		)
	}
	in := j.inputs[i]
	if in.arrivalTimed {
		if data.Len() > 0 {
			in.held = append(in.held[:0], in.newest(data)...)
			in.full = true
		}
		return nil
	}
	if j.auto != nil && j.live && in.loaded && !in.pushed && t.Len() > 0 {
		in.unload(t.ValueAt[telem.TimeStamp](0))
	}
	from := len(in.stamps)
	j.numbered = slices.AppendSeq(j.numbered[:0], numbers.All())
	j.add(i, data, t, j.numbered, false)
	if !in.pushed && len(in.stamps) > from {
		in.pushedFrom, in.pushed = in.stamps[from], true
	}
	if j.auto != nil && t.Len() > 0 {
		in.trim()
		j.arrive(i)
	}
	return nil
}

// add appends the samples of input i. It skips each one whose stamp is before the
// input's last, or repeats it where repeats does not allow that. load is true when Load
// gives the samples.
func (j *Join) add(
	i int,
	data, t telem.Series,
	numbers []telem.Alignment,
	load bool,
) {
	in := j.inputs[i]
	ts := unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
	first := in.addOrdered(
		data,
		t,
		numbers,
		j.repeats(in, load, in.last),
		j.auto != nil,
	)
	last, added := in.last, in.added
	// pos is the byte of data where sample k starts, and kept the byte where the run
	// that follows the last skip starts, which add appends at the next skip or at the
	// end.
	pos, kept := first*in.density, first*in.density
	for k := first; k < len(ts); k++ {
		next := pos + in.density
		if in.density == 0 {
			_, n := telem.UnmarshalVariableSample(data.Data[pos:])
			next = pos + n
		}
		stamp := ts[k]
		if added && (stamp < last || stamp == last && !j.repeats(in, load, last)) {
			in.data = append(in.data, data.Data[kept:pos]...)
			pos, kept = next, next
			continue
		}
		last, added = stamp, true
		in.stamps = append(in.stamps, stamp)
		if in.density == 0 {
			in.offsets = append(in.offsets, len(in.data)+pos-kept)
		}
		if in.aligned {
			in.alignments = append(in.alignments, numberAt(t, numbers, k))
		}
		if j.auto != nil {
			in.clocks = append(in.clocks, t.Clock)
		}
		pos = next
	}
	in.data = append(in.data, data.Data[kept:pos]...)
	in.last, in.added = last, added
}

// addOrdered appends the first samples of data that each follow the one before them, in
// one copy, and returns how many. It takes none of a type of variable size. repeats is
// true when the first one can repeat the input's last stamp, and clocks is true when
// the input keeps the clock of each sample.
func (in *input) addOrdered(
	data, t telem.Series,
	numbers []telem.Alignment,
	repeats, clocks bool,
) int {
	if in.density == 0 {
		return 0
	}
	ts := unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
	n := ordered(ts, in.last, in.added, repeats)
	if n == 0 {
		return 0
	}
	in.stamps = append(in.stamps, ts[:n]...)
	in.data = append(in.data, data.Data[:n*in.density]...)
	if in.aligned {
		from := len(in.alignments)
		in.alignments = slices.Grow(in.alignments, n)[:from+n]
		if added := in.alignments[from:]; len(numbers) > 0 {
			copy(added, numbers)
		} else {
			for k := range added {
				added[k] = t.Alignment + telem.Alignment(k)
			}
		}
	}
	if clocks {
		from := len(in.clocks)
		in.clocks = slices.Grow(in.clocks, n)[:from+n]
		added := in.clocks[from:]
		for k := range added {
			added[k] = t.Clock
		}
	}
	in.last, in.added = ts[n-1], true
	return n
}

// numberAt returns the alignment of sample k of a push with stamps t and numbers.
func numberAt(t telem.Series, numbers []telem.Alignment, k int) telem.Alignment {
	if len(numbers) > 0 {
		return numbers[k]
	}
	return t.Alignment + telem.Alignment(k)
}

// repeats reports whether a sample of in can repeat its last stamp. A live push can
// only with no primary, and not where the last stamp is one that Load added, as a
// stream can repeat the loaded samples.
func (j *Join) repeats(in *input, load bool, last telem.TimeStamp) bool {
	return load || !j.live || j.auto != nil && (!in.loaded || last != in.loadedTo)
}

// ordered returns how many stamps of ts, from the first, each follow the one before
// them. When added is true, the first stamp must also follow last, or repeat it when
// repeats is true.
func ordered(
	ts []telem.TimeStamp,
	last telem.TimeStamp,
	added, repeats bool,
) int {
	if len(ts) == 0 || added && (ts[0] < last || ts[0] == last && !repeats) {
		return 0
	}
	for k := 1; k < len(ts); k++ {
		if ts[k] <= ts[k-1] {
			return k
		}
	}
	return len(ts)
}

// newest returns the last sample of data, with its length prefix for a variable-density
// input.
func (in *input) newest(data telem.Series) []byte {
	if in.density > 0 {
		return data.Data[len(data.Data)-in.density:]
	}
	var sample []byte
	for b := data.Data; ; {
		_, n := telem.UnmarshalVariableSample(b)
		if n == 0 {
			return sample
		}
		sample, b = b[:n], b[n:]
	}
}

// hold makes the added sample k of in its held sample.
func (in *input) hold(k int) {
	if in.density == 0 {
		in.held = append(in.held[:0], in.data[in.start(k):in.start(k+1)]...)
		return
	}
	offset := k * in.density
	copy(in.held, in.data[offset:offset+in.density])
}

// start returns the byte of a variable-density input's data where its added sample k
// starts.
func (in *input) start(k int) int {
	if k == len(in.offsets) {
		return len(in.data)
	}
	return in.offsets[k]
}

// size returns the bytes of in's data that its first n added samples take.
func (in *input) size(n int) int {
	if in.density == 0 {
		return in.start(n)
	}
	return n * in.density
}

// validate returns why the join refuses the samples data of input i with stamps t, or
// nil.
func (j *Join) validate(i int, data, t telem.Series) error {
	if i < 0 || i >= len(j.inputs) {
		return errors.Wrapf(validate.ErrValidation, "input %d does not exist", i)
	}
	in := j.inputs[i]
	switch {
	case data.DataType != in.dataType:
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d has data type %s, not %s",
			i,
			in.dataType,
			data.DataType,
		)
	case in.arrivalTimed:
		return nil
	case t.DataType != telem.TimestampT:
		return errors.Wrapf(
			validate.ErrValidation,
			"stamps of input %d have data type %s, not timestamp",
			i,
			t.DataType,
		)
	case data.Len() != t.Len():
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d has %d samples and %d stamps",
			i,
			data.Len(),
			t.Len(),
		)
	case j.auto != nil && in.aligned && t.Multiple() != 1:
		return errors.Wrapf(
			validate.ErrValidation,
			"input %d steps its alignment by %d, not 1",
			i,
			t.Multiple(),
		)
	case i == j.primary && t.Multiple() != 1:
		return errors.Wrapf(
			validate.ErrValidation,
			"primary input %d steps its alignment by %d, not 1",
			i,
			t.Multiple(),
		)
	}
	return nil
}

// Next appends to out a joined sample for each pushed primary stamp up to until. A live
// read passes the newest primary stamp, so no input is waited for. A history read paces
// its inputs, so each input's value at a stamp is known: it pushes to the input with
// the earliest newest stamp each time, and passes to Next the last stamp at or before
// which no later push brings a sample. Once the primary has no samples left, it stops
// pushing an input when the input's newest stamp reaches the primary's last.
//
// A join with no primary makes the outputs that Automatic says. A live one passes
// telem.TimeStampMax.
func (j *Join) Next(until telem.TimeStamp, out *Output) {
	if j.auto != nil {
		j.nextAutomatic(until, out)
		return
	}
	p := j.inputs[j.primary]
	for p.first < len(p.stamps) && p.stamps[p.first] <= until {
		if n := j.stretch(until); n > 0 {
			j.emitStretch(n, out)
		} else {
			j.nextStamp(out)
		}
	}
	// No later primary stamp comes at or before until, so the other inputs pass it too,
	// which bounds their buffers across a gap of the primary.
	if p.first < len(p.stamps) {
		j.pass(until)
	}
	for i, in := range j.inputs {
		if j.live && i != j.primary {
			in.bound()
		}
		in.compact()
	}
}

// nextStamp joins the primary's next stamp alone.
func (j *Join) nextStamp(out *Output) {
	p := j.inputs[j.primary]
	stamp := p.stamps[p.first]
	j.pass(stamp)
	p.hold(p.first)
	switch {
	case stamp < j.from || (p.loaded && stamp <= p.loadedTo):
	case j.addMissing(stamp, out):
		j.joined = false
	default:
		j.emit(p.first, out)
	}
	p.first++
}

// stretch returns how many primary stamps from the next one, up to until, Next can join
// in bulk. Over them, each other input either has its next sample at each stamp, as an
// input on the primary's clock does, or keeps its held sample. It returns 0 when the
// next stamp needs a join of its own.
func (j *Join) stretch(until telem.TimeStamp) int {
	p := j.inputs[j.primary]
	k := p.first
	if p.stamps[k] < j.from || (p.loaded && p.stamps[k] <= p.loadedTo) {
		return 0
	}
	for _, in := range j.inputs {
		if in.density == 0 || in.arrivalTimed {
			return 0
		}
	}
	stamps := p.stamps[k:]
	n := sort.Search(len(stamps), func(d int) bool { return stamps[d] > until })
	for i, in := range j.inputs {
		if i == j.primary || j.shares(in, stamps[0]) {
			continue
		}
		if !in.holds(stamps[0]) {
			return 0
		}
		if in.first < len(in.stamps) {
			next := in.stamps[in.first]
			n = sort.Search(n, func(d int) bool { return stamps[d] >= next })
		}
	}
	// The alignments and each input on the primary's clock bound the stretch by linear
	// scans. They scan a window that doubles until one of them ends in it, so that a
	// short stretch never pays for a scan to until.
	for from, to := 0, min(n, 64); ; from, to = to, min(2*to, n) {
		m := contiguous(p.alignments[k:k+to], from)
		for i, in := range j.inputs {
			if i != j.primary && j.shares(in, stamps[0]) {
				m = j.sharedFor(in, stamps, m, from)
			}
		}
		if m < to || to == n {
			return m
		}
	}
}

// contiguous returns how many alignments of a, from the first, follow it one by one,
// given that the first from of them do.
func contiguous(a []telem.Alignment, from int) int {
	d := from
	for d < len(a) && a[d] == a[0]+telem.Alignment(d) {
		d++
	}
	return d
}

// shares reports whether the next sample of in lies at stamp, the stamp of the next
// primary sample.
func (j *Join) shares(in *input, stamp telem.TimeStamp) bool {
	return in.first < len(in.stamps) && in.stamps[in.first] == stamp
}

// sharedFor returns how many of the first n of stamps, from the first, the next samples
// of in lie at, given that the first from of them do. It stops at a stamp that the
// primary or in repeats, whose samples nextStamp pairs.
func (j *Join) sharedFor(in *input, stamps []telem.TimeStamp, n, from int) int {
	next := in.stamps[in.first:]
	d := from
	for d < min(n, len(next)) && next[d] == stamps[d] &&
		!repeated(next, d) && !repeated(stamps, d) {
		d++
	}
	return d
}

// repeated reports whether the stamp after stamps[d] is the same one.
func repeated(stamps []telem.TimeStamp, d int) bool {
	return d+1 < len(stamps) && stamps[d+1] == stamps[d]
}

// emitStretch joins the next n primary stamps in bulk, as n calls to nextStamp do.
func (j *Join) emitStretch(n int, out *Output) {
	p := j.inputs[j.primary]
	k := p.first
	alignment, stamp := p.alignments[k], p.stamps[k]
	run := j.runAt(out, alignment, stamp)
	for i, in := range j.inputs {
		values := &run.Values[i]
		switch {
		case i == j.primary:
			values.Data = append(values.Data, p.data[k*p.density:(k+n)*p.density]...)
		case j.shares(in, stamp):
			start := in.first * in.density
			values.Data = append(values.Data, in.data[start:start+n*in.density]...)
			in.skip(n)
		default:
			for range n {
				values.Data = append(values.Data, in.held...)
			}
		}
	}
	j.emitStamps(run, alignment, 1, p.stamps[k:k+n])
	p.hold(k + n - 1)
	p.first += n
}

// pass moves the held sample of each other input than the primary to its last sample at
// or before stamp. It stops before a sample that belongs to a later primary sample.
func (j *Join) pass(stamp telem.TimeStamp) {
	for i, in := range j.inputs {
		if i == j.primary {
			continue
		}
		for in.first < len(in.stamps) && in.stamps[in.first] <= stamp && !j.later(in) {
			in.skip(1)
		}
	}
}

// later reports whether the next sample of in belongs to a primary sample after the
// next one: that one has the same alignment and stamp.
func (j *Join) later(in *input) bool {
	// A live input keeps no alignments.
	if j.live {
		return false
	}
	p, k := j.inputs[j.primary], in.first
	stamp, alignment := in.stamps[k], in.alignments[k]
	if stamp != p.stamps[p.first] || alignment == p.alignments[p.first] {
		return false
	}
	// Alignments can fall between two samples, so this scans the repeats of the stamp.
	for d := p.first + 1; d < len(p.stamps) && p.stamps[d] == stamp; d++ {
		if p.alignments[d] == alignment {
			return true
		}
	}
	return false
}

// skip moves the held sample of in over its next n added samples.
func (in *input) skip(n int) {
	last := in.first + n - 1
	in.hold(last)
	in.heldStamp, in.full = in.stamps[last], true
	in.first = last + 1
}

// most is the number of samples past the held one that an input keeps.
const most = 1 << 16

// mostBytes is the size of the samples past the held one that a live variable-density
// input keeps: most samples of 1 KiB.
const mostBytes = most << 10

// bound steps in past all but its last most samples, and past all but its last
// mostBytes of variable-density samples. A later primary stamp before the held sample
// gets no output.
func (in *input) bound() {
	for in.over() {
		in.skip(1)
	}
}

// over reports whether in keeps more samples past the held one than a live join may.
func (in *input) over() bool {
	return len(in.stamps)-in.first > most ||
		in.density == 0 && len(in.data)-in.start(in.first) > mostBytes
}

// addMissing adds to out each input other than the primary that holds no sample for
// stamp, unless out has the input, and reports whether there is one.
func (j *Join) addMissing(stamp telem.TimeStamp, out *Output) bool {
	missing := false
	for i, in := range j.inputs {
		if i == j.primary || in.holds(stamp) {
			continue
		}
		missing = true
		if !slices.Contains(out.Missing, i) {
			out.Missing = append(out.Missing, i)
		}
	}
	return missing
}

// holds reports whether in has a held sample for stamp. A sample that bound stepped to
// can lie after stamp.
func (in *input) holds(stamp telem.TimeStamp) bool {
	return in.full && (in.arrivalTimed || in.heldStamp <= stamp)
}

// emit appends the held samples of the inputs at the primary sample k to out, in a new
// run when the sample does not follow the last one that got an output.
func (j *Join) emit(k int, out *Output) {
	p := j.inputs[j.primary]
	j.emitHeld(p.alignments[k], p.stamps[k], out)
}

// emitHeld appends the held samples of the inputs to out at stamp, in a new run when
// alignment does not follow that of the last output.
func (j *Join) emitHeld(
	alignment telem.Alignment,
	stamp telem.TimeStamp,
	out *Output,
) {
	run := j.runAt(out, alignment, stamp)
	for i, in := range j.inputs {
		run.Values[i].Data = append(run.Values[i].Data, in.held...)
	}
	j.record(run, telem.AlignmentStretch{First: alignment, Count: 1})
	run.Time.Data = telem.ByteOrder.AppendUint64(run.Time.Data, uint64(stamp))
	run.Time.TimeRange.End = after(stamp)
	j.last, j.joined = alignment, true
}

// emitStamps ends run with outputs at stamps, whose alignments start at first, a step
// apart. The caller adds their values.
func (j *Join) emitStamps(
	run *Run,
	first, step telem.Alignment,
	stamps []telem.TimeStamp,
) {
	n := len(stamps)
	j.record(run, telem.AlignmentStretch{First: first, Step: step, Count: n})
	run.Time.Data = append(
		run.Time.Data,
		unsafe.CastSlice[telem.TimeStamp, byte](stamps)...,
	)
	run.Time.TimeRange.End = after(stamps[n-1])
	j.last, j.joined = first+telem.Alignment(n-1)*step, true
}

// record adds the alignments of outputs, which count the samples in counted, to run in
// a whole join.
func (j *Join) record(run *Run, outputs telem.AlignmentStretch) {
	if !j.whole {
		return
	}
	run.Numbers = run.Numbers.Append(outputs)
	domain := outputs.First.DomainIndex()
	if j.auto.domains.Contains(domain) {
		return
	}
	j.auto.domains.Add(domain)
	sources := make([]Source, len(j.auto.counted))
	for i, s := range j.auto.counted {
		sources[i] = Source{Clock: s.clock, Domain: s.alignment.DomainIndex()}
	}
	run.Domains = append(run.Domains, Domain{Index: domain, Sources: sources})
}

// runAt returns the run of out that an output with alignment at stamp goes to: the last
// one when the output continues it, or else a new one.
func (j *Join) runAt(
	out *Output,
	alignment telem.Alignment,
	stamp telem.TimeStamp,
) *Run {
	if len(out.Runs) == 0 || !j.whole && (!j.joined || alignment != j.last+1) {
		j.startRun(out, alignment, stamp)
	}
	return &out.Runs[len(out.Runs)-1]
}

// startRun appends a run that starts at alignment and stamp to out, and reuses the
// buffers of a run that out held before a reset.
func (j *Join) startRun(out *Output, alignment telem.Alignment, stamp telem.TimeStamp) {
	if len(out.Runs) < cap(out.Runs) {
		out.Runs = out.Runs[:len(out.Runs)+1]
	} else {
		out.Runs = append(out.Runs, Run{})
	}
	run := &out.Runs[len(out.Runs)-1]
	if len(run.Values) != len(j.inputs) {
		run.Values = make([]telem.Series, len(j.inputs))
	}
	for i, in := range j.inputs {
		run.Values[i] = telem.Series{
			DataType: in.dataType,
			Data:     run.Values[i].Data[:0],
		}
	}
	run.Numbers, run.Domains = run.Numbers[:0], run.Domains[:0]
	run.Time = telem.Series{
		DataType:  telem.TimestampT,
		Data:      run.Time.Data[:0],
		Alignment: alignment,
		TimeRange: telem.TimeRange{Start: stamp, End: after(stamp)},
	}
}

// after returns the end of a time range whose last stamp is stamp.
func after(stamp telem.TimeStamp) telem.TimeStamp {
	if stamp == telem.TimeStampMax {
		return stamp
	}
	return stamp + 1
}

// compact drops the samples that Next passed, once they are half of the buffer.
func (in *input) compact() {
	if in.first == 0 || in.first*2 < len(in.stamps) {
		return
	}
	n := copy(in.stamps, in.stamps[in.first:])
	in.stamps = in.stamps[:n]
	if in.density == 0 {
		in.compactOffsets()
	} else {
		in.data = in.data[:copy(in.data, in.data[in.first*in.density:])]
	}
	if in.alignments != nil {
		in.alignments = in.alignments[:copy(in.alignments, in.alignments[in.first:])]
	}
	if in.clocks != nil {
		in.clocks = in.clocks[:copy(in.clocks, in.clocks[in.first:])]
	}
	in.first = 0
}

// compactOffsets drops the data and offsets of the samples of a variable-density input
// before first.
func (in *input) compactOffsets() {
	from := in.start(in.first)
	in.data = in.data[:copy(in.data, in.data[from:])]
	in.offsets = in.offsets[:copy(in.offsets, in.offsets[in.first:])]
	for k := range in.offsets {
		in.offsets[k] -= from
	}
}
