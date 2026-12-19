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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// flipOnce flips a bit at file offset at in the first read that covers it.
type flipOnce struct {
	io.ReaderAt
	at      int64
	flipped bool
}

func (r *flipOnce) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.ReaderAt.ReadAt(p, off)
	if !r.flipped && r.at >= off && r.at < off+int64(n) {
		p[r.at-off] ^= 1
		r.flipped = true
	}
	return n, err
}

var _ = Describe("Damage reread check", func() {
	It("Should find no damage in a committed tail whose first read fails its check",
		func() {
			budget := MustSucceed(segment.NewBudget(1, 1, goExec))
			h := MustSucceed(budget.Create(xfs.NewMem(), "3.seg"))
			w := MustSucceed(segment.NewWriter(h, cfg))
			Expect(w.Write(pattern(100))).To(Succeed())
			length, tail := w.Commit()
			com := segment.Committed{
				Config:  cfg,
				Key:     6,
				Length:  int64(length),
				TailCRC: tail,
			}
			// A read fault that a second read does not repeat, as a checked read
			// allows for.
			r := &flipOnce{ReaderAt: h, at: cfg.FileOffset(50)}
			_, damaged, lost, err := com.Damage(segment.NewReader(nil), r)
			Expect(err).ToNot(HaveOccurred())
			Expect(lost).To(BeFalse())
			Expect(r.flipped).To(BeTrue())
			Expect(damaged).To(BeFalse())
			Expect(h.Close()).To(Succeed())
		},
	)
})
