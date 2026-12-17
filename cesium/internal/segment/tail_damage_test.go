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
	"bytes"
	"encoding/binary"
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type firstTailFault struct {
	io.ReaderAt
	offset int64
	reads  int
}

func (f *firstTailFault) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.ReaderAt.ReadAt(p, off)
	if off == f.offset {
		f.reads++
		if f.reads == 1 && n > 0 {
			p[0] ^= 1
		}
	}
	return n, err
}

var _ = Describe("Checking committed tail damage", func() {
	const block = segment.BlockSize
	createTail := func(dt telem.DataType, size int) (segment.Committed, []byte) {
		GinkgoHelper()
		fs := xfs.NewMem()
		b := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
		h := MustOpen(b.Create(fs, "tail.seg"))
		cfg := segment.Config{
			ID:       7,
			Clock:    1,
			DataType: uint8(telem.CodeOf(dt)),
			Variable: dt.IsVariable(),
		}
		w := MustSucceed(segment.NewWriter(h, cfg))
		data := make([]byte, size)
		if cfg.Variable {
			binary.LittleEndian.PutUint32(data, uint32(size-4))
		}
		Expect(w.Write(data)).To(Succeed())
		Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
		length, crc := w.Commit()
		Expect(int(length)).To(Equal(size))
		return segment.Committed{
			Config: cfg, Key: 2, Length: int64(length), TailCRC: crc,
		}, MustSucceed(xfs.ReadFile(fs, "tail.seg"))
	}

	DescribeTable("checking a transient failure",
		func(dt telem.DataType, size int, offset int64) {
			s, data := createTail(dt, size)
			r := &firstTailFault{ReaderAt: bytes.NewReader(data), offset: offset}
			from, damaged, fullFailed, err := s.Damage(segment.NewReader(nil), r)
			Expect(err).NotTo(HaveOccurred())
			Expect(damaged).To(BeFalse())
			Expect(fullFailed).To(BeFalse())
			Expect(from).To(BeZero())
			Expect(r.reads).To(Equal(2))
		},
		Entry("rereads the tail", telem.Int64T, 8192, int64(0)),
		Entry("rereads the preceding block", telem.Int64T, block+8, int64(0)),
		Entry("rereads the variable trailer", telem.StringT, block, int64(block)),
	)

	DescribeTable("locating a failed block",
		func(size, flip, short, from int, preceding bool) {
			s, data := createTail(telem.Int64T, size)
			if short != 0 {
				data = data[:len(data)-short]
			} else {
				data[flip] ^= 1
			}
			start, damaged, fullFailed, err := s.Damage(
				segment.NewReader(nil),
				bytes.NewReader(data),
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(damaged).To(BeTrue())
			Expect(start).To(Equal(int64(from)))
			Expect(fullFailed).To(Equal(preceding))
		},
		Entry("starts at the tail boundary", 14672, 14617, 0, 0, false),
		Entry("keeps a checked preceding block", block+8, block+4, 0, block, false),
		Entry("detects a short tail", block+8, 0, 1, block, false),
		Entry("detects a missing trailer", block, 0, 4, 0, true),
		Entry("locates bad full block data", block+8, 0, 0, 0, true),
	)

	It("checks the variable trailer even when the data checksum passes", func() {
		s, data := createTail(telem.StringT, block)
		data[block] ^= 1
		from, damaged, fullFailed, err := s.Damage(
			segment.NewReader(nil),
			bytes.NewReader(data),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(damaged).To(BeTrue())
		Expect(fullFailed).To(BeTrue())
		Expect(from).To(BeZero())
	})

	It("skips a preceding block outside the last disk block", func() {
		s, data := createTail(telem.Int64T, block+4096)
		data[block] ^= 1
		_, damaged, fullFailed, err := s.Damage(
			segment.NewReader(nil),
			bytes.NewReader(data),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(damaged).To(BeFalse())
		Expect(fullFailed).To(BeFalse())
	})

	It("keeps a missing file distinct from a short file", func() {
		s, _ := createTail(telem.Int64T, 8)
		b := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
		h := DeferClose(b.Open(xfs.NewMem(), "missing.seg"))
		from, damaged, fullFailed, err := s.Damage(segment.NewReader(nil), h)
		Expect(errors.Is(err, os.ErrNotExist)).To(BeTrue())
		Expect(errors.Is(err, place.ErrCorrupt)).To(BeTrue())
		Expect(from).To(BeZero())
		Expect(damaged).To(BeFalse())
		Expect(fullFailed).To(BeFalse())
	})
})
