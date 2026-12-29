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
	"runtime"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The values below copy the constants of the format.
const (
	fixedTrailer        = 4
	noStart      uint32 = 0xFFFFFFFF
	version      uint16 = 1
)

var (
	cfg = segment.Config{
		DB:       7,
		ID:       3,
		DataType: 4,
		Clock:    0x00200001,
		Version:  version,
	}
	varCfg = segment.Config{
		DB:       7,
		ID:       3,
		DataType: 9,
		Clock:    0x00200001,
		Version:  version,
		Variable: true,
	}
	keyframeCfg = segment.Config{
		DB:       7,
		ID:       3,
		DataType: uint8(telem.CodeOf(telem.VideoT)),
		Clock:    0x00200001,
		Version:  segment.KeyframeVersion,
		Variable: true,
	}
)

// pattern returns n bytes that differ from block to block.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/segment.BlockSize)
	}
	return b
}

// placeAt returns the place of bytes at file offset off of the segment of c.
func placeAt(c segment.Config, off int64) place.Place {
	return place.Segment(
		c.DB,
		c.ID,
		uint64(off),
		override.Numeric(version, c.Version),
		c.DataType,
		c.Clock,
	)
}

// samples returns the stream of variable-density samples with the body sizes, and the
// stream offset where each starts.
func samples(sizes ...int) (stream []byte, starts []int64) {
	for i, size := range sizes {
		starts = append(starts, int64(len(stream)))
		stream = binary.LittleEndian.AppendUint32(stream, uint32(size))
		for j := range size {
			stream = append(stream, byte(i+j*3))
		}
	}
	return stream, starts
}

// expectVariableTrailers expects the trailer of each full block in file bytes b of a
// stream whose samples start at starts.
func expectVariableTrailers(b, stream []byte, starts []int64) {
	GinkgoHelper()
	full := len(stream) / segment.BlockSize
	Expect(b).To(HaveLen(len(stream) + full*16))
	for blk := range full {
		lo, hi := int64(blk*segment.BlockSize), int64((blk+1)*segment.BlockSize)
		var pos uint32
		off := noStart
		for _, s := range starts {
			if s < lo {
				pos++
			} else if s < hi && off == noStart {
				off = uint32(s - lo)
			}
		}
		fileOff := varCfg.FileOffset(lo)
		block := b[fileOff : fileOff+segment.BlockSize]
		Expect(block).To(Equal(stream[lo:hi]))
		t := b[fileOff+segment.BlockSize : fileOff+segment.BlockSize+16]
		Expect(binary.LittleEndian.Uint32(t)).To(Equal(pos), "first_pos of %d", blk)
		Expect(binary.LittleEndian.Uint32(t[4:])).To(Equal(off), "first_off of %d", blk)
		Expect(binary.LittleEndian.Uint32(t[8:])).
			To(Equal(placeAt(varCfg, fileOff).Sum(block)))
		Expect(binary.LittleEndian.Uint32(t[12:])).
			To(Equal(placeAt(varCfg, fileOff+segment.BlockSize).Sum(t[:12])))
	}
}

