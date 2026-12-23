// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"

	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

const (
	// recordData holds a frame encoded by the frame codec.
	recordData byte = 0
	// recordTerminator ends the body. Its payload is empty when the read completed and
	// a JSON error payload when it did not.
	recordTerminator byte = 1
)

const recordHeaderSize = 5

// timeColumn is the name of the column that holds the stamps of a CSV or TDMS export.
const timeColumn = "time"

// NewFrameEncoder returns an encoder that writes a read as a sequence of records, each
// a one-byte kind, a four-byte little-endian length, and that many bytes of payload.
// Data records hold the requested channels and the time of each timed one, encoded by
// the frame codec. The last record is a terminator: empty when the read completed, a
// JSON error payload when it did not. A body that ends without a terminator was cut
// short in transit. errs encodes the error payload.
func NewFrameEncoder(errs *errors.Codec) http.Encoder {
	return frameEncoder{errs: errs}
}

type frameEncoder struct{ errs *errors.Codec }

// ContentType implements http.Encoder.
func (frameEncoder) ContentType() string { return frameContentType }

// EncodeStream implements http.Encoder. value must be a ReadResponse. ctx bounds the
// iterators that the encoder opens.
func (e frameEncoder) EncodeStream(ctx context.Context, w io.Writer, value any) error {
	res, err := readResponse(value)
	if err != nil {
		return err
	}
	keys, dataTypes := keysAndDataTypes(res.Channels)
	iter, err := openRanges(ctx, res, keys, res.TimeRanges, nil, res.Contiguous)
	if err != nil {
		return err
	}
	c := codec.NewStatic(keys, dataTypes)
	var buf bytes.Buffer
	write := func(fr Frame) error {
		buf.Reset()
		if err := c.EncodeStream(ctx, &buf, fr); err != nil {
			return err
		}
		return writeRecord(w, recordData, buf.Bytes())
	}
	readErr := drainer(res)(iter, write)
	var payload []byte
	if readErr != nil {
		fErr := e.errs.Encode(readErr, false)
		if payload, err = json.Codec.Encode(fErr); err != nil {
			return err
		}
	}
	return writeRecord(w, recordTerminator, payload)
}

