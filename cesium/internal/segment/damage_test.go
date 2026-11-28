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

var _ = Describe("Damage", func() {
	var (
		fs     xfs.FS
		budget *segment.Budget
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		budget = MustSucceed(segment.NewBudget(4, 4, segment.GoExecutor))
	})
	// commit writes stream to a new segment of c and returns its commit.
	commit := func(c segment.Config, stream []byte) (int64, uint32) {
		GinkgoHelper()
		h := MustSucceed(budget.CreateHeld(fs, "3.seg"))
		w := segment.NewWriter(h, c)
		Expect(w.Write(stream)).To(Succeed())
		length, crc := w.Commit()
		Expect(h.Close()).To(Succeed())
		return int64(length), crc
	}
	// zeroEnd zeroes the committed bytes of the 4 KiB disk block that holds the end of
	// the segment of c at length, as a crash during the next sync can.
	zeroEnd := func(c segment.Config, length int64) {
		GinkgoHelper()
		end := c.FileOffset(length)
		f := MustSucceed(fs.Open("3.seg", os.O_RDWR))
		MustSucceed(f.WriteAt(make([]byte, end-end&^4095), end&^4095))
		Expect(f.Close()).To(Succeed())
	}
	damage := func(c segment.Config, length int64, crc uint32) (int64, bool) {
		GinkgoHelper()
		h := budget.Open(fs, "3.seg")
		defer func() { Expect(h.Close()).To(Succeed()) }()
		s := segment.Committed{Config: c, Length: length, TailCRC: crc}
		return MustSucceed2(s.Damage(h))
	}
	variable, _ := samples(10, 3*segment.BlockSize, 7, 2*segment.BlockSize+60, 5)

	It("Should find damage in a committed tail whose every read fails", func() {
		length, crc := commit(cfg, pattern(100))
		h := budget.Open(fs, "3.seg")
		defer func() { Expect(h.Close()).To(Succeed()) }()
		s := segment.Committed{Config: cfg, Length: length, TailCRC: crc}
		r := &flipReader{ReaderAt: h, at: 50, left: -1}
		from, damaged := MustSucceed2(s.Damage(r))
		Expect(damaged).To(BeTrue())
		Expect(from).To(BeZero())
		Expect(r.reads).To(Equal(2))
	})

	It("Should find no damage in a segment that no commit wrote", func() {
		commit(cfg, nil)
		// The state stores a TailCRC of 0 for a segment that no commit wrote.
		_, damaged := damage(cfg, 0, 0)
		Expect(damaged).To(BeFalse())
	})

	DescribeTable("Should find no damage in an intact segment",
		func(c segment.Config, stream []byte) {
			length, crc := commit(c, stream)
			_, damaged := damage(c, length, crc)
			Expect(damaged).To(BeFalse())
		},
		Entry("fixed density, inside a block", cfg, pattern(5000)),
		Entry("fixed density, on a block edge", cfg, pattern(2*segment.BlockSize)),
		Entry("fixed density, past a block edge", cfg, pattern(2*segment.BlockSize+50)),
		Entry("variable density", varCfg, variable),
	)

	DescribeTable(
		"Should cut damage at the end of the last full block that passes its check",
		func(c segment.Config, n int, from int64) {
			length, crc := commit(c, pattern(n))
			zeroEnd(c, length)
			gotFrom, damaged := damage(c, length, crc)
			Expect(damaged).To(BeTrue())
			Expect(gotFrom).To(Equal(from))
		},
		Entry("in a tail with no full block before it", cfg, 5000, int64(0)),
		Entry(
			"in the middle of a tail, keeping every earlier full block",
			cfg,
			2*segment.BlockSize+10000,
			int64(2*segment.BlockSize),
		),
		Entry(
			"in the tail and the trailer of the last full block",
			cfg,
			segment.BlockSize+50,
			int64(0),
		),
		Entry(
			"in the tail and the data of the last full block",
			cfg,
			2*segment.BlockSize+50,
			int64(segment.BlockSize),
		),
		Entry(
			"in the last full block, when the tail is empty",
			cfg,
			2*segment.BlockSize,
			int64(segment.BlockSize),
		),
	)
})

