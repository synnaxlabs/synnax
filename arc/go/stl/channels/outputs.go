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
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
)

// output holds what the program writes to a channel in one cycle.
type output struct {
	Digest
	// group is the group of the channel, or nil when it is in none.
	group *group
	// samples holds the samples of the cycle, except those that body holds.
	samples telem.Series
	// body holds the body writes to a grouped channel until flush stamps them.
	body telem.Series
	// positions records where the body writes fall among the timestamped writes.
	positions []position
	// written is true once the program wrote the channel this cycle.
	written bool
}

// group holds what the state knows of a Group while the program runs.
type group struct {
	// times holds the timestamps of the group's samples this cycle.
	times telem.Series
	// last holds what flush wrote to the time of the group in earlier cycles.
	last  lastStamp
	clock uint32
	// writers counts the outputs of the group that the program wrote this cycle.
	writers int
}

// outputs holds the writes of a program and gives them timestamps.
type outputs struct {
	// digests holds the digest of each channel that the program names. Storage or a
	// calculator picks the clocks, and a channel can leave a clock for good.
	digests map[uint32]Digest
	byKey   map[uint32]*output
	// written and writtenGroups hold what the program wrote this cycle, in the order of
	// the first writes.
	written       []*output
	writtenGroups []*group
	// reserved is the last timestamp that the clock of this cycle gave to a node.
	reserved telem.TimeStamp
	// writeErr is the first body write error since the last TakeWriteError.
	writeErr error
}

func newOutputs(digests []Digest, groups []Group) outputs {
	o := outputs{
		digests: make(map[uint32]Digest, len(digests)),
		byKey:   make(map[uint32]*output),
	}
	for _, d := range digests {
		o.digests[d.Key] = d
	}
	for _, g := range groups {
		grp := &group{clock: g.Clock, last: lastStamp{noStamp, noStamp}}
		for _, key := range g.Channels {
			o.output(key).group = grp
		}
	}
	return o
}

func (o *outputs) output(key uint32) *output {
	out := o.byKey[key]
	if out == nil {
		out = &output{Digest: o.digests[key]}
		out.Key = key
		o.byKey[key] = out
	}
	return out
}

// SetClock sets the clock of the group of output to clock, so the next Flush sends the
// time of the group under clock. It does nothing when output is in no group.
func (o *outputs) SetClock(output, clock uint32) {
	if out := o.byKey[output]; out != nil && out.group != nil {
		out.group.clock = clock
	}
}

// SetReserved sets the last timestamp that the clock of this cycle gave to a node, or
// zero when it gave none. Call it after each scheduler cycle, before Flush. Flush does
// not count the timestamps from now through last as supplied.
func (o *outputs) SetReserved(last telem.TimeStamp) { o.reserved = last }

// flush does the work of ProgramState.Flush.
func (o *outputs) flush(
	fr telem.Frame[uint32],
	now telem.TimeStamp,
) (telem.Frame[uint32], telem.TimeStamp, bool) {
	highest := o.stamp(now)
	flushed := false
	for _, out := range o.written {
		if len(out.samples.Data) > 0 {
			fr = fr.Append(out.Key, out.samples.DeepCopy())
			flushed = true
		}
		out.samples, out.written = cleared(out.samples), false
	}
	for _, g := range o.writtenGroups {
		if g.clock != 0 && len(g.times.Data) > 0 {
			fr = fr.Append(g.clock, g.times.DeepCopy())
			flushed = true
		}
		g.times, g.writers = cleared(g.times), 0
	}
	o.written, o.writtenGroups = o.written[:0], o.writtenGroups[:0]
	return fr, highest, flushed
}

// cleared returns s with no samples, keeping its buffer.
func cleared(s telem.Series) telem.Series {
	s.Data = s.Data[:0]
	s.TimeRange = telem.TimeRangeZero
	s.Alignment = 0
	return s
}