func writeRecord(w io.Writer, kind byte, payload []byte) error {
	var header [recordHeaderSize]byte
	header[0] = kind
	telem.ByteOrder.PutUint32(header[1:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// rangeIterator reads a list of time ranges through one iterator, in order, as if they
// were one range.
type rangeIterator struct {
	iter *svcframer.Iterator
	// name names the channels in the errors of iter.
	name   func(error) error
	ranges []telem.TimeRange
	// current is the index of the range the iterator reads.
	current int
}

// openRanges opens an iterator over keys that reads ranges, which holds at least one
// range, and reads the keys of untimed with no time. contiguous is as in the config of
// the iterator. Its errors name their channels through res.Name. The caller must close
// it.
func openRanges(
	ctx context.Context,
	res ReadResponse,
	keys channel.Keys,
	ranges []telem.TimeRange,
	untimed channel.Keys,
	contiguous bool,
) (*rangeIterator, error) {
	name := func(err error) error { return res.Name(ctx, err) }
	iter, err := res.OpenIterator(ctx, keys, ranges[0], untimed, contiguous)
	if err != nil {
		return nil, name(err)
	}
	return &rangeIterator{iter: iter, name: name, ranges: ranges}, nil
}

// SeekFirst seeks to the first sample of the ranges, and reports whether they hold one.
func (r *rangeIterator) SeekFirst() bool { return r.seek(0, 1) }

// SeekLast seeks to the last sample of the ranges, and reports whether they hold one.
func (r *rangeIterator) SeekLast() bool { return r.seek(len(r.ranges)-1, -1) }

// Next reads the next span of samples, moving on to the next range that holds samples
// when the current one runs out. It reports whether it read any.
func (r *rangeIterator) Next(span telem.TimeSpan) bool {
	for !r.iter.Next(span) {
		if !r.seek(r.current+1, 1) {
			return false
		}
	}
	return true
}

// Prev reads the previous span of samples in the current range. It reports whether it
// read any.
func (r *rangeIterator) Prev(span telem.TimeSpan) bool { return r.iter.Prev(span) }

// Value returns the frame of the last read.
func (r *rangeIterator) Value() Frame { return r.iter.Value() }

// Close closes the iterator and returns the error that stopped its reads.
func (r *rangeIterator) Close() error { return r.name(r.iter.Close()) }

// seek seeks to the nearest sample of the first range, from the i-th on in the
// direction of step, that holds one, and reports whether one does. A step of 1 seeks to
// the first sample of a range, and -1 to the last. It stops at the error that stopped
// the iterator, and leaves it for Close to return.
func (r *rangeIterator) seek(i, step int) bool {
	for ; i >= 0 && i < len(r.ranges); i += step {
		if i != r.current {
			// Setting the bounds clears the error.
			if r.iter.Error() != nil {
				return false
			}
			r.iter.SetBounds(r.ranges[i])
			r.current = i
		}
		if step > 0 && r.iter.SeekFirst() || step < 0 && r.iter.SeekLast() {
			return true
		}
	}
	return false
}

// drain seeks iter to its first sample and calls f with every frame it returns,
// stopping at the first error. It always closes iter, and it returns the read error
// that Close reports.
func drain(iter *rangeIterator, f func(Frame) error) error {
	var err error
	if iter.SeekFirst() {
		for iter.Next(IteratorAutoSpan) {
			if err = f(iter.Value()); err != nil {
				break
			}
		}
	}
	return errors.Combine(err, iter.Close())
}

// drainLatest seeks iter to the end of its ranges and calls f with the frame it reads
// back, which holds up to the chunk size of iter for each channel. It always closes
// iter, and it returns the read error that Close reports.
func drainLatest(iter *rangeIterator, f func(Frame) error) error {
	var err error
	if iter.SeekLast() && iter.Prev(IteratorAutoSpan) {
		err = f(iter.Value())
	}
	return errors.Combine(err, iter.Close())
}

// drainEarliest seeks iter to its first sample and calls f with the frame it reads,
// which holds up to the chunk size of iter for each channel. It always closes iter, and
// it returns the read error that Close reports.
func drainEarliest(iter *rangeIterator, f func(Frame) error) error {
	var err error
	if iter.SeekFirst() && iter.Next(IteratorAutoSpan) {
		err = f(iter.Value())
	}
	return errors.Combine(err, iter.Close())
}

// drainer returns the drain that reads the samples res asks for.
func drainer(res ReadResponse) func(*rangeIterator, func(Frame) error) error {
	switch {
	case res.Latest > 0:
		return drainLatest
	case res.Earliest > 0:
		return drainEarliest
	default:
		return drain
	}
}

func readResponse(value any) (ReadResponse, error) {
	res, ok := value.(ReadResponse)
	if !ok {
		return res, errors.Newf("[api.Read] cannot encode a value of type %T", value)
	}
	return res, nil
}

// groupByIndex groups the channels of res by the index channel that timestamps them,
// ordered by the first channel each group timestamps. Each group starts with its index.
// A channel with no index, such as the output of a calculation, has a group of its own,
// which starts with the channel, since the clocks of its series time it. It returns a
// validation error when res leaves out the index of a channel, reads a channel with no
// index untimed, or carries a limit reduction.
func groupByIndex(res ReadResponse) ([][]channel.Channel, error) {
	if _, ok := res.Reduction.Variant.(telem.LimitReduction); ok {
		// A limit leaves non-numeric channels raw beside their reduced index, so their
		// samples have no row.
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a CSV or TDMS read cannot take a limit reduction: use a stride",
		)
	}
	all := slices.Concat(res.Channels, res.Indexes)
	records := make(map[channel.Key]channel.Channel, len(all))
	for _, ch := range all {
		records[ch.Key()] = ch
	}
	position := make(map[channel.Key]int, len(all))
	groups := make([][]channel.Channel, 0, len(all))
	for _, ch := range res.Channels {
		lead := ch.Index()
		if lead == 0 && !slices.Contains(res.UntimedKeys, ch.Key()) {
			lead = ch.Key()
		}
		index, ok := records[lead]
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"channel %s has no index in the read: add its index to keys or set "+
					"timestamps_included",
				ch.Name,
			)
		}
		i, ok := position[index.Key()]
		if !ok {
			i, position[index.Key()] = len(groups), len(groups)
			groups = append(groups, []channel.Channel{index})
		}
		if !ch.IsIndex {
			groups[i] = append(groups[i], ch)
		}
	}
	return groups, nil
}

// column walks the samples of one channel. It reads the channel through its own
// iterator, one chunk at a time, so it never holds more than one chunk ahead of the
// samples written.
type column struct {
	key channel.Key
	// index is the key of the index channel that timestamps the column, or the key of
	// the column for a channel with no index.
	index channel.Key
	// stamps is true for the first column of the group of a channel with no index,
	// which holds the stamps of the series of the channel.
	stamps bool
	name   string
	// dataType is the data type of the first pending series.
	dataType telem.DataType
	// size is the byte size of one sample of the first pending series, or 0 for a
	// variable-length data type.
	size int
	iter *rangeIterator
	// done is true once iter has no samples left.
	done bool
	// pending holds the series read for the channel that are not fully written.
	pending []telem.Series
	// offset is the byte position of the next sample within the first pending series.
	offset int
	// position is the index of the next sample within the first pending series.
	position uint32
}

