// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/bit"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// Frame is a performance-optimized record of numeric keys to series.
// size = 24 + 24 + 1 + 16 + (7 buffer) = 72 bytes.
type Frame[K types.SizedNumeric] struct {
	// keys are the keys of the frame record. the keys slice is guaranteed to have the
	// same length as the series slice. Keys are not guaranteed to be unique.
	// 24 bytes
	keys []K
	// series is the series of the frame record. the series slice is guaranteed to have
	// the same length as the keys slice.
	series []Series
	// 24 bytes
	// mask is used as a high-performance filter for removing entries from the frame.
	// it allows for an alternative to filtering by creating copies of the key and
	// series slices. Mask can only handle frames with up to 128 entries.
	mask struct {
		// 1 byte
		enabled bool
		// 16 bytes
		bit.Mask128
	}
}

// UnsafeReinterpretKeysAs reinterprets the keys of the frame as a different type.
// UnsafeReinterpretKeysAs does no static type checking and is unsafe. Caveat emptor.
func (f Frame[K]) UnsafeReinterpretKeysAs[O types.SizedNumeric]() Frame[O] {
	return Frame[O]{
		// The keys keep their spare capacity, as the series do, so that an append does
		// not copy all of them.
		keys:   unsafe.ReinterpretSlice[K, O](f.keys[:cap(f.keys)])[:len(f.keys)],
		series: f.series,
		mask:   f.mask,
	}
}

// UnaryFrame creates a new frame with a single key and series.
func UnaryFrame[K types.SizedNumeric](key K, series Series) Frame[K] {
	return Frame[K]{keys: []K{key}, series: []Series{series}}
}

// MultiFrame creates a new Frame with multiple keys and series. The keys and series
// slices must be the same length, or this function will panic.
func MultiFrame[K types.SizedNumeric](keys []K, series []Series) Frame[K] {
	if len(keys) != len(series) {
		panic("keys and series must be of the same length")
	}
	return Frame[K]{keys: keys, series: series}
}

// AllocFrame returns an empty frame with room for capacity entries before it grows.
func AllocFrame[K types.SizedNumeric](capacity int) Frame[K] {
	return Frame[K]{keys: make([]K, 0, capacity), series: make([]Series, 0, capacity)}
}

// String returns a string representation of the frame. It should not be used in
// performance-critical paths.
func (f Frame[K]) String() string {
	if f.Empty() {
		return "Frame{}"
	}
	var b strings.Builder
	b.WriteString("Frame{\n")
	for key, series := range f.Entries() {
		_, _ = fmt.Fprintf(&b, " %v: %v, \n", key, series)
	}
	b.WriteString("}")
	return b.String()
}

// ShouldExcludeRaw returns true if the entry at index i is excluded from the frame
// due to filtering rules.
func (f Frame[K]) ShouldExcludeRaw(rawIndex int) bool {
	return f.mask.enabled && f.mask.Get(rawIndex)
}

// KeysSlice returns the slice of keys in the frame.
//
// If the frame has been filtered via KeepKeys or ExcludeKeys, this function will
// result in a deep copy of the keys slice, and may have a considerable performance
// impact. If the frame has not been filtered, the performance impact is negligible.
func (f Frame[K]) KeysSlice() []K {
	if !f.mask.enabled {
		return f.keys
	}
	keys := make([]K, 0, len(f.keys))
	for k := range f.Keys() {
		keys = append(keys, k)
	}
	return keys
}

// SeriesSlice returns the slice of series in the frame.
//
// If the frame has been filtered via KeepKeys or ExcludeKeys, this function will
// result in a deep copy of the series slice, and may have a considerable performance
// impact. If the frame has not been filtered, the performance impact is negligible.
func (f Frame[K]) SeriesSlice() []Series {
	if !f.mask.enabled {
		return f.series
	}
	series := make([]Series, 0, len(f.series))
	for s := range f.Series() {
		series = append(series, s)
	}
	return series
}

// RawSeries returns the raw slice of series in the frame. This includes any series that
// have been filtered out by KeepKeys or ExcludeKeys. To check whether an index in this
// slice has been filtered out, use ShouldExcludeRaw. Use it only on
// performance-critical paths where the closures that Series and SeriesI allocate cost
// too much.
//
// It is not safe to modify the contents of the returned slice.
func (f Frame[K]) RawSeries() []Series { return f.series }

// RawKeys returns the raw slice of keys in the frame. This includes any keys that have
// been filtered out by KeepKeys or ExcludeKeys. To check whether an index in this slice
// has been filtered out, use ShouldExcludeRaw.
//
// It is not safe to modify the contents of the returned slice.
func (f Frame[K]) RawKeys() []K { return f.keys }

