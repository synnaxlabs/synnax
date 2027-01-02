// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package telem defines the core telemetry types: time stamps, spans, ranges, rates,
// data types, series, and frames. Cesium, Arc, and the Core use them to store, move,
// and process telemetry.
package telem

import (
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/bounds"
	"github.com/synnaxlabs/x/errors"
	xslices "github.com/synnaxlabs/x/slices"
	"github.com/synnaxlabs/x/stringer"
	xunsafe "github.com/synnaxlabs/x/unsafe"
	"github.com/synnaxlabs/x/validate"
)

// Series is a strongly-typed array of telemetry samples backed by a binary buffer.
// Supports both fixed-density primitive types and variable-density types (strings,
// JSON).
type Series struct {
	// TimeRange is the time range covered by the samples in this series.
	TimeRange TimeRange `json:"time_range"`
	// DataType is the data type of all samples in this series.
	DataType DataType `json:"data_type"`
	// Data is the raw binary buffer containing the sample data.
	Data []byte `json:"data"`
	// Alignment defines the location of the series relative to other series in a
	// logical group. Typically used for defining the position of the series within a
	// channel's data.
	Alignment Alignment `json:"alignment"`
	// AlignmentMultiple is the number of alignment steps between consecutive samples.
	// It is above one when each sample stands for a group of stored samples. Zero means
	// one.
	AlignmentMultiple uint32 `json:"alignment_multiple,omitempty"`
	// Clock is the key of the clock that timed the samples. Zero means no clock.
	Clock uint32 `json:"clock,omitzero"`
	// Unit is the key of the unit of the samples. Zero means no unit, and UnknownUnit
	// a unit that nobody knows any more.
	Unit uint16 `json:"unit_key,omitzero"`
}

// UnknownUnit is the Series.Unit of samples whose unit is lost, as after a repair of
// damaged storage. No unit has this key.
const UnknownUnit uint16 = math.MaxUint16

// NamedUnit is the Series.Unit of samples that the Core converted into a unit that
// their channel never had, because the reader named it by text. No unit has this key,
// and storage never holds it.
const NamedUnit uint16 = math.MaxUint16 - 1

// Multiple returns the number of alignment steps between consecutive samples.
func (s Series) Multiple() uint32 { return max(s.AlignmentMultiple, 1) }

// Len returns the number of samples currently in the Series.
func (s Series) Len() int64 {
	if len(s.Data) == 0 {
		return 0
	}
	if s.DataType.IsVariable() {
		var count int64
		data := s.Data
		for {
			_, n := UnmarshalVariableSample(data)
			if n == 0 {
				return count
			}
			data = data[n:]
			count++
		}
	}
	return s.DataType.Density().SampleCount(s.Size())
}

// SplitAt returns the first n samples of s, and the rest. Both share the data of s, and
// keep its time range. It panics when s holds fewer than n samples.
func (s Series) SplitAt(n int64) (head, tail Series) {
	offset := int(n) * int(s.DataType.Density())
	if s.DataType.IsVariable() {
		offset = 0
		for i := range n {
			_, size := UnmarshalVariableSample(s.Data[offset:])
			if size == 0 {
				panic(fmt.Sprintf("split at sample %d of a series of %d", n, i))
			}
			offset += size
		}
	}
	head, tail = s, s
	head.Data, tail.Data = s.Data[:offset:offset], s.Data[offset:]
	tail.Alignment = s.Alignment.AddSamples(uint32(n) * s.Multiple())
	return head, tail
}

// Pick returns the samples of s at indices, which must rise, as one series aligned from
// the first of them on. It copies their data.
func (s Series) Pick(indices []int) Series {
	picked := s
	picked.Data = nil
	if len(indices) == 0 {
		return picked
	}
	picked.Alignment = s.Alignment.AddSamples(uint32(indices[0]) * s.Multiple())
	if s.DataType.IsVariable() {
		at, offset := 0, 0
		for _, i := range indices {
			for ; ; at++ {
				_, size := UnmarshalVariableSample(s.Data[offset:])
				if size == 0 {
					panic(fmt.Sprintf("pick sample %d of a series of %d", i, at))
				}
				offset += size
				if at == i {
					picked.Data = append(picked.Data, s.Data[offset-size:offset]...)
					at++
					break
				}
			}
		}
		return picked
	}
	density := int(s.DataType.Density())
	picked.Data = make([]byte, 0, len(indices)*density)
	for _, i := range indices {
		picked.Data = append(picked.Data, s.Data[i*density:(i+1)*density]...)
	}
	return picked
}

