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
	"fmt"
	"math"
	"slices"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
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

// group holds what the state knows of a Group while the program runs.
type group struct {
	// times holds the timestamps of the group's samples this cycle.
	times telem.Series
	// last holds what Flush wrote to the time of the group in earlier cycles.
	last  lastStamp
	clock uint32
	// writers counts the outputs of the group that wrote this cycle.
	writers int
	// active is true when Flush sends times.
	active bool
}

// ProgramState manages channel I/O buffers and the time groups of the outputs.
type ProgramState struct {
	// reads holds each buffer by pointer, so Ingest and ClearReads change it in place.
	reads map[uint32]*buffer
	// writes holds this cycle's samples, except the writes that unstamped holds.
	writes map[uint32]telem.Series
	// unstamped holds body writes to grouped channels until Flush stamps them.
	unstamped map[uint32]telem.Series
	// positions records where body writes fall among each channel's timestamped writes.
	positions       map[uint32][]position
	activeWriteKeys []uint32
	// groups holds the groups of the program, numbered at load.
	groups []group
	// groupOf holds the number of the group of each output that has one.
	groupOf map[uint32]int
	// activeGroups holds the numbers of the groups that Flush sends.
	activeGroups []int
	// written holds the numbers of the groups that an output wrote to this cycle.
	written []int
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
	// named holds each channel that a digest names. Storage or a calculator picks the
	// clocks, and a channel can leave a clock for good.
	named set.Set[uint32]
	// inUse holds each clock out of named that times the newest series of a channel.
	// ClearReads fills it again on each call.
	inUse set.Set[uint32]
	// names holds the name of each channel that a digest names.
	names map[uint32]string
	// dataTypes holds the data type of each channel that a digest names.
	dataTypes map[uint32]telem.DataType
	// reserved is the last timestamp that the clock of this cycle gave to a node.
	reserved telem.TimeStamp
	// arrivals holds the buffer of each series with no clock that this cycle ingested.
	arrivals []*buffer
	// reserve takes timestamps from the clock of the cycle for the arrival stamps that
	// a function body reads.
	reserve func(n int) telem.TimeStamp
	// writeErr is the first body write error since the last TakeWriteError.
	writeErr error
	// truncations holds the truncations since the last TakeTruncations.
	truncations []Truncation
	// mostAdded is the most series ingested for one channel that the program names
	// since the last ClearReads.
	mostAdded uint64
	// joins is true from JoinSeries to the next ClearReads.
	joins bool
}

// NewProgramState creates a new ProgramState from channel digests and the groups of the
// program's outputs. A write to a channel in no group goes out with no time.
func NewProgramState(digests []Digest, groups []Group) *ProgramState {
	ps := &ProgramState{
		reads:     make(map[uint32]*buffer),
		writes:    make(map[uint32]telem.Series),
		unstamped: make(map[uint32]telem.Series),
		positions: make(map[uint32][]position),
		named:     make(set.Set[uint32]),
		inUse:     make(set.Set[uint32]),
		awaited:   make(map[uint32]telem.Alignment),
		groups:    make([]group, len(groups)),
		groupOf:   make(map[uint32]int),
		names:     make(map[uint32]string),
		dataTypes: make(map[uint32]telem.DataType),
	}
	for _, d := range digests {
		ps.names[d.Key], ps.dataTypes[d.Key] = d.Name, d.DataType
		ps.named.Add(d.Key)
	}
	for i, g := range groups {
		ps.groups[i] = group{clock: g.Clock, last: lastStamp{noStamp, noStamp}}
		for _, key := range g.Channels {
			ps.groupOf[key] = i
		}
	}
	return ps
}

// SetClock sets the clock of the group of output to clock, so the next Flush sends the
// time of the group under clock. It does nothing when output is in no group.
func (ps *ProgramState) SetClock(output, clock uint32) {
	if g, ok := ps.groupOf[output]; ok {
		ps.groups[g].clock = clock
	}
}

// Ingest adds external channel data to the read buffer. It records a Truncation for the
// first float series of each channel that the program reads as an integer.
func (ps *ProgramState) Ingest(fr telem.Frame[uint32]) {
	for rawI, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		b := ps.reads[key]
		if b == nil {
			b = &buffer{}
			ps.reads[key] = b
		}
		ser := fr.RawSeriesAt(rawI)
		b.MultiSeries = b.Append(ser)
		if b.arrival != nil {
			b.arrival = append(b.arrival, telem.Series{})
		}
		b.ingested++
		dt, reads := ps.dataTypes[key]
		if reads {
			b.added++
			ps.mostAdded = max(ps.mostAdded, b.added)
		}
		if !b.truncated && telem.Truncates(ser.DataType, dt) {
			b.truncated = true
			ps.truncations = append(
				ps.truncations,
				Truncation{Key: key, Name: ps.names[key], From: ser.DataType, To: dt},
			)
		}
		if ser.Clock == 0 {
			ps.arrivals = append(ps.arrivals, b)
		} else if ser.Clock == key && len(ps.awaited) > 0 {
			_, ok := ps.awaited[key]
			ps.brought = ps.brought || ok
		}
	}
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
// Series with no clock still get one cycle each.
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

