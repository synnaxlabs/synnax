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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Committed.Cut", func() {
	createSegment := func(dt telem.DataType, data []byte) (segment.Committed, []byte) {
		GinkgoHelper()
		fs := xfs.NewMem()
		b := MustSucceed(segment.NewBudget(1, 1, func(f func()) { f() }))
		h := MustOpen(b.Create(fs, "1.seg"))
		cfg := segment.Config{
			ID:       1,
			Clock:    2,
			DataType: uint8(telem.CodeOf(dt)),
			Variable: dt.IsVariable(),
		}
		w := MustSucceed(segment.NewWriter(h, cfg))
		Expect(w.Write(data)).To(Succeed())
		Expect(b.Sync([]*segment.Handle{h})).To(Succeed())
		length, crc := w.Commit()
		Expect(int(length)).To(Equal(len(data)))
		return segment.Committed{
			Config: cfg, Key: 3, Length: int64(length), TailCRC: crc,
		}, MustSucceed(xfs.ReadFile(fs, "1.seg"))
	}

	const block = segment.BlockSize
	DescribeTable(
		"fixed samples without a trailer",
		func(from int64, n, k, want uint32) {
			s, raw := createSegment(telem.Int64T, make([]byte, block+8))
			const off = block - 16
			count, end := MustSucceed2(
				s.Cut(bytes.NewReader(raw[:block]), off, n, k, from),
			)
			Expect(count).To(Equal(want))
			Expect(end).To(Equal(int64(off) + 8*int64(want)))
		},
		Entry("keeps the whole block", int64(block), uint32(3), uint32(3), uint32(2)),
		Entry(
			"stops before a partial sample",
			int64(block-1),
			uint32(3),
			uint32(3),
			uint32(1),
		),
		Entry(
			"stops at the requested count",
			int64(block),
			uint32(3),
			uint32(1),
			uint32(1),
		),
		Entry(
			"stops at the pointer end",
			int64(block),
			uint32(1),
			uint32(3),
			uint32(1),
		),
		Entry(
			"keeps nothing before the pointer",
			int64(0),
			uint32(3),
			uint32(3),
			uint32(0),
		),
	)

	It("refuses an unknown fixed density", func() {
		s := segment.Committed{Length: 8}
		Expect(
			s.Cut(bytes.NewReader(nil), 0, 1, 1, 8),
		).Error().
			To(MatchError(place.ErrCorrupt))
	})

	createStrings := func() (segment.Committed, []byte) {
		GinkgoHelper()
		// An empty sample precedes the pointer. Its second length straddles two blocks.
		data := make([]byte, block+5)
		binary.LittleEndian.PutUint32(data[4:], block-10)
		binary.LittleEndian.PutUint32(data[block-2:], 3)
		copy(data[block+2:], "abc")
		return createSegment(telem.StringT, data)
	}

	It("stops before a split length without reading the missing block", func() {
		s, raw := createStrings()
		r := bytes.NewReader(raw[:s.FileOffset(block)])
		count, end := MustSucceed2(s.Cut(r, 4, 2, 2, block))
		Expect(count).To(Equal(uint32(1)))
		Expect(end).To(Equal(int64(block - 2)))
	})

	It("checks both parts of a split length only when needed", func() {
		s, raw := createStrings()
		r := bytes.NewReader(raw)
		count, end := MustSucceed2(s.Cut(r, 4, 2, 2, s.Length))
		Expect(count).To(Equal(uint32(2)))
		Expect(end).To(Equal(s.Length))
		raw[s.FileOffset(block)] ^= 1
		count, end = MustSucceed2(s.Cut(r, 4, 2, 1, s.Length))
		Expect(count).To(Equal(uint32(1)))
		Expect(end).To(Equal(int64(block - 2)))
		Expect(s.Cut(r, 4, 2, 2, s.Length)).Error().To(MatchError(place.ErrCorrupt))
	})

	It("excludes a value that extends past the cut", func() {
		s, raw := createStrings()
		count, end := MustSucceed2(s.Cut(bytes.NewReader(raw), 4, 2, 2, s.Length-1))
		Expect(count).To(Equal(uint32(1)))
		Expect(end).To(Equal(int64(block - 2)))
	})
})