func (f Frame[K]) normalizeIndex(index int) int {
	length := len(f.series) - f.mask.TrueCount()
	if index < 0 {
		index = length + index
	}
	if index < 0 || index >= length {
		panic("index out of range")
	}
	if !f.mask.enabled {
		return index
	}
	for i := 0; i <= index; i++ {
		if f.mask.Get(i) {
			index++
		}
	}
	return index
}

// RawSeriesAt returns the series at the given index in the frame without checking for
// filtering rules. This function is unsafe and should only be used in conjunction with
// indexes generated by RawSeries or RawKeys. To set the series at the given index, use
// SetRawSeriesAt.
func (f Frame[K]) RawSeriesAt(i int) Series {
	return f.series[i]
}

// SetSeriesAt sets the series at the given index in the frame.
func (f Frame[K]) SetSeriesAt(i int, s Series) {
	i = f.normalizeIndex(i)
	f.series[i] = s
}

// SetRawSeriesAt sets the series at the given index in the frame without checking for
// filtering rules. This function is unsafe and should only be used in conjunction with
// indexes generated by using RawSeriesAt, RawSeries, or RawKeys.
func (f Frame[K]) SetRawSeriesAt(i int, s Series) { f.series[i] = s }

// Series returns an iterable sequence of series in the frame.
func (f Frame[K]) Series() iter.Seq[Series] {
	return func(yield func(Series) bool) {
		for i, s := range f.series {
			if !f.ShouldExcludeRaw(i) && !yield(s) {
				return
			}
		}
	}
}

// SeriesI returns an iterable sequence of series in the frame with their indices.
func (f Frame[K]) SeriesI() iter.Seq2[int, Series] {
	return func(yield func(int, Series) bool) {
		offset := 0
		for i, s := range f.series {
			if f.ShouldExcludeRaw(i) {
				offset++
				continue
			}
			if !yield(i-offset, s) {
				return
			}
		}
	}
}

// Entries returns an iterable sequence of key-series pairs in the frame.
func (f Frame[K]) Entries() iter.Seq2[K, Series] {
	return func(yield func(K, Series) bool) {
		for i, k := range f.keys {
			if !f.ShouldExcludeRaw(i) && !yield(k, f.series[i]) {
				return
			}
		}
	}
}

// HasData returns true if there are any samples in the frame.
func (f Frame[K]) HasData() bool {
	for i, s := range f.series {
		if !f.ShouldExcludeRaw(i) && s.Len() > 0 {
			return true
		}
	}
	return false
}

// Keys returns an iterable sequence of keys in the frame.
func (f Frame[K]) Keys() iter.Seq[K] {
	return func(yield func(K) bool) {
		for i, k := range f.keys {
			if !f.ShouldExcludeRaw(i) && !yield(k) {
				return
			}
		}
	}
}

// RawKeyAt returns the key at the given index in the frame without checking for
// filtering rules. This function is unsafe and should only be used in conjunction with
// indexes generated by RawSeries or RawKeys.
func (f Frame[K]) RawKeyAt(i int) K {
	return f.keys[i]
}

var (
	_ json.MarshalerTo     = Frame[int8]{}
	_ json.UnmarshalerFrom = &Frame[int8]{}
)

type serializableFrame[K comparable] struct {
	Keys   []K      `json:"keys"`
	Series []Series `json:"series"`
}

// MarshalJSONTo implements json.MarshalerTo to handle data masking.
func (f Frame[K]) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, serializableFrame[K]{
		Keys:   f.KeysSlice(),
		Series: f.SeriesSlice(),
	})
}

// UnmarshalJSONFrom implements json.UnmarshalerFrom. It replaces the receiver whole, so
// a mask left over from an earlier value cannot filter the decoded entries.
func (f *Frame[K]) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var frame serializableFrame[K]
	if err := json.UnmarshalDecode(dec, &frame); err != nil {
		return err
	}
	if len(frame.Keys) != len(frame.Series) {
		return errors.Wrapf(
			validate.ErrValidation,
			"frame has %d keys but %d series",
			len(frame.Keys), len(frame.Series),
		)
	}
	*f = Frame[K]{keys: frame.Keys, series: frame.Series}
	return nil
}

// Get gets all series in the frame matching the given key.
func (f Frame[K]) Get(key K) MultiSeries {
	var n int
	for i, k := range f.keys {
		if k == key && !f.ShouldExcludeRaw(i) {
			n++
		}
	}
	series := make([]Series, 0, n)
	for i, k := range f.keys {
		if k == key && !f.ShouldExcludeRaw(i) {
			series = append(series, f.series[i])
		}
	}
	return MultiSeries{Series: series}
}

