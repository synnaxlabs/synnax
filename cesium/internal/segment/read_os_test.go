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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/x/testutil"
)

// hiddenFile hides the syscall.Conn of an OS file, so ReadStored reads it block by
// block.
type hiddenFile struct{ io.ReaderAt }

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
	committed := func(length int64, variable bool) segment.Committed {
		return segment.Committed{
			ID: 1, DataType: 1, Version: 1, Variable: variable,
			Length: length,
		}
	}

	DescribeTable(
		"reads the stream bytes past the trailers",
		func(trailer int, variable bool) {
			stream, f, _ := writeSegment(40, trailer)
			com := committed(int64(len(stream)), variable)
			r := rand.New(rand.NewPCG(3, 4))
			for range 2000 {
				off := r.Int64N(int64(len(stream)))
				n := 1 + r.IntN(int(min(int64(len(stream))-off, 3*segment.BlockSize)))
				p := make([]byte, n)
				Expect(com.ReadStored(f, p, off)).To(Succeed())
				Expect(p).To(Equal(stream[off : off+int64(n)]))
			}
		},
		Entry("fixed", 4, false),
		Entry("variable", 16, true),
	)

	It("Should read a span of more blocks than one preadv takes", func() {
		stream, f, _ := writeSegment(520, 4)
		com := committed(int64(len(stream)), false)
		const off = 100
		p := make([]byte, len(stream)-off)
		Expect(com.ReadStored(f, p, off)).To(Succeed())
		Expect(p).To(Equal(stream[off:]))
	})

	It("Should return the error of a block by block read for a file cut short", func() {
		stream, f, name := writeSegment(40, 4)
		Expect(os.Truncate(name, 20*(segment.BlockSize+4)+segment.BlockSize/2)).
			To(Succeed())
		com := committed(int64(len(stream)), false)
		off := int64(18*segment.BlockSize + 7)
		osErr := com.ReadStored(f, make([]byte, 4*segment.BlockSize), off)
		Expect(osErr).To(MatchError(place.ErrCorrupt))
		Expect(com.ReadStored(hiddenFile{f}, make([]byte, 4*segment.BlockSize), off)).
			To(MatchError(osErr.Error()))
	})
})
