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

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// Digest provides metadata about a channel for state initialization.
type Digest struct {
	DataType telem.DataType
	// Name is the name of the channel, which errors name it by.
	Name  string
	Key   uint32
	Index uint32
}

// buffer holds the series of a channel that the program read and has not cleared.
type buffer struct {
	telem.MultiSeries
	// ingested counts every series ingested for the channel.
	ingested uint64
}

// first returns the ingest number of the first series in b. Series are numbered from 0
// in the order they were ingested.
func (b buffer) first() uint64 { return b.ingested - uint64(len(b.Series)) }

// ProgramState manages channel I/O buffers and index mapping.
type ProgramState struct {
	reads map[uint32]buffer
	// writes holds this cycle's samples, except the writes that unstamped holds.
	writes map[uint32]telem.Series
	// unstamped holds body writes to indexed channels, and every write to an index,
	// until Flush stamps them.
	unstamped map[uint32]telem.Series
	// positions records where body writes fall among each channel's timestamped writes.
	positions       map[uint32][]position
	activeWriteKeys []uint32
	indexes         map[uint32]uint32
	// names holds the name of each channel that a digest names.
	names map[uint32]string
	// dataTypes holds the data type of each channel that a digest names.
	dataTypes map[uint32]telem.DataType
	// lastStamps holds the last timestamp of each index.
	lastStamps map[uint32]lastStamp
	// reserved is the last timestamp that the clock of this cycle gave to a node.
	reserved telem.TimeStamp
	// writers counts the channels that wrote to each index this cycle. Flush reuses it.
	writers map[uint32]int
	// writeErr is the first body write error since the last TakeWriteError.
	writeErr error
}

// NewProgramState creates a new ProgramState from channel digests.
func NewProgramState(digests []Digest) *ProgramState {
	ps := &ProgramState{
		reads:      make(map[uint32]buffer),
		writes:     make(map[uint32]telem.Series),
		unstamped:  make(map[uint32]telem.Series),
		positions:  make(map[uint32][]position),
		indexes:    make(map[uint32]uint32),
		names:      make(map[uint32]string),
		dataTypes:  make(map[uint32]telem.DataType),
		lastStamps: make(map[uint32]lastStamp),
		writers:    make(map[uint32]int),
	}
	for _, d := range digests {
		ps.indexes[d.Key], ps.names[d.Key] = d.Index, d.Name
		ps.dataTypes[d.Key] = d.DataType
		ps.lastStamps[d.Index] = lastStamp{noStamp, noStamp}
	}
	return ps
}

// Ingest adds external channel data to the read buffer.
func (ps *ProgramState) Ingest(fr telem.Frame[uint32]) {
	for rawI, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		b := ps.reads[key]
		b.MultiSeries = b.Append(fr.RawSeriesAt(rawI))
		b.ingested++
		ps.reads[key] = b
	}
}

// SetReserved sets the last timestamp that the clock of this cycle gave to a node, or
// zero when it gave none. Call it after each scheduler cycle, before Flush. Flush does
// not count the timestamps from now through last as supplied.
func (ps *ProgramState) SetReserved(last telem.TimeStamp) { ps.reserved = last }

// Flush extracts buffered channel writes into a frame and clears the write buffer. Only
// channels written in the current cycle are flushed. A channel alone on its index gets
// its samples in time order, and samples with equal timestamps keep the order the
// program wrote them in. Its body writes take the later of now and 1ns after the last
// timestamp of the index. Channels that share an index are stamped from that same time,
// and only when none of them supplied timestamps. A timestamp that is not after the
// last one, in this cycle or a later one, moves to 1ns after it, unless the program
// supplied it and it is below the last one that the program supplied. Flush returns the
// highest stamp it synthesized, so the caller's clock can resume above it, and reports
// whether anything was flushed. The highest stamp is zero when nothing was synthesized.
func (ps *ProgramState) Flush(
	fr telem.Frame[uint32],
	now telem.TimeStamp,
) (telem.Frame[uint32], telem.TimeStamp, bool) {
	if len(ps.activeWriteKeys) == 0 {
		return fr, 0, false
	}
	ps.stampNamed()
	highest := ps.stampIndexes(now)
	flushed := false
	for _, key := range ps.activeWriteKeys {
		data, ok := ps.writes[key]
		if !ok || len(data.Data) == 0 {
			continue
		}
		fr = fr.Append(key, data.DeepCopy())
		flushed = true
		data.Data = data.Data[:0]
		data.TimeRange = telem.TimeRangeZero
		data.Alignment = 0
		ps.writes[key] = data
	}
	ps.activeWriteKeys = ps.activeWriteKeys[:0]
	return fr, highest, flushed
}