// SetReserved sets the last timestamp that the clock of this cycle gave to a node, or
// zero when it gave none. Call it after each scheduler cycle, before Flush. Flush does
// not count the timestamps from now through last as supplied.
func (ps *ProgramState) SetReserved(last telem.TimeStamp) { ps.reserved = last }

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
	if len(ps.activeWriteKeys) == 0 {
		return fr, 0, false
	}
	highest := ps.stampGroups(now)
	flushed := false
	for _, key := range ps.activeWriteKeys {
		data, ok := ps.writes[key]
		if !ok || len(data.Data) == 0 {
			continue
		}
		fr = fr.Append(key, data.DeepCopy())
		flushed = true
		ps.writes[key] = cleared(data)
	}
	for _, g := range ps.activeGroups {
		grp := &ps.groups[g]
		if grp.clock != 0 && len(grp.times.Data) > 0 {
			fr = fr.Append(grp.clock, grp.times.DeepCopy())
			flushed = true
		}
		grp.times, grp.active = cleared(grp.times), false
	}
	ps.activeWriteKeys = ps.activeWriteKeys[:0]
	ps.activeGroups = ps.activeGroups[:0]
	return fr, highest, flushed
}

// cleared returns s with no samples, keeping its buffer.
func cleared(s telem.Series) telem.Series {
	s.Data = s.Data[:0]
	s.TimeRange = telem.TimeRangeZero
	s.Alignment = 0
	return s
}

// stampGroups gives every sample written this cycle to a grouped channel a timestamp
// and returns the highest timestamp it synthesized.
func (ps *ProgramState) stampGroups(now telem.TimeStamp) (highest telem.TimeStamp) {
	for _, key := range ps.activeWriteKeys {
		if g, ok := ps.groupOf[key]; ok {
			if ps.groups[g].writers == 0 {
				ps.written = append(ps.written, g)
			}
			ps.groups[g].writers++
		}
	}
	for _, g := range ps.written {
		if ps.groups[g].writers > 1 {
			highest = max(highest, ps.breakTies(g, noStamp, now))
		}
	}
	for _, key := range ps.activeWriteKeys {
		g, ok := ps.groupOf[key]
		if !ok {
			continue
		}
		var last telem.TimeStamp
		if ps.groups[g].writers == 1 {
			last = ps.stampAlone(key, g, now)
		} else {
			last = ps.stampGroup(key, g, now)
		}
		highest = max(highest, last)
	}
	for _, g := range ps.activeGroups {
		if ps.groups[g].writers == 0 {
			highest = max(highest, ps.breakTies(g, noStamp, now))
		}
	}
	for _, g := range ps.written {
		ps.groups[g].writers = 0
	}
	ps.written = ps.written[:0]
	return highest
}

// stampAlone gives the body writes of key, the one writer of group g, a timestamp and
// puts all of its samples in time order. It returns the last timestamp it synthesized,
// or zero when it synthesized none.
func (ps *ProgramState) stampAlone(
	key uint32,
	g int,
	now telem.TimeStamp,
) telem.TimeStamp {
	grp := &ps.groups[g]
	data, times := ps.writes[key], grp.times
	var (
		order   []int
		highest = noStamp
	)
	if body := ps.unstamped[key]; len(body.Data) > 0 {
		if len(times.Data) == 0 {
			times = telem.Series{
				DataType:  telem.TimestampT,
				Data:      times.Data[:0],
				Alignment: body.Alignment,
				TimeRange: body.TimeRange,
			}
			ps.activateGroup(g)
		}
		stamped, n := int(times.Len()), int(body.Len())
		highest = max(now, grp.last.next)
		times.Data = slices.Grow(times.Data, n*int(telem.TimestampT.Density()))
		for range n {
			times.Data = telem.ByteOrder.AppendUint64(times.Data, uint64(highest))
		}
		data = ps.appendBody(data, key)
		if pos := ps.positions[key]; len(pos) > 0 {
			order = writeOrder(stamped, n, pos)
			ps.positions[key] = pos[:0]
		}
	}
	sortByTime(&data, &times, order)
	ps.writes[key], grp.times = data, times
	return max(highest, ps.breakTies(g, highest, now))
}