// Append adds a new key-series pair to the end of the frame, returning the updated
// frame.
func (f Frame[K]) Append(key K, series Series) Frame[K] {
	f = f.reserve(1)
	f.keys = append(f.keys, key)
	f.series = append(f.series, series)
	return f
}

// reserve returns a frame that can hold n more entries. When a filtered frame would
// grow past the capacity of its mask, it returns an unfiltered copy of the kept
// entries.
func (f Frame[K]) reserve(n int) Frame[K] {
	if !f.mask.enabled || len(f.keys)+n <= f.mask.Cap() {
		return f
	}
	return Frame[K]{keys: f.KeysSlice(), series: f.SeriesSlice()}
}

// Grow ensures the frame has capacity for at least n additional entries beyond its
// current length, allocating a larger backing array if necessary.
func (f Frame[K]) Grow(n int) Frame[K] {
	f.keys = slices.Grow(f.keys, n)
	f.series = slices.Grow(f.series, n)
	return f
}

// Empty returns true if the frame has no keys or series.
func (f Frame[K]) Empty() bool {
	return f.Count() == 0
}

// Len returns the largest total number of samples in all series for a particular key.
func (f Frame[K]) Len() int64 {
	var (
		length  int64
		lengths = make(map[K]int64)
	)
	for k, s := range f.Entries() {
		v := lengths[k] + s.Len()
		lengths[k] = v
		if v > length {
			length = v
		}
	}
	return length
}

// Count returns the number of keys/series in the frame.
func (f Frame[K]) Count() int {
	if f.mask.enabled {
		return len(f.series) - f.mask.TrueCount()
	}
	return len(f.series)
}

func (f Frame[K]) Extend(frames ...Frame[K]) Frame[K] {
	if len(frames) == 0 {
		return f
	}
	n := 0
	for _, fr := range frames {
		n += fr.Count()
	}
	f = f.reserve(n)
	f.keys = slices.Grow(f.keys, n)
	f.series = slices.Grow(f.series, n)
	for _, fr := range frames {
		if !fr.mask.enabled {
			f.keys = append(f.keys, fr.keys...)
			f.series = append(f.series, fr.series...)
		} else {
			for i, k := range fr.keys {
				if !fr.ShouldExcludeRaw(i) {
					f.keys = append(f.keys, k)
					f.series = append(f.series, fr.series[i])
				}
			}
		}
	}
	return f
}

// ShallowCopy returns a shallow copy of the frame, i.e., the keys and series slices
// are copied, but the series themselves are not.
func (f Frame[K]) ShallowCopy() Frame[K] {
	keys := make([]K, len(f.keys))
	copy(keys, f.keys)
	series := make([]Series, len(f.series))
	copy(series, f.series)
	return Frame[K]{keys: keys, series: series, mask: f.mask}
}

// KeepKeys filters the frame to only include the keys in the given set, returning a
// shallow copy of the filtered frame.
func (f Frame[K]) KeepKeys(keys set.Set[K]) Frame[K] {
	return f.filter(keys, len(keys), set.Set[K].Contains)
}

// KeepTimed filters the frame to the series of keys and the time series they need: the
// series of each key that a kept series names as its clock, unless untimed holds the
// key of the kept series, and the series of each key of owed. A reader is owed a clock
// when an earlier frame named it past the stamps of that frame. It returns a shallow
// copy of the filtered frame.
func (f Frame[K]) KeepTimed(keys, untimed set.Set[K], owed []K) Frame[K] {
	var (
		buf    [clockSetSize]uint32
		clocks = buf[:0]
		many   set.Set[uint32]
	)
	for _, c := range owed {
		if !slices.Contains(clocks, uint32(c)) {
			clocks = append(clocks, uint32(c))
		}
	}
	if len(clocks) > clockSetSize {
		many = set.New(clocks...)
	}
	for i, k := range f.keys {
		if f.ShouldExcludeRaw(i) || !keys.Contains(k) || untimed.Contains(k) {
			continue
		}
		c := f.series[i].Clock
		if c == 0 {
			continue
		}
		if many != nil {
			many.Add(c)
		} else if !slices.Contains(clocks, c) {
			clocks = append(clocks, c)
			if len(clocks) > clockSetSize {
				many = set.New(clocks...)
			}
		}
	}
	if many != nil {
		return f.filter(timed[K]{keys: keys, clocks: many}, len(f.keys), timed[K].has)
	}
	if len(clocks) == 0 {
		return f.KeepKeys(keys)
	}
	// The loops below repeat filter, since passing clocks to it moves buf to the heap.
	if len(f.keys) < f.mask.Cap() {
		f.mask.enabled = true
		for i, k := range f.keys {
			if !keys.Contains(k) && !slices.Contains(clocks, uint32(k)) {
				f.mask.Mask128 = f.mask.Set(i, true)
			}
		}
		return f
	}
	var (
		fKeys   = make([]K, 0, len(f.keys))
		fSeries = make([]Series, 0, len(f.keys))
	)
	for k, s := range f.Entries() {
		if keys.Contains(k) || slices.Contains(clocks, uint32(k)) {
			fKeys = append(fKeys, k)
			fSeries = append(fSeries, s)
		}
	}
	return Frame[K]{keys: fKeys, series: fSeries}
}