// stampNamed gives the timestamps that the program wrote to an index by name this cycle
// to the body writes of each channel on the index, when they are as many. When no
// channel takes them, they replace the timestamps of the index's other writes, when
// they are as many, or else follow them.
func (ps *ProgramState) stampNamed() {
	var taken set.Set[uint32]
	for _, key := range ps.activeWriteKeys {
		idx := ps.indexOf(key)
		if idx == 0 {
			continue
		}
		named, body := ps.unstamped[idx], ps.unstamped[key]
		if len(named.Data) == 0 || named.Len() != body.Len() {
			continue
		}
		ps.positions[key] = ps.positions[key][:0]
		ps.stampWrite(key, idx, body, named, true)
		body.Data = body.Data[:0]
		ps.unstamped[key] = body
		if taken == nil {
			taken = make(set.Set[uint32])
		}
		taken.Add(idx)
	}
	for _, key := range ps.activeWriteKeys {
		named := ps.unstamped[key]
		if ps.indexes[key] != key || len(named.Data) == 0 {
			continue
		}
		switch stamps := ps.writes[key]; {
		case taken.Contains(key):
		case stamps.Len() == named.Len():
			copy(stamps.Data, named.Data)
		default:
			ps.appendWriteSeries(ps.writes, key, named)
		}
		named.Data = named.Data[:0]
		ps.unstamped[key] = named
	}
}

// stampIndexes gives every sample written this cycle a timestamp and returns the
// highest timestamp it synthesized.
func (ps *ProgramState) stampIndexes(now telem.TimeStamp) (highest telem.TimeStamp) {
	clear(ps.writers)
	for _, key := range ps.activeWriteKeys {
		if idx := ps.indexOf(key); idx != 0 {
			ps.writers[idx]++
		}
	}
	for idx, n := range ps.writers {
		if n > 1 {
			highest = max(highest, ps.breakTies(idx, noStamp, now))
		}
	}
	for _, key := range ps.activeWriteKeys {
		idx := ps.indexOf(key)
		if idx == 0 {
			continue
		}
		var last telem.TimeStamp
		if ps.writers[idx] == 1 {
			last = ps.stampAlone(key, idx, now)
		} else {
			last = ps.stampGroup(key, idx, now)
		}
		highest = max(highest, last)
	}
	return highest
}

// stampAlone gives the body writes of key a timestamp and puts all of its samples in
// time order. It returns the last timestamp it synthesized, or zero when it synthesized
// none.
func (ps *ProgramState) stampAlone(
	key, idx uint32,
	now telem.TimeStamp,
) telem.TimeStamp {
	data, times := ps.writes[key], ps.writes[idx]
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
			ps.activeWriteKeys = append(ps.activeWriteKeys, idx)
		}
		stamped, n := int(times.Len()), int(body.Len())
		highest = max(now, ps.lastStamps[idx].next)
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
	ps.writes[key], ps.writes[idx] = data, times
	return max(highest, ps.breakTies(idx, highest, now))
}

// stampGroup appends key's body writes to its timestamped samples. When the shared
// index has no timestamps yet, it stamps one per sample of key, starting at the later
// of now and 1ns after the last timestamp of the index, and returns the last one.
// Otherwise it returns zero.
func (ps *ProgramState) stampGroup(
	key, idx uint32,
	now telem.TimeStamp,
) telem.TimeStamp {
	data := ps.appendBody(ps.writes[key], key)
	ps.writes[key] = data
	ps.positions[key] = ps.positions[key][:0]
	if len(ps.writes[idx].Data) > 0 {
		return 0
	}
	count := data.Len()
	if count == 0 {
		return 0
	}
	last := ps.lastStamps[idx]
	start := max(now, last.next)
	stamps := telem.Arrange(start, int(count), 1*telem.NanosecondTS)
	last.next = start + telem.TimeStamp(count)
	ps.lastStamps[idx] = last
	stamps.Alignment = data.Alignment
	stamps.TimeRange = data.TimeRange
	ps.writes[idx] = stamps
	ps.activeWriteKeys = append(ps.activeWriteKeys, idx)
	return stamps.ValueAt[telem.TimeStamp](-1)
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

// noStamp is the timestamp of an index that has none yet. It is below every timestamp
// that a program writes.
const noStamp = telem.TimeStamp(math.MinInt64)

// lastStamp holds what Flush wrote to an index in earlier cycles: next, 1ns after the
// last timestamp, and supplied, the last one that the program supplied. Each is noStamp
// until the index has one.
type lastStamp struct{ supplied, next telem.TimeStamp }

// breakTies moves each timestamp written to idx this cycle that is not after the last
// one to 1ns after it, unless the program supplied it and it is below the last one that
// the program supplied. The first one is checked against the last timestamp of idx. A
// timestamp that the clock of this cycle gave to a node, or equal to made, the one that
// the body writes to idx got, does not count as supplied. breakTies returns the last
// timestamp it moved that the program did not supply, or zero when there is none.
func (ps *ProgramState) breakTies(
	idx uint32,
	made, now telem.TimeStamp,
) telem.TimeStamp {
	var moved telem.TimeStamp
	last := ps.lastStamps[idx]
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](ps.writes[idx].Data)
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
	ps.lastStamps[idx] = last
	return moved
}

