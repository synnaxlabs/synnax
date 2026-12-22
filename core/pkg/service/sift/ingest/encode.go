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
	"slices"
	"time"
	"uuid"

	ingestv1 "github.com/sift-stack/sift/go/gen/sift/ingest/v1"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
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

// batchSize is the most requests that one batch holds.
const batchSize = 256

// batch is what a reader hands to its sender in one step.
type batch struct {
	// requests hold samples of one flow, the oldest first.
	requests []*ingestv1.IngestWithConfigDataStreamRequest
	// samples is the number of values in requests.
	samples uint64
	// index is the index whose position moves to next once requests are sent. It is 0
	// when no position moves.
	index channel.Key
	next  telem.TimeStamp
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
				Flow:              f.index.Name,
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