func newColumn(ch channel.Channel) column {
	c := column{key: ch.Key(), index: ch.Index(), name: ch.Name}
	if c.index == 0 {
		c.index = c.key
	}
	return c
}

// newLeadColumn returns the first column of a group, which ch leads: the stamps of ch
// when it is a data channel with no index, or else the samples of ch.
func newLeadColumn(ch channel.Channel) column {
	c := newColumn(ch)
	c.stamps = !ch.IsIndex
	return c
}

// openColumns opens an iterator for every column over the rows of its index. A column
// whose index has no stamp in the rows gets no iterator and is done at once. On
// failure, it closes the iterators it opened.
func openColumns(ctx context.Context, res ReadResponse, columns []*column) error {
	var (
		indexes = make(channel.Keys, len(columns))
		stamped = make(set.Set[channel.Key])
	)
	for i, c := range columns {
		indexes[i] = c.index
		if c.stamps {
			stamped.Add(c.key)
		}
	}
	ranges, err := rowRanges(ctx, res, indexes.Unique(), stamped)
	if err != nil {
		return err
	}
	for _, c := range columns {
		r := ranges[c.index]
		if len(r) == 0 {
			c.done = true
			continue
		}
		// A column takes its rows from its index, so it reads no time, unless it holds
		// the stamps of its channel.
		keys, untimed := channel.Keys{c.key}, channel.Keys{c.key}
		if c.stamps {
			untimed = nil
		}
		iter, err := openRanges(ctx, res, keys, r, untimed, true)
		if err != nil {
			return errors.Combine(err, closeColumns(columns))
		}
		c.iter, c.done = iter, !iter.SeekFirst()
	}
	return nil
}

