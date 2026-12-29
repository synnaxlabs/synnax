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
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Bare", func() {
	// bare writes stream to a file with no trailers, as an old data file holds it, and
	// returns the committed part of the bare segment of c in it.
	bare := func(c segment.Config, stream []byte) (xfs.File, segment.Committed) {
		GinkgoHelper()
		f := MustSucceed(xfs.NewMem().Open("1.domain", os.O_CREATE|os.O_RDWR))
		DeferCleanup(func() { Expect(f.Close()).To(Succeed()) })
		MustSucceed(f.Write(stream))
		c.Bare = true
		return f, segment.Committed{Config: c, Key: 6, Length: int64(len(stream))}
	}
	const blocks = 3*segment.BlockSize + 100
	// checked gives com the sums of the blocks of stream from block from, as the check
	// file of the segment holds them.
	checked := func(com segment.Committed, stream []byte, from int64) segment.Committed {
		com.Checks = &segment.Checks{From: from}
		for b := from; b*segment.BlockSize < com.Length; b++ {
			p := stream[b*segment.BlockSize : min((b+1)*segment.BlockSize, com.Length)]
			com.Checks.Sums = append(com.Checks.Sums, com.BlockSum(b, p))
		}
		return com
	}
	// readAll reads the stream bytes of com from off to its end in f through rd.
	readAll := func(rd *segment.Reader, f io.ReaderAt, com segment.Committed, off int64) error {
		return rd.Read(f, com, make([]byte, com.Length-off), off)
	}

	It("Should read each byte at its own file offset, over the blocks", func() {
		stream := pattern(blocks)
		f, com := bare(cfg, stream)
		Expect(com.FileOffset(blocks)).To(Equal(int64(blocks)))
		for _, r := range [][2]int{
			{0, blocks},
			{segment.BlockSize - 5, segment.BlockSize + 5},
			{2*segment.BlockSize + 1, blocks},
		} {
			stored := make([]byte, r[1]-r[0])
			Expect(
				segment.NewReader(nil).ReadStored(f, com, stored, int64(r[0])),
			).To(Succeed())
			Expect(stored).To(Equal(stream[r[0]:r[1]]), "range %v", r)
			checked := make([]byte, r[1]-r[0])
			Expect(segment.NewReader(segment.NewCache(4)).Read(
				f,
				com,
				checked,
				int64(r[0]),
			)).To(Succeed())
			Expect(checked).To(Equal(stream[r[0]:r[1]]), "range %v", r)
		}
	})

	It("Should read a stamp with a checked reader", func() {
		stream := make([]byte, blocks/8*8)
		for i := range len(stream) / 8 {
			binary.LittleEndian.PutUint64(stream[8*i:], uint64(i))
		}
		f, com := bare(cfg, stream)
		rd := segment.NewReader(segment.NewCache(4))
		Expect(com.Stamp(rd, f, 0, segment.BlockSize/8+3)).
			To(Equal(int64(segment.BlockSize/8 + 3)))
	})

	It("Should find where each variable sample starts from its length prefixes",
		func() {
			sizes := make([]int, 0, 4000)
			for i := range cap(sizes) {
				sizes = append(sizes, i%97)
			}
			stream, starts := samples(sizes...)
			Expect(len(stream)).To(BeNumerically(">", 2*segment.BlockSize))
			f, com := bare(varCfg, stream)
			buf := make([]byte, 64)
			for _, rd := range []*segment.Reader{nil, segment.NewReader(nil)} {
				for _, k := range []uint32{0, 1, 1500, 3999} {
					Expect(com.SeekFrom(rd, f, buf, 0, k)).To(Equal(starts[k]))
				}
				Expect(com.SeekFrom(rd, f, buf, starts[10], 2000)).
					To(Equal(starts[2010]))
				Expect(com.CountWithin(rd, f, buf, starts[10], starts[2010]+3)).
					To(Equal(uint32(2000)))
			}
		})

	Describe("Checks", func() {
		var (
			stream []byte
			f      xfs.File
			com    segment.Committed
		)
		BeforeEach(func() {
			stream = pattern(blocks)
			f, com = bare(cfg, stream)
			com = checked(com, stream, 0)
		})

		It("Should read each byte of a segment that has its checks, with each reader",
			func() {
				for _, rd := range []*segment.Reader{
					segment.NewReader(nil),
					segment.NewReader(segment.NewCache(4)),
				} {
					for _, r := range [][2]int{
						{0, blocks},
						{segment.BlockSize - 5, segment.BlockSize + 5},
						{2*segment.BlockSize + 1, 2*segment.BlockSize + 9},
						{3 * segment.BlockSize, blocks},
					} {
						p := make([]byte, r[1]-r[0])
						Expect(rd.Read(f, com, p, int64(r[0]))).To(Succeed())
						Expect(p).To(Equal(stream[r[0]:r[1]]), "range %v", r)
					}
				}
			})

		It("Should read a block whose first read fails its check once more", func() {
			bad := &flipReader{ReaderAt: f, at: segment.BlockSize + 50, left: 1}
			Expect(readAll(segment.NewReader(nil), bad, com, 0)).To(Succeed())
			Expect(bad.reads).To(Equal(2))
		})

		DescribeTable(
			"Should return a block that fails two reads as corrupt, with its "+
				"key, its segment, and its offset",
			func(at int64, start string) {
				bad := &flipReader{ReaderAt: f, at: at, left: -1}
				Expect(readAll(segment.NewReader(nil), bad, com, 0)).To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"block at stream offset %s of segment 3 of key 6 fails two reads",
						start,
					)),
				))
			},
			Entry("a full block", int64(segment.BlockSize+50), "65536"),
			Entry("the last block, which is not full", int64(blocks-1), "196608"),
		)

		It("Should check the samples of a stamp read", func() {
			bad := &flipReader{ReaderAt: f, at: 8*(segment.BlockSize/8+3) + 1, left: -1}
			rd := segment.NewReader(nil)
			Expect(com.Stamp(rd, f, 0, segment.BlockSize/8+3)).To(Equal(
				int64(binary.LittleEndian.Uint64(stream[8*(segment.BlockSize/8+3):])),
			))
			MustSucceed(com.Stamp(rd, bad, 0, 2*segment.BlockSize/8))
			rd.Reset()
			Expect(com.Stamp(rd, bad, 0, segment.BlockSize/8+3)).Error().
				To(MatchError(place.ErrCorrupt))
		})

		It("Should check a segment whose checks start past its first block", func() {
			com = checked(com, stream, 2)
			Expect(readAll(segment.NewReader(nil), f, com, 2*segment.BlockSize+1)).
				To(Succeed())
			bad := &flipReader{ReaderAt: f, at: 3*segment.BlockSize + 7, left: -1}
			Expect(readAll(segment.NewReader(nil), bad, com, 2*segment.BlockSize)).
				To(MatchError(place.ErrCorrupt))
		})

		It("Should read a segment that has no checks with no check", func() {
			com.Checks = nil
			bad := &flipReader{ReaderAt: f, at: 50, left: -1}
			p := make([]byte, 100)
			Expect(segment.NewReader(nil).Read(bad, com, p, 0)).To(Succeed())
			Expect(p[50]).To(Equal(stream[50] ^ 1))
		})
	})
})
