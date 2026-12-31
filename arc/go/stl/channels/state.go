// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels

import (
	"cmp"
	"slices"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Digest provides metadata about a channel for state initialization.
type Digest struct {
	DataType telem.DataType
	// Name is the name of the channel, which errors name it by.
	Name string
	Key  uint32
	// Virtual is true when the channel stores no samples.
	Virtual bool
}

// Group is a set of outputs that share one time series.
type Group struct {
	// Channels are the keys of the group's outputs, in ascending order.
	Channels []uint32
	// Clock is the key that the group's time goes under, or zero until SetClock names
	// one.
	Clock uint32
}

// NewGroups returns the groups of the channels of digests that outputs holds. The
// stored outputs in one group of compiled, the groups that the compiler merged, form
// one group. Any other stored output has a group of its own, and a virtual output is in
// none. No group has a clock. The groups are in the order of their lowest key.
func NewGroups(
	digests []Digest,
	outputs set.Set[uint32],
	compiled []ir.TimeGroup,
) []Group {
	merged := make(map[uint32]int)
	for i, g := range compiled {
		for _, key := range g.Channels {
			merged[key] = i
		}
	}
	var stored []uint32
	for _, d := range digests {
		if outputs.Contains(d.Key) && !d.Virtual {
			stored = append(stored, d.Key)
		}
	}
	slices.Sort(stored)
	var (
		groups     []Group
		byCompiled = make(map[int]int)
	)
	for _, key := range stored {
		c, ok := merged[key]
		if !ok {
			groups = append(groups, Group{Channels: []uint32{key}})
			continue
		}
		if i, ok := byCompiled[c]; ok {
			groups[i].Channels = append(groups[i].Channels, key)
			continue
		}
		byCompiled[c] = len(groups)
		groups = append(groups, Group{Channels: []uint32{key}})
	}
	return groups
}

// buffer holds the series of a channel that the program read and has not cleared.
type buffer struct {
	telem.MultiSeries
	// arrival holds the arrival stamps of each series with no clock, at the index of
	// the series, or an empty series until a read asks for them. It is nil, or as long
	// as Series.
	arrival []telem.Series
	// ingested counts every series ingested for the channel, and added those since the
	// last ClearReads of a channel that the program names.
	ingested, added uint64
	// arrived is the stamp of the cycle that ingested the series before number
	// arrivedTo, when no read asked for its arrival stamps in that cycle.
	arrived   telem.TimeStamp
	arrivedTo uint64
	// times holds the times of the newest series at the last ClearReads, when the
	// newest series of its clock does not hold them.
	times telem.Series
	// runs holds the times of a clock that series wait for, in order, with those that
	// touch joined. folded is the ingest number after the last series that is in runs.
	runs   []telem.Series
	folded uint64
	// waits counts the series at the start of Series that waited for their times at the
	// last ClearReads. ready counts those that got their times since then.
	waits, ready int
	// kept counts the series that the last ClearReads kept.
	kept int
	// waitBytes counts the bytes of the series that wait, without the newest one.
	waitBytes int
	// truncated is true once Ingest recorded a Truncation of the channel.
	truncated bool
	// skipped is true once ClearReads recorded a Skip of the channel.
	skipped bool
}

// Truncation is a channel whose samples lose their fraction when the program reads
// them, because its data type changed after the compile.
type Truncation struct {
	// Name is the name of the channel at the compile.
	Name string
	// From is the data type of the samples that arrived.
	From telem.DataType
	// To is the integer type that the program reads them as.
	To telem.DataType
	// Key is the key of the channel.
	Key uint32
}

// Skip is a channel with samples that the program did not use, because their times did
// not arrive.
type Skip struct {
	// Name is the name of the channel at the compile.
	Name string
	// Key is the key of the channel.
	Key uint32
}

const (
	// maxWaits is the most series of one channel that wait for their times, without the
	// newest one.
	maxWaits = 1024
	// maxWaitBytes is the most bytes of the series of a program that wait.
	maxWaitBytes = 16 << 20
)

// first returns the ingest number of the first series in b. Series are numbered from 0
// in the order they were ingested.
func (b *buffer) first() uint64 { return b.ingested - uint64(len(b.Series)) }

// rawSeries is the place of a series in a frame.
type rawSeries struct {
	key uint32
	raw int
}

// arrival is a frame that takes several cycles to read.
type arrival struct {
	frame telem.Frame[uint32]
	// cycles holds the raw index of each series that each later cycle reads.
	cycles [][]int
}

// ProgramState manages channel I/O buffers and the time groups of the outputs.
type ProgramState struct {
	outputs
	// digests holds the digest of each channel that the program names. Storage or a
	// calculator picks the clocks, and a channel can leave a clock for good.
	digests map[uint32]Digest
	// reads holds each buffer by pointer, so Ingest and ClearReads change it in place.
	reads map[uint32]*buffer
	// waiting holds each buffer with series that wait for their times. ClearReads fills
	// it again on each call.
	waiting []*buffer
	// late holds each buffer whose newest series gave up its times, which can still
	// come. ClearReads fills it again on each call.
	late []*buffer
	// awaited holds the first alignment that a series waits for on each clock.
	awaited map[uint32]telem.Alignment
	// waitBytes is the sum of the waitBytes of all buffers.
	waitBytes int
	// brought is true when a time of an awaited clock came since the last ClearReads.
	brought bool
	// skips holds the skips since the last TakeSkips.
	skips []Skip
	// timed holds the time buffers that ClearReads trims or drops after the others.
	timed []timedBuffer
	// inUse holds each clock out of digests that times the newest series of a channel.
	// ClearReads fills it again on each call.
	inUse set.Set[uint32]
	// arrivals holds the buffer of each series with no clock that this cycle ingested.
	arrivals []*buffer
	// reserve takes timestamps from the clock of the cycle for the arrival stamps that
	// a function body reads.
	reserve func(n int) telem.TimeStamp
	// truncations holds the truncations since the last TakeTruncations.
	truncations []Truncation
	// mostAdded is the most series ingested for one channel that the program names
	// since the last ClearReads.
	mostAdded uint64
	// joins is true from JoinSeries to the next ClearReads.
	joins bool
	// arrival is the frame of the last IngestArrival, while IngestHeld has series of it
	// to ingest.
	arrival arrival
	// unclocked is the scratch space of splitArrival.
	unclocked []rawSeries
}

// NewProgramState creates a new ProgramState from channel digests and the groups of the
// program's outputs. A write to a channel in no group goes out with no time.
func NewProgramState(digests []Digest, groups []Group) *ProgramState {
	ps := &ProgramState{
		outputs: newOutputs(digests, groups),
		digests: make(map[uint32]Digest, len(digests)),
		reads:   make(map[uint32]*buffer),
		inUse:   make(set.Set[uint32]),
		awaited: make(map[uint32]telem.Alignment),
	}
	for _, d := range digests {
		ps.digests[d.Key] = d
	}
	return ps
}

// Ingest adds external channel data to the read buffer. It records a Truncation for the
// first float series of each channel that the program reads as an integer.
func (ps *ProgramState) Ingest(fr telem.Frame[uint32]) {
	series := fr.RawSeries()
	for rawI, key := range fr.RawKeys() {
		if !fr.ShouldExcludeRaw(rawI) {
			ps.ingestSeries(key, &series[rawI])
		}
	}
	ps.findTimes()
}

// IngestArrival ingests what the next cycle reads of fr. A cycle reads one series with
// no clock of each channel, as if each came in a frame of its own. When fr holds more,
// IngestHeld ingests the rest. The last cycle reads the newest series of each channel
// and every series with a clock.
func (ps *ProgramState) IngestArrival(fr telem.Frame[uint32]) {
	ps.arrival = arrival{frame: fr, cycles: ps.splitArrival(fr)}
	if !ps.IngestHeld() {
		ps.arrival = arrival{}
		ps.Ingest(fr)
	}
}

// IngestHeld ingests what the next cycle reads of the last arrival. It returns false
// when the cycles before read all of it. Call it after ClearReads.
func (ps *ProgramState) IngestHeld() bool {
	a := &ps.arrival
	if len(a.cycles) == 0 {
		return false
	}
	for _, rawI := range a.cycles[0] {
		ps.ingestSeries(a.frame.RawKeyAt(rawI), &a.frame.RawSeries()[rawI])
	}
	if a.cycles = a.cycles[1:]; len(a.cycles) == 0 {
		*a = arrival{}
	}
	ps.findTimes()
	return true
}

// splitArrival returns the raw index of each series of fr that each cycle reads, or nil
// when one cycle reads all of fr.
func (ps *ProgramState) splitArrival(fr telem.Frame[uint32]) [][]int {
	keys, series := fr.RawKeys(), fr.RawSeries()
	// Channels in ascending order all differ, so each one has one series.
	ascending := true
	for i := 1; i < len(keys) && ascending; i++ {
		ascending = keys[i-1] < keys[i]
	}
	if ascending {
		return nil
	}
	ps.unclocked = ps.unclocked[:0]
	for rawI, key := range keys {
		if series[rawI].Clock == 0 && !fr.ShouldExcludeRaw(rawI) {
			ps.unclocked = append(ps.unclocked, rawSeries{key: key, raw: rawI})
		}
	}
	if len(ps.unclocked) < 2 {
		return nil
	}
	slices.SortFunc(ps.unclocked, func(a, b rawSeries) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.raw, b.raw))
	})
	most, run := 1, 1
	for i, s := range ps.unclocked[1:] {
		if s.key != ps.unclocked[i].key {
			run = 0
		}
		run++
		most = max(most, run)
	}
	if most == 1 {
		return nil
	}
	// The newest series of each channel goes to the last cycle, so count from the end.
	cycles, left := make([][]int, most), most
	for i, s := range slices.Backward(ps.unclocked) {
		if i+1 < len(ps.unclocked) && s.key != ps.unclocked[i+1].key {
			left = most
		}
		left--
		cycles[left] = append(cycles[left], s.raw)
	}
	for rawI := range keys {
		if series[rawI].Clock != 0 && !fr.ShouldExcludeRaw(rawI) {
			cycles[most-1] = append(cycles[most-1], rawI)
		}
	}
	return cycles
}

