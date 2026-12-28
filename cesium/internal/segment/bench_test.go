// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkWrite measures a write of one series to an open fixed-density segment in
// memory. PutBack undoes each write, so each one writes over the bytes of the last.
func BenchmarkWrite(b *testing.B) {
	for _, size := range []int{512, 16 << 10, 1 << 20} {
		b.Run(fmt.Sprintf("bytes=%d", size), func(b *testing.B) {
			budget, err := segment.NewBudget(1, 4, goExec)
			if err != nil {
				b.Fatal(err)
			}
			h, err := budget.Create(xfs.NewMem(), "1.seg")
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				if err := h.Close(); err != nil {
					b.Error(err)
				}
			})
			w, err := segment.NewWriter(h, cfg)
			if err != nil {
				b.Fatal(err)
			}
			data := pattern(size)
			b.SetBytes(int64(size))
			b.ReportAllocs()
			for b.Loop() {
				if err = w.Write(data); err != nil {
					b.Fatal(err)
				}
				w.PutBack()
			}
		})
	}
}

// readSegment returns the committed part of a fixed-density segment of size bytes in
// memory, and its handle.
func readSegment(b *testing.B, size int) (*segment.Handle, segment.Committed) {
	b.Helper()
	budget, err := segment.NewBudget(1, 1, goExec)
	if err != nil {
		b.Fatal(err)
	}
	h, err := budget.Create(xfs.NewMem(), "1.seg")
	if err != nil {
		b.Fatal(err)
	}
	w, err := segment.NewWriter(h, cfg)
	if err != nil {
		b.Fatal(err)
	}
	if err = w.Write(pattern(size)); err != nil {
		b.Fatal(err)
	}
	length, tail := w.Commit()
	return h, segment.Committed{Config: cfg, Length: int64(length), TailCRC: tail}
}

// BenchmarkReadScan measures a checked read of a whole segment of 16 MiB in memory,
// which costs one copy and one checksum pass per byte.
func BenchmarkReadScan(b *testing.B) {
	h, com := readSegment(b, 16<<20)
	rd := segment.NewReader(nil)
	p := make([]byte, com.Length)
	b.SetBytes(com.Length)
	b.ReportAllocs()
	for b.Loop() {
		if err := rd.Read(h, com, p, 0); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadStride measures a wide-stride read: one 8-byte sample from each of 64
// blocks, which checks one block per kept sample.
func BenchmarkReadStride(b *testing.B) {
	h, com := readSegment(b, 64*segment.BlockSize)
	rd := segment.NewReader(nil)
	p := make([]byte, 8)
	b.ReportAllocs()
	for b.Loop() {
		for blk := range int64(64) {
			if err := rd.Read(h, com, p, blk*segment.BlockSize+100); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkUnpack reads a clock with jitter of 32 blocks from an OS file: all of it,
// 125 stamps at a time, and one stamp by its time, raw and packed. The reads check no
// block.
func BenchmarkUnpack(b *testing.B) {
	const size = 32 * segment.BlockSize
	r := rand.New(rand.NewPCG(1, 2))
	raw := make([]byte, size)
	stamps := make([]int64, size/8)
	for i := range stamps {
		stamps[i] = int64(i)*1_000_000 + r.Int64N(5_000)
		binary.LittleEndian.PutUint64(raw[8*i:], uint64(stamps[i]))
	}
	for _, version := range []uint16{segment.RawVersion, segment.PackedVersion} {
		c := cfg
		c.DataType, c.Version = uint8(telem.CodeOf(telem.TimestampT)), version
		h, s := osSegment(b, c, raw)
		rd := segment.NewReader(nil)
		rd.UseChecks(false)
		read := func(p []byte, off int64) error {
			if version == segment.PackedVersion {
				return rd.Unpack(h, s, p, off)
			}
			return rd.ReadStored(h, s, p, off)
		}
		name := fmt.Sprintf("version %d", version)
		b.Run(name+"/all", func(b *testing.B) { benchReads(b, size, size, size, read) })
		b.Run(name+"/125 stamps", func(b *testing.B) {
			benchReads(b, size, 1_000, 1_000, read)
		})
		b.Run(name+"/one stamp", func(b *testing.B) {
			// The step is odd in stamps, so each read is in another block.
			benchReads(b, size, 8, 5*segment.BlockSize+8, read)
		})
		if version != segment.PackedVersion {
			continue
		}
		b.Run(name+"/search", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ts := stamps[r.IntN(len(stamps))]
				if _, _, err := rd.Search(h, s, ts, 0, size/8); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// benchReads reads n of size bytes at a time, each step bytes after the last.
func benchReads(
	b *testing.B,
	size, n, step int,
	read func(p []byte, off int64) error,
) {
	b.Helper()
	p, off := make([]byte, n), 0
	b.SetBytes(int64(n))
	b.ReportAllocs()
	for b.Loop() {
		if err := read(p, int64(off)); err != nil {
			b.Fatal(err)
		}
		if off += step; off+n > size {
			off %= step
		}
	}
}

// osSegment writes raw as a segment of c to an OS file.
func osSegment(
	b *testing.B,
	c segment.Config,
	raw []byte,
) (*segment.Handle, segment.Committed) {
	b.Helper()
	fs, err := xfs.Default.Sub(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	budget, err := segment.NewBudget(4, 4, goExec)
	if err != nil {
		b.Fatal(err)
	}
	h, err := budget.Create(fs, "1.seg")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := h.Close(); err != nil {
			b.Error(err)
		}
	})
	w, err := segment.NewWriter(h, c)
	if err != nil {
		b.Fatal(err)
	}
	if c.Version == segment.PackedVersion {
		p, err := segment.NewPacker(w, int64(len(raw)))
		if err != nil {
			b.Fatal(err)
		}
		if err = p.Add(raw); err != nil {
			b.Fatal(err)
		}
		if fits, err := p.Close(); err != nil || !fits {
			b.Fatal(fits, err)
		}
	} else if err = w.Write(raw); err != nil {
		b.Fatal(err)
	}
	length, tail := w.Commit()
	return h, segment.Committed{Config: c, Length: int64(length), TailCRC: tail}
}
