// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	db         = 0x1122334455667788
	generation = 3
)

// sealedFrame sets the crc field of the frame in b to the checksum of the bytes it
// covers at offset, so a spec can change a field and keep the check.
func sealedFrame(b []byte, offset uint64) []byte {
	crc := place.Log(db, generation, offset, 1).Sum(b[8:])
	binary.LittleEndian.PutUint32(b[4:], crc)
	return b
}

// sealedHeader sets the checksum of the header copy in b at offset 0, with the format
// version that b holds, as the binary that writes that version does.
func sealedHeader(b []byte) []byte {
	version := binary.LittleEndian.Uint16(b[8:])
	crc := place.Log(db, generation, 0, version).Sum(b[:60])
	binary.LittleEndian.PutUint32(b[60:], crc)
	return b
}

var header = log.Header{
	DB:         db,
	Generation: generation,
	Sequence:   41,
	Size:       log.FileSize,
	PrevCRC:    0xCAFEF00D,
}

var _ = Describe("Frame", func() {
	entries := entryOf(&log.Drop{Key: 3})

	It("Should encode a frame in the layout of the format", func() {
		f := log.Frame{Count: 1, Sequence: 9, PrevCRC: 0xABCD, Entries: entries}
		b := f.Append(nil, db, generation, 8_192)
		Expect(b).To(HaveLen(f.Size()))
		Expect(b[:32]).To(Equal(concat(
			le32(0x464C5043, f.CRC, uint32(len(entries)), 1),
			le64(9),
			le32(0xABCD, 0),
		)))
		Expect(f.CRC).To(Equal(place.Log(db, generation, 8_192, 1).Sum(b[8:])))
		Expect(b[32:]).To(Equal(entries))
	})

	It("Should decode a frame that it encodes", func() {
		f := log.Frame{Count: 1, Sequence: 9, PrevCRC: 7, Entries: entries}
		b := f.Append([]byte("prefix"), db, generation, 12_288)
		Expect(log.DecodeFrame(b[6:], db, generation, 12_288)).To(Equal(f))
	})

	It("Should decode a clean mark", func() {
		f := log.Frame{Sequence: 10, PrevCRC: 7, Clean: true}
		b := f.Append(nil, db, generation, 8_192)
		Expect(binary.LittleEndian.Uint32(b[28:])).To(Equal(uint32(1)))
		decoded := MustSucceed(log.DecodeFrame(b, db, generation, 8_192))
		Expect(decoded.Clean).To(BeTrue())
		Expect(decoded.Count).To(BeZero())
	})

	It("Should ignore bytes after the frame", func() {
		f := log.Frame{Count: 1, Sequence: 9, Entries: entries}
		b := append(f.Append(nil, db, generation, 8_192), 1, 2, 3)
		Expect(MustSucceed(log.DecodeFrame(b, db, generation, 8_192)).Entries).
			To(Equal(entries))
	})

	DescribeTable(
		"Should refuse a frame that fails its check at its place",
		func(dbOf, generationOf, offset uint64) {
			f := log.Frame{Count: 1, Sequence: 9, Entries: entries}
			b := f.Append(nil, db, generation, 8_192)
			Expect(
				log.DecodeFrame(b, dbOf, generationOf, offset),
			).Error().
				To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("fails its check")),
				))
		},
		Entry("another database", uint64(1), uint64(generation), uint64(8_192)),
		Entry("another generation", uint64(db), uint64(4), uint64(8_192)),
		Entry("another offset", uint64(db), uint64(generation), uint64(12_288)),
	)

	DescribeTable(
		"Should refuse a frame that breaks the format",
		func(b []byte, message string) {
			Expect(log.DecodeFrame(b, db, generation, 8_192)).Error().To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
		},
		refusalEntries(frameRefusals),
	)

	It("Should give the size of a frame from its header alone", func() {
		f := log.Frame{Count: 1, Sequence: 9, Entries: entries}
		b := f.Append(nil, db, generation, 8_192)
		b[40] ^= 0xFF
		size := MustBeOK(log.FrameSize(b[:log.FrameHeaderSize]))
		Expect(size).To(Equal(f.Size()))
	})

	It("Should decode the entries of a frame that fails its check", func() {
		f := log.Frame{Count: 1, Sequence: 9, Entries: entries}
		b := f.Append(nil, db, generation, 8_192)
		b[4] ^= 0xFF
		count, decoded, ok := log.DecodeUnchecked(append(b, 1, 2))
		Expect(ok).To(BeTrue())
		Expect(count).To(Equal(uint32(1)))
		Expect(decoded).To(Equal(entries))
	})

	It("Should bound the count of a damaged frame by its bytes", func() {
		f := log.Frame{Count: 1_000, Sequence: 9, Entries: entries}
		b := f.Append(nil, db, generation, 8_192)
		count, _, ok := log.DecodeUnchecked(b)
		Expect(ok).To(BeTrue())
		// An entry header is 8 bytes.
		Expect(count).To(Equal(uint32(len(entries) / 8)))
	})

	DescribeTable(
		"Should decode no damaged frame whose bytes do not hold it",
		func(b []byte) {
			count, decoded, ok := log.DecodeUnchecked(b)
			Expect(ok).To(BeFalse())
			Expect(count).To(BeZero())
			Expect(decoded).To(BeNil())
		},
		Entry("no magic", concat(le32(0x464C5044, 0, 0, 0), make([]byte, 16))),
		Entry("entries past its bytes", concat(le32(0x464C5043, 0, 64, 1),
			make([]byte, 16))),
	)

	DescribeTable(
		"Should give no size for a header that breaks the format",
		func(b []byte) {
			_, ok := log.FrameSize(b)
			Expect(ok).To(BeFalse())
		},
		Entry("a short header", le32(0x464C5043, 0, 0, 0)),
		Entry("no magic", concat(le32(0x464C5044, 0, 0, 0), make([]byte, 16))),
		Entry(
			"entries past the largest frame",
			concat(le32(0x464C5043, 0, log.MaxFrame-31, 0), make([]byte, 16)),
		),
	)

	DescribeTable(
		"Should find the first frame magic at a multiple of 8",
		func(b []byte, base, at, want int64) {
			Expect(log.NextMagic(b, base, at)).To(Equal(want))
		},
		Entry("no magic", make([]byte, 64), int64(0), int64(0), int64(-1)),
		Entry(
			"a magic at the start",
			le32(0x464C5043, 0),
			int64(0),
			int64(0),
			int64(0),
		),
		Entry(
			"a magic before at",
			le32(0x464C5043, 0, 0x464C5043, 0),
			int64(0),
			int64(1),
			int64(8),
		),
		Entry(
			"a magic off the grid before one on it",
			concat(make([]byte, 4), le32(0x464C5043, 0x464C5043)),
			int64(0),
			int64(0),
			int64(8),
		),
		Entry(
			"a magic off the grid alone",
			concat(make([]byte, 4), le32(0x464C5043, 0)),
			int64(0),
			int64(0),
			int64(-1),
		),
		Entry(
			"offsets from a base",
			concat(make([]byte, 4), le32(0x464C5043, 0x464C5043)),
			int64(4),
			int64(4),
			int64(8),
		),
		Entry(
			"a magic off the grid at the end",
			concat(make([]byte, 4), le32(0x464C5043)),
			int64(0),
			int64(0),
			int64(-1),
		),
		Entry("a cut magic", []byte{0x43, 0x50, 0x4C}, int64(0), int64(0), int64(-1)),
	)

	It("Should find the offset that a check of each offset on the grid finds", func() {
		rng := rand.New(rand.NewPCG(1, 2))
		magic := le32(0x464C5043)
		// Bytes of the magic and zeros make many near misses.
		alphabet := append([]byte{0, 0}, magic...)
		for range 2_000 {
			b := make([]byte, rng.IntN(256))
			for i := range b {
				b[i] = alphabet[rng.IntN(len(alphabet))]
			}
			for range rng.IntN(6) {
				if len(b) >= len(magic) {
					copy(b[rng.IntN(len(b)-len(magic)+1):], magic)
				}
			}
			base := int64(rng.IntN(64))
			at := base + int64(rng.IntN(len(b)+1))
			want := int64(-1)
			for off := (at + 7) &^ 7; off-base+4 <= int64(len(b)); off += 8 {
				if bytes.Equal(b[off-base:off-base+4], magic) {
					want = off
					break
				}
			}
			Expect(log.NextMagic(b, base, at)).To(
				Equal(want),
				"base %d, at %d, bytes % x",
				base,
				at,
				b,
			)
		}
	})

	It("Should refuse a frame larger than 16 MiB that passes its check", func() {
		entry := make([]byte, log.MaxFrame-log.FrameHeaderSize+8)
		f := log.Frame{Count: 1, Sequence: 1, Entries: entry}
		b := f.Append(nil, db, generation, log.FramesStart)
		Expect(log.DecodeFrame(b, db, generation, log.FramesStart)).Error().
			To(SatisfyAll(
				MatchError(ContainSubstring("past its bounds")),
				MatchError(ContainSubstring("frame at 8192")),
			))
	})
})