// ingestSeries adds ser to the read buffer of the channel key. Call findTimes after the
// last series of a cycle.
func (ps *ProgramState) ingestSeries(key uint32, ser *telem.Series) {
	b := ps.reads[key]
	if b == nil {
		b = &buffer{}
		ps.reads[key] = b
	}
	b.MultiSeries = b.Append(*ser)
	if b.arrival != nil {
		b.arrival = append(b.arrival, telem.Series{})
	}
	b.ingested++
	d, named := ps.digests[key]
	if named {
		b.added++
		ps.mostAdded = max(ps.mostAdded, b.added)
	}
	if !b.truncated && telem.Truncates(ser.DataType, d.DataType) {
		b.truncated = true
		ps.truncations = append(
			ps.truncations,
			Truncation{Key: key, Name: d.Name, From: ser.DataType, To: d.DataType},
		)
	}
	if ser.Clock == 0 {
		ps.arrivals = append(ps.arrivals, b)
	} else if ser.Clock == key && len(ps.awaited) > 0 {
		_, ok := ps.awaited[key]
		ps.brought = ps.brought || ok
	}
}

// findTimes counts the series that the times ingested for this cycle make ready.
func (ps *ProgramState) findTimes() {
	if ps.brought {
		ps.countReady()
	}
	for _, b := range ps.late {
		if _, ok := ps.timesOf(b, b.Series[0], b.Series[0].AlignmentBounds()); ok {
			ps.mostAdded = max(ps.mostAdded, b.added+1)
		}
	}
}