// Time returns the times of the samples of the series at raw position i, as a
// timestamp series whose sample j is the time of sample j. It can cover only the first
// samples of the series: its length gives how many. The times share their data with
// the clock series. A series that is its own clock gives its own values. Time returns
// false when the series has no clock, when the frame holds no series of its clock that
// covers its first sample, when the clock does not hold 64-bit times, or when a sample
// stands for a group of stored samples.
//
// Of the clock series with the same alignment bounds as the series, the n-th is the
// clock of the n-th series of the same key with those bounds. Else the first clock
// series that holds the first sample is the clock.
func (f Frame[K]) Time(i int) (Series, bool) {
	s, key := f.series[i], f.keys[i]
	if s.Clock == 0 || s.Multiple() > 1 {
		return Series{}, false
	}
	if uint32(key) == s.Clock {
		return timesOf(s, 0, s.Len())
	}
	b := s.AlignmentBounds()
	nth := 0
	for j := range i {
		if f.keys[j] == key && !f.ShouldExcludeRaw(j) &&
			f.series[j].AlignmentBounds() == b {
			nth++
		}
	}
	held := -1
	for j, k := range f.keys {
		c := f.series[j]
		if uint32(k) != s.Clock || f.ShouldExcludeRaw(j) || c.Multiple() > 1 {
			continue
		}
		cb := c.AlignmentBounds()
		if cb == b {
			if nth == 0 {
				return timesOf(c, 0, s.Len())
			}
			nth--
		}
		if held < 0 && cb.Lower <= b.Lower && b.Lower < cb.Upper {
			held = j
		}
	}
	if held < 0 {
		return Series{}, false
	}
	c := f.series[held]
	return timesOf(c, int64(b.Lower-c.Alignment), s.Len())
}

// placed is a series of a frame at raw position raw.
type placed struct {
	key    uint32
	bounds AlignmentBounds
	raw    int
}

func (p placed) sameBounds(
	o placed,
) bool {
	return p.key == o.key && p.bounds == o.bounds
}

func comparePlaced(a, b placed) int {
	return cmp.Or(
		cmp.Compare(a.key, b.key),
		cmp.Compare(a.bounds.Lower, b.bounds.Lower),
		cmp.Compare(a.bounds.Upper, b.bounds.Upper),
		cmp.Compare(a.raw, b.raw),
	)
}

// scanned is the most series of a frame for which Times calls Time for each.
const scanned = 16

// Times returns what Time returns for each raw position, with a zero series where Time
// returns false and for a series that the filter of the frame leaves out. Time looks
// through the whole frame, so use Times for the series of a frame that can hold many.
func (f Frame[K]) Times() []Series {
	times := make([]Series, len(f.keys))
	if len(f.keys) <= scanned {
		for i := range f.keys {
			if !f.ShouldExcludeRaw(i) {
				times[i], _ = f.Time(i)
			}
		}
		return times
	}
	order := make([]placed, 0, len(f.keys))
	for i, key := range f.keys {
		if s := f.series[i]; !f.ShouldExcludeRaw(i) && s.Multiple() <= 1 {
			order = append(order, placed{
				key:    uint32(key),
				bounds: s.AlignmentBounds(),
				raw:    i,
			})
		}
	}
	slices.SortFunc(order, comparePlaced)
	// reach holds the highest end of the series of the same key up to each one.
	reach := make([]Alignment, len(order))
	for i, p := range order {
		if reach[i] = p.bounds.Upper; i > 0 && order[i-1].key == p.key {
			reach[i] = max(reach[i], reach[i-1])
		}
	}
	nth := 0
	for i, p := range order {
		if nth++; i == 0 || !order[i-1].sameBounds(p) {
			nth = 0
		}
		s := f.series[p.raw]
		if s.Clock == 0 {
			continue
		}
		if p.key == s.Clock {
			times[p.raw], _ = timesOf(s, 0, s.Len())
			continue
		}
		p.key = s.Clock
		same, _ := slices.BinarySearchFunc(
			order,
			placed{key: p.key, bounds: p.bounds, raw: -1},
			comparePlaced,
		)
		if same += nth; same < len(order) && order[same].sameBounds(p) {
			times[p.raw], _ = timesOf(f.series[order[same].raw], 0, s.Len())
			continue
		}
		if held := holder(order, reach, p); held >= 0 {
			c := f.series[held]
			offset := int64(p.bounds.Lower - c.Alignment)
			times[p.raw], _ = timesOf(c, offset, s.Len())
		}
	}
	return times
}