var _ = DescribeTable(
	"NextBlock",
	func(off, want int64) { Expect(log.NextBlock(off)).To(Equal(want)) },
	Entry("the start of the file", int64(0), int64(0)),
	Entry("the start of a block", int64(8_192), int64(8_192)),
	Entry("the first byte after a start", int64(8_193), int64(12_288)),
	Entry("the last byte of a block", int64(12_287), int64(12_288)),
)

var _ = Describe("Header", func() {
	DescribeTable(
		"Should decode a copy that it encodes",
		func(offset uint64) {
			Expect(
				log.DecodeHeader(header.Encode(offset), db, generation, offset),
			).To(Equal(header))
		},
		Entry("first copy", uint64(0)),
		Entry("second copy", uint64(log.HeaderCopy)),
	)

	It("Should encode a header in the layout of the format", func() {
		b := header.Encode(0)
		Expect(b).To(Equal(concat(
			[]byte("CSPTRLOG"),
			[]byte{1, 0, 0, 0, 0, 0, 0, 0},
			le64(db, generation, 41, log.FileSize),
			le32(0xCAFEF00D, 0, 0),
			le32(place.Log(db, generation, 0, 1).Sum(b[:60])),
		)))
	})

	It("Should refuse a copy decoded at the offset of the other copy", func() {
		Expect(
			log.DecodeHeader(header.Encode(0), db, generation, log.HeaderCopy),
		).Error().
			To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("log header at 4096 fails its check")),
			))
	})

	DescribeTable(
		"Should refuse a copy of another log",
		func(dbOf, generationOf uint64) {
			Expect(log.DecodeHeader(header.Encode(0), dbOf, generationOf, 0)).Error().
				To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("log header at 0 fails its check")),
				))
		},
		Entry("another database", uint64(1), uint64(generation)),
		Entry("another generation", uint64(db), uint64(4)),
	)

	It("Should refuse a copy without the magic", func() {
		b := header.Encode(0)
		b[0] = 'X'
		Expect(log.DecodeHeader(sealedHeader(b), db, generation, 0)).Error().
			To(MatchError(ContainSubstring("fails its check")))
	})

	It("Should refuse a log format version that this binary does not know", func() {
		b := header.Encode(0)
		b[8] = 2
		Expect(
			log.DecodeHeader(sealedHeader(b), db, generation, 0),
		).Error().
			To(SatisfyAll(
				MatchError(log.ErrUnknown),
				MatchError(ContainSubstring("log format version 2")),
			))
	})

	DescribeTable(
		"Should refuse a copy with a set reserved byte",
		func(at int) {
			b := header.Encode(0)
			b[at] = 1
			Expect(
				log.DecodeHeader(sealedHeader(b), db, generation, 0),
			).Error().
				To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("set reserved byte")),
				))
		},
		Entry("after the version", 12),
		Entry("after the link", 55),
	)

	It("Should refuse a short copy", func() {
		Expect(log.DecodeHeader(make([]byte, 63), db, generation, 0)).Error().
			To(MatchError(ContainSubstring("needs 64 bytes, but 63 remain")))
	})

	It("Should give the crc field of the first copy as its crc", func() {
		b := header.Encode(0)
		Expect(header.CRC()).To(Equal(binary.LittleEndian.Uint32(b[60:])))
		Expect(header.CRC()).ToNot(Equal(
			binary.LittleEndian.Uint32(header.Encode(log.HeaderCopy)[60:]),
		))
	})

	It("Should write both copies to the start of a log file", func() {
		fs := xfs.NewMem()
		f := MustSucceed(fs.Open(logName, os.O_CREATE|os.O_RDWR))
		Expect(log.WriteHeader(f, header)).To(Succeed())
		Expect(f.Close()).To(Succeed())
		b := fileBytes(fs)
		Expect(b).To(HaveLen(log.HeaderCopy + log.HeaderSize))
		Expect(b[:log.HeaderSize]).To(Equal(header.Encode(0)))
		Expect(b[log.HeaderSize:log.HeaderCopy]).To(Equal(
			make([]byte, log.HeaderCopy-log.HeaderSize),
		))
		Expect(b[log.HeaderCopy:]).To(Equal(header.Encode(log.HeaderCopy)))
	})

	DescribeTable(
		"Should return the error of a copy that fails to write",
		func(at int64, written []int64) {
			w := &refusingWriter{at: at}
			Expect(log.WriteHeader(w, header)).To(MatchError(errRefused))
			Expect(w.written).To(Equal(written))
		},
		Entry("first copy", int64(0), []int64(nil)),
		Entry("second copy", int64(log.HeaderCopy), []int64{0}),
	)

	DescribeTable(
		"Should give the database that a header names, with no check",
		func(b []byte) {
			Expect(MustBeOK(log.HeaderDB(b))).To(Equal(uint64(db)))
		},
		Entry("a valid copy", header.Encode(0)),
		Entry("a copy that fails its check", func() []byte {
			b := header.Encode(0)
			b[60] ^= 0xFF
			return b
		}()),
		Entry("a log file", concat(header.Encode(0), make([]byte, log.FramesStart))),
	)

	It("Should give no database for bytes shorter than a header", func() {
		Expect(log.HeaderDB(header.Encode(0)[:log.HeaderSize-1])).To(BeZero())
	})

	It("Should read a header copy that fails its check as corrupt, also when its "+
		"version is unknown", func() {
		b := header.Encode(0)
		binary.LittleEndian.PutUint16(b[8:], 2)
		_, err := log.DecodeHeader(b, db, generation, 0)
		Expect(err).To(MatchError(place.ErrCorrupt))
		Expect(err).To(MatchError(ContainSubstring(
			"log header at 0 fails its check for generation 3",
		)))
		Expect(err).ToNot(MatchError(log.ErrUnknown))
	})

	DescribeTable(
		"Should refuse a header copy of another database or generation as one that "+
			"fails its check",
		func(change func(*log.Header)) {
			h := header
			change(&h)
			Expect(log.DecodeHeader(h.Encode(0), db, generation, 0)).Error().
				To(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(
						"log header at 0 fails its check for generation 3",
					)),
				))
		},
		Entry("another database", func(h *log.Header) { h.DB = 1 }),
		Entry("another generation", func(h *log.Header) { h.Generation = 4 }),
	)
})

var errRefused = errors.New("refused")

// refusingWriter fails the write at offset at with errRefused, and records the offsets
// of the writes that it takes.
type refusingWriter struct {
	at      int64
	written []int64
}

func (w *refusingWriter) WriteAt(p []byte, off int64) (int, error) {
	if off == w.at {
		return 0, errRefused
	}
	w.written = append(w.written, off)
	return len(p), nil
}
