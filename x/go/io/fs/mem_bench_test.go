// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/synnaxlabs/x/io/fs"
)

// BenchmarkMemAppend measures appends that grow a file to 256 MiB, and the longest one.
func BenchmarkMemAppend(b *testing.B) {
	const size = 256 << 20
	block := bytes.Repeat([]byte{0xff}, 160<<10)
	b.SetBytes(size)
	b.ReportAllocs()
	var longest time.Duration
	for b.Loop() {
		f, err := fs.NewMem().Open("f.bin", os.O_CREATE|os.O_WRONLY)
		if err != nil {
			b.Fatal(err)
		}
		for off := int64(0); off < size; off += int64(len(block)) {
			start := time.Now()
			if _, err = f.WriteAt(block, off); err != nil {
				b.Fatal(err)
			}
			longest = max(longest, time.Since(start))
		}
		if err = f.Close(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(longest.Microseconds())/1000, "longest-ms")
}

// BenchmarkMemReadAt measures reads of 64 KiB, one after another, in a file of 64 MiB.
func BenchmarkMemReadAt(b *testing.B) {
	const size = 64 << 20
	f, err := fs.NewMem().Open("f.bin", os.O_CREATE|os.O_RDWR)
	if err != nil {
		b.Fatal(err)
	}
	if _, err = f.WriteAt(bytes.Repeat([]byte{0xff}, size), 0); err != nil {
		b.Fatal(err)
	}
	p := make([]byte, 64<<10)
	b.SetBytes(int64(len(p)))
	for i := 0; b.Loop(); i++ {
		if _, err = f.ReadAt(p, int64(i*len(p)%size)); err != nil {
			b.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		b.Fatal(err)
	}
}

// BenchmarkMemSmallAppend measures writes of 64 bytes that grow a file to 64 KiB.
func BenchmarkMemSmallAppend(b *testing.B) {
	block := bytes.Repeat([]byte{0xff}, 64)
	b.ReportAllocs()
	for b.Loop() {
		f, err := fs.NewMem().Open("f.bin", os.O_CREATE|os.O_WRONLY)
		if err != nil {
			b.Fatal(err)
		}
		for off := int64(0); off < 64<<10; off += 64 {
			if _, err = f.WriteAt(block, off); err != nil {
				b.Fatal(err)
			}
		}
		if err = f.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
