// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pack_test

import (
	"math/rand/v2"
	"testing"

	"github.com/synnaxlabs/cesium/internal/pack"
)

// BenchmarkDecode unpacks a full block of each method.
func BenchmarkDecode(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, c := range []struct {
		name    string
		density int
		at      func(int) uint64
	}{
		{"runs", 1, func(i int) uint64 { return uint64(i / 5000 % 2) }},
		{"bits", 1, func(int) uint64 { return r.Uint64N(2) }},
		{"list", 4, func(int) uint64 { return r.Uint64N(900) * 0x9E3779B97F4A7C15 }},
		{"narrow steps", 8, func(i int) uint64 { return uint64(i)*1e6 + r.Uint64N(8e3) }},
		{"middle steps", 8, func(i int) uint64 { return uint64(i)*1e6 + r.Uint64N(5e5) }},
		{"wide steps", 8, func(i int) uint64 { return uint64(i)*1e12 + r.Uint64N(1e10) }},
	} {
		raw := bytesOf(c.density, pack.MaxBytes/c.density, c.at)
		block, dst := packed(raw, c.density), make([]byte, len(raw))
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			var d pack.Decoder
			for b.Loop() {
				if err := d.Decode(dst, block, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
