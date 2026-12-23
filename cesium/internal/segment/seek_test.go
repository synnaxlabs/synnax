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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// trailerCounter counts the trailers read from a variable-density segment.
type trailerCounter struct {
	io.ReaderAt
	n int
}

func (c *trailerCounter) ReadAt(p []byte, off int64) (int, error) {
	const block = segment.BlockSize + 16
	if (off-varCfg.FileOffset(0))%block == segment.BlockSize {
		c.n++
	}
	return c.ReaderAt.ReadAt(p, off)
}

var _ = Describe("Seek", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				h    *segment.Handle
				tail uint32
				// unchecked is a nil reader, with which SeekFrom checks nothing.
				unchecked *segment.Reader
			)
			// write writes the samples of sizes to a new variable-density segment, and
			// returns the stream and the stream offset where each sample starts.
			write := func(sizes ...int) ([]byte, []int64) {
				GinkgoHelper()
				b := MustSucceed(segment.NewBudget(1, 4, goExec))
				h = MustSucceed(b.Create(makeFS(), "3.seg"))
				DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
				stream, starts := samples(sizes...)
				w := MustSucceed(segment.NewWriter(h, varCfg))
				Expect(w.Write(stream)).To(Succeed())
				_, tail = w.Commit()
				return stream, starts
			}
			// committed returns the committed part of the segment that holds stream.
			committed := func(stream []byte) *segment.Committed {
				return &segment.Committed{
					Config:  varCfg,
					Length:  int64(len(stream)),
					TailCRC: tail,
				}
			}

			// change sets field off (0 first_pos, 4 first_off) of the trailer of full
			// block b to v, and makes the checksum of the trailer pass.
			change := func(b, off int64, v uint32) {
				GinkgoHelper()
				at := varCfg.FileOffset((b+1)*segment.BlockSize) - 16
				t := make([]byte, 12)
				MustSucceed(h.ReadAt(t, at))
				binary.LittleEndian.PutUint32(t[off:], v)
				t = binary.LittleEndian.AppendUint32(t, placeAt(varCfg, at).Sum(t))
				Expect(h.WriteAt(t, at)).To(Equal(16))
			}

			// sampled returns the positions to seek: each position that starts in block
			// 0, block 1, or the tail block, the first and last start of each other
			// block, and every 7th position. The full sweep returns every position.
			sampled := func(stream []byte, starts []int64) []uint32 {
				stride := Sweep(7, 1)
				tailBlock := int64(len(stream)-1) / segment.BlockSize
				blockOf := func(pos int) int64 {
					return starts[pos] / segment.BlockSize
				}
				var positions []uint32
				for pos := range starts {
					block := blockOf(pos)
					first := pos == 0 || blockOf(pos-1) != block
					last := pos == len(starts)-1 || blockOf(pos+1) != block
					if block < 2 || block == tailBlock || first || last ||
						pos%stride == 0 {
						positions = append(positions, uint32(pos))
					}
				}
				return positions
			}

			DescribeTable(
				"Should find where each sample starts from the start of the stream",
				func(sizes []int, bufSize int) {
					stream, starts := write(sizes...)
					buf := make([]byte, bufSize)
					for _, pos := range sampled(stream, starts) {
						Expect(committed(stream).SeekFrom(unchecked, h, buf, 0, pos)).
							To(Equal(starts[pos]), "position %d", pos)
					}
				},
				Entry("a sample over a whole block", []int{70_000, 10, 200_000, 9}, 16),
				Entry(
					"a run of blocks with no start",
					[]int{3, 4, 400_000, 5, 6},
					segment.BlockSize,
				),
				Entry("a length that crosses a block end",
					[]int{segment.BlockSize - 6, 100, 66_000, 2}, 16),
				Entry("a sample that starts at a block start",
					[]int{segment.BlockSize - 4, 5, segment.BlockSize - 9, 1}, 64),
				Entry("many small samples", repeat(13, 20_000), segment.BlockSize),
				Entry("samples in the tail block only", []int{1, 2, 3}, 16),
				Entry("one block per sample", repeat(segment.BlockSize-4, 6), 16),
			)

			DescribeTable(
				"Should count the whole samples between a sample and an offset",
				func(sizes []int, bufSize int) {
					stream, starts := write(sizes...)
					buf := make([]byte, bufSize)
					ends := append(slices.Clone(starts[1:]), int64(len(stream)))
					n := len(starts)
					step := max(1, n/20)
					for i := 0; i < n; i += step {
						tos := []int64{starts[i], int64(len(stream))}
						for j := i; j < n; j += step {
							tos = append(tos, ends[j]-1, ends[j], min(
								ends[j]+3,
								int64(len(stream)),
							))
						}
						for b := int64(0); b < int64(len(stream)); b += segment.BlockSize {
							tos = append(tos, max(b, starts[i]))
						}
						for _, rd := range []*segment.Reader{
							unchecked,
							segment.NewReader(nil),
						} {
							for _, to := range tos {
								want := 0
								for _, end := range ends[i:] {
									if end > to {
										break
									}
									want++
								}
								Expect(committed(stream).CountWithin(
									rd,
									h,
									buf,
									starts[i],
									to,
								)).To(Equal(uint32(want)), "sample %d to %d", i, to)
							}
						}
					}
				},
				Entry("a sample over a whole block", []int{70_000, 10, 200_000, 9}, 16),
				Entry(
					"a run of blocks with no start",
					[]int{3, 4, 400_000, 5, 6},
					segment.BlockSize,
				),
				Entry("a last sample over many blocks", []int{3, 4, 400_000}, 16),
				Entry("a length that crosses a block end",
					[]int{segment.BlockSize - 6, 100, 66_000, 2}, 16),
				Entry("a sample that starts at a block start",
					[]int{segment.BlockSize - 4, 5, segment.BlockSize - 9, 1}, 64),
				Entry("many small samples", repeat(13, 20_000), segment.BlockSize),
				Entry("samples in the tail block only", []int{1, 2, 3}, 16),
				Entry("one block per sample", repeat(segment.BlockSize-4, 6), 16),
			)

			DescribeTable(
				"Should find the start of the sample k positions after each sample",
				func(sizes []int, bufSize int) {
					stream, starts := write(sizes...)
					buf := make([]byte, bufSize)
					n := len(starts)
					step := max(1, n/50)
					for i := 0; i < n; i += step {
						for _, k := range []int{0, 1, n/3 - i, n - 1 - i} {
							if k < 0 || i+k >= n {
								continue
							}
							Expect(committed(stream).SeekFrom(
								unchecked,
								h,
								buf,
								starts[i],
								uint32(k),
							)).To(Equal(starts[i+k]), "sample %d, k %d", i, k)
						}
					}
				},
				Entry("a sample over a whole block", []int{70_000, 10, 200_000, 9}, 16),
				Entry(
					"a run of blocks with no start",
					[]int{3, 4, 400_000, 5, 6},
					segment.BlockSize,
				),
				Entry("a length that crosses a block end",
					[]int{segment.BlockSize - 6, 100, 66_000, 2}, 16),
				Entry("a sample that starts at a block start",
					[]int{segment.BlockSize - 4, 5, segment.BlockSize - 9, 1}, 64),
				Entry("many small samples", repeat(13, 20_000), segment.BlockSize),
				Entry("samples in the tail block only", []int{1, 2, 3}, 16),
				Entry("one block per sample", repeat(segment.BlockSize-4, 6), 16),
			)

			It(
				"Should find a sample far after another by the trailers of a few blocks "+
					"and two windows",
				func() {
					stream, starts := write(repeat(segment.BlockSize/2-4, 200)...)
					r := &countingReader{ReaderAt: h}
					buf := make([]byte, segment.BlockSize)
					Expect(
						committed(stream).SeekFrom(unchecked, r, buf, starts[11], 130),
					).
						To(Equal(starts[141]))
					Expect(r.reads).To(BeNumerically("<=", 12))
				},
			)

			It(
				"Should refuse a trailer that counts more samples than the segment",
				func() {
					stream, _ := write(repeat(1000, 200)...)
					change(1, 0, 9999)
					Expect(
						committed(stream).SeekFrom(
							unchecked,
							h,
							make([]byte, 16),
							0,
							150,
						),
					).
						Error().
						To(And(
							MatchError(place.ErrCorrupt),
							MatchError(ContainSubstring("starts past the length")),
						))
				},
			)

			It(
				"Should refuse to count over a trailer that counts no more samples than "+
					"the block of the first sample",
				func() {
					stream, starts := write(repeat(1000, 400)...)
					change(4, 0, 1)
					Expect(committed(stream).CountWithin(
						unchecked,
						h,
						make([]byte, 16),
						starts[70],
						5*segment.BlockSize-1,
					)).Error().To(SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring("segment block 4 counts 1 samples "+
							"before it")),
					))
				},
			)

			// Each segment has more than 256 full blocks, so a search that only halves
			// them reads at least 8 trailers.
			DescribeTable("Should read few trailers to find a sample",
				func(sizes []int, limit int) {
					stream, starts := write(sizes...)
					Expect(len(stream)).To(BeNumerically(">", 256*segment.BlockSize))
					buf := make([]byte, 64)
					for pos := 0; pos < len(starts); pos += 1 + len(starts)/500 {
						r := &trailerCounter{ReaderAt: h}
						Expect(committed(stream).SeekFrom(
							unchecked, r, buf, 0, uint32(pos),
						)).To(Equal(starts[pos]))
						Expect(r.n).To(BeNumerically("<=", limit), "position %d", pos)
					}
				},
				Entry("samples of one size", repeat(1_000, 17_000), 6),
				Entry("a large sample among many small ones", func() []int {
					sizes := repeat(8_000, 2_200)
					for i := 0; i < len(sizes); i += 60 {
						sizes[i] = 50_000
					}
					return sizes
				}(), 8),
				Entry("small samples, then large ones",
					append(repeat(20, 20_000), repeat(30_000, 600)...), 16),
			)

			// trailer is a change to field off (0 first_pos, 4 first_off) of the
			// trailer of full block b.
			type trailer struct {
				b, off int64
				v      uint32
			}
			// allBut sets first_pos to v in each of n full blocks but block b.
			allBut := func(n, b int64, v uint32) []trailer {
				var t []trailer
				for i := range n {
					if i != b {
						t = append(t, trailer{i, 0, v})
					}
				}
				return t
			}

			// Each entry seeks 10 samples from sample 2, at the start of block 1. The
			// walk ends at sample 4, the start of block 2, whose trailer stays good.
			// The search for sample 12 then reads only the changed trailers that lead
			// it astray.
			DescribeTable(
				"Should refuse trailers that disagree with one another past the first "+
					"block that the walk reaches",
				func(changes []trailer, msg string) {
					stream, starts := write(repeat(segment.BlockSize/2-4, 200)...)
					for _, c := range changes {
						change(c.b, c.off, c.v)
					}
					Expect(
						committed(stream).SeekFrom(
							unchecked,
							h,
							make([]byte, 16),
							starts[2],
							10,
						),
					).Error().To(SatisfyAll(
						MatchError(place.ErrCorrupt),
						MatchError(ContainSubstring(msg)),
					))
				},
				Entry("every block but block 2 counts more samples before it",
					allBut(100, 2, 1<<31), "segment block 0 counts samples before it"),
				Entry(
					"block 6 starts no sample, and blocks 0, 1, and 5 count too many",
					[]trailer{
						{0, 0, 12},
						{1, 0, 12},
						{5, 0, 1 << 31},
						{6, 4, noStart},
					},
					"segment block 0 starts no sample",
				),
				Entry(
					"blocks 5 and 6 start no sample",
					[]trailer{{5, 4, noStart}, {6, 4, noStart}},
					"segment block 5 starts no sample, but the block after it counts more",
				),
			)

			DescribeTable("Should find each sample start with checks, as with none",
				func(sizes []int) {
					stream, starts := write(sizes...)
					rd := segment.NewReader(nil)
					buf := make([]byte, 16)
					for pos := range uint32(len(starts)) {
						Expect(committed(stream).SeekFrom(rd, h, buf, 0, pos)).
							To(Equal(starts[pos]), "position %d", pos)
					}
				},
				Entry("a sample over a whole block", []int{70_000, 10, 200_000, 9}),
				Entry("one block per sample", repeat(segment.BlockSize-4, 6)),
			)

			// The walk from sample 0 ends at sample 2, the first start of block 1, so
			// the seek reads the trailer of block 1 first.
			DescribeTable("Should read a trailer that fails its check once again",
				func(rd *segment.Reader) {
					stream, starts := write(repeat(segment.BlockSize/2-4, 20)...)
					at := varCfg.FileOffset(2*segment.BlockSize) - 16
					bad := &flipReader{ReaderAt: h, at: at, left: 1}
					Expect(
						committed(stream).SeekFrom(rd, bad, make([]byte, 16), 0, 15),
					).
						To(Equal(starts[15]))
				},
				Entry("with checked blocks", segment.NewReader(nil)),
				Entry("with no checks of blocks", unchecked),
			)

			refuseTwice := func(rd *segment.Reader) {
				stream, _ := write(repeat(segment.BlockSize/2-4, 20)...)
				at := varCfg.FileOffset(2*segment.BlockSize) - 16
				bad := &flipReader{ReaderAt: h, at: at, left: -1}
				Expect(committed(stream).SeekFrom(
					rd,
					bad,
					make([]byte, 16),
					0,
					15,
				)).Error().To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"trailer of segment block 1 of segment 3 of key 0 "+
							"fails two reads",
					)),
				))
				Expect(bad.reads).To(Equal(2))
			}
			DescribeTable("Should refuse a trailer that fails its check on two reads",
				refuseTwice,
				Entry("with checked blocks", segment.NewReader(nil)),
				Entry("with no checks of blocks", unchecked),
			)

			It("Should refuse a sample length in a block that fails its check", func() {
				stream, _ := write(5, 5, 5)
				bad := &flipReader{ReaderAt: h, at: 1, left: -1}
				Expect(committed(stream).SeekFrom(
					segment.NewReader(nil),
					bad,
					make([]byte, 16),
					0,
					2,
				)).Error().To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("fails two reads")),
				))
			})

			It("Should refuse a sample length that runs past the segment", func() {
				stream, starts := write(5, 5, 5)
				Expect(
					h.WriteAt(binary.LittleEndian.AppendUint32(nil, 1<<20), starts[1]),
				).
					To(Equal(4))
				buf := make([]byte, 16)
				Expect(committed(stream).SeekFrom(unchecked, h, buf, 0, 2)).
					Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("sample 2 at stream offset")),
				))
			})
		})
	}
})
