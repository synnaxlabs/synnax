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
		budget = MustSucceed(segment.NewBudget(4, 4, goExec))
	})
	// commit writes stream to a new segment of c and returns its commit.
	commit := func(c segment.Config, stream []byte) (int64, uint32) {
		GinkgoHelper()
		h := MustSucceed(budget.CreateHeld(fs, "3.seg"))
		w := MustSucceed(segment.NewWriter(h, c))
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
		start := (end - 1) &^ 4095
		f := MustSucceed(fs.Open("3.seg", os.O_RDWR))
		MustSucceed(f.WriteAt(make([]byte, end-start), start))
		Expect(f.Close()).To(Succeed())
	}
	damage := func(c segment.Config, length int64, crc uint32) (int64, bool, bool) {
		GinkgoHelper()
		h := budget.Open(fs, "3.seg")
		defer func() { Expect(h.Close()).To(Succeed()) }()
		s := segment.Committed{Config: c, Length: length, TailCRC: crc}
		from, damaged, fullFailed, err := s.Damage(segment.NewReader(nil), h)
		Expect(err).ToNot(HaveOccurred())
		return from, damaged, fullFailed
	}
	variable, _ := samples(10, 3*segment.BlockSize, 7, 2*segment.BlockSize+60, 5)

	DescribeTable("Should find no damage in an intact segment",
		func(c segment.Config, stream []byte) {
			length, crc := commit(c, stream)
			_, damaged, _ := damage(c, length, crc)
			Expect(damaged).To(BeFalse())
		},
		Entry("fixed density, inside a block", cfg, pattern(5000)),
		Entry("fixed density, on a block edge", cfg, pattern(2*segment.BlockSize)),
		Entry("fixed density, past a block edge", cfg, pattern(2*segment.BlockSize+50)),
		Entry("variable density", varCfg, variable),
	)

	DescribeTable(
		"Should find damage from the start of the first block that fails",
		func(c segment.Config, n int, from int64, fullFailed bool) {
			length, crc := commit(c, pattern(n))
			zeroEnd(c, length)
			gotFrom, damaged, gotFull := damage(c, length, crc)
			Expect(damaged).To(BeTrue())
			Expect(gotFrom).To(Equal(from))
			Expect(gotFull).To(Equal(fullFailed))
		},
		Entry("in the tail", cfg, 5000, int64(0), false),
		Entry(
			"in the trailer of the last full block, which is lost",
			cfg,
			segment.BlockSize+50,
			int64(0),
			true,
		),
		Entry(
			"in the data of the last full block, whose trailer is lost",
			cfg,
			2*segment.BlockSize+50,
			int64(segment.BlockSize),
			true,
		),
		Entry(
			"in the last trailer, when the end is on a disk block edge",
			cfg,
			segment.BlockSize+4092,
			int64(0),
			true,
		),
		Entry(
			"in the last full block, when the tail is empty",
			cfg,
			2*segment.BlockSize,
			int64(segment.BlockSize),
			true,
		),
	)
})
