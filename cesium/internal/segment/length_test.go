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
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stream length and tail checksum", func() {
	var fs xfs.FS
	BeforeEach(func() { fs = xfs.NewMem() })

	// write writes the stream of n bytes to a new file of the segment of c, commits
	// it, and returns its file with the length and the tail checksum of the commit.
	write := func(c segment.Config, n int) (xfs.File, int64, uint32) {
		GinkgoHelper()
		budget := MustSucceed(segment.NewBudget(4, 4, goExec))
		h := MustSucceed(budget.Create(fs, "3.seg"))
		w := MustSucceed(segment.NewWriter(h, c))
		Expect(w.Write(pattern(n))).To(Succeed())
		length, crc := w.Commit()
		Expect(h.Close()).To(Succeed())
		return MustOpen(fs.Open("3.seg", os.O_RDONLY)), int64(length), crc
	}

	DescribeTable("TailCRC returns the tail checksum of a commit",
		func(n int) {
			f, length, crc := write(cfg, n)
			Expect(length).To(BeEquivalentTo(n))
			Expect(cfg.TailCRC(f, length)).To(Equal(crc))
		},
		Entry("inside the first block", 100),
		Entry("at a block boundary", segment.BlockSize),
		Entry("inside a later block", 2*segment.BlockSize+17),
	)

	It("Should fail TailCRC when the file ends before the length", func() {
		f, length, _ := write(cfg, 100)
		Expect(cfg.TailCRC(f, length+10)).Error().
			To(MatchError(ContainSubstring("read of the tail block at stream offset 0")))
	})

	DescribeTable("StreamLength returns the stream bytes of a file size",
		func(c segment.Config, size, want int64) {
			Expect(c.StreamLength(size)).To(Equal(want))
		},
		Entry("an empty file", cfg, int64(0), int64(0)),
		Entry("inside the first block", cfg, int64(100), int64(100)),
		Entry("a block cut before its trailer", cfg, int64(segment.BlockSize),
			int64(segment.BlockSize)),
		Entry("a trailer cut short", cfg, int64(segment.BlockSize+2),
			int64(segment.BlockSize)),
		Entry("a block and its trailer", cfg, int64(segment.BlockSize+4),
			int64(segment.BlockSize)),
		Entry("a byte past a trailer", cfg, int64(segment.BlockSize+5),
			int64(segment.BlockSize+1)),
		Entry("a variable trailer cut short", varCfg, int64(segment.BlockSize+15),
			int64(segment.BlockSize)),
		Entry("a byte past a variable trailer", varCfg, int64(segment.BlockSize+17),
			int64(segment.BlockSize+1)),
	)

	It("Should give the stream length of a written file", func() {
		f, length, _ := write(cfg, 3*segment.BlockSize+9)
		info := MustSucceed(f.Stat())
		Expect(cfg.StreamLength(info.Size())).To(Equal(length))
	})
})