// countReady counts the series that got the times they waited for. The times can come
// after the data of a frame, so the whole frame must be in.
func (ps *ProgramState) countReady() {
	for _, b := range ps.waiting {
		b.ready = 0
		for _, ser := range b.Series[:b.waits] {
			if _, ok := ps.timesOf(b, ser, ser.AlignmentBounds()); ok {
				b.ready++
			}
		}
		ps.mostAdded = max(ps.mostAdded, b.added+uint64(b.ready))
	}
}

// MostAdded returns the most series that became ready since the last ClearReads for one
// of the channels in the digests: those that Ingest added, and those of earlier cycles
// whose times came. A source gives one series of its channel each cycle, so after that
// many cycles each source has given all of them.
func (ps *ProgramState) MostAdded() uint64 { return ps.mostAdded }

// JoinSeries makes each source give all of its series at once until the next
// ClearReads: one series with exactly the samples that it would give if each series had
// a cycle of its own. A frame has several series of a channel when their alignments do
// not follow each other, as the outputs of a calculation with no leading input do not.
// Series with no clock still get one cycle each, which IngestArrival gives them.
func (ps *ProgramState) JoinSeries() { ps.joins = true }

// SetReserveStamps sets the function that takes timestamps from the clock of the cycle
// for the arrival stamps that ReadStamp makes. Call it before each call of a function
// body.
func (ps *ProgramState) SetReserveStamps(reserve func(n int) telem.TimeStamp) {
	ps.reserve = reserve
}

