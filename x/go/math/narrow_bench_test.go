// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math_test

import (
	"testing"

	"github.com/synnaxlabs/x/math"
)

const benchLen = 4096

func benchInts() []int {
	in := make([]int, benchLen)
	for i := range in {
		in[i] = i
	}
	return in
}

func BenchmarkNarrow(b *testing.B) {
	in, out := benchInts(), make([]uint32, benchLen)
	for b.Loop() {
		for i, v := range in {
			n, err := math.Narrow[uint32](v)
			if err != nil {
				b.Fatal(err)
			}
			out[i] = n
		}
	}
}

func BenchmarkMustNarrow(b *testing.B) {
	in, out := benchInts(), make([]uint32, benchLen)
	for b.Loop() {
		for i, v := range in {
			out[i] = math.MustNarrow[uint32](v)
		}
	}
}

func BenchmarkReinterpret(b *testing.B) {
	in, out := make([]int64, benchLen), make([]uint64, benchLen)
	for i := range in {
		in[i] = int64(i) - benchLen/2
	}
	for b.Loop() {
		for i, v := range in {
			out[i] = math.Reinterpret[uint64](v)
		}
	}
}
