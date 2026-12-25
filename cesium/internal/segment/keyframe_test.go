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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// frames returns a stream of samples with the body sizes, of which those at keys are
// keyframes, and the stream offset where each starts.
func frames(keys []int, sizes ...int) (stream []byte, starts []int64) {
	stream, starts = samples(sizes...)
	for i, start := range starts {
		if sizes[i] == 0 {
			continue
		}
		stream[start+4] = 0
		if slices.Contains(keys, i) {
			stream[start+4] = 1
		}
	}
	return stream, starts
}

var _ = Describe("Keyframe format", func() {
	var (
		fs xfs.FS
		h  *segment.Handle
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		h = MustOpen(MustSucceed(segment.NewBudget(1, 1, goExec)).Create(fs, "3.seg"))
	})

	DescribeTable("Should end each full block with the place of the last keyframe",
		func(keys, sizes []int, want ...uint32) {
			stream, starts := frames(keys, sizes...)
			w := MustSucceed(segment.NewWriter(h, keyframeCfg))
			Expect(w.Write(stream)).To(Succeed())
			b := MustSucceed(xfs.ReadFile(fs, "3.seg"))
			Expect(b).To(HaveLen(len(stream) + 20*len(want)))
			for blk, key := range want {
				at := int64(blk) * (segment.BlockSize + 20)
				block := b[at : at+segment.BlockSize]
				trailer := b[at+segment.BlockSize:][:20]
				lo := int64(blk) * segment.BlockSize
				first := slices.IndexFunc(starts, func(s int64) bool { return s >= lo })
				if first < 0 {
					first = len(starts)
				}
				Expect(binary.LittleEndian.Uint32(trailer)).To(Equal(uint32(first)))
				Expect(binary.LittleEndian.Uint32(trailer[8:])).
					To(Equal(key), "last_key of block %d", blk)
				Expect(binary.LittleEndian.Uint32(trailer[12:])).
					To(Equal(placeAt(keyframeCfg, at).Sum(block)))
				Expect(binary.LittleEndian.Uint32(trailer[16:])).To(Equal(
					placeAt(keyframeCfg, at+segment.BlockSize).Sum(trailer[:16]),
				))
			}
		},
		Entry("with none", nil, []int{100_000, 40_000}, noStart, noStart),
		Entry("in the block", []int{1}, []int{6, 70_000}, uint32(10)),
		Entry("in a block before", []int{0}, []int{200_000}, uint32(0), uint32(0),
			uint32(0)),
		Entry("with several in one block", []int{0, 1, 3}, []int{6, 6, 6, 6, 70_000},
			uint32(30)),
		Entry("with one that starts at a block end", []int{1},
			[]int{segment.BlockSize - 4, 65_532}, noStart, uint32(segment.BlockSize)),
		Entry("with one whose length ends the block", []int{1},
			[]int{segment.BlockSize - 8, 70_000}, uint32(segment.BlockSize-4),
			uint32(segment.BlockSize-4)),
		Entry("with one whose length crosses the block end", []int{1},
			[]int{segment.BlockSize - 6, 70_000}, uint32(segment.BlockSize-2),
			uint32(segment.BlockSize-2)),
		Entry("with an empty sample before a sample that starts with an odd length",
			nil, []int{0, 65_537}, noStart),
	)

	DescribeTable("Should find where each sample starts", func(sizes []int) {
		stream, starts := frames([]int{1}, sizes...)
		w := MustSucceed(segment.NewWriter(h, keyframeCfg))
		Expect(w.Write(stream)).To(Succeed())
		length, tail := w.Commit()
		s := &segment.Committed{
			Config: keyframeCfg, Length: int64(length), TailCRC: tail,
		}
		buf := make([]byte, 20)
		for pos, start := range starts {
			Expect(s.SeekFrom(segment.NewReader(nil), h, buf, 0, uint32(pos))).
				To(Equal(start), "position %d", pos)
		}
	},
		Entry("over whole blocks", []int{70_000, 10, 200_000, 9}),
		Entry("in many blocks", repeat(30_000, 40)),
		Entry("after a length that crosses a block end",
			[]int{segment.BlockSize - 6, 100, 66_000, 2}),
	)

	DescribeTable("VersionOf", func(dt telem.DataType, want uint16) {
		Expect(segment.VersionOf(uint8(telem.CodeOf(dt)))).To(Equal(want))
	},
		Entry("a number", telem.Float64T, segment.RawVersion),
		Entry("a stamp", telem.TimestampT, segment.RawVersion),
		Entry("text", telem.StringT, segment.RawVersion),
		Entry("JSON", telem.JSONT, segment.RawVersion),
		Entry("video", telem.VideoT, segment.KeyframeVersion),
	)

	It("Should give a code with no data type the raw version", func() {
		Expect(segment.VersionOf(255)).To(Equal(segment.RawVersion))
	})
})

var _ = Describe("Split", func() {
	var w *segment.Writer
	stream, starts := frames([]int{2}, 40_000, 40_000, 40_000, 40_000)
	BeforeEach(func() {
		b := MustSucceed(segment.NewBudget(1, 1, goExec))
		w = MustSucceed(segment.NewWriter(
			MustOpen(b.Create(xfs.NewMem(), "3.seg")),
			keyframeCfg,
		))
	})
	// expectAt expects a commit of the stream up to n.
	expectAt := func(length, tail uint32, n int64) {
		GinkgoHelper()
		full := n - n%segment.BlockSize
		Expect(length).To(Equal(uint32(n)))
		Expect(tail).To(Equal(
			placeAt(keyframeCfg, keyframeCfg.FileOffset(full)).Sum(stream[full:n]),
		))
	}

	It("Should end the next commit there and leave the rest to the one after", func() {
		Expect(w.Write(stream[:starts[2]])).To(Succeed())
		w.Split()
		Expect(w.Write(stream[starts[2]:])).To(Succeed())
		length, tail := w.Commit()
		expectAt(length, tail, starts[2])
		Expect(w.Uncommitted(nil)).To(Equal(stream[starts[2]:]))
		length, tail = w.Pending()
		expectAt(length, tail, int64(len(stream)))
		length, tail = w.Commit()
		expectAt(length, tail, int64(len(stream)))
		Expect(w.Uncommitted(nil)).To(BeEmpty())
	})

	It("Should keep the first split before a commit", func() {
		Expect(w.Write(stream[:starts[1]])).To(Succeed())
		w.Split()
		Expect(w.Write(stream[starts[1]:starts[2]])).To(Succeed())
		w.Split()
		Expect(w.Write(stream[starts[2]:])).To(Succeed())
		length, tail := w.Commit()
		expectAt(length, tail, starts[1])
	})

	It("Should go with the writes that a PutBack takes back", func() {
		Expect(w.Write(stream[:starts[1]])).To(Succeed())
		w.Commit()
		Expect(w.Write(stream[starts[1]:starts[2]])).To(Succeed())
		w.Split()
		Expect(w.Write(stream[starts[2]:])).To(Succeed())
		w.PutBack()
		length, tail := w.Pending()
		expectAt(length, tail, starts[1])
		Expect(w.Write(stream[starts[1]:])).To(Succeed())
		length, tail = w.Commit()
		expectAt(length, tail, int64(len(stream)))
	})
})