// holder returns the lowest raw position in order of a series of the key of p that
// holds the first sample of p, or -1 when none does.
func holder(order []placed, reach []Alignment, p placed) int {
	lower := p.bounds.Lower
	end, _ := slices.BinarySearchFunc(order, p, func(o, p placed) int {
		if c := cmp.Compare(o.key, p.key); c != 0 {
			return c
		}
		if o.bounds.Lower <= lower {
			return -1
		}
		return 1
	})
	held := -1
	for i := end - 1; i >= 0 && order[i].key == p.key && reach[i] > lower; i-- {
		if o := order[i]; o.bounds.Upper > lower && (held < 0 || o.raw < held) {
			held = o.raw
		}
	}
	return held
}

// timesOf returns at most n samples of clock from offset as a timestamp series, or
// false when clock does not hold 64-bit times.
func timesOf(clock Series, offset, n int64) (Series, bool) {
	if clock.DataType != TimestampT && clock.DataType != Int64T {
		return Series{}, false
	}
	n = min(n, clock.Len()-offset)
	lo, hi := offset*8, (offset+n)*8
	t := Series{
		DataType:  TimestampT,
		Data:      clock.Data[lo:hi:hi],
		Alignment: clock.Alignment.AddSamples(uint32(offset)),
		Clock:     clock.Clock,
	}
	if n > 0 {
		t.TimeRange = TimeRange{
			Start: t.ValueAt[TimeStamp](0),
			End:   t.ValueAt[TimeStamp](-1) + 1,
		}
	}
	return t, true
}

// clockSetSize is the count of clocks past which KeepTimed finds them in a set. A scan
// of a few clocks costs less than a hash.
const clockSetSize = 8

// timed holds the keys that KeepTimed keeps and the clocks they name.
type timed[K types.SizedNumeric] struct {
	keys   set.Set[K]
	clocks set.Set[uint32]
}

func (t timed[K]) has(k K) bool {
	return t.keys.Contains(k) || t.clocks.Contains(uint32(k))
}

// notContains and notInSet are defined statically so that they don't accidentally
// escape to the heap, applying more pressure on GC.
func notContains[T comparable](s []T, e T) bool { return !lo.Contains(s, e) }

func notInSet[T comparable](s set.Set[T], e T) bool { return !s.Contains(e) }

// excludeScanSize is the most key pairs that ExcludeKeys compares before it finds keys
// in a set instead. Building the set costs more than a scan of fewer pairs.
const excludeScanSize = 4096

// ExcludeKeys filters the frame to include any keys that are NOT in the given slice,
// returning a shallow copy of the filtered frame.
func (f Frame[K]) ExcludeKeys(keys []K) Frame[K] {
	if len(keys) == 0 {
		return f
	}
	if len(keys)*len(f.keys) <= excludeScanSize {
		return f.filter(keys, len(f.keys), notContains)
	}
	return f.filter(set.New(keys...), len(f.keys), notInSet)
}

func (f Frame[K]) filter[S any](src S, count int, keep func(S, K) bool) Frame[K] {
	if len(f.keys) < f.mask.Cap() {
		f.mask.enabled = true
		for i, key := range f.keys {
			if !keep(src, key) {
				f.mask.Mask128 = f.mask.Set(i, true)
			}
		}
		return f
	}
	count = min(len(f.keys), count)
	var (
		fKeys   = make([]K, 0, count)
		fSeries = make([]Series, 0, count)
	)
	for k, s := range f.Entries() {
		if keep(src, k) {
			fKeys = append(fKeys, k)
			fSeries = append(fSeries, s)
		}
	}
	return Frame[K]{keys: fKeys, series: fSeries}
}
