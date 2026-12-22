// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest

import (
	"cmp"
	"slices"
	"time"
	"uuid"

	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// column finds the samples of one data channel in a frame by alignment.
type column struct {
	series []telem.Series
	// cur is the index in series of the series that held the last sample found.
	cur int
	// variable holds each sample of series[cur] when its data type is variable.
	variable [][]byte
}

// errConversion marks the error of a sample that does not convert exactly to the data
// type of its Sift channel. Each attempt fails on it again, so it ends Upload or
// Stream.
var errConversion = errors.New("failed to convert a sample for Sift")

// newColumn returns the column of the series of ch, each converted to the data type of
// ch by telem.ConvertExact.
func newColumn(ch channel.Channel, series []telem.Series) (*column, error) {
	var converted []telem.Series
	for i, s := range series {
		if s.DataType == ch.DataType {
			continue
		}
		c, err := telem.ConvertExact(s, ch.DataType)
		if err != nil {
			return nil, errors.Mark(
				errors.Wrapf(err, "channel %s", ch.Name),
				errConversion,
			)
		}
		if converted == nil {
			converted = slices.Clone(series)
		}
		converted[i] = c
	}
	if converted == nil {
		converted = series
	}
	return &column{series: converted, cur: -1}, nil
}

// keyed holds the series of a frame by channel key.
type keyed map[channel.Key][]telem.Series

func newKeyed(fr framer.Frame) keyed {
	k := make(keyed, fr.Count())
	for key, s := range fr.Entries() {
		k[key] = append(k[key], s)
	}
	return k
}

// from returns the series of k that can hold a sample at or after ts. data holds the
// keys of k that are channels with no index. The others are their clocks.
func (k keyed) from(ts telem.TimeStamp, data set.Set[channel.Key]) keyed {
	rest := make(keyed)
	for key, all := range k {
		for _, s := range all {
			if data.Contains(key) && s.TimeRange.End <= ts {
				continue
			}
			if !data.Contains(key) &&
				(s.Len() == 0 || s.ValueAt[telem.TimeStamp](-1) < ts) {
				continue
			}
			rest[key] = append(rest[key], s)
		}
	}
	return rest
}

// covering returns the series of stamps in k that times every sample of s, a series of
// a channel with no index, and false when k holds none.
func (k keyed) covering(s telem.Series) (telem.Series, bool) {
	if s.Clock == 0 {
		return telem.Series{}, false
	}
	bounds := s.AlignmentBounds()
	for _, stamps := range k[channel.Key(s.Clock)] {
		held := stamps.AlignmentBounds()
		if held.Lower <= bounds.Lower && held.Upper >= bounds.Upper {
			return stamps, true
		}
	}
	return telem.Series{}, false
}

// batchSize is the most requests that one batch holds.
const batchSize = 256

// batch is what a reader hands to its sender in one step.
type batch struct {
	// requests hold samples of one flow, the oldest first.
	requests []*ingestv1.IngestWithConfigDataStreamRequest
	// samples is the number of values in requests.
	samples uint64
	// index is the index whose position moves to next once requests are sent. It is 0
	// when no index position moves.
	index channel.Key
	next  telem.TimeStamp
	// timed is set when the batch holds the channels with no index, so the position of
	// each of channels moves past its last value in requests.
	timed bool
	// last holds, for each of channels, the time after its last value in requests, or 0
	// when it has none.
	channels []channel.Channel
	last     []telem.TimeStamp
	// marked holds the channels that the reader marked since its last batch.
	marked marks
	// live is set once the reader sends live samples.
	live bool
	// checkpoint asks the sender to wait for Sift to confirm, once requests are sent.
	checkpoint *checkpoint
}

// advance moves the time in values of each channel past its last value in b.
func (b batch) advance(values map[channel.Key]telem.TimeStamp) {
	for i, ts := range b.last {
		if key := b.channels[i].Key(); ts > values[key] {
			values[key] = ts
		}
	}
}

// move moves the positions in sent that b moves.
func (b batch) move(sent Positions) {
	if b.index != 0 {
		sent[b.index] = b.next
	}
	if b.timed {
		b.advance(sent)
	}
}

// errOffClock marks the error of a series that its channel's index does not time, or
// of a stored series of a channel with no index that no clock times. Each attempt
// fails on it again, so it ends Upload or Stream.
var errOffClock = errors.Wrap(validate.ErrValidation, "samples are off their clock")

// offClock returns the errOffClock error for a series of ch, whose index is index or
// the zero channel.
func offClock(ch, index channel.Channel) error {
	if index.Key() == 0 {
		return errors.Wrapf(
			errOffClock,
			"channel %s has stored samples with no timestamps",
			ch.Name,
		)
	}
	return errors.Wrapf(
		errOffClock,
		"channel %s has samples that its index channel %s does not time",
		ch.Name,
		index.Name,
	)
}

// encode calls emit with the requests for the timestamps of f in fr at or after from
// that have a value, in batches of at most batchSize. The next of a batch is the
// timestamp after the last one read for it. The last batch holds no request when the
// timestamps at the end of fr have no value.
func encode(
	configID string,
	f flow,
	fr keyed,
	from telem.TimeStamp,
	emit func(batch) error,
) error {
	var (
		emitted = from
		columns = make([]*column, len(f.channels))
		b       batch
	)
	begin := func() {
		b = batch{
			channels: f.channels,
			last:     make([]telem.TimeStamp, len(f.channels)),
			next:     emitted,
		}
	}
	flush := func() error {
		if err := emit(b); err != nil {
			return err
		}
		emitted = b.next
		begin()
		return nil
	}
	begin()
	for i, ch := range f.channels {
		for _, s := range fr[ch.Key()] {
			if s.Clock != 0 && channel.Key(s.Clock) != f.index.Key() {
				return offClock(ch, f.index)
			}
		}
		c, err := newColumn(ch, fr[ch.Key()])
		if err != nil {
			return err
		}
		columns[i] = c
	}
	for _, idx := range fr[f.index.Key()] {
		for j := range int(idx.Len()) {
			ts := idx.ValueAt[telem.TimeStamp](j)
			if ts < from {
				continue
			}
			a := idx.Alignment.AddSamples(uint32(j))
			req := &ingestv1.IngestWithConfigDataStreamRequest{
				IngestionConfigId: configID,
				Flow:              f.name,
				Timestamp:         timestamppb.New(time.Unix(0, int64(ts))),
				ChannelValues: make(
					[]*ingestv1.IngestWithConfigDataChannelValue,
					len(columns),
				),
			}
			var n uint64
			for i, c := range columns {
				v := c.value(a)
				if v != empty {
					n++
					b.last[i] = ts + 1
				}
				req.ChannelValues[i] = v
			}
			b.next = max(b.next, ts+1)
			if n == 0 {
				continue
			}
			b.samples += n
			if b.requests == nil {
				b.requests = make(
					[]*ingestv1.IngestWithConfigDataStreamRequest,
					0,
					min(batchSize, int(idx.Len())-j),
				)
			}
			b.requests = append(b.requests, req)
			if len(b.requests) < batchSize {
				continue
			}
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if len(b.requests) == 0 && b.next == emitted {
		return nil
	}
	return flush()
}

// stamped is one stamp of one clock.
type stamped struct {
	ts        telem.TimeStamp
	alignment telem.Alignment
	// clock is the position of the columns of the clock.
	clock int
}

// encodeTimed calls emit with the requests for the stamps before through of each clock
// of the channels of f, the flow of the channels with no index, in time order and in
// batches of at most batchSize. A request is one stamp of one clock, and holds the
// value of each channel on that clock at the stamp that is at or after the channel's
// time in from. It returns an error that wraps errOffClock for a series with no clock.
func encodeTimed(
	configID string,
	f flow,
	fr keyed,
	from map[channel.Key]telem.TimeStamp,
	through telem.TimeStamp,
	emit func(batch) error,
) error {
	byClock, err := f.byClock(fr)
	if err != nil {
		return err
	}
	var (
		all    []stamped
		clocks [][]*column
		// starts holds the times in from before the first emit, which can move them.
		starts = make([]telem.TimeStamp, len(f.channels))
	)
	for i, ch := range f.channels {
		starts[i] = from[ch.Key()]
	}
	for clock, series := range byClock {
		columns, err := columnsOf(f.channels, series)
		if err != nil {
			return err
		}
		all = appendStamps(all, fr[channel.Key(clock)], through, len(clocks))
		clocks = append(clocks, columns)
	}
	slices.SortFunc(all, func(a, b stamped) int {
		return cmp.Or(cmp.Compare(a.ts, b.ts), cmp.Compare(a.alignment, b.alignment))
	})
	b := newTimedBatch(f.channels)
	for _, s := range all {
		values := take(&b, s, clocks[s.clock], starts)
		if values == nil {
			continue
		}
		b.requests = append(b.requests, &ingestv1.IngestWithConfigDataStreamRequest{
			IngestionConfigId: configID,
			Flow:              f.name,
			Timestamp:         timestamppb.New(time.Unix(0, int64(s.ts))),
			ChannelValues:     values,
		})
		if len(b.requests) < batchSize {
			continue
		}
		if err := emit(b); err != nil {
			return err
		}
		b = newTimedBatch(f.channels)
	}
	if len(b.requests) == 0 {
		return nil
	}
	return emit(b)
}

// byClock returns the series of the channels of f in fr by their clock, and then by the
// position of the channel. It returns an error that wraps errOffClock for a series with
// no clock.
func (f flow) byClock(fr keyed) (map[uint32][][]telem.Series, error) {
	out := make(map[uint32][][]telem.Series)
	for i, ch := range f.channels {
		for _, s := range fr[ch.Key()] {
			if s.Clock == 0 {
				return nil, offClock(ch, f.index)
			}
			if out[s.Clock] == nil {
				out[s.Clock] = make([][]telem.Series, len(f.channels))
			}
			out[s.Clock][i] = append(out[s.Clock][i], s)
		}
	}
	return out, nil
}

// columnsOf returns the column of each of channels, whose series are at its position in
// series, and nil for a channel with no series.
func columnsOf(
	channels []channel.Channel,
	series [][]telem.Series,
) ([]*column, error) {
	columns := make([]*column, len(channels))
	for i, ch := range channels {
		if len(series[i]) == 0 {
			continue
		}
		c, err := newColumn(ch, series[i])
		if err != nil {
			return nil, err
		}
		columns[i] = c
	}
	return columns, nil
}

// appendStamps appends each stamp of series before through to out once. series holds
// the stamps of the clock whose columns are at position clock.
func appendStamps(
	out []stamped,
	series []telem.Series,
	through telem.TimeStamp,
	clock int,
) []stamped {
	series = slices.Clone(series)
	slices.SortFunc(series, func(a, b telem.Series) int {
		return cmp.Compare(a.Alignment, b.Alignment)
	})
	// A frame can hold a stamp twice, in a series carried from an earlier step and in a
	// later one.
	var next telem.Alignment
	for _, idx := range series {
		for j := range int(idx.Len()) {
			a := idx.Alignment.AddSamples(uint32(j))
			ts := idx.ValueAt[telem.TimeStamp](j)
			if a < next || ts >= through {
				continue
			}
			next = a + 1
			out = append(out, stamped{ts: ts, alignment: a, clock: clock})
		}
	}
	return out
}

// newTimedBatch returns an empty batch of channels, which have no index.
func newTimedBatch(channels []channel.Channel) batch {
	return batch{
		timed:    true,
		channels: channels,
		last:     make([]telem.TimeStamp, len(channels)),
	}
}

// take counts the values of columns at s in b and returns them, or nil when there are
// none. A column gives no value before its time in starts.
func take(
	b *batch,
	s stamped,
	columns []*column,
	starts []telem.TimeStamp,
) []*ingestv1.IngestWithConfigDataChannelValue {
	var values []*ingestv1.IngestWithConfigDataChannelValue
	for i, c := range columns {
		if c == nil || s.ts < starts[i] {
			continue
		}
		v := c.value(s.alignment)
		if v == empty {
			continue
		}
		if values == nil {
			values = slices.Repeat(
				[]*ingestv1.IngestWithConfigDataChannelValue{empty},
				len(columns),
			)
		}
		values[i] = v
		b.last[i] = max(b.last[i], s.ts+1)
		b.samples++
	}
	return values
}

var empty = &ingestv1.IngestWithConfigDataChannelValue{
	Type: &ingestv1.IngestWithConfigDataChannelValue_Empty{Empty: &emptypb.Empty{}},
}

// seek moves the column to the series that holds alignment a. It returns false when
// no series holds a.
func (c *column) seek(a telem.Alignment) bool {
	if c.cur >= 0 && c.series[c.cur].AlignmentBounds().Contains(a) {
		return true
	}
	c.cur = slices.IndexFunc(c.series, func(s telem.Series) bool {
		return s.AlignmentBounds().Contains(a)
	})
	if c.cur < 0 {
		return false
	}
	c.variable = nil
	if s := c.series[c.cur]; s.DataType.IsVariable() {
		for sample := range s.Samples() {
			c.variable = append(c.variable, sample)
		}
	}
	return true
}

// value returns the sample of the column at alignment a, or empty if the frame holds
// none.
func (c *column) value(a telem.Alignment) *ingestv1.IngestWithConfigDataChannelValue {
	if !c.seek(a) {
		return empty
	}
	s := c.series[c.cur]
	i := int(a.SampleIndex() - s.Alignment.SampleIndex())
	switch s.DataType {
	case telem.Float64T:
		return doubleValue(s.ValueAt[float64](i))
	case telem.Float32T:
		return floatValue(s.ValueAt[float32](i))
	case telem.Int8T:
		return int32Value(int32(s.ValueAt[int8](i)))
	case telem.Int16T:
		return int32Value(int32(s.ValueAt[int16](i)))
	case telem.Int32T:
		return int32Value(s.ValueAt[int32](i))
	case telem.Int64T:
		return int64Value(s.ValueAt[int64](i))
	case telem.TimestampT:
		return int64Value(int64(s.ValueAt[telem.TimeStamp](i)))
	case telem.Uint8T:
		return uint32Value(uint32(s.ValueAt[uint8](i)))
	case telem.Uint16T:
		return uint32Value(uint32(s.ValueAt[uint16](i)))
	case telem.Uint32T:
		return uint32Value(s.ValueAt[uint32](i))
	case telem.Uint64T:
		return uint64Value(s.ValueAt[uint64](i))
	case telem.BooleanT:
		return boolValue(s.ValueAt[uint8](i) != 0)
	case telem.UUIDT:
		return stringValue(uuid.UUID(s.At(i)).String())
	case telem.StringT, telem.JSONT:
		return stringValue(string(c.variable[i]))
	case telem.BytesT:
		return bytesValue(c.variable[i])
	case telem.VideoT:
		fallthrough
	default:
		panic("unknown data type " + string(s.DataType))
	}
}

func doubleValue(v float64) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Double{Double: v},
	}
}

func floatValue(v float32) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Float{Float: v},
	}
}

func uint64Value(v uint64) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Uint64{Uint64: v},
	}
}

func boolValue(v bool) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Bool{Bool: v},
	}
}

func bytesValue(v []byte) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Bytes{Bytes: v},
	}
}

func int32Value(v int32) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Int32{Int32: v},
	}
}

func int64Value(v int64) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Int64{Int64: v},
	}
}

func uint32Value(v uint32) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_Uint32{Uint32: v},
	}
}

func stringValue(v string) *ingestv1.IngestWithConfigDataChannelValue {
	return &ingestv1.IngestWithConfigDataChannelValue{
		Type: &ingestv1.IngestWithConfigDataChannelValue_String_{String_: v},
	}
}
