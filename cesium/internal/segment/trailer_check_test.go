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
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a variable trailer that fails its own checksum", func() {
	var (
		fs     xfs.FS
		budget *segment.Budget
		s      segment.Committed
	)
	// The stream ends 6 bytes into block 2, so the disk block of the end starts in
	// block 1, the last full block.
	stream, _ := samples(2*segment.BlockSize-6, 4)
	BeforeEach(func() {
		fs = xfs.NewMem()
		budget = MustSucceed(segment.NewBudget(4, 4, goExec))
		h := MustSucceed(budget.CreateHeld(fs, "3.seg"))
		w := MustSucceed(segment.NewWriter(h, varCfg))
		Expect(w.Write(stream)).To(Succeed())
		length, crc := w.Commit()
		Expect(h.Close()).To(Succeed())
		s = segment.Committed{Config: varCfg, Length: int64(length), TailCRC: crc}
		// Flip a byte of first_pos in the trailer of block 1. The crc of the block data
		// stays intact, so only the checksum of the trailer finds the flip.
		at := varCfg.FileOffset(2*segment.BlockSize) - 16
		f := MustSucceed(fs.Open("3.seg", os.O_RDWR))
		b := make([]byte, 1)
		MustSucceed(f.ReadAt(b, at))
		b[0] ^= 0xFF
		MustSucceed(f.WriteAt(b, at))
		Expect(f.Close()).To(Succeed())
	})

	It("Should find damage in the last full block", func() {
		h := budget.Open(fs, "3.seg")
		defer func() { Expect(h.Close()).To(Succeed()) }()
		from, damaged, lost, err := s.Damage(segment.NewReader(nil), h)
		Expect(err).ToNot(HaveOccurred())
		Expect(lost).To(BeTrue())
		Expect(damaged).To(BeTrue())
		Expect(from).To(Equal(int64(segment.BlockSize)))
	})

	It("Should refuse to resume the segment", func() {
		h := MustSucceed(budget.OpenHeld(fs, "3.seg"))
		defer func() { Expect(h.Close()).To(Succeed()) }()
		Expect(
			segment.Resume(segment.NewReader(nil), h, s),
		).Error().
			To(MatchError(place.ErrCorrupt))
	})
})