// stamp gives every sample written this cycle to a grouped channel a timestamp and
// returns the highest timestamp it synthesized.
func (o *outputs) stamp(now telem.TimeStamp) (highest telem.TimeStamp) {
	for _, g := range o.writtenGroups {
		if g.writers > 1 {
			highest = max(highest, o.breakTies(g, noStamp, now))
		}
	}
	for _, out := range o.written {
		switch {
		case out.group == nil:
		case out.group.writers == 1:
			highest = max(highest, o.stampAlone(out, now))
		default:
			highest = max(highest, out.stampShared(now))
		}
	}
	return highest
}

// stampAlone gives the body writes of out, the one writer of its group, a timestamp and
// puts all of its samples in time order. It returns the last timestamp it synthesized,
// or zero when it synthesized none.
func (o *outputs) stampAlone(out *output, now telem.TimeStamp) telem.TimeStamp {
	var (
		times   = &out.group.times
		order   []int
		highest = noStamp
	)
	if body := out.body; len(body.Data) > 0 {
		if len(times.Data) == 0 {
			times.DataType = telem.TimestampT
			times.Alignment, times.TimeRange = body.Alignment, body.TimeRange
		}
		stamped, n := int(times.Len()), int(body.Len())
		highest = max(now, out.group.last.next)
		times.Data = slices.Grow(times.Data, n*int(telem.TimestampT.Density()))
		for range n {
			times.Data = telem.ByteOrder.AppendUint64(times.Data, uint64(highest))
		}
		if len(out.positions) > 0 {
			order = writeOrder(stamped, n, out.positions)
		}
		out.takeBody()
	}
	sortByTime(&out.samples, times, order)
	return max(highest, o.breakTies(out.group, highest, now))
}

// stampShared appends the body writes of out to its timestamped samples. When the group
// has no timestamps yet, it stamps one per sample of out, starting at the later of now
// and 1ns after the last timestamp of the group, and returns the last one. Otherwise it
// returns zero.
func (out *output) stampShared(now telem.TimeStamp) telem.TimeStamp {
	out.takeBody()
	var (
		g     = out.group
		count = out.samples.Len()
	)
	if len(g.times.Data) > 0 || count == 0 {
		return 0
	}
	start := max(now, g.last.next)
	g.times = telem.Arrange(start, int(count), 1*telem.NanosecondTS)
	g.times.Alignment, g.times.TimeRange = out.samples.Alignment, out.samples.TimeRange
	g.last.next = start + telem.TimeStamp(count)
	return g.last.next - 1
}

