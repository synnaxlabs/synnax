// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"bytes"
	"testing"

	"github.com/synnaxlabs/x/telem"
)

var fuzzDataTypes = []telem.DataType{
	telem.Uint8T, telem.Uint16T, telem.Uint32T, telem.Uint64T,
	telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T,
	telem.Float32T, telem.Float64T, telem.TimestampT, telem.UUIDT,
	telem.BooleanT, telem.StringT, telem.BytesT, telem.JSONT,
}

// maxAtSamples bounds the samples of one input that At reads, because At reads a
// variable-density series from its start.
const maxAtSamples = 1024

// FuzzSeries asserts that no data makes a read of the samples or a downsample of a
// series
// panic, and that a valid series prints, splits, and has samples that hold all of its
// data.
func FuzzSeries(f *testing.F) {
	for i, dt := range fuzzDataTypes {
		if dt.IsVariable() {
			f.Add(
				uint8(i),
				telem.NewSeriesV(`"a"`, "", "12").Data,
				uint32(1),
				uint32(2),
			)
		} else {
			f.Add(uint8(i), telem.MakeSeries(dt, 3).Data, uint32(0), uint32(2))
		}
		f.Add(uint8(i), []byte{1, 0, 0}, uint32(0), uint32(0))
		f.Add(uint8(i), []byte{0xff, 0xff, 0xff, 0xff, 1}, uint32(3), uint32(3))
	}
	f.Fuzz(func(t *testing.T, dataType uint8, data []byte, start, factor uint32) {
		s := telem.Series{
			DataType:  fuzzDataTypes[int(dataType)%len(fuzzDataTypes)],
			Data:      data,
			Alignment: telem.NewAlignment(0, start),
		}
		var (
			samples [][]byte
			joined  []byte
		)
		for sample := range s.Samples() {
			if i := len(samples); i < maxAtSamples && !bytes.Equal(s.At(i), sample) {
				t.Fatalf("sample %d is %x, but At gives %x", i, sample, s.At(i))
			}
			if _, err := telem.AppendSampleText(nil, s.DataType, sample); err != nil {
				t.Fatal(err)
			}
			samples = append(samples, sample)
			if s.DataType.IsVariable() {
				sample = telem.MarshalVariableSample(sample)
			}
			joined = append(joined, sample...)
		}
		if s.Len() != int64(len(samples)) {
			t.Fatalf("length %d with %d samples", s.Len(), len(samples))
		}
		if !bytes.HasPrefix(data, joined) {
			t.Fatalf("samples %x are not the start of %x", joined, data)
		}
		_ = s.Downsample(factor)
		if s.Validate() != nil {
			return
		}
		if len(joined) != len(data) {
			t.Fatalf("a valid series of %d bytes gives %d", len(data), len(joined))
		}
		head, tail := s.SplitAt(s.Len() / 2)
		if head.Len()+tail.Len() != s.Len() {
			t.Fatalf("split %d samples into %d and %d", s.Len(), head.Len(), tail.Len())
		}
		_ = s.DataString()
	})
}
