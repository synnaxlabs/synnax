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
	// recordUnits holds the unit of each channel, as the JSON of a unit selection.
	recordUnits byte = 2
)

const recordHeaderSize = 5

// timeColumn is the name of the column that holds the stamps of a CSV or TDMS export.
const timeColumn = "time"

// NewFrameEncoder returns an encoder that writes a read as a sequence of records, each
// a one-byte kind, a four-byte little-endian length, and that many bytes of payload.
// The first record holds the unit of each channel, when the request asks for it. Data
// records hold the requested channels and the time of each timed one, encoded by the
// frame codec. The last record is a terminator: empty when the read completed, a JSON
// error payload when it did not. A body that ends without a terminator was cut short in
// transit. errs encodes the error payload.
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
	iter, err := openRanges(ctx, res, keys, res.TimeRanges, res.Contiguous)
	if err != nil {
		return err
	}
	if res.Units != nil {
		if err = writeUnits(w, *res.Units); err != nil {
			return errors.Combine(err, iter.Close())
		}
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

func writeUnits(w io.Writer, units svcframer.UnitSelection) error {
	payload, err := json.Codec.Encode(units)
	if err != nil {
		return err
	}
	return writeRecord(w, recordUnits, payload)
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
	// keys are the channels of iter, and stored those of them that storage holds.
	keys, stored channel.Keys
	// name names the channels in the errors of iter.
	name   func(error) error
	ranges []telem.TimeRange
	// current is the index of the range the iterator reads.
	current int
}

// openRanges opens an iterator over keys that reads ranges, which holds at least one
// range. contiguous is as in the config of the iterator. Its errors name their channels
// through res.Name. The caller must close it.
func openRanges(
	ctx context.Context,
	res ReadResponse,
	keys channel.Keys,
	ranges []telem.TimeRange,
	contiguous bool,
) (*rangeIterator, error) {
	name := func(err error) error { return res.Name(ctx, err) }
	iter, err := res.OpenIterator(ctx, keys, ranges[0], contiguous)
	if err != nil {
		return nil, name(err)
	}
	var stored channel.Keys
	for _, ch := range res.Channels {
		if !ch.Virtual && keys.Contains(ch.Key()) {
			stored = append(stored, ch.Key())
		}
	}
	return &rangeIterator{
		iter:   iter,
		keys:   keys,
		stored: stored,
		name:   name,
		ranges: ranges,
	}, nil
}

// SeekFirst seeks to the first sample of the ranges, and reports whether they hold one.
func (r *rangeIterator) SeekFirst() bool { return r.seek(0) }

// Next reads the next span of samples, moving on to the next range that holds samples
// when the current one runs out. It reports whether it read any.
func (r *rangeIterator) Next(span telem.TimeSpan) bool {
	for !r.iter.Next(span) {
		if !r.seek(r.current + 1) {
			return false
		}
	}
	return true
}

// Value returns the frame of the last read.
func (r *rangeIterator) Value() Frame { return r.iter.Value() }

// Close closes the iterator and returns the error that stopped its reads.
func (r *rangeIterator) Close() error { return r.name(r.iter.Close()) }

// seek seeks to the first sample of the first range, from the i-th on, that holds one,
// and reports whether one does. It stops at the error that stopped the iterator, and
// leaves it for Close to return.
func (r *rangeIterator) seek(i int) bool {
	for ; i < len(r.ranges); i++ {
		if i != r.current {
			// Setting the bounds clears the error.
			if r.iter.Error() != nil {
				return false
			}
			r.iter.SetBounds(r.ranges[i])
			r.current = i
		}
		if r.iter.SeekFirst() {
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

// drainLatest calls f, in time order, with the frames of the newest n samples of each
// channel of iter, whose chunk size is n and which holds one range. It always closes
// iter, and it returns the read error that Close reports.
func drainLatest(iter *rangeIterator, n int64, f func(Frame) error) error {
	return drainFrames(iter, iter.iter.ReadNewest(n, iter.keys, iter.stored), f)
}

// drainEarliest does what drainLatest does for the oldest n samples of each channel.
func drainEarliest(iter *rangeIterator, n int64, f func(Frame) error) error {
	return drainFrames(iter, iter.iter.ReadOldest(n, iter.keys, iter.stored), f)
}

func drainFrames(iter *rangeIterator, frames []Frame, f func(Frame) error) error {
	for _, fr := range frames {
		if err := f(fr); err != nil {
			return errors.Combine(err, iter.Close())
		}
	}
	return iter.Close()
}

// drainer returns the drain that reads the samples res asks for.
func drainer(res ReadResponse) func(*rangeIterator, func(Frame) error) error {
	switch {
	case res.Latest > 0:
		return func(iter *rangeIterator, f func(Frame) error) error {
			return drainLatest(iter, int64(res.Latest), f)
		}
	case res.Earliest > 0:
		return func(iter *rangeIterator, f func(Frame) error) error {
			return drainEarliest(iter, int64(res.Earliest), f)
		}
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

// column walks the samples of one channel and their stamps. It reads the channel
// through its own iterator, one chunk at a time, so it never holds more than one chunk
// ahead of the samples written.
type column struct {
	key  channel.Key
	name string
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
	// times holds the stamps of the samples of each pending series.
	times [][]telem.TimeStamp
	// offset is the byte position of the next sample within the first pending series.
	offset int
	// position is the index of the next sample within the first pending series.
	position int
	// err is the error that stopped the column before its iterator ended.
	err error
}

// newColumns returns a column for each channel of res, in order. It returns a
// validation error when res reads video or a channel with no time, or carries a limit
// reduction.
func newColumns(ctx context.Context, res ReadResponse) ([]column, error) {
	if _, ok := res.Reduction.Variant.(telem.LimitReduction); ok {
		// A limit leaves non-numeric channels raw beside the reduced ones, so their
		// samples share no rows.
		return nil, errors.Wrap(
			validate.ErrValidation,
			"a CSV or TDMS read cannot take a limit reduction: use a stride",
		)
	}
	paths, err := res.Paths(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{timeColumn: 1}
	for _, path := range paths {
		counts[path]++
	}
	columns := make([]column, len(res.Channels))
	for i, ch := range res.Channels {
		if slices.Contains(res.UntimedKeys, ch.Key()) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"a CSV or TDMS read needs the time of channel %s: remove it from "+
					"untimed_keys",
				paths[ch.Key()],
			)
		}
		stored, err := res.StoredTypes(ctx, ch.Key())
		if err != nil {
			return nil, res.Name(ctx, err)
		}
		if ch.DataType == telem.VideoT || slices.Contains(stored, telem.VideoT) {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"a CSV or TDMS read cannot hold video: remove channel %s",
				paths[ch.Key()],
			)
		}
		name := paths[ch.Key()]
		if counts[name] > 1 {
			name = keyedName(name, ch.Key())
		}
		columns[i] = column{key: ch.Key(), name: name}
	}
	return columns, nil
}

// openColumns opens an iterator for every column over the rows of its channel. A column
// whose channel has no sample in the rows gets no iterator and is done at once. It
// returns a validation error when the samples of a channel are in two units. On
// failure, it closes the iterators it opened.
func openColumns(ctx context.Context, res ReadResponse, columns []*column) error {
	ranges, err := rowRanges(ctx, res, columns)
	if err != nil {
		return err
	}
	if err = checkUnits(ctx, res, ranges); err != nil {
		return err
	}
	for _, c := range columns {
		r := ranges[c.key]
		if len(r) == 0 {
			c.done = true
			continue
		}
		iter, err := openRanges(ctx, res, channel.Keys{c.key}, r, true)
		if err != nil {
			return errors.Combine(err, closeColumns(columns))
		}
		c.iter, c.done = iter, !iter.SeekFirst()
	}
	return nil
}

// checkUnits returns a validation error when the samples of a channel of res in its
// ranges are in two units, which one column of numbers cannot tell apart.
func checkUnits(
	ctx context.Context,
	res ReadResponse,
	ranges map[channel.Key][]telem.TimeRange,
) error {
	for _, ch := range res.Channels {
		units, err := res.MixedUnits(ctx, ch, ranges[ch.Key()])
		if err != nil {
			return res.Name(ctx, err)
		}
		if len(units) > 0 {
			return errors.Wrapf(
				validate.ErrValidation,
				"a CSV or TDMS read cannot hold samples of channel %s in %s and in %s: "+
					"shorten the time range or remove the channel",
				ch.Handle,
				units[0],
				units[1],
			)
		}
	}
	return nil
}

// rowRanges returns the time ranges that each column reads: the ranges of res, narrowed
// to its newest or oldest rows when res asks for them. A row is a stamp of a sample of
// one or more columns, so a latest read of n rows holds the n newest stamps of all
// columns together. The ranges of a column end at its last stamp in those rows, so a
// write that lands after the read adds no rows. A column with no stamp in the rows gets
// no ranges.
func rowRanges(
	ctx context.Context,
	res ReadResponse,
	columns []*column,
) (map[channel.Key][]telem.TimeRange, error) {
	ranges := make(map[channel.Key][]telem.TimeRange, len(columns))
	count := int(max(res.Latest, res.Earliest))
	if count == 0 {
		for _, c := range columns {
			ranges[c.key] = res.TimeRanges
		}
		return ranges, nil
	}
	var (
		stamps []telem.TimeStamp
		last   = make(map[channel.Key]telem.TimeStamp, len(columns))
	)
	for _, c := range columns {
		iter, err := openRanges(ctx, res, channel.Keys{c.key}, res.TimeRanges, true)
		if err != nil {
			return nil, err
		}
		if err = drainer(res)(iter, func(fr Frame) error {
			for _, s := range fr.Get(c.key).Series {
				read, err := c.stampsOf(fr, s)
				if err != nil {
					return err
				}
				if len(read) > 0 {
					last[c.key] = read[len(read)-1]
				}
				stamps = append(stamps, read...)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		// Trim after each column, so stamps never holds more than two chunks.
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
	for key, stamp := range last {
		if stamp >= start {
			ranges[key] = []telem.TimeRange{
				{Start: start, End: min(stamp, end).Add(telem.Nanosecond)},
			}
		}
	}
	return ranges, nil
}

// closeColumns closes the iterator of every column and returns the errors that stopped
// the columns.
func closeColumns(columns []*column) error {
	var err error
	for _, c := range columns {
		if c.iter != nil {
			err = errors.Combine(err, errors.Combine(c.err, c.iter.Close()))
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
			c.pending, c.times = c.pending[1:], c.times[1:]
			c.head()
		}
		if c.done {
			return nil, 0
		}
		if c.done = !c.iter.Next(IteratorAutoSpan); !c.done {
			c.err = c.load(c.iter.Value())
			c.done = c.err != nil
		}
	}
}

// load sets the pending samples of the column to those that fr holds.
func (c *column) load(fr Frame) error {
	c.pending, c.times = nil, c.times[:0]
	series := fr.Get(c.key).Series
	for _, s := range series {
		stamps, err := c.stampsOf(fr, s)
		if err != nil {
			return err
		}
		c.times = append(c.times, stamps)
	}
	c.pending = series
	c.head()
	return nil
}

// stampsOf returns the stamps in fr of the samples of s, a series of the column.
func (c *column) stampsOf(fr Frame, s telem.Series) ([]telem.TimeStamp, error) {
	bounds := s.AlignmentBounds()
	for _, t := range fr.Get(channel.Key(s.Clock)).Series {
		held := t.AlignmentBounds()
		if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
			continue
		}
		stamps := unsafe.CastSlice[byte, telem.TimeStamp](t.Data)
		step := t.Multiple()
		from := (bounds.Lower.SampleIndex() - held.Lower.SampleIndex()) / step
		to := (bounds.Upper.SampleIndex() - held.Lower.SampleIndex()) / step
		return stamps[from:to], nil
	}
	return nil, errors.Newf("[api.Read] channel %s has samples with no time", c.name)
}

// head points the column at the first sample of its first pending series.
func (c *column) head() {
	c.offset, c.position = 0, 0
	if len(c.pending) == 0 {
		return
	}
	c.dataType, c.size = c.pending[0].DataType, 0
	if !c.dataType.IsVariable() {
		c.size = int(c.dataType.Density())
	}
}

// time returns the stamp of the sample the column points at, and reports whether it has
// one.
func (c *column) time() (telem.TimeStamp, bool) {
	if _, n := c.sample(); n == 0 {
		return 0, false
	}
	return c.times[0][c.position], true
}

// stamps returns the stamps of the samples left in the series the column points at.
// Only valid when the column has a sample.
func (c *column) stamps() []telem.TimeStamp { return c.times[0][c.position:] }

// countBefore returns the number of stamps from the first on, which comes before next,
// that come before next. It takes time in the log of the count, so a short count is
// cheap in a long series.
func countBefore(stamps []telem.TimeStamp, next telem.TimeStamp) int {
	lo, hi := 0, 1
	for hi < len(stamps) && stamps[hi] < next {
		lo, hi = hi, min(2*hi, len(stamps))
	}
	return lo + 1 + sort.Search(
		hi-lo-1,
		func(i int) bool { return stamps[lo+1+i] >= next },
	)
}

// advance moves the column past the sample it points at, which occupies n bytes.
func (c *column) advance(n int) {
	c.offset += n
	c.position++
}

// skip moves the column past the next k samples of its series. Only valid for a
// fixed-size data type, and when the series holds them.
func (c *column) skip(k int) {
	c.offset += k * c.size
	c.position += k
}

// keyedName returns name followed by key, which a CSV or TDMS export gives a channel
// whose name another column takes.
func keyedName(name string, key channel.Key) string {
	return fmt.Sprintf("%s (%s)", name, key)
}

func keysAndDataTypes(channels []channel.Channel) (channel.Keys, []telem.DataType) {
	keys := make(channel.Keys, len(channels))
	dataTypes := make([]telem.DataType, len(channels))
	for i, ch := range channels {
		keys[i], dataTypes[i] = ch.Key(), ch.DataType
	}
	return keys, dataTypes
}