// stampGroup appends key's body writes to its timestamped samples. When group g has no
// timestamps yet, it stamps one per sample of key, starting at the later of now and 1ns
// after the last timestamp of the group, and returns the last one. Otherwise it returns
// zero.
func (ps *ProgramState) stampGroup(
	key uint32,
	g int,
	now telem.TimeStamp,
) telem.TimeStamp {
	grp := &ps.groups[g]
	data := ps.appendBody(ps.writes[key], key)
	ps.writes[key] = data
	ps.positions[key] = ps.positions[key][:0]
	if len(grp.times.Data) > 0 {
		return 0
	}
	count := data.Len()
	if count == 0 {
		return 0
	}
	start := max(now, grp.last.next)
	stamps := telem.Arrange(start, int(count), 1*telem.NanosecondTS)
	grp.last.next = start + telem.TimeStamp(count)
	stamps.Alignment = data.Alignment
	stamps.TimeRange = data.TimeRange
	grp.times = stamps
	ps.activateGroup(g)
	return stamps.ValueAt[telem.TimeStamp](-1)
}

// activateGroup records group g as written this cycle, unless it already is.
func (ps *ProgramState) activateGroup(g int) {
	if !ps.groups[g].active {
		ps.groups[g].active = true
		ps.activeGroups = append(ps.activeGroups, g)
	}
}

// appendBody moves key's body writes to the end of data and returns the result.
func (ps *ProgramState) appendBody(data telem.Series, key uint32) telem.Series {
	body := ps.unstamped[key]
	if len(body.Data) == 0 {
		return data
	}
	if len(data.Data) == 0 {
		data.DataType = body.DataType
		data.Alignment = body.Alignment
		data.TimeRange = body.TimeRange
	}
	data.Data = append(data.Data, body.Data...)
	body.Data = body.Data[:0]
	ps.unstamped[key] = body
	return data
}

// position holds the sample counts of a channel's body writes and timestamped writes
// when a timestamped write arrives after a body write.
type position struct{ body, stamped int }

// writeOrder returns the order the program wrote a channel's samples in. Indexes below
// stamped are timestamped samples, and the rest are body writes.
func writeOrder(stamped, body int, positions []position) []int {
	order := make([]int, 0, stamped+body)
	var s, b int
	take := func(p position) {
		for ; s < p.stamped; s++ {
			order = append(order, s)
		}
		for ; b < p.body; b++ {
			order = append(order, stamped+b)
		}
	}
	for _, p := range positions {
		take(p)
	}
	take(position{body: body, stamped: stamped})
	return order
}

// sortByTime reorders the samples of data and times together so that times does not
// decrease. Samples with equal timestamps keep their place in order, or their place in
// times when order is nil. When data and times hold different numbers of samples, it
// changes neither, and the writer refuses the frame.
func sortByTime(data, times *telem.Series, order []int) {
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](times.Data)
	if order == nil {
		if slices.IsSorted(stamps) {
			return
		}
		order = make([]int, len(stamps))
		for i := range order {
			order[i] = i
		}
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp.Compare(stamps[a], stamps[b])
	})
	if slices.IsSorted(order) || data.Len() != int64(len(stamps)) {
		return
	}
	sortedStamps := make([]byte, 0, len(times.Data))
	for _, i := range order {
		sortedStamps = telem.ByteOrder.AppendUint64(sortedStamps, uint64(stamps[i]))
	}
	sortedData := make([]byte, 0, len(data.Data))
	if data.DataType.IsVariable() {
		samples := slices.AppendSeq(make([][]byte, 0, len(order)), data.Samples())
		for _, i := range order {
			sortedData = telem.ByteOrder.AppendUint32(
				sortedData,
				uint32(len(samples[i])),
			)
			sortedData = append(sortedData, samples[i]...)
		}
	} else {
		den := int(data.DataType.Density())
		for _, i := range order {
			sortedData = append(sortedData, data.Data[i*den:(i+1)*den]...)
		}
	}
	times.Data, data.Data = sortedStamps, sortedData
}

// noStamp is the timestamp of a group that has none yet. It is below every timestamp
// that a program writes.
const noStamp = telem.TimeStamp(math.MinInt64)

// lastStamp holds what Flush wrote to the time of a group in earlier cycles: next, 1ns
// after the last timestamp, and supplied, the last one that the program supplied. Each
// is noStamp until the group has one.
type lastStamp struct{ supplied, next telem.TimeStamp }