// rowRanges returns the time ranges that the columns of each index read: the ranges of
// res, narrowed to its newest or oldest rows when res asks for them. A row is a stamp
// of one or more of indexes, so a latest read of n rows holds the n newest stamps of
// all indexes together. The ranges of an index end at its last stamp in those rows, so
// a write that lands after the read adds no rows. An index with no stamp in the rows
// gets no ranges. The stamps of each key of stamped, a channel with no index, are those
// of the clocks of its series.
func rowRanges(
	ctx context.Context,
	res ReadResponse,
	indexes channel.Keys,
	stamped set.Set[channel.Key],
) (map[channel.Key][]telem.TimeRange, error) {
	ranges := make(map[channel.Key][]telem.TimeRange, len(indexes))
	count := int(max(res.Latest, res.Earliest))
	if count == 0 {
		for _, index := range indexes {
			ranges[index] = res.TimeRanges
		}
		return ranges, nil
	}
	var (
		stamps []telem.TimeStamp
		last   = make(map[channel.Key]telem.TimeStamp, len(indexes))
	)
	for _, index := range indexes {
		iter, err := openRanges(
			ctx,
			res,
			channel.Keys{index},
			res.TimeRanges,
			nil,
			true,
		)
		if err != nil {
			return nil, err
		}
		if err = drainer(res)(iter, func(fr Frame) error {
			series := fr.Get(index).Series
			if stamped.Contains(index) {
				series = fr.TimeOf(index).Series
			}
			for _, s := range series {
				read := unsafe.CastSlice[byte, telem.TimeStamp](s.Data)
				if len(read) > 0 {
					last[index] = read[len(read)-1]
				}
				stamps = append(stamps, read...)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		// Trim after each index, so stamps never holds more than two chunks.
		slices.Sort(stamps)
		stamps = slices.Compact(stamps)
		if res.Latest > 0 {
			stamps = stamps[max(len(stamps)-count, 0):]
		} else {
			stamps = stamps[:min(count, len(stamps))]
		}
	}
	if len(stamps) == 0 {
		return ranges, nil
	}
	start, end := stamps[0], stamps[len(stamps)-1]
	for index, stamp := range last {
		if stamp >= start {
			ranges[index] = []telem.TimeRange{
				{Start: start, End: min(stamp, end).Add(telem.Nanosecond)},
			}
		}
	}
	return ranges, nil
}

// closeColumns closes the iterator of every column and returns their read errors.
func closeColumns(columns []*column) error {
	var err error
	for _, c := range columns {
		if c.iter != nil {
			err = errors.Combine(err, c.iter.Close())
			c.iter = nil
		}
	}
	return err
}

// sample discards the series the column has fully written, reading the next chunk when
// none is left, then returns the sample the column points at and the number of bytes it
// occupies. n is 0 when no sample remains.
func (c *column) sample() (sample []byte, n int) {
	for {
		for len(c.pending) > 0 {
			data := c.pending[0].Data[c.offset:]
			if c.size == 0 {
				sample, n = telem.UnmarshalVariableSample(data)
			} else if len(data) >= c.size {
				sample, n = data[:c.size], c.size
			}
			if n > 0 {
				return sample, n
			}
			c.pending, c.offset, c.position = c.pending[1:], 0, 0
			c.head()
		}
		if c.done {
			return nil, 0
		}
		if c.done = !c.iter.Next(IteratorAutoSpan); !c.done {
			if c.stamps {
				c.pending = c.iter.Value().TimeOf(c.key).Series
			} else {
				c.pending = c.iter.Value().Get(c.key).Series
			}
			c.head()
		}
	}
}

// head sets the data type and sample size of the column from its first pending series.
func (c *column) head() {
	if len(c.pending) == 0 {
		return
	}
	c.dataType, c.size = c.pending[0].DataType, 0
	if !c.dataType.IsVariable() {
		c.size = int(c.dataType.Density())
	}
}

// time returns the stamp of the sample an index column points at, and reports whether
// it has one.
func (c *column) time() (telem.TimeStamp, bool) {
	sample, n := c.sample()
	if n == 0 {
		return 0, false
	}
	return telem.TimeStamp(telem.ByteOrder.Uint64(sample)), true
}

// countBefore returns the number of samples of the index column's series, from the one
// it points at, that come before next, or every sample left in the series when later is
// false. Only valid when the column has a sample, and it comes before next. It takes
// time in the log of the count, so a short count is cheap in a long series.
func (c *column) countBefore(next telem.TimeStamp, later bool) int {
	k := c.remaining()
	if !later {
		return k
	}
	data := c.pending[0].Data[c.offset:]
	before := func(i int) bool {
		return telem.TimeStamp(telem.ByteOrder.Uint64(data[8*i:])) < next
	}
	lo, hi := 0, 1
	for hi < k && before(hi) {
		lo, hi = hi, min(2*hi, k)
	}
	return lo + 1 + sort.Search(
		hi-lo-1,
		func(i int) bool { return !before(lo + 1 + i) },
	)
}

// alignment returns the alignment of the sample the column points at. Only valid when
// sample returns one.
func (c *column) alignment() telem.Alignment {
	return c.pending[0].Alignment.AddSamples(c.position * c.pending[0].Multiple())
}

// advance moves the column past the sample it points at, which occupies n bytes.
func (c *column) advance(n int) {
	c.offset += n
	c.position++
}

// remaining returns the number of samples left in the series the column points at. Only
// valid for a fixed-size data type, and when sample returns one.
func (c *column) remaining() int {
	return (len(c.pending[0].Data) - c.offset) / c.size
}

// skip moves the column past the next k samples of its series. Only valid for a
// fixed-size data type, and when the series holds them.
func (c *column) skip(k int) {
	c.offset += k * c.size
	c.position += uint32(k)
}

// clock returns the clock of the series that an index column points at: its key, or
// the clock of the stamps that it holds. Only valid when the column has a sample.
func (c *column) clock() uint32 {
	if c.stamps {
		return c.pending[0].Clock
	}
	return uint32(c.key)
}

// clockError returns an error when the series the column points at is not on the clock
// of index, so its samples cannot pair with the samples of index. Only valid when the
// column has a sample.
func (c *column) clockError(index *column) error {
	if c.pending[0].Clock != index.clock() {
		return errors.Newf(
			"[api.Read] channel %s has samples that do not pair with the time of its "+
				"index channel %s",
			c.name,
			index.name,
		)
	}
	return nil
}

// keyedName returns the name of ch followed by its key, which a CSV or TDMS export
// gives a channel whose name another column takes.
func keyedName(ch channel.Channel) string {
	return fmt.Sprintf("%s (%s)", ch.Name, ch.Key())
}

func keysAndDataTypes(channels []channel.Channel) (channel.Keys, []telem.DataType) {
	keys := make(channel.Keys, len(channels))
	dataTypes := make([]telem.DataType, len(channels))
	for i, ch := range channels {
		keys[i], dataTypes[i] = ch.Key(), ch.DataType
	}
	return keys, dataTypes
}