var _ = Describe("Cut", func() {
	var (
		fs     xfs.FS
		budget *segment.Budget
		h      *segment.Handle
	)
	stream, _ := samples(10, 5, 300, 7)
	BeforeEach(func() {
		fs = xfs.NewMem()
		budget = MustSucceed(segment.NewBudget(4, 4, segment.GoExecutor))
		h = MustSucceed(budget.CreateHeld(fs, "3.seg"))
		w := segment.NewWriter(h, varCfg)
		Expect(w.Write(stream)).To(Succeed())
		w.Commit()
		DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
	})

	DescribeTable(
		"Should stop at the first fixed-density sample with a byte at or after the "+
			"damage, or at sample k",
		func(k uint32, from int64, wantK uint32) {
			s := segment.Committed{Config: cfg, Length: 80 + 8*100}
			gotK, off := MustSucceed2(s.Cut(h, 80, 100, k, from))
			Expect(gotK).To(Equal(wantK))
			Expect(off).To(Equal(80 + 8*int64(wantK)))
		},
		Entry("inside a sample", uint32(100), int64(123), uint32(5)),
		Entry("on a sample start", uint32(100), int64(120), uint32(5)),
		Entry("before sample k", uint32(2), int64(123), uint32(2)),
		Entry("at the pointer start", uint32(100), int64(80), uint32(0)),
	)

	DescribeTable("Should cut no sample of a pointer that starts at or after from",
		func(c segment.Config, from int64) {
			s := segment.Committed{Config: c, Length: int64(len(stream))}
			gotK, off := MustSucceed2(s.Cut(h, 100, 4, 4, from))
			Expect(gotK).To(BeZero())
			Expect(off).To(Equal(int64(100)))
		},
		Entry("fixed density, from before the pointer", cfg, int64(50)),
		Entry("variable density, from before the pointer", varCfg, int64(50)),
		Entry("variable density, from at the pointer", varCfg, int64(100)),
	)

	DescribeTable(
		"Should stop at the first variable-density sample with a byte at or after a "+
			"block edge, reading no byte from it on",
		func(sizes []int, k, wantK uint32) {
			stream, starts := samples(sizes...)
			h := MustSucceed(budget.CreateHeld(fs, "4.seg"))
			DeferCleanup(func() { Expect(h.Close()).To(Succeed()) })
			w := segment.NewWriter(h, varCfg)
			Expect(w.Write(stream)).To(Succeed())
			w.Commit()
			from := int64(segment.BlockSize)
			f := MustSucceed(fs.Open("4.seg", os.O_RDWR))
			garbage := make([]byte, int64(len(stream))-from)
			for i := range garbage {
				garbage[i] = 0xFF
			}
			MustSucceed(f.WriteAt(garbage, varCfg.FileOffset(from)))
			Expect(f.Close()).To(Succeed())
			s := segment.Committed{Config: varCfg, Length: int64(len(stream))}
			gotK, off := MustSucceed2(s.Cut(h, 0, uint32(len(sizes)), k, from))
			Expect(gotK).To(Equal(wantK))
			Expect(off).To(Equal(starts[wantK]))
		},
		// Each layout puts the block edge where the entry names it.
		Entry("inside a sample body", []int{10, 65530, 7}, uint32(3), uint32(1)),
		Entry("on a sample start", []int{10, 65518, 7}, uint32(3), uint32(2)),
		Entry("inside a sample length", []int{10, 65516, 7}, uint32(3), uint32(2)),
		Entry("at the end of a sample", []int{10, 65519, 7}, uint32(3), uint32(1)),
		Entry("before sample k", []int{10, 65530, 7}, uint32(1), uint32(1)),
	)
})