// takeBody moves the body writes of out to the end of its samples.
func (out *output) takeBody() {
	body := out.body
	if len(body.Data) == 0 {
		return
	}
	if len(out.samples.Data) == 0 {
		out.samples.DataType = body.DataType
		out.samples.Alignment, out.samples.TimeRange = body.Alignment, body.TimeRange
	}
	out.samples.Data = append(out.samples.Data, body.Data...)
	out.body.Data, out.positions = body.Data[:0], out.positions[:0]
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

// breakTies moves each timestamp written to g this cycle that is not after the
// last one to 1ns after it, unless the program supplied it and it is below the last one
// that the program supplied. The first one is checked against the last timestamp of g.
// A timestamp that the clock of this cycle gave to a node, or equal to made, the one
// that the body writes to g got, does not count as supplied. breakTies returns the last
// timestamp it moved that the program did not supply, or zero when there is none.
func (o *outputs) breakTies(g *group, made, now telem.TimeStamp) telem.TimeStamp {
	var (
		moved  telem.TimeStamp
		last   = g.last
		stamps = unsafe.CastSlice[byte, telem.TimeStamp](g.times.Data)
	)
	for i, stamp := range stamps {
		own := stamp >= now && stamp <= max(now, o.reserved)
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
	g.last = last
	return moved
}

// writeValue buffers a value that a function body writes to key, converted to the data
// type of the channel. It drops a value that does not convert, and TakeWriteError
// returns the error of the first one.
func (o *outputs) writeValue(key uint32, value telem.Series) {
	out := o.output(key)
	value, err := out.convert(value)
	if err != nil {
		if o.writeErr == nil {
			o.writeErr = err
		}
		return
	}
	o.markWritten(out)
	buf := out.bodyWrites()
	*buf = appendSeries(*buf, value)
}

// TakeWriteError returns and clears the error of the first function body write that
// did not convert to its channel's data type. It returns nil if every write converted.
func (o *outputs) TakeWriteError() error {
	err := o.writeErr
	o.writeErr = nil
	return err
}

// bodyWrites returns the series that body writes to out go into. Writes to a grouped
// channel wait in body until flush stamps them.
func (out *output) bodyWrites() *telem.Series {
	if out.group != nil {
		return &out.body
	}
	return &out.samples
}

func (o *outputs) markWritten(out *output) {
	if out.written {
		return
	}
	out.written = true
	o.written = append(o.written, out)
	if g := out.group; g != nil {
		if g.writers == 0 {
			o.writtenGroups = append(o.writtenGroups, g)
		}
		g.writers++
	}
}

// writeFixed buffers a value that a function body writes to key. A value of another
// type than the channel's goes through writeValue, which converts it.
func (o *outputs) writeFixed[T telem.FixedSample](key uint32, value T) {
	var (
		dt  = telem.InferDataType[T]()
		out = o.output(key)
	)
	if out.DataType != "" && out.DataType != dt {
		o.writeValue(key, telem.NewSeriesV(value))
		return
	}
	o.markWritten(out)
	acc := out.bodyWrites()
	if len(acc.Data) == 0 {
		acc.DataType = dt
	}
	if acc.DataType != dt {
		*acc = telem.NewSeriesV(value)
		return
	}
	den := int(dt.Density())
	start := len(acc.Data)
	acc.Data = slices.Grow(acc.Data, den)[:start+den]
	unsafe.CastSlice[byte, T](acc.Data)[start/den] = value
}

// writeChannel buffers data and time for key, with data converted to the data type of
// the channel. It fails, and buffers nothing, when data does not convert.
func (o *outputs) writeChannel(key uint32, data, time telem.Series) error {
	out := o.output(key)
	data, err := out.convert(data)
	if err != nil {
		return err
	}
	o.markWritten(out)
	if out.group != nil {
		out.markPosition()
		out.group.write(int(out.samples.Len()), time)
	}
	out.samples = appendSeries(out.samples, data)
	return nil
}

// write adds time to the times of g, for samples of one output from start on. Outputs
// that share g write the same samples of its time. Where they meet samples of the time
// that another output wrote this cycle, the time keeps the later of the two timestamps.
func (g *group) write(start int, time telem.Series) {
	stamps := unsafe.CastSlice[byte, telem.TimeStamp](g.times.Data)
	incoming := unsafe.CastSlice[byte, telem.TimeStamp](time.Data)
	shared := min(max(len(stamps)-start, 0), len(incoming))
	for i, stamp := range incoming[:shared] {
		stamps[start+i] = max(stamps[start+i], stamp)
	}
	time.Data = time.Data[shared*int(telem.TimestampT.Density()):]
	g.times = appendSeries(g.times, time)
}

// convert returns data in the data type of the channel.
func (out *output) convert(data telem.Series) (telem.Series, error) {
	converted, err := telem.Convert(data, out.DataType)
	if err != nil {
		return telem.Series{}, errors.Wrapf(err, "write to %s", out.text())
	}
	return converted, nil
}

// text returns the channel as errors name it.
func (d Digest) text() string {
	if d.Name != "" {
		return fmt.Sprintf("channel %s (%d)", d.Name, d.Key)
	}
	return fmt.Sprintf("channel %d", d.Key)
}

// markPosition records how many body writes came before a timestamped write.
func (out *output) markPosition() {
	body, pos := int(out.body.Len()), out.positions
	if body == 0 || len(pos) > 0 && pos[len(pos)-1].body == body {
		return
	}
	out.positions = append(
		pos,
		position{body: body, stamped: int(out.group.times.Len())},
	)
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