// ReadStamp returns the timestamp of the sample that a read of key gives: the stamp in
// the series of its clock that holds it, or else its arrival stamp. The arrival stamp
// of a sample from an earlier cycle is the stamp of that cycle. It returns zero when
// the channel has no sample, or the series of its clock is absent.
func (ps *ProgramState) ReadStamp(key uint32) telem.TimeStamp {
	b := ps.reads[key]
	if b == nil || len(b.Series) == 0 {
		return 0
	}
	i := len(b.Series) - 1
	ser := b.Series[i]
	if ser.Len() == 0 {
		return 0
	}
	var (
		times telem.Series
		ok    = true
	)
	if ser.Clock == 0 {
		if b.arrivedTo == b.ingested {
			return b.arrived
		}
		if ps.reserve == nil {
			panic("arc: a stamp read of a channel with no clock needs SetReserveStamps")
		}
		times = ps.arrivalStamps(b, i, ps.reserve)
	} else {
		times, ok = ps.timesOf(b, ser, ser.AlignmentBounds())
	}
	if !ok || times.Len() == 0 {
		return 0
	}
	return times.ValueAt[telem.TimeStamp](-1)
}

// arrivalStamps returns the arrival stamps of the series at index i of b, which has no
// clock. The first ask takes them from reserve, and later asks get the same stamps
// until the state drops the series.
func (ps *ProgramState) arrivalStamps(
	b *buffer,
	i int,
	reserve func(n int) telem.TimeStamp,
) telem.Series {
	if b.arrival == nil {
		b.arrival = make([]telem.Series, len(b.Series))
	}
	if stamps := b.arrival[i]; len(stamps.Data) > 0 {
		return stamps
	}
	ser := b.Series[i]
	n := int(ser.Len())
	if n == 0 {
		return telem.Series{}
	}
	stamps := telem.Arrange(reserve(n), n, 1*telem.NanosecondTS)
	stamps.Alignment = ser.Alignment
	b.arrival[i] = stamps
	return stamps
}

// stampArrivals keeps now, the stamp of the cycle, for the newest series of each
// channel that got one with no clock this cycle, unless it has its arrival stamps.
func (ps *ProgramState) stampArrivals(now telem.TimeStamp) {
	for _, b := range ps.arrivals {
		if b.arrival == nil || len(b.arrival[len(b.arrival)-1].Data) == 0 {
			b.arrived, b.arrivedTo = now, b.ingested
		}
	}
	clear(ps.arrivals)
	ps.arrivals = ps.arrivals[:0]
}

// timesOf returns the timestamps of ser, a series of b whose alignment bounds are ab.
// It returns false when a timestamp of ser did not come yet.
func (ps *ProgramState) timesOf(
	b *buffer,
	ser telem.Series,
	ab telem.AlignmentBounds,
) (telem.Series, bool) {
	if b.times.Clock == ser.Clock && within(b.times.AlignmentBounds(), ab) {
		return timesIn([]telem.Series{b.times}, ser, ab)
	}
	if times := ps.reads[ser.Clock]; times != nil {
		if t, ok := timesIn(times.Series, ser, ab); ok {
			return t, true
		}
		times.fold()
		return timesIn(times.runs, ser, ab)
	}
	return telem.Series{}, false
}