// Validate checks that the series data buffer is structurally valid for its declared
// DataType. For fixed-density types, it verifies that the buffer length is an exact
// multiple of the sample size. For variable-density types, it verifies that the
// length-prefix chain exactly consumes the buffer. For JSONT, it additionally verifies
// that each sample is valid JSON. For StringT, it verifies that each sample is valid
// UTF-8.
func (s Series) Validate() error {
	if len(s.Data) == 0 {
		return nil
	}
	if s.DataType.IsVariable() {
		return s.validateVariable()
	}
	d := s.DataType.Density()
	if d == UnknownDensity {
		return nil
	}
	if len(s.Data)%int(d) != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"expected data length to be a multiple of %d for data type %s, but got %d",
			d, s.DataType, len(s.Data),
		)
	}
	return nil
}

func (s Series) validateVariable() error {
	data := s.Data
	for len(data) >= variableLengthPrefixSize {
		sample, n := UnmarshalVariableSample(data)
		if n == 0 {
			return errors.Wrapf(
				validate.ErrValidation,
				"variable-density length prefix at byte %d claims %d bytes, but only %d remain",
				len(s.Data)-len(data),
				ByteOrder.Uint32(data),
				len(data)-variableLengthPrefixSize,
			)
		}
		if s.DataType == JSONT && !jsontext.Value(sample).IsValid() {
			return errors.Wrapf(
				validate.ErrValidation,
				"sample %q is not valid JSON",
				sample,
			)
		}
		if s.DataType == StringT && !utf8.Valid(sample) {
			return errors.Wrapf(
				validate.ErrValidation,
				"sample %q is not valid UTF-8",
				sample,
			)
		}
		data = data[n:]
	}
	if len(data) != 0 {
		return errors.Wrapf(
			validate.ErrValidation,
			"variable-density buffer has %d trailing bytes after last complete sample",
			len(data),
		)
	}
	return nil
}

// Size returns the number of bytes in the Series.
func (s Series) Size() Size { return Size(len(s.Data)) }

// Samples returns an iterator over the samples in the Series.
func (s Series) Samples() iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		if s.DataType.IsVariable() {
			data := s.Data
			for {
				sample, n := UnmarshalVariableSample(data)
				if n == 0 || !yield(sample) {
					return
				}
				data = data[n:]
			}
		}
		den := int64(s.DataType.Density())
		for i := range s.Len() {
			b := s.Data[i*den : (i+1)*den]
			if !yield(b) {
				return
			}
		}
	}
}

// At returns the binary representation of the sample at the given index.
func (s Series) At(i int) []byte {
	i = xslices.ConvertNegativeIndex(i, int(s.Len()))
	if s.DataType.IsVariable() {
		for sample := range s.Samples() {
			if i == 0 {
				return sample
			}
			i--
		}
		panic(fmt.Sprintf(
			"index %v out of bounds for series with length %v",
			i,
			s.Len(),
		))
	}
	den := int(s.DataType.Density())
	return s.Data[i*den : (i+1)*den]
}

// Resized returns s with length samples. It truncates the data when length is less
// than the current length and appends zero bytes when it is greater. The result can
// share its buffer with s. Resized panics for a negative length or a variable-density
// series.
func (s Series) Resized(length int64) Series {
	if length < 0 {
		panic("cannot resize series to negative length")
	}
	if s.DataType.IsVariable() {
		panic("cannot resize variable-density series")
	}
	var (
		density     = int(s.DataType.Density())
		targetSize  = int(length) * density
		currentSize = len(s.Data)
	)
	if targetSize < currentSize {
		s.Data = s.Data[:targetSize]
	} else if targetSize > currentSize {
		s.Data = append(s.Data, make([]byte, targetSize-currentSize)...)
	}
	return s
}

// ValueAt returns the numeric value at the given index in the series. ValueAt supports
// negative indices, which will be wrapped around the end of the series. ValueAt cannot
// be used for variable density series.
func (s Series) ValueAt[T FixedSample](i int) T {
	i = xslices.ConvertNegativeIndex(i, int(s.Len()))
	data := xunsafe.CastSlice[byte, T](s.Data)
	return data[i]
}

// SetValueAt sets the value at the given index in the series. SetValueAt supports
// negative indices, which will be wrapped around the end of the series. SetValueAt
// cannot be used for variable density series.
func (s Series) SetValueAt[T FixedSample](i int, v T) {
	i = xslices.ConvertNegativeIndex(i, int(s.Len()))
	data := xunsafe.CastSlice[byte, T](s.Data)
	data[i] = v
}