// breakTies moves each timestamp written to group g this cycle that is not after the
// last one to 1ns after it, unless the program supplied it and it is below the last one
// that the program supplied. The first one is checked against the last timestamp of g.
// A timestamp that the clock of this cycle gave to a node, or equal to made, the one
// that the body writes to g got, does not count as supplied. breakTies returns the last
// timestamp it moved that the program did not supply, or zero when there is none.
func (ps *ProgramState) breakTies(g int, made, now telem.TimeStamp) telem.TimeStamp {
	var (
		moved  telem.TimeStamp
		grp    = &ps.groups[g]
		last   = grp.last
		stamps = unsafe.CastSlice[byte, telem.TimeStamp](grp.times.Data)
	)
	for i, stamp := range stamps {
		own := stamp >= now && stamp <= max(now, ps.reserved)
		supplied := stamp != made && !own
		if stamp < last.next && (!supplied || stamp >= last.supplied) {
			stamps[i] = last.next
			if !supplied {
				moved = last.next
			}
		}
		if supplied {
			last.supplied = stamp
		}
		last.next = stamps[i] + 1
	}
	grp.last = last
	return moved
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
// it times
// no newest series and no series waits for it.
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
			if n > 1 || b.folded > 0 || !ps.named.Contains(key) {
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
			if !ps.named.Contains(lastClock) {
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
		clear(ps.awaited)
		for _, b := range ps.waiting {
			for _, ser := range b.Series[:b.waits] {
				ps.await(ser)
			}
		}
	}
	ps.brought = false
	for _, t := range ps.timed {
		from, awaited := ps.awaited[t.clock]
		if !awaited && !ps.named.Contains(t.clock) && !ps.inUse.Contains(t.clock) {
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
		named   = ps.named.Contains(key)
		newest  telem.Series
		skipped bool
	)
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
	// The newest series never counts against a limit.
	bytes := 0
	for _, ser := range b.Series[start:max(start, n-1)] {
		bytes += len(ser.Data)
	}
	ps.waitBytes += bytes - b.waitBytes
	for start < n-1 && (n-1-start > maxWaits || ps.waitBytes > maxWaitBytes) {
		size := len(b.Series[start].Data)
		bytes, ps.waitBytes = bytes-size, ps.waitBytes-size
		start++
		skipped = true
	}
	b.waitBytes, b.waits, b.ready = bytes, n-start, 0
	if skipped && named && !b.skipped {
		b.skipped = true
		ps.skips = append(ps.skips, Skip{Key: key, Name: ps.names[key]})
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
	copy(b.Series, b.Series[drop:])
	clear(b.Series[n:])
	b.Series = b.Series[:n]
	if cap(b.Series) > max(clearReadsReallocThreshold, 2*n) {
		b.Series = slices.Clone(b.Series)
	}
	if b.arrival != nil {
		copy(b.arrival, b.arrival[drop:])
		clear(b.arrival[n:])
		b.arrival = b.arrival[:n]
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

// writeValue buffers a value that a function body writes to key, converted to the data
// type of the channel. It drops a value that does not convert, and TakeWriteError
// returns the error of the first one.
func (ps *ProgramState) writeValue(key uint32, value telem.Series) {
	value, err := ps.convert(key, value)
	if err != nil {
		if ps.writeErr == nil {
			ps.writeErr = err
		}
		return
	}
	ps.appendWriteSeries(ps.bodyWrites(key), key, value)
}

// TakeWriteError returns and clears the error of the first function body write that
// did not convert to its channel's data type. It returns nil if every write converted.
func (ps *ProgramState) TakeWriteError() error {
	err := ps.writeErr
	ps.writeErr = nil
	return err
}

// bodyWrites returns the buffer that body writes to key go into. Writes to a grouped
// channel wait in unstamped until Flush stamps them.
func (ps *ProgramState) bodyWrites(key uint32) map[uint32]telem.Series {
	if _, ok := ps.groupOf[key]; ok {
		return ps.unstamped
	}
	return ps.writes
}

// activate records key as written this cycle, unless it already is.
func (ps *ProgramState) activate(key uint32) {
	if len(ps.writes[key].Data) == 0 && len(ps.unstamped[key].Data) == 0 {
		ps.activeWriteKeys = append(ps.activeWriteKeys, key)
	}
}

// appendFixedWriteSample buffers a value that a function body writes to key. A value
// of another type than the channel's goes through writeValue, which converts it.
func appendFixedWriteSample[T telem.FixedSample](
	ps *ProgramState,
	key uint32,
	value T,
) {
	dt := telem.InferDataType[T]()
	if want, ok := ps.dataTypes[key]; ok && want != dt {
		ps.writeValue(key, telem.NewSeriesV(value))
		return
	}
	buf := ps.bodyWrites(key)
	acc := buf[key]
	if len(acc.Data) == 0 {
		ps.activate(key)
		acc.DataType = dt
	}
	if acc.DataType != dt && len(acc.Data) > 0 {
		buf[key] = telem.NewSeriesV(value)
		return
	}
	den := int(dt.Density())
	sampleStart := len(acc.Data)
	acc.Data = slices.Grow(acc.Data, den)
	acc.Data = acc.Data[:sampleStart+den]
	unsafe.CastSlice[byte, T](acc.Data)[sampleStart/den] = value
	buf[key] = acc
}

// writeChannel buffers data and time for key, with data converted to the data type of
// the channel. It fails, and buffers nothing, when data does not convert.
func (ps *ProgramState) writeChannel(key uint32, data, time telem.Series) error {
	data, err := ps.convert(key, data)
	if err != nil {
		return err
	}
	g, ok := ps.groupOf[key]
	if !ok {
		ps.appendWriteSeries(ps.writes, key, data)
		return nil
	}
	ps.markPosition(key, g)
	ps.stampWrite(key, g, data, time)
	return nil
}

// stampWrite buffers data for key and time for group g. Channels that share g write the
// same samples of its time. Where the samples of key meet samples of the time that
// another channel wrote this cycle, the time keeps the later of the two timestamps.
func (ps *ProgramState) stampWrite(key uint32, g int, data, time telem.Series) {
	start := int(ps.writes[key].Len())
	ps.appendWriteSeries(ps.writes, key, data)
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](ps.groups[g].times.Data)
	incoming := unsafe.CastSlice[byte, telem.TimeStamp](time.Data)
	shared := min(max(len(stamps)-start, 0), len(incoming))
	for i, stamp := range incoming[:shared] {
		stamps[start+i] = max(stamps[start+i], stamp)
	}
	time.Data = time.Data[shared*int(telem.TimestampT.Density()):]
	ps.appendTimes(g, time)
}

// convert returns data in the data type of the channel of key.
func (ps *ProgramState) convert(key uint32, data telem.Series) (telem.Series, error) {
	converted, err := telem.Convert(data, ps.dataTypes[key])
	if err != nil {
		return telem.Series{}, errors.Wrapf(err, "write to %s", ps.channelText(key))
	}
	return converted, nil
}

// channelText returns the channel of key as errors name it.
func (ps *ProgramState) channelText(key uint32) string {
	if name := ps.names[key]; name != "" {
		return fmt.Sprintf("channel %s (%d)", name, key)
	}
	return fmt.Sprintf("channel %d", key)
}

// markPosition records how many body writes to key came before a timestamped write.
func (ps *ProgramState) markPosition(key uint32, g int) {
	body := int(ps.unstamped[key].Len())
	if body == 0 {
		return
	}
	pos := ps.positions[key]
	if len(pos) > 0 && pos[len(pos)-1].body == body {
		return
	}
	ps.positions[key] = append(pos, position{
		body:    body,
		stamped: int(ps.groups[g].times.Len()),
	})
}

// appendTimes appends source to the time of group g this cycle.
func (ps *ProgramState) appendTimes(g int, source telem.Series) {
	ps.activateGroup(g)
	ps.groups[g].times = appendSeries(ps.groups[g].times, source)
}

func (ps *ProgramState) appendWriteSeries(
	buf map[uint32]telem.Series,
	key uint32,
	source telem.Series,
) {
	acc := buf[key]
	if len(acc.Data) == 0 {
		ps.activate(key)
	}
	buf[key] = appendSeries(acc, source)
}

// appendSeries appends the samples of source to acc and returns the result. When the
// two have different data types, the result is a copy of source.
func appendSeries(acc, source telem.Series) telem.Series {
	if len(acc.Data) == 0 {
		acc.DataType = source.DataType
	}
	if len(source.Data) == 0 {
		return acc
	}
	if acc.DataType != source.DataType && len(acc.Data) > 0 {
		return source.DeepCopy()
	}
	if len(acc.Data) == 0 {
		acc.TimeRange = source.TimeRange
		acc.Alignment = source.Alignment
	} else {
		if source.TimeRange.Start < acc.TimeRange.Start {
			acc.TimeRange.Start = source.TimeRange.Start
		}
		if source.TimeRange.End > acc.TimeRange.End {
			acc.TimeRange.End = source.TimeRange.End
		}
	}
	acc.Data = append(acc.Data, source.Data...)
	return acc
}