// timesIn returns the timestamps of ser, whose alignment bounds are ab, from the one of
// times that holds it.
func timesIn(
	times []telem.Series,
	ser telem.Series,
	ab telem.AlignmentBounds,
) (telem.Series, bool) {
	// Match by alignment, not position: a clock also buffers the time of other
	// channels' series, and a data series can cover only part of the time series that
	// holds it. A time series with the same bounds wins over one that holds it: an
	// averaged result is one sample at the first alignment of a wider input.
	var (
		t     telem.Series
		found bool
	)
	for _, time := range times {
		bounds := time.AlignmentBounds()
		if bounds == ab {
			return time, true
		}
		if !found && within(bounds, ab) {
			t, found = time, true
		}
	}
	if !found {
		return telem.Series{}, false
	}
	var (
		density = int64(t.DataType.Density())
		start   = int64(ser.Alignment-t.Alignment) * density
	)
	t.Data = t.Data[start : start+ser.Len()*density]
	t.Alignment = ser.Alignment
	t.TimeRange = ser.TimeRange
	return t, true
}

// fold joins each series of b, the buffer of a clock, that came since the last fold to
// the runs of b.
func (b *buffer) fold() {
	first := b.first()
	for i := max(b.folded, first) - first; i < uint64(len(b.Series)); i++ {
		// An averaged time stands for several alignments, so it never joins.
		if ser := b.Series[i]; ser.Len() > 0 && ser.Multiple() == 1 {
			b.join(ser)
		}
	}
	b.folded = b.ingested
}

// join adds ser to the runs of b. It never writes to the bytes of ser, which other
// readers of its frame share.
func (b *buffer) join(ser telem.Series) {
	at := len(b.runs)
	for at > 0 && b.runs[at-1].Alignment > ser.Alignment {
		at--
	}
	ser.Data = slices.Clip(ser.Data)
	b.runs = slices.Insert(b.runs, at, ser)
	for i := max(at, 1); i < len(b.runs) && i <= at+1; {
		var (
			left, right = &b.runs[i-1], b.runs[i]
			end         = left.AlignmentBounds().Upper
			bounds      = right.AlignmentBounds()
		)
		if bounds.Lower > end {
			i++
			continue
		}
		if bounds.Upper > end {
			*left = appendSeries(*left, tail(right, int(end-bounds.Lower)))
		}
		b.runs = slices.Delete(b.runs, i, i+1)
	}
}

// trimRuns drops each time in the runs of b that is before from.
func (b *buffer) trimRuns(from telem.Alignment) {
	b.runs = slices.DeleteFunc(b.runs, func(run telem.Series) bool {
		return run.AlignmentBounds().Upper <= from
	})
	if len(b.runs) > 0 && b.runs[0].Alignment < from {
		b.runs[0] = tail(b.runs[0], int(from-b.runs[0].Alignment))
	}
}

// TakeSkips returns and clears the skips that ClearReads recorded. It returns at most
// one for each channel in the life of the state.
func (ps *ProgramState) TakeSkips() []Skip {
	skips := ps.skips
	ps.skips = nil
	return skips
}

// TakeTruncations returns and clears the truncations that Ingest recorded. It returns
// at most one for each channel in the life of the state.
func (ps *ProgramState) TakeTruncations() []Truncation {
	truncations := ps.truncations
	ps.truncations = nil
	return truncations
}

// Flush extracts buffered channel writes into a frame and clears the write buffer. Only
// channels written in the current cycle are flushed, and then the time of each group
// that has a clock, under its clock. A channel alone in its group gets its samples in
// time order, and samples with equal timestamps keep the order the program wrote them
// in. Its body writes take the later of now and 1ns after the last timestamp of the
// group. Channels that share a group are stamped from that same time, and only when
// none of them supplied timestamps. A timestamp that is not after the last one, in this
// cycle or a later one, moves to 1ns after it, unless the program supplied it and it is
// below the last one that the program supplied. Flush returns the highest stamp it
// synthesized, so the caller's clock can resume above it, and reports whether anything
// was flushed. The highest stamp is zero when nothing was synthesized.
func (ps *ProgramState) Flush(
	fr telem.Frame[uint32],
	now telem.TimeStamp,
) (telem.Frame[uint32], telem.TimeStamp, bool) {
	ps.stampArrivals(now)
	return ps.flush(fr, now)
}