// Last returns a one-sample series holding the last sample of s. Panics when empty.
func (s Series) Last() Series {
	data := s.At(-1)
	if s.DataType.IsVariable() {
		data = NewSeriesV(string(data)).Data
	}
	return Series{
		DataType:  s.DataType,
		Data:      data,
		Alignment: s.Alignment.AddSamples(uint32(s.Len()-1) * s.Multiple()),
		TimeRange: s.TimeRange,
		Clock:     s.Clock,
		Unit:      s.Unit,
	}
}

// CopyValue copies the sample at srcIdx in src to dstIdx in dst. dst and src must have
// the same DataType, and that DataType cannot be of variable density.
func CopyValue(dst, src Series, dstIdx, srcIdx int) {
	if dst.DataType != src.DataType || dst.DataType.IsVariable() ||
		src.DataType.IsVariable() {
		panic("cannot copy values from non-variable series")
	}
	den := int(dst.DataType.Density())
	copy(dst.Data[dstIdx*den:(dstIdx+1)*den], src.Data[srcIdx*den:(srcIdx+1)*den])
}

// AlignmentBounds returns the alignment bounds of the series. The lower bound is the
// alignment of the first sample, and the upper bound is one alignment multiple past the
// last sample. The lower bound is inclusive, while the upper bound is exclusive.
func (s Series) AlignmentBounds() AlignmentBounds {
	return AlignmentBounds{
		Lower: s.Alignment,
		Upper: NewAlignment(
			s.Alignment.DomainIndex(),
			s.Alignment.SampleIndex()+uint32(s.Len())*s.Multiple(),
		),
	}
}

// String implements the fmt.Stringer interface.
func (s Series) String() string {
	var b strings.Builder
	_, _ = fmt.Fprintf(
		&b,
		"Series{Alignment: %v, TimeRange: %v, DataType: %v, Len: %d, Size: %d bytes, Contents: ",
		s.Alignment.String(),
		s.TimeRange.String(),
		s.DataType,
		s.Len(),
		s.Size(),
	)
	b.WriteString(s.DataString())
	b.WriteString("}")
	return b.String()
}

// Downsample returns a copy of the series that keeps the samples whose alignment is a
// multiple of factor, so series that share an alignment space keep the same samples.
// The copy has the alignment of its first sample and an alignment multiple of factor. A
// factor below 2 returns the series unchanged.
func (s Series) Downsample(factor uint32) Series {
	if factor <= 1 || len(s.Data) == 0 {
		return s
	}
	var (
		f    = int64(factor)
		skip = (f - int64(s.Alignment.SampleIndex())%f) % f
		out  = Series{
			TimeRange:         s.TimeRange,
			DataType:          s.DataType,
			Alignment:         s.Alignment.AddSamples(uint32(skip)),
			AlignmentMultiple: factor,
			Clock:             s.Clock,
			Unit:              s.Unit,
		}
	)
	if s.DataType.IsVariable() {
		samples := unmarshalVariable[[]byte](s.Data)
		kept := make([][]byte, 0, int64(len(samples))/f+1)
		for i := skip; i < int64(len(samples)); i += f {
			kept = append(kept, samples[i])
		}
		out.Data = marshalVariable(kept)
		return out
	}
	density := int64(s.DataType.Density())
	out.Data = make([]byte, 0, (s.Len()/f+1)*density)
	for i := skip; i < s.Len(); i += f {
		out.Data = append(out.Data, s.Data[i*density:(i+1)*density]...)
	}
	return out
}

const maxDisplayValues = 12

func truncateAndFormatSlice[T any](slice []T) string {
	return stringer.TruncateAndFormatSlice(slice, maxDisplayValues)
}

// DeepCopy creates a deep copy of the series, including all of its data.
func (s Series) DeepCopy() Series {
	return Series{
		TimeRange:         s.TimeRange,
		Alignment:         s.Alignment,
		AlignmentMultiple: s.AlignmentMultiple,
		DataType:          s.DataType,
		Data:              slices.Clone(s.Data),
		Clock:             s.Clock,
		Unit:              s.Unit,
	}
}

// CopiedFrom returns a copy of src that reuses the buffer capacity of s to avoid
// allocation. Holders on emit hot paths should prefer this over DeepCopy (SY-4506).
func (s Series) CopiedFrom(src Series) Series {
	src.Data = append(s.Data[:0], src.Data...)
	return src
}