// clearReadsReallocThreshold is the backing array capacity above which
// ClearReads allocates a fresh slice instead of re-slicing in place. Below
// this threshold, slices.Delete zeroes old references (allowing GC) without
// allocating.
const clearReadsReallocThreshold = 64

// ClearReads clears accumulated channel read buffers while preserving the
// latest series for each channel.
func (ps *ProgramState) ClearReads() {
	for key, ser := range ps.reads {
		if len(ser.Series) <= 1 {
			continue
		}
		if cap(ser.Series) > clearReadsReallocThreshold {
			ser.Series = []telem.Series{ser.Series[len(ser.Series)-1]}
		} else {
			ser.Series = slices.Delete(
				ser.Series, 0, len(ser.Series)-1,
			)
		}
		ps.reads[key] = ser
	}
}

// ReadValue reads a single value from a channel (for WASM runtime bindings).
func (ps *ProgramState) ReadValue(key uint32) (telem.Series, bool) {
	ms, ok := ps.reads[key]
	if !ok || len(ms.Series) == 0 {
		return telem.Series{}, false
	}
	return ms.Series[len(ms.Series)-1], ok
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

// bodyWrites returns the buffer that body writes to key go into. Writes to an index or
// an indexed channel wait in unstamped until Flush stamps them.
func (ps *ProgramState) bodyWrites(key uint32) map[uint32]telem.Series {
	if ps.indexes[key] != 0 {
		return ps.unstamped
	}
	return ps.writes
}

// indexOf returns the index that stamps the writes to key, or zero when key has no
// index or is an index.
func (ps *ProgramState) indexOf(key uint32) uint32 {
	if idx := ps.indexes[key]; idx != key {
		return idx
	}
	return 0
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

// readSeries reads buffered data and time series from a channel.
func (ps *ProgramState) readSeries(
	key uint32,
) (data buffer, time telem.MultiSeries, ok bool) {
	data, ok = ps.reads[key]
	if !ok {
		return buffer{}, telem.MultiSeries{}, false
	}
	indexKey := ps.indexes[key]
	if indexKey == 0 {
		return data, telem.MultiSeries{}, len(data.Series) > 0
	}
	index, ok := ps.reads[indexKey]
	if !ok {
		return buffer{}, telem.MultiSeries{}, false
	}
	return data, index.MultiSeries, len(index.Series) > 0 && len(data.Series) > 0
}

// writeChannel buffers data and time for key, with data converted to the data type of
// the channel. It fails, and buffers nothing, when data does not convert.
func (ps *ProgramState) writeChannel(key uint32, data, time telem.Series) error {
	data, err := ps.convert(key, data)
	if err != nil {
		return err
	}
	idx := ps.indexOf(key)
	if idx == 0 {
		// A flow into an index counts as a timestamp that the program wrote to it.
		ps.appendWriteSeries(ps.bodyWrites(key), key, data)
		return nil
	}
	ps.markPosition(key, idx)
	ps.stampWrite(key, idx, data, time, false)
	return nil
}

// stampWrite buffers data for key and time for idx. Channels that share idx write the
// same samples of it. Where the samples of key meet samples of idx that another channel
// wrote this cycle, idx keeps the later of the two timestamps, or the timestamp of time
// when named.
func (ps *ProgramState) stampWrite(
	key, idx uint32,
	data, time telem.Series,
	named bool,
) {
	start := int(ps.writes[key].Len())
	ps.appendWriteSeries(ps.writes, key, data)
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](ps.writes[idx].Data)
	incoming := unsafe.CastSlice[byte, telem.TimeStamp](time.Data)
	shared := min(max(len(stamps)-start, 0), len(incoming))
	for i, stamp := range incoming[:shared] {
		if named {
			stamps[start+i] = stamp
		} else {
			stamps[start+i] = max(stamps[start+i], stamp)
		}
	}
	time.Data = time.Data[shared*int(telem.TimestampT.Density()):]
	ps.appendWriteSeries(ps.writes, idx, time)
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
func (ps *ProgramState) markPosition(key, idx uint32) {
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
		stamped: int(ps.writes[idx].Len()),
	})
}

func (ps *ProgramState) appendWriteSeries(
	buf map[uint32]telem.Series,
	key uint32,
	source telem.Series,
) {
	acc := buf[key]
	if len(acc.Data) == 0 {
		ps.activate(key)
		acc.DataType = source.DataType
	}
	if len(source.Data) == 0 {
		buf[key] = acc
		return
	}
	if acc.DataType != source.DataType && len(acc.Data) > 0 {
		acc = source.DeepCopy()
		buf[key] = acc
		return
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
	buf[key] = acc
}