// clearReadsReallocThreshold is the backing array capacity above which
// ClearReads allocates a fresh slice instead of re-slicing in place. Below
// this threshold, ClearReads zeroes old references (allowing GC) without
// allocating.
const clearReadsReallocThreshold = 64

// timedBuffer is the buffer of a clock, which ClearReads trims or drops after the
// others.
type timedBuffer struct {
	clock uint32
	b     *buffer
}

// ClearReads clears accumulated channel read buffers. It keeps the newest series of
// each channel with its times, and each older one that waits for its times. It records
// a Skip for a channel with a series whose times can no longer come, or that waits
// before one that has its times. It drops a clock that the program does not name once
// it times no newest series and no series waits for it.
func (ps *ProgramState) ClearReads() {
	ps.timed, ps.waiting, ps.late = ps.timed[:0], ps.waiting[:0], ps.late[:0]
	ps.mostAdded = 0
	ps.joins = false
	clear(ps.inUse)
	// Most channels end on the newest series of their clock, which is kept anyway, so
	// the bounds of that series are found once per clock.
	var (
		lastClock uint32
		newest    telem.AlignmentBounds
		// stale is true when awaited can hold an alignment that nothing waits for.
		stale = ps.brought
	)
	for key, b := range ps.reads {
		b.added = 0
		n := len(b.Series)
		if n == 0 {
			continue
		}
		last := b.Series[n-1]
		if last.Clock == key {
			if _, named := ps.digests[key]; n > 1 || b.folded > 0 || !named {
				ps.timed = append(ps.timed, timedBuffer{clock: key, b: b})
			}
			continue
		}
		if b.waits == n && !ps.brought {
			ps.waiting = append(ps.waiting, b)
			continue
		}
		if last.Clock == 0 && b.waits == 0 {
			b.keepLast(1)
			continue
		}
		if last.Clock != 0 && last.Clock != lastClock {
			lastClock, newest = last.Clock, telem.AlignmentBounds{}
			if _, named := ps.digests[lastClock]; !named {
				ps.inUse.Add(lastClock)
			}
			if times := ps.reads[last.Clock]; times != nil && len(times.Series) > 0 {
				newest = times.lastTime().AlignmentBounds()
			}
		}
		// The usual case: one new series, which has its times.
		if n <= b.kept+1 && b.waits == 0 && within(newest, last.AlignmentBounds()) {
			b.times = telem.Series{}
			b.keepLast(1)
			continue
		}
		stale = ps.settle(key, b) || stale
	}
	if stale {
		ps.awaitAgain()
	}
	ps.brought = false
	ps.trimClocks()
}

// awaitAgain finds again the oldest alignment that waits on each clock.
func (ps *ProgramState) awaitAgain() {
	clear(ps.awaited)
	for _, b := range ps.waiting {
		for _, ser := range b.Series[:b.waits] {
			ps.await(ser)
		}
	}
}

// trimClocks keeps the newest series of each clock of timed and the runs that a series
// waits for, and drops each clock that nothing uses.
func (ps *ProgramState) trimClocks() {
	for _, t := range ps.timed {
		from, awaited := ps.awaited[t.clock]
		_, named := ps.digests[t.clock]
		if !awaited && !named && !ps.inUse.Contains(t.clock) {
			delete(ps.reads, t.clock)
			continue
		}
		t.b.Series[len(t.b.Series)-1] = t.b.lastTime()
		t.b.keepLast(1)
		if awaited {
			t.b.trimRuns(from)
		} else {
			t.b.runs, t.b.folded = nil, 0
		}
	}
}