// DataString returns a string representation of the data in a series.
func (s Series) DataString() string {
	if s.Len() == 0 {
		return "[]"
	}
	if s.DataType.IsVariable() {
		return truncateAndFormatSlice(s.Unmarshal[string]())
	}
	switch s.DataType {
	case Float64T:
		return truncateAndFormatSlice(s.Unmarshal[float64]())
	case Float32T:
		return truncateAndFormatSlice(s.Unmarshal[float32]())
	case Int64T:
		return truncateAndFormatSlice(s.Unmarshal[int64]())
	case Int32T:
		return truncateAndFormatSlice(s.Unmarshal[int32]())
	case Int16T:
		return truncateAndFormatSlice(s.Unmarshal[int16]())
	case Int8T:
		return truncateAndFormatSlice(s.Unmarshal[int8]())
	case Uint64T:
		return truncateAndFormatSlice(s.Unmarshal[uint64]())
	case Uint32T:
		return truncateAndFormatSlice(s.Unmarshal[uint32]())
	case Uint16T:
		return truncateAndFormatSlice(s.Unmarshal[uint16]())
	case Uint8T:
		return truncateAndFormatSlice(s.Unmarshal[uint8]())
	case BooleanT:
		return truncateAndFormatSlice(s.Unmarshal[bool]())
	case TimestampT:
		return formatTimeStampDeltas(s.Unmarshal[TimeStamp]())
	case UUIDT, StringT, BytesT, JSONT, VideoT:
		fallthrough
	default:
		return fmt.Sprintf("%v", s.Data)
	}
}

// formatTimeStampDeltas formats the first timestamp in full and every other timestamp
// as its offset from the first.
func formatTimeStampDeltas(data []TimeStamp) string {
	first, last := xslices.Truncate(data, maxDisplayValues)
	firstDeltas := make([]string, len(first)-1)
	for i := 1; i < len(first); i++ {
		firstDeltas[i-1] = "+" + TimeSpan(first[i]-first[0]).String()
	}
	firstDeltaStr := strings.Trim(fmt.Sprintf("%v", firstDeltas), "[]")
	if len(last) == 0 {
		return fmt.Sprintf("[%s %v]", first[0], firstDeltaStr)
	}
	lastDeltas := make([]string, len(last))
	for i := range last {
		lastDeltas[i] = "+" + TimeSpan(last[i]-first[0]).String()
	}
	lastDeltaStr := strings.Trim(fmt.Sprintf("%v", lastDeltas), "[]")
	return fmt.Sprintf("[%s %v ... %v]", first[0], firstDeltaStr, lastDeltaStr)
}

// AlignmentBounds is a set of lower and upper bounds for the alignment of a
// multi-sample data structure (such as a Series or MultiSeries). The lower bound
// represents the alignment of the first sample, while the upper bound represents the
// alignment of the last sample + 1. The lower bound is inclusive, while the upper bound
// is exclusive.
type AlignmentBounds = bounds.Bounds[Alignment]

// AlignmentBoundsZero is a set of alignment bounds whose lower and upper bound are both
// zero.
var AlignmentBoundsZero = AlignmentBounds{}

// MultiSeries is a collection of ordered Series, which can hold different data types.
type MultiSeries struct{ Series []Series }

// AlignmentBounds returns the alignment bounds of the MultiSeries.
func (m MultiSeries) AlignmentBounds() AlignmentBounds {
	if len(m.Series) == 0 {
		return AlignmentBoundsZero
	}
	return AlignmentBounds{
		Lower: m.Series[0].AlignmentBounds().Lower,
		Upper: m.Series[len(m.Series)-1].AlignmentBounds().Upper,
	}
}

// Within returns the samples with the alignments in bounds, all of which one of the
// series must hold. It returns false when none does.
func (m MultiSeries) Within(bounds AlignmentBounds) (Series, bool) {
	for _, s := range m.Series {
		held, multiple := s.AlignmentBounds(), Alignment(s.Multiple())
		if held.Lower > bounds.Lower || held.Upper < bounds.Upper {
			continue
		}
		_, s = s.SplitAt(int64((bounds.Lower - held.Lower) / multiple))
		s, _ = s.SplitAt(int64((bounds.Upper - bounds.Lower) / multiple))
		return s, true
	}
	return Series{}, false
}

// Append appends a series of any data type to the MultiSeries.
func (m MultiSeries) Append(series Series) MultiSeries {
	m.Series = append(m.Series, series)
	return m
}

// Len returns the aggregate length of all series in the MultiSeries.
func (m MultiSeries) Len() int64 {
	return lo.SumBy(m.Series, func(s Series) int64 { return s.Len() })
}
