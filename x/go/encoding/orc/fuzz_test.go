// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package orc_test

import (
	"bytes"
	"testing"

	"github.com/synnaxlabs/x/encoding/orc"
)

// readers holds each read method of a Reader as a function that reads a value and
// writes it back, so the bytes of two reads compare equal also for NaN.
var readers = []func(*orc.Reader, *orc.Writer) error{
	readWith((*orc.Reader).Uint8, (*orc.Writer).Uint8),
	readWith((*orc.Reader).Uint16, (*orc.Writer).Uint16),
	readWith((*orc.Reader).Uint32, (*orc.Writer).Uint32),
	readWith((*orc.Reader).Uint64, (*orc.Writer).Uint64),
	readWith((*orc.Reader).Int8, (*orc.Writer).Int8),
	readWith((*orc.Reader).Int16, (*orc.Writer).Int16),
	readWith((*orc.Reader).Int32, (*orc.Writer).Int32),
	readWith((*orc.Reader).Int64, (*orc.Writer).Int64),
	readWith((*orc.Reader).Float32, (*orc.Writer).Float32),
	readWith((*orc.Reader).Float64, (*orc.Writer).Float64),
	readWith((*orc.Reader).String, (*orc.Writer).String),
	readWith((*orc.Reader).ReadWithLen, (*orc.Writer).WriteWithLen),
}

func readWith[T any](
	read func(*orc.Reader) (T, error),
	write func(*orc.Writer, T),
) func(*orc.Reader, *orc.Writer) error {
	return func(r *orc.Reader, w *orc.Writer) error {
		v, err := read(r)
		if err != nil {
			return err
		}
		write(w, v)
		return nil
	}
}

// FuzzReader asserts that no data makes a read panic, that the two modes of a Reader
// accept the same data, and that a write of the values gives the data that was read.
func FuzzReader(f *testing.F) {
	all := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
	w := orc.NewWriter(0)
	w.Uint8(1)
	w.Uint16(2)
	w.Uint32(3)
	w.Uint64(4)
	w.Int8(-1)
	w.Int16(-2)
	w.Int32(-3)
	w.Int64(-4)
	w.Float32(1.5)
	w.Float64(-2.5)
	w.String("text")
	w.WriteWithLen([]byte{1, 2, 3})
	f.Add(w.Bytes(), all)
	f.Add([]byte{}, all)
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 1}, []byte{10})
	f.Add([]byte{0, 0, 0, 9, 1}, []byte{11})
	f.Fuzz(func(t *testing.T, data, fields []byte) {
		const limit = 1 << 20
		if len(data) > limit {
			// Only the stream mode limits the length of a string.
			return
		}
		stream := orc.NewReader(
			bytes.NewReader(data),
			orc.Config{MaxStringLen: limit, MaxCollectionLen: limit},
		)
		direct := orc.NewReader(nil)
		direct.ResetBytes(data)
		fromStream, fromDirect := orc.NewWriter(0), orc.NewWriter(0)
		for i, field := range fields {
			read := readers[int(field)%len(readers)]
			streamErr := read(stream, fromStream)
			directErr := read(direct, fromDirect)
			if (streamErr == nil) != (directErr == nil) {
				t.Fatalf("field %d: stream %v, direct %v", i, streamErr, directErr)
			}
			if streamErr != nil {
				break
			}
		}
		if !bytes.Equal(fromStream.Bytes(), fromDirect.Bytes()) {
			t.Fatalf("stream %x, direct %x", fromStream.Bytes(), fromDirect.Bytes())
		}
		if !bytes.HasPrefix(data, fromDirect.Bytes()) {
			t.Fatalf("wrote %x from %x", fromDirect.Bytes(), data)
		}
	})
}
