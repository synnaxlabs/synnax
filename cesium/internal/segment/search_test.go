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
	"math"
	"os"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Search", func() {
	var fs xfs.FS
	BeforeEach(func() { fs = xfs.NewMem() })

	// write writes stream to a new file of the segment of c and returns its bytes.
	write := func(c segment.Config, stream []byte) []byte {
		GinkgoHelper()
		budget := MustSucceed(segment.NewBudget(4, 4, goExec))
		h := MustSucceed(budget.Create(fs, "3.seg"))
		w := MustSucceed(segment.NewWriter(h, c))
		Expect(w.Write(stream)).To(Succeed())
		w.Commit()
		Expect(h.Close()).To(Succeed())
		f := MustSucceed(fs.Open("3.seg", os.O_RDONLY))
		defer func() { Expect(f.Close()).To(Succeed()) }()
		return MustSucceed(io.ReadAll(f))
	}

	// search searches candidates in b, with tail when it is not nil.
	search := func(
		b []byte,
		tail *segment.Tail,
		candidates ...segment.Config,
	) (segment.Config, string) {
		GinkgoHelper()
		return MustSucceed2(
			segment.Search(readerAt(b), int64(len(b)), candidates, tail),
		)
	}
	// tailOf returns the tail of b, a file of the segment of c, at stream length n.
	tailOf := func(b []byte, c segment.Config, n int64) *segment.Tail {
		GinkgoHelper()
		return &segment.Tail{Length: n, CRC: MustSucceed(c.TailCRC(readerAt(b), n))}
	}

	other := cfg
	other.DataType = 5
	otherClock := cfg
	otherClock.Clock = 0x00200002
	wrongDB := cfg
	wrongDB.DB++

	It("Should find the config whose first block passes", func() {
		b := write(cfg, pattern(3*segment.BlockSize+9))
		found, reason := search(b, nil, other, otherClock, varCfg, keyframeCfg, cfg)
		Expect(reason).To(BeEmpty())
		Expect(found).To(Equal(cfg))
	})

	It("Should find a variable-density config among fixed ones", func() {
		stream, _ := samples(70_000, 9)
		b := write(varCfg, stream)
		found, reason := search(b, nil, other, cfg, varCfg)
		Expect(reason).To(BeEmpty())
		Expect(found).To(Equal(varCfg))
	})

	DescribeTable("Should tell the formats of one data type apart",
		func(v uint16) {
			raw, c := keyframeCfg, keyframeCfg
			raw.Version, c.Version = segment.RawVersion, v
			stream, _ := samples(70_000, 9)
			found, reason := search(write(c, stream), nil, raw, keyframeCfg)
			Expect(reason).To(BeEmpty())
			Expect(found).To(Equal(c))
		},
		Entry("raw", segment.RawVersion),
		Entry("with keyframes", segment.KeyframeVersion),
	)

	It("Should find the config from a later block when the first fails", func() {
		b := write(cfg, pattern(2*segment.BlockSize))
		b[5] ^= 0xFF
		found, reason := search(b, nil, other, cfg)
		Expect(reason).To(BeEmpty())
		Expect(found).To(Equal(cfg))
	})

	DescribeTable("Should give why it finds no config",
		func(n int, change func([]byte), reason string, candidates ...segment.Config) {
			b := write(cfg, pattern(n))
			change(b)
			found, got := search(b, nil, candidates...)
			Expect(got).To(Equal(reason))
			Expect(found).To(Equal(segment.Config{}))
		},
		Entry("no full block", segment.BlockSize-1, func([]byte) {},
			"it holds no full block", cfg),
		Entry("no candidate passes", 2*segment.BlockSize, func([]byte) {},
			"no candidate passes a full block", other, otherClock),
		Entry("no block passes", segment.BlockSize, func(b []byte) { b[0] ^= 1 },
			"no candidate passes a full block", cfg),
		Entry("two candidates pass", segment.BlockSize, func([]byte) {},
			"type 4 with clock 2097153 and type 4 with clock 2097153 both pass "+
				"block 0", cfg, cfg),
	)

	DescribeTable("Should not pass a full block of text",
		func(changed int) {
			stream, _ := samples(70_000, 9)
			b := write(varCfg, stream)
			b[changed] ^= 1
			found, reason := search(b, nil, varCfg)
			Expect(reason).To(Equal("no candidate passes a full block"))
			Expect(found).To(Equal(segment.Config{}))
		},
		Entry("with a changed byte", 5),
		Entry("with a changed byte in its trailer", segment.BlockSize),
		Entry("with a changed checksum of its trailer", segment.BlockSize+12),
	)

	DescribeTable("Should find the config of a file with no full block by its tail",
		func(c segment.Config) {
			stream := pattern(40)
			if c.Variable {
				stream, _ = samples(40, 9)
			}
			b := write(c, stream)
			// The file holds later bytes than the tail.
			tail := tailOf(b, c, int64(len(stream)-8))
			found, reason := search(
				b,
				tail,
				other,
				otherClock,
				varCfg,
				keyframeCfg,
				cfg,
			)
			Expect(reason).To(BeEmpty())
			Expect(found).To(Equal(c))
		},
		Entry("of a fixed-density type", cfg),
		Entry("of a variable-density type", varCfg),
		Entry("of a type with keyframes", keyframeCfg),
	)

	DescribeTable("Should find the config by the tail when no full block passes",
		func(n int) {
			b := write(cfg, pattern(n))
			tail := tailOf(b, cfg, int64(n))
			b[5] ^= 0xFF
			found, reason := search(b, tail, other, cfg)
			Expect(reason).To(BeEmpty())
			Expect(found).To(Equal(cfg))
		},
		Entry("and the tail holds bytes", segment.BlockSize+40),
		Entry("and the tail is empty", segment.BlockSize),
	)

	DescribeTable("Should give why it finds no config by the tail",
		func(change func([]byte) []byte, reason string, candidates ...segment.Config) {
			b := write(cfg, pattern(40))
			tail := tailOf(b, cfg, 40)
			found, got := search(change(b), tail, candidates...)
			Expect(got).To(Equal(reason))
			Expect(found).To(Equal(segment.Config{}))
		},
		Entry("no candidate passes", func(b []byte) []byte { return b },
			"no candidate passes a block", other, otherClock, varCfg),
		Entry("a byte of it changed", func(b []byte) []byte {
			b[0] ^= 1
			return b
		}, "no candidate passes a block", cfg),
		Entry("the file ends before it", func(b []byte) []byte { return b[:39] },
			"no candidate passes a block", cfg, varCfg),
		Entry("two candidates pass", func(b []byte) []byte { return b },
			"type 4 with clock 2097153 and type 4 with clock 2097153 both pass "+
				"block 0", cfg, cfg),
	)

	Describe("Many candidates", func() {
		// every holds a config of each data type for each of four clocks. The search
		// checks so many in another way than a few.
		var every []segment.Config
		for code := range telem.DataTypeCode(math.MaxUint8) {
			dt := code.DataType()
			if dt == "" {
				continue
			}
			for clock := range uint32(4) {
				c := cfg
				c.DataType, c.Variable = uint8(code), dt.IsVariable()
				c.Version = segment.VersionOf(c.DataType)
				c.Clock += clock
				every = append(every, c)
			}
		}

		DescribeTable("Should find the config of each data type, as among a few",
			func(n int, tailed bool) {
				Expect(len(every)).To(BeNumerically(">", 40))
				for _, c := range every {
					stream := pattern(n)
					if c.Variable {
						stream, _ = samples(n, 9)
					}
					b := write(c, stream)
					var tail *segment.Tail
					if tailed {
						tail = tailOf(b, c, int64(len(stream)))
					}
					found, reason := search(b, tail, every...)
					Expect(reason).To(BeEmpty())
					Expect(found).To(Equal(c))
					few, reason := search(b, tail, wrongDB, c)
					Expect(reason).To(BeEmpty())
					Expect(few).To(Equal(found))
					Expect(fs.Remove("3.seg")).To(Succeed())
				}
			},
			Entry("by the first full block", 2*segment.BlockSize, false),
			Entry("by a tail of one byte", 1, true),
			Entry("by a tail of an odd length", 1237, true),
			Entry("by a tail past a full block", segment.BlockSize+5, true),
		)

		It("Should give that two of them pass", func() {
			b := write(cfg, pattern(segment.BlockSize))
			_, reason := search(b, nil, append(slices.Clone(every), cfg)...)
			Expect(reason).To(Equal("type 4 with clock 2097153 and type 4 with clock " +
				"2097153 both pass block 0"))
		})

		It("Should give that none of them passes", func() {
			b := write(cfg, pattern(segment.BlockSize))
			b[7] ^= 1
			_, reason := search(b, nil, every...)
			Expect(reason).To(Equal("no candidate passes a full block"))
		})
	})

	DescribeTable("Should return the error of a read",
		func(size int64, tail *segment.Tail, read string) {
			failing := failingReader{err: errors.New("disk gone")}
			Expect(segment.Search(failing, size, []segment.Config{cfg}, tail)).Error().
				To(MatchError(SatisfyAll(
					ContainSubstring(read),
					ContainSubstring("disk gone"),
				)))
		},
		Entry("of a full block", int64(2*segment.BlockSize+8), nil, "read of block 0"),
		Entry("of the last block", int64(40), &segment.Tail{Length: 40},
			"read of the last block"),
	)
})

// readerAt reads b.
type readerAt []byte

func (b readerAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(b)) {
		return 0, io.EOF
	}
	n := copy(p, b[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// failingReader fails each read with err.
type failingReader struct{ err error }

func (r failingReader) ReadAt([]byte, int64) (int, error) { return 0, r.err }
