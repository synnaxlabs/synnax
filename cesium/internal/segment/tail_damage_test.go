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
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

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
			Version:  segment.VersionOf(uint8(telem.CodeOf(dt))),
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

	// The read of a full block covers its trailer too, but checks only the block. So a
	// trailer entry flips two reads to reach the read of the trailer.
	DescribeTable("checking a transient failure",
		func(dt telem.DataType, size int, offset int64, flips int) {
			s, data := createTail(dt, size)
			r := &flipReader{ReaderAt: bytes.NewReader(data), at: offset, left: flips}
			from, damaged, fullFailed, err := s.Damage(segment.NewReader(nil), r)
			Expect(err).NotTo(HaveOccurred())
			Expect(damaged).To(BeFalse())
			Expect(fullFailed).To(BeFalse())
			Expect(from).To(BeZero())
			Expect(r.reads).To(Equal(flips + 1))
		},
		Entry("rereads the tail", telem.Int64T, 8192, int64(0), 1),
		Entry("rereads the preceding block", telem.Int64T, block+8, int64(0), 1),
		Entry("rereads the variable trailer", telem.StringT, block, int64(block), 2),
		Entry("rereads the keyframe trailer", telem.VideoT, block, int64(block), 2),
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

	DescribeTable("checks the trailer even when the data checksum passes", func(
		dt telem.DataType,
		size, field int,
	) {
		s, data := createTail(dt, size)
		last := int64(size/block-1) * block
		data[s.FileOffset(last)+block+int64(field)] ^= 1
		from, damaged, fullFailed, err := s.Damage(
			segment.NewReader(nil),
			bytes.NewReader(data),
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(damaged).To(BeTrue())
		Expect(fullFailed).To(BeTrue())
		Expect(from).To(Equal(last))
	},
		Entry("of text", telem.StringT, block, 0),
		Entry("of text, before a short tail", telem.StringT, 2*block+8, 0),
		Entry("of video", telem.VideoT, block, 0),
		Entry("of video, in its last keyframe", telem.VideoT, block, 8),
	)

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

var _ = Describe("Resuming a checked length walk", func() {
	const block = segment.BlockSize
	cfg := segment.Config{
		ID: 1, Clock: 1, Variable: true,
		DataType: uint8(telem.CodeOf(telem.StringT)),
	}
	DescribeTable("reading a split length",
		func(left, offset, failures int) {
			mem, reads := xfs.NewMem(), 0
			fs := fstestutil.Intercept(mem)
			fs.Add(func(c *fstestutil.Call) bool {
				return c.Op == fstestutil.OpReadAt && c.Offset == int64(offset)
			}, func(c *fstestutil.Call, next func() error) error {
				err := next()
				if len(c.Data) > 0 {
					reads++
					if reads <= failures {
						c.Data[0] ^= 1
					}
				}
				return err
			})
			b := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
			h := MustOpen(b.Create(fs, "tail.seg"))
			w := MustSucceed(segment.NewWriter(h, cfg))
			split := block - left
			first := split + 4 + 257
			data := make([]byte, first+8)
			binary.LittleEndian.PutUint32(data, uint32(split-4))
			binary.LittleEndian.PutUint32(data[split:], 257)
			Expect(w.Write(data)).To(Succeed())
			Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
			length, crc := w.Commit()
			s := segment.Committed{Config: cfg, Length: int64(length), TailCRC: crc}
			rd := segment.NewReader(nil)
			raw := MustSucceed(xfs.ReadFile(mem, "tail.seg"))
			_, damaged, _, err := s.Damage(rd, bytes.NewReader(raw))
			Expect(err).NotTo(HaveOccurred())
			Expect(damaged).To(BeFalse())
			resumed, err := segment.Resume(rd, h, s)
			Expect(reads).To(Equal(2))
			if failures == 2 {
				Expect(err).To(MatchError(place.ErrCorrupt))
				Expect(resumed).To(BeNil())
				return
			}
			Expect(err).NotTo(HaveOccurred())
			rest := make([]byte, 3*block-len(data))
			binary.LittleEndian.PutUint32(rest, uint32(2*block-len(data)-4))
			Expect(resumed.Write(rest)).To(Succeed())
			Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
			raw = MustSucceed(xfs.ReadFile(mem, "tail.seg"))
			second := raw[cfg.FileOffset(2*block)-16:]
			Expect(binary.LittleEndian.Uint32(second)).To(Equal(uint32(2)))
			Expect(
				binary.LittleEndian.Uint32(second[4:]),
			).To(Equal(uint32(first - block)))
			third := raw[cfg.FileOffset(3*block)-16:]
			Expect(binary.LittleEndian.Uint32(third)).To(Equal(uint32(5)))
		},
		Entry("retries the full block with one byte left", 1, 0, 1),
		Entry("retries the trailer with two bytes left", 2, block, 1),
		Entry("retries the tail with three bytes left", 3, block+16, 1),
		Entry("rejects a bad full block", 1, 0, 2),
		Entry("rejects a bad trailer", 2, block, 2),
		Entry("rejects a bad tail", 3, block+16, 2),
	)

	DescribeTable("refusing a checked length past the committed end",
		func(size int) {
			b := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
			h := MustOpen(b.Create(xfs.NewMem(), "tail.seg"))
			data := []byte{1, 0, 0, 0}[:size]
			Expect(MustSucceed(h.WriteAt(data, 0))).To(Equal(size))
			Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
			s := segment.Committed{
				Config: cfg, Length: int64(size),
				TailCRC: place.Segment(0, 1, 0, 1, cfg.DataType, 1).Sum(data),
			}
			Expect(segment.Resume(segment.NewReader(nil), h, s)).Error().
				To(MatchError(place.ErrCorrupt))
		},
		Entry("in the prefix", 3),
		Entry("in the payload", 4),
	)
})
