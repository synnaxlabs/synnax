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
	"math/rand/v2"
	"os"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// frames returns a stream of samples with the body sizes, of which those at keys are
// keyframes, and the stream offset where each starts.
func frames(keys []int, sizes ...int) ([]byte, []int64) {
	stream, starts := samples(sizes...)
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

// readCounts counts the reads of an io.ReaderAt at each offset.
type readCounts struct {
	io.ReaderAt
	at map[int64]int
}

// ReadAt implements io.ReaderAt.
func (c readCounts) ReadAt(p []byte, off int64) (int, error) {
	c.at[off]++
	return c.ReaderAt.ReadAt(p, off)
}

// isKeyframe reports whether b starts with the length and the body of a keyframe.
func isKeyframe(b []byte) bool {
	return binary.LittleEndian.Uint32(b) > 0 && b[4]&1 != 0
}

var _ = Describe("Keyframe", func() {
	// write writes stream to a new segment, and returns its handle and its committed
	// part.
	write := func(stream []byte) (*segment.Handle, *segment.Committed) {
		GinkgoHelper()
		b := MustSucceed(segment.NewBudget(1, 4, goExec))
		h := MustSucceed(b.Create(xfs.NewMem(), "3.seg"))
		DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
		w := MustSucceed(segment.NewWriter(h, varCfg))
		Expect(w.Write(stream)).To(Succeed())
		length, tail := w.Commit()
		return h, &segment.Committed{
			Config: varCfg, Length: int64(length), TailCRC: tail,
		}
	}
	// expectBack expects KeyframeBack of the sample at pos, from the sample at from, to
	// match a scan of stream.
	expectBack := func(
		h io.ReaderAt,
		s *segment.Committed,
		rd *segment.Reader,
		buf, stream []byte,
		starts []int64,
		from, pos int,
	) {
		GinkgoHelper()
		var (
			back uint32
			ok   bool
		)
		for i := pos; i >= from && !ok; i-- {
			if isKeyframe(stream[starts[i]:]) {
				back, ok = uint32(pos-i), true
			}
		}
		got, gotOK := MustSucceed2(
			s.KeyframeBack(rd, h, buf, starts[from], uint32(pos-from)),
		)
		Expect(gotOK).To(Equal(ok), "position %d from %d", pos, from)
		Expect(got).To(Equal(back), "position %d from %d", pos, from)
	}

	DescribeTable("Should find the last keyframe at or before each sample",
		func(keys, sizes []int, bufSize int) {
			stream, starts := frames(keys, sizes...)
			h, s := write(stream)
			buf := make([]byte, bufSize)
			for pos := range starts {
				expectBack(h, s, nil, buf, stream, starts, 0, pos)
				expectBack(
					h,
					s,
					segment.NewReader(nil),
					buf,
					stream,
					starts,
					pos/2,
					pos,
				)
			}
		},
		Entry("in one unfinished block", []int{1, 3}, repeat(9, 6), 20),
		Entry("with no keyframe", nil, repeat(30_000, 9), 64),
		Entry("with one keyframe far before", []int{0}, repeat(30_000, 40), 64),
		Entry("with no keyframe before the first blocks", []int{12}, repeat(30_000, 20),
			4096),
		Entry("with keyframes over whole blocks", []int{0, 5},
			[]int{300_000, 9_000, 0, 70_000, 9_000, 300_000, 9_000, 9_000}, 4096),
		Entry("with a length that ends its block", []int{1},
			[]int{segment.BlockSize - 8, 100, 66_000, 2, 70_000, 3}, 20),
		Entry("with a length that crosses a block end", []int{1},
			[]int{segment.BlockSize - 6, 100, 66_000, 2, 70_000, 3}, 20),
		Entry("with empty samples", []int{2}, []int{0, 0, 40, 0, 70_000, 0, 0}, 20),
	)

	It("Should match a scan over random samples", func() {
		eachRunKey(12, func(runKey uint64) {
			r := rand.New(rand.NewPCG(runKey, 3))
			var keys []int
			sizes := make([]int, 60)
			for i := range sizes {
				if r.IntN(12) == 0 {
					keys = append(keys, i)
				}
				sizes[i] = r.IntN([]int{3, 200, 40_000, 200_000}[r.IntN(4)])
			}
			stream, starts := frames(keys, sizes...)
			h, s := write(stream)
			buf := make([]byte, 20+r.IntN(5000))
			for pos := range starts {
				expectBack(h, s, nil, buf, stream, starts, r.IntN(pos+1), pos)
			}
		})
	})

	It("Should read a segment with no trailers", func() {
		stream, starts := frames([]int{1}, 9, 70_000, 9, 70_000, 9)
		fs := xfs.NewMem()
		f := MustOpen(fs.Open("1.domain", os.O_CREATE|os.O_RDWR))
		MustSucceed(f.Write(stream))
		s := &segment.Committed{Config: varCfg, Length: int64(len(stream))}
		s.Bare = true
		buf := make([]byte, 64)
		for pos := range starts {
			expectBack(f, s, nil, buf, stream, starts, 0, pos)
		}
	})

	DescribeTable("Should fail when a trailer that it reads is damaged",
		func(rd *segment.Reader) {
			stream, _ := frames([]int{0}, repeat(30_000, 40)...)
			h, s := write(stream)
			// The way back to the keyframe reads the trailer of each block.
			at := varCfg.FileOffset(4*segment.BlockSize) - 16
			Expect(h.WriteAt([]byte{99}, at)).To(Equal(1))
			Expect(s.KeyframeBack(rd, h, make([]byte, 64), 0, 39)).Error().
				To(MatchError(place.ErrCorrupt))
		},
		Entry("with checked blocks", segment.NewReader(nil)),
		Entry("with no checks of blocks", nil),
	)

	It("Should fail when a length leads past the sample", func() {
		stream, starts := frames(nil, repeat(30_000, 40)...)
		h, s := write(stream)
		// The seek to sample 39 reads no length of the block before that of the sample,
		// so only the walk back reads this one.
		at := varCfg.FileOffset(starts[36])
		Expect(h.WriteAt(binary.LittleEndian.AppendUint32(nil, 90_000), at)).
			To(Equal(4))
		Expect(s.KeyframeBack(nil, h, make([]byte, 64), 0, 39)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("no sample starts at stream offset")),
		))
	})

	It("Should read each length and each trailer once on the way back", func() {
		stream, _ := frames(nil, repeat(30_000, 40)...)
		h, s := write(stream)
		seek, back := readCounts{h, map[int64]int{}}, readCounts{h, map[int64]int{}}
		MustSucceed(s.SeekFrom(nil, seek, make([]byte, 64), 0, 39))
		_, ok := MustSucceed2(s.KeyframeBack(nil, back, make([]byte, 64), 0, 39))
		Expect(ok).To(BeFalse())
		for off, n := range back.at {
			Expect(n-seek.at[off]).To(BeNumerically("<=", 1), "file offset %d", off)
		}
	})
})