var _ = Describe("Segment", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				fs     xfs.FS
				budget *segment.Budget
				h      *segment.Handle
			)
			BeforeEach(func() {
				fs = makeFS()
				budget = MustSucceed(segment.NewBudget(4, 4, goExec))
			})

			create := func(c segment.Config) *segment.Writer {
				GinkgoHelper()
				h = MustSucceed(budget.Create(fs, "3.seg"))
				return MustSucceed(segment.NewWriter(h, c))
			}

			fileBytes := func() []byte {
				GinkgoHelper()
				f := MustSucceed(fs.Open("3.seg", os.O_RDONLY))
				defer func() { Expect(f.Close()).To(Succeed()) }()
				return MustSucceed(io.ReadAll(f))
			}

			Describe("Fixed density", func() {
				It(
					"Should follow each full block with the checksum of the block at "+
						"its place",
					func() {
						w := create(cfg)
						data := pattern(2*segment.BlockSize + 10)
						Expect(w.Write(data)).To(Succeed())
						Expect(h.Close()).To(Succeed())
						b := fileBytes()
						Expect(b).To(HaveLen(len(data) + 2*fixedTrailer))
						first := b[:segment.BlockSize]
						Expect(binary.LittleEndian.Uint32(b[segment.BlockSize:])).
							To(Equal(placeAt(cfg, 0).Sum(first)))
						second := b[65_540 : 65_540+segment.BlockSize]
						Expect(
							binary.LittleEndian.Uint32(b[65_540+segment.BlockSize:]),
						).
							To(Equal(placeAt(cfg, 65_540).Sum(second)))
					},
				)

				It(
					"Should return the running checksum of the unfinished block at "+
						"a commit",
					func() {
						w := create(cfg)
						data := pattern(segment.BlockSize + 100)
						Expect(w.Write(data[:30])).To(Succeed())
						Expect(w.Write(data[30:])).To(Succeed())
						length, tail := w.Commit()
						Expect(length).To(Equal(uint32(len(data))))
						Expect(tail).
							To(Equal(
								placeAt(cfg, 65_540).Sum(data[segment.BlockSize:]),
							))
						Expect(h.Close()).To(Succeed())
					},
				)

				It(
					"Should give an empty block the checksum of its place alone",
					func() {
						w := create(cfg)
						Expect(w.Write(pattern(segment.BlockSize))).To(Succeed())
						_, tail := w.Commit()
						Expect(tail).To(Equal(placeAt(cfg, 65_540).Sum(nil)))
						Expect(h.Close()).To(Succeed())
					},
				)

				It(
					"Should give the pending length and checksum without committing them",
					func() {
						w := create(cfg)
						Expect(w.Write(pattern(20))).To(Succeed())
						length, tail := w.Commit()
						Expect(w.Write(pattern(30))).To(Succeed())
						pending, pendingTail := w.Pending()
						Expect(pending).To(Equal(uint32(50)))
						w.PutBack()
						back, backTail := w.Pending()
						Expect(
							[]uint32{back, backTail},
						).To(Equal([]uint32{length, tail}),
							"a put back returns to the last commit")
						Expect(w.Write(pattern(30))).To(Succeed())
						again, againTail := w.Commit()
						Expect([]uint32{again, againTail}).
							To(Equal([]uint32{pending, pendingTail}))
						Expect(h.Close()).To(Succeed())
					},
				)

				It(
					"Should put the length and checksum back to the last commit",
					func() {
						w := create(cfg)
						data := pattern(segment.BlockSize + 50)
						Expect(w.Write(data[:20])).To(Succeed())
						length, tail := w.Commit()
						Expect(w.Write(pattern(segment.BlockSize))).To(Succeed())
						w.PutBack()
						pending, _ := w.Pending()
						Expect(pending).To(Equal(length))
						Expect(w.Write(data[20:])).To(Succeed())
						again, againTail := w.Commit()
						Expect(again).To(Equal(uint32(len(data))))
						Expect(againTail).ToNot(Equal(tail))
						Expect(h.Close()).To(Succeed())
						b := fileBytes()
						Expect(binary.LittleEndian.Uint32(b[segment.BlockSize:])).
							To(Equal(placeAt(cfg, 0).Sum(data[:segment.BlockSize])))
					},
				)
			})

			It("Should copy nothing of a write that fills no block", func() {
				h = MustSucceed(budget.Create(nullFS{FS: fs}, "3.seg"))
				w := MustSucceed(segment.NewWriter(h, cfg))
				data := pattern(segment.BlockSize - 10)
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				Expect(w.Write(data)).To(Succeed())
				runtime.ReadMemStats(&after)
				Expect(after.TotalAlloc - before.TotalAlloc).
					To(BeNumerically("<", segment.BlockSize/4))
				Expect(h.Close()).To(Succeed())
			})

			It("Should stage at most one block and its trailer of a large write, and "+
				"write a last piece with nothing staged from the caller's bytes",
				func() {
					ops := opfs.New(fs)
					budget2 := MustSucceed(segment.NewBudget(1, 1, goExec))
					h2 := MustSucceed(budget2.Create(ops, "4.seg"))
					w := MustSucceed(segment.NewWriter(h2, cfg))
					Expect(w.Write(pattern(100))).To(Succeed())
					Expect(w.Write(pattern(3*segment.BlockSize + 50))).To(Succeed())
					Expect(w.Write(pattern(segment.BlockSize - 100))).To(Succeed())
					Expect(w.Write(pattern(10))).To(Succeed())
					Expect(h2.Close()).To(Succeed())
					Expect(ops.Sizes()).To(Equal([]int{
						100,
						segment.BlockSize - 100 + 4,
						segment.BlockSize + 4,
						segment.BlockSize + 4,
						150,
						segment.BlockSize - 150 + 4 + 50,
						10,
					}))
				})

			Describe("Variable density", func() {
				DescribeTable(
					"Should give each trailer the position and offset "+
						"of the first sample that starts in its block",
					func(sizes []int, split bool) {
						stream, starts := samples(sizes...)
						w := create(varCfg)
						if split {
							for i, s := range starts {
								end := int64(len(stream))
								if i+1 < len(starts) {
									end = starts[i+1]
								}
								Expect(w.Write(stream[s:end])).To(Succeed())
							}
						} else {
							Expect(w.Write(stream)).To(Succeed())
						}
						length, tail := w.Commit()
						Expect(h.Close()).To(Succeed())
						Expect(length).To(Equal(uint32(len(stream))))
						full := int64(
							len(stream) / segment.BlockSize * segment.BlockSize,
						)
						Expect(tail).To(Equal(
							placeAt(varCfg, varCfg.FileOffset(full)).Sum(stream[full:]),
						))
						expectVariableTrailers(fileBytes(), stream, starts)
					},
					Entry(
						"a sample over a whole block",
						[]int{70_000, 10, 200_000, 9},
						false,
					),
					Entry(
						"the same samples in one write each",
						[]int{70_000, 10, 200_000, 9},
						true,
					),
					Entry(
						"a length that crosses a block end",
						[]int{segment.BlockSize - 6, 100, 66_000},
						true,
					),
					Entry(
						"a sample that starts at a block start",
						[]int{segment.BlockSize - 4, 5, segment.BlockSize - 9, 1},
						false,
					),
					Entry("many small samples", repeat(3, 50_000), false),
					Entry("empty samples", repeat(0, 40_000), true),
				)

				It(
					"Should refuse a write that ends inside a sample and change "+
						"nothing",
					func() {
						stream, starts := samples(10, 70_000, 20)
						w := create(varCfg)
						Expect(w.Write(stream[:starts[1]])).To(Succeed())
						Expect(w.Write(stream[starts[1] : starts[1]+3])).To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("ends inside the length at 0")),
						))
						Expect(w.Write(stream[starts[1] : starts[2]-1])).To(SatisfyAll(
							MatchError(validate.ErrValidation),
							MatchError(ContainSubstring("ends inside a sample")),
						))
						pending, _ := w.Pending()
						Expect(int64(pending)).To(Equal(starts[1]))
						Expect(w.Write(stream[starts[1]:])).To(Succeed())
						Expect(h.Close()).To(Succeed())
						expectVariableTrailers(fileBytes(), stream, starts)
					},
				)

				It(
					"Should put the sample count and block state back to the last "+
						"commit",
					func() {
						old, _ := samples(5, 70_000)
						w := create(varCfg)
						Expect(w.Write(old[:9])).To(Succeed())
						w.Commit()
						Expect(w.Write(old[9:])).To(Succeed())
						w.PutBack()
						stream, starts := samples(5, 100, 140_000, 7)
						Expect(w.Write(stream[9:])).To(Succeed())
						Expect(h.Close()).To(Succeed())
						expectVariableTrailers(fileBytes(), stream, starts)
					},
				)
			})

			It("Should refuse to create a segment file that exists", func() {
				create(cfg)
				Expect(h.Close()).To(Succeed())
				Expect(budget.Create(fs, "3.seg")).Error().
					To(MatchError(ContainSubstring("exists")))
			})
		})
	}

	// newWriter returns the writer of a new segment with a stream limit of limit.
	newWriter := func(limit int64) (*segment.Writer, error) {
		GinkgoHelper()
		budget := MustSucceed(segment.NewBudget(1, 1, goExec))
		h := MustSucceed(budget.Create(xfs.NewMem(), "1.seg"))
		DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
		c := cfg
		c.MaxLength = limit
		return segment.NewWriter(h, c)
	}

	It("Should take a stream limit of 4 GiB less one byte, the most that a 32-bit "+
		"length holds", func() {
		MustSucceed(newWriter(1<<32 - 1))
	})

	DescribeTable("Should refuse a stream limit that is negative or past 4 GiB less "+
		"one byte", func(limit int64) {
		Expect(newWriter(limit)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("max_length")),
		))
	},
		Entry("negative", int64(-1)),
		Entry("4 GiB", int64(1<<32)),
	)

	It("Should take a write that ends one byte under the stream limit, and refuse "+
		"one that ends one byte past it", func() {
		const limit = 3 << 20
		budget := MustSucceed(segment.NewBudget(1, 1, goExec))
		h := MustSucceed(budget.Create(nullFS{FS: xfs.NewMem()}, "1.seg"))
		c := cfg
		c.MaxLength = limit
		w := MustSucceed(segment.NewWriter(h, c))
		chunk := make([]byte, 1<<20)
		for range 2 {
			Expect(w.Write(chunk)).To(Succeed())
		}
		Expect(w.Write(chunk[:1<<20-1])).To(Succeed())
		pending, _ := w.Pending()
		Expect(pending).To(BeEquivalentTo(limit - 1))
		Expect(w.Write(chunk[:2])).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"segment of 3145727 stream bytes cannot grow by 2 past its limit of "+
					"3145728",
			)),
		))
		pending, _ = w.Pending()
		Expect(pending).To(BeEquivalentTo(limit - 1))
		Expect(w.Write(chunk[:1])).To(Succeed())
		length, _ := w.Commit()
		Expect(length).To(Equal(uint32(limit)))
		Expect(w.Write(chunk[:1])).To(MatchError(validate.ErrValidation))
		Expect(h.Close()).To(Succeed())
	})

	DescribeTable("Should be encoded only when a read of its samples needs a Reader",
		func(version uint16, want bool) {
			Expect(segment.Config{Version: version}.Encoded()).To(Equal(want))
		},
		Entry("of an old file", uint16(0), false),
		Entry("raw", segment.RawVersion, false),
		Entry("of progressions", segment.ProgressionVersion, true),
		Entry("of key frames", segment.KeyframeVersion, false),
		Entry("packed", segment.PackedVersion, true),
	)

	// The files keep nothing, so the count leaves out OS file writes, which allocate in
	// the Go runtime on Windows.
	DescribeTable(
		"Should allocate nothing per write once its buffer has grown",
		func(c segment.Config, data []byte) {
			budget := MustSucceed(segment.NewBudget(1, 1, goExec))
			h := MustSucceed(budget.Create(nullFS{FS: xfs.NewMem()}, "1.seg"))
			w := MustSucceed(segment.NewWriter(h, c))
			Expect(w.Write(data)).To(Succeed())
			w.PutBack()
			var err error
			Expect(testing.AllocsPerRun(10, func() {
				err = errors.Join(err, w.Write(data))
				w.PutBack()
			})).To(BeZero())
			Expect(err).ToNot(HaveOccurred())
			Expect(h.Close()).To(Succeed())
		},
		Entry("fixed, inside a block", cfg, pattern(512)),
		Entry("fixed, over blocks", cfg, pattern(3*segment.BlockSize)),
		Entry("variable, over blocks", varCfg, first(samples(200_000, 7))),
		Entry("keyframes, over blocks", keyframeCfg, first(samples(200_000, 7))),
	)

	DescribeTable(
		"Should place stream offsets past the trailers of the blocks before them",
		func(c segment.Config, x, want int64) {
			Expect(c.FileOffset(x)).To(Equal(want))
		},
		Entry("start", cfg, int64(0), int64(0)),
		Entry("inside the first block", cfg, int64(65_535), int64(65_535)),
		Entry("start of the second block", cfg, int64(65_536), int64(65_540)),
		Entry("third block", cfg, int64(131_073), int64(131_081)),
		Entry("variable, inside the first block", varCfg, int64(65_535), int64(65_535)),
		Entry("variable, second block", varCfg, int64(65_536), int64(65_552)),
		Entry("variable, third block", varCfg, int64(131_073), int64(131_105)),
		Entry("keyframes, second block", keyframeCfg, int64(65_536), int64(65_556)),
		Entry("keyframes, third block", keyframeCfg, int64(131_073), int64(131_113)),
	)

	DescribeTable(
		"Should give the file offset of a stream range inside one block, and refuse one "+
			"that crosses a block end",
		func(c segment.Config, x int64, n int, want int64, inBlock bool) {
			got, ok := c.BlockOffset(x, n)
			Expect(ok).To(Equal(inBlock))
			Expect(got).To(Equal(want))
		},
		Entry("start", cfg, int64(0), 8, int64(0), true),
		Entry(
			"to the end of the first block",
			cfg,
			int64(65_528),
			8,
			int64(65_528),
			true,
		),
		Entry(
			"over the end of the first block",
			cfg,
			int64(65_532),
			8,
			int64(0),
			false,
		),
		Entry("start of the second block", cfg, int64(65_536), 8, int64(65_540), true),
		Entry("variable, second block", varCfg, int64(65_536), 4, int64(65_552), true),
		Entry("variable, over a block end", varCfg, int64(65_535), 4, int64(0), false),
	)
})

func first[A, B any](a A, _ B) A { return a }

// nullFS keeps no byte that its files write.
type nullFS struct{ xfs.FS }

func (f nullFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return nullFile{File: file}, nil
}

type nullFile struct{ xfs.File }

func (nullFile) WriteAt(p []byte, _ int64) (int, error) { return len(p), nil }

func repeat(size, n int) []int {
	s := make([]int, n)
	for i := range s {
		s[i] = size
	}
	return s
}
