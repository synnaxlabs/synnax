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
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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
			Expect(com.ReadStored(f, stored, int64(r[0]))).To(Succeed())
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
			}
		})
})
