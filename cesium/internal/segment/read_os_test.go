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
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/x/testutil"
)

// hiddenFile hides the syscall.Conn of an OS file, so ReadStored reads it block by
// block.
type hiddenFile struct{ io.ReaderAt }

// countedFile counts the ReadAt calls on an OS file and keeps its syscall.Conn.
type countedFile struct {
	*os.File
	readAts int
}

func (f *countedFile) ReadAt(p []byte, off int64) (int, error) {
	f.readAts++
	return f.File.ReadAt(p, off)
}

var _ = Describe("ReadStored on an OS file", func() {
	// writeSegment writes a file of blocks random stream blocks, each followed by a
	// trailer of trailer bytes, and returns the stream, the open file, and its path.
	writeSegment := func(blocks, trailer int) ([]byte, *os.File, string) {
		GinkgoHelper()
		stream := make([]byte, blocks*segment.BlockSize)
		r := rand.New(rand.NewPCG(1, 2))
		for i := range stream {
			stream[i] = byte(r.Uint32())
		}
		file := make([]byte, 0, blocks*(segment.BlockSize+trailer))
		for b := range blocks {
			file = append(file, stream[b*segment.BlockSize:(b+1)*segment.BlockSize]...)
			for range trailer {
				file = append(file, 0xEE)
			}
		}
		name := filepath.Join(GinkgoT().TempDir(), "s.seg")
		Expect(os.WriteFile(name, file, 0o600)).To(Succeed())
		f := MustSucceed(os.Open(filepath.Clean(name)))
		DeferCleanup(f.Close)
		return stream, f, name
	}
	committed := func(length int64, variable, bare bool) segment.Committed {
		return segment.Committed{
			ID: 1, DataType: 1, Version: 1, Variable: variable, Bare: bare,
			Length: length,
		}
	}

	DescribeTable(
		"Should read the stream bytes past the trailers",
		func(trailer int, variable, bare bool) {
			stream, f, _ := writeSegment(40, trailer)
			com := committed(int64(len(stream)), variable, bare)
			r := rand.New(rand.NewPCG(3, 4))
			for range 2000 {
				off := r.Int64N(int64(len(stream)))
				n := 1 + r.IntN(int(min(int64(len(stream))-off, 3*segment.BlockSize)))
				p := make([]byte, n)
				Expect(segment.NewReader(nil).ReadStored(f, com, p, off)).To(Succeed())
				Expect(p).To(Equal(stream[off : off+int64(n)]))
			}
		},
		Entry("fixed", 4, false, false),
		Entry("variable", 16, true, false),
		Entry("bare", 0, false, true),
	)

	It("Should read a span of more blocks than one preadv takes, with no ReadAt on "+
		"Linux and macOS", func() {
		stream, f, _ := writeSegment(520, 4)
		com := committed(int64(len(stream)), false, false)
		const off = 100
		p := make([]byte, len(stream)-off)
		cf := &countedFile{File: f}
		Expect(segment.NewReader(nil).ReadStored(cf, com, p, off)).To(Succeed())
		Expect(p).To(Equal(stream[off:]))
		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			Expect(cf.readAts).To(BeZero())
		} else {
			Expect(cf.readAts).To(Equal(520))
		}
	})

	It("Should return the error of a block by block read for a file cut short", func() {
		stream, f, name := writeSegment(40, 4)
		Expect(os.Truncate(name, 20*(segment.BlockSize+4)+segment.BlockSize/2)).
			To(Succeed())
		com := committed(int64(len(stream)), false, false)
		off := int64(18*segment.BlockSize + 7)
		osErr := segment.NewReader(nil).
			ReadStored(f, com, make([]byte, 4*segment.BlockSize), off)
		Expect(osErr).To(MatchError(place.ErrCorrupt))
		Expect(
			segment.NewReader(nil).
				ReadStored(hiddenFile{f}, com, make([]byte, 4*segment.BlockSize), off),
		).
			To(MatchError(osErr.Error()))
	})

	Describe("Through a Reader", func() {
		vectored := runtime.GOOS == "linux" || runtime.GOOS == "darwin"

		It("Should read a file opened again after its first handle closed, with no "+
			"ReadAt on Linux and macOS", func() {
			stream, _, name := writeSegment(8, 4)
			com := committed(int64(len(stream)), false, false)
			rd := segment.NewReader(nil)
			p := make([]byte, 3*segment.BlockSize)
			first := MustSucceed(os.Open(filepath.Clean(name)))
			Expect(rd.ReadStored(first, com, p, 100)).To(Succeed())
			Expect(p).To(Equal(stream[100 : 100+len(p)]))
			Expect(first.Close()).To(Succeed())
			again := &countedFile{File: MustSucceed(os.Open(filepath.Clean(name)))}
			DeferCleanup(again.Close)
			Expect(rd.ReadStored(again, com, p, 2*segment.BlockSize+9)).To(Succeed())
			Expect(p).To(Equal(stream[2*segment.BlockSize+9 : 5*segment.BlockSize+9]))
			if vectored {
				Expect(again.readAts).To(BeZero())
			} else {
				Expect(again.readAts).To(Equal(4))
			}
		})

		It("Should allocate nothing after its first read of a span that fits the "+
			"iovecs that x/sys keeps on the stack, on Linux and macOS", func() {
			if !vectored {
				Skip("no vectored read on " + runtime.GOOS)
			}
			stream, f, _ := writeSegment(8, 4)
			com := committed(int64(len(stream)), false, false)
			rd := segment.NewReader(nil)
			// 4 blocks and the 3 trailers between them: 7 iovecs.
			p := make([]byte, 3*segment.BlockSize)
			Expect(rd.ReadStored(f, com, p, 7)).To(Succeed())
			var err error
			allocs := testing.AllocsPerRun(20, func() {
				err = rd.ReadStored(f, com, p, 7)
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(allocs).To(BeZero())
			Expect(p).To(Equal(stream[7 : 7+len(p)]))
		})

		It("Should allocate nothing after its first read of a span of many blocks on "+
			"Linux", func() {
			if runtime.GOOS != "linux" {
				Skip("the kept iovec list is only on Linux")
			}
			stream, f, _ := writeSegment(40, 4)
			com := committed(int64(len(stream)), false, false)
			rd := segment.NewReader(nil)
			// 31 blocks and the 30 trailers between them: 61 iovecs.
			p := make([]byte, 30*segment.BlockSize)
			Expect(rd.ReadStored(f, com, p, 7)).To(Succeed())
			var err error
			allocs := testing.AllocsPerRun(20, func() {
				err = rd.ReadStored(f, com, p, 7)
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(allocs).To(BeZero())
			Expect(p).To(Equal(stream[7 : 7+len(p)]))
		})
	})
})