// settle keeps the newest series of b, the buffer of the channel key, and the series
// before it that wait for their times. It reports whether a series stopped waiting.
func (ps *ProgramState) settle(key uint32, b *buffer) bool {
	var (
		n       = len(b.Series)
		old     = b.waits
		judged  = min(b.kept-b.waits, n-1)
		start   = n
		newest  telem.Series
		skipped bool
	)
	d, named := ps.digests[key]
	for i := n - 1; i >= judged; i-- {
		if i < old && !ps.brought && start == i+1 {
			// No time came for the old series, so they all still wait.
			start = 0
			break
		}
		ser := b.Series[i]
		if ser.Clock == 0 {
			continue
		}
		ab := ser.AlignmentBounds()
		times, ok := ps.timesOf(b, ser, ab)
		switch {
		case ok && i == n-1:
			newest = times
		case ok:
		case start == i+1 && named && ps.canCome(ser.Clock, ab.Upper):
			start = i
		default:
			skipped = true
			if i == n-1 && named {
				ps.late = append(ps.late, b)
			}
		}
	}
	b.times = newest
	kept := ps.limitWaits(b, start)
	skipped = skipped || kept > start
	start = kept
	b.waits, b.ready = n-start, 0
	if skipped && named && !b.skipped {
		b.skipped = true
		ps.skips = append(ps.skips, Skip{Key: key, Name: d.Name})
	}
	if start < n {
		ps.waiting = append(ps.waiting, b)
		for _, ser := range b.Series[max(start, old):] {
			ps.await(ser)
		}
	}
	b.keepLast(max(1, n-start))
	return start > 0 && old > 0
}

// limitWaits returns the index of the first series of b, at or after start, that can
// wait within the limits on the count and the bytes of the series that wait, and counts
// the bytes of those that do. The newest series never counts against a limit.
func (ps *ProgramState) limitWaits(b *buffer, start int) int {
	last, bytes := len(b.Series)-1, 0
	for _, ser := range b.Series[start:max(start, last)] {
		bytes += len(ser.Data)
	}
	ps.waitBytes += bytes - b.waitBytes
	for start < last && (last-start > maxWaits || ps.waitBytes > maxWaitBytes) {
		size := len(b.Series[start].Data)
		bytes, ps.waitBytes = bytes-size, ps.waitBytes-size
		start++
	}
	b.waitBytes = bytes
	return start
}

// await records that ser waits for its times.
func (ps *ProgramState) await(ser telem.Series) {
	from, ok := ps.awaited[ser.Clock]
	if !ok || ser.Alignment < from {
		ps.awaited[ser.Clock] = ser.Alignment
	}
}

// canCome reports whether clock can still bring times before end. The times of a clock
// come in order.
func (ps *ProgramState) canCome(clock uint32, end telem.Alignment) bool {
	times := ps.reads[clock]
	return times == nil || !slices.ContainsFunc(
		times.Series,
		func(t telem.Series) bool { return t.AlignmentBounds().Upper >= end },
	)
}

// lastTime returns the time in b, the buffer of a clock, that brings the last stamps. A
// result, and a time that comes again, only repeat stamps, so they replace no time.
func (b *buffer) lastTime() telem.Series {
	last := b.Series[0]
	for _, t := range b.Series[1:] {
		end, lastEnd := t.AlignmentBounds().Upper, last.AlignmentBounds().Upper
		if t.Alignment.DomainIndex() != last.Alignment.DomainIndex() ||
			end > lastEnd || (end == lastEnd && t.Len() > last.Len()) {
			last = t
		}
	}
	return last
}

// keepLast leaves the last n series in b.
func (b *buffer) keepLast(n int) {
	b.kept = n
	drop := len(b.Series) - n
	if drop <= 0 {
		return
	}
	b.Series = slices.Delete(b.Series, 0, drop)
	if cap(b.Series) > max(clearReadsReallocThreshold, 2*n) {
		b.Series = slices.Clone(b.Series)
	}
	if b.arrival != nil {
		b.arrival = slices.Delete(b.arrival, 0, drop)
		if cap(b.arrival) > max(clearReadsReallocThreshold, 2*n) {
			b.arrival = slices.Clone(b.arrival)
		}
	}
}

// within reports whether outer holds inner.
func within(outer, inner telem.AlignmentBounds) bool {
	return outer.Lower <= inner.Lower && inner.Upper <= outer.Upper
}

// ReadValue reads a single value from a channel (for WASM runtime bindings).
func (ps *ProgramState) ReadValue(key uint32) (telem.Series, bool) {
	ms := ps.reads[key]
	if ms == nil || len(ms.Series) == 0 {
		return telem.Series{}, false
	}
	return ms.Series[len(ms.Series)-1], true
}
