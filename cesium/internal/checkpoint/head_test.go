// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"encoding/binary"
	"encoding/hex"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// withUnits gives each segment of s a unit of its own, from 0x0100 on.
func withUnits(s *state.Snapshot) *state.Snapshot {
	unit := uint16(0x0100)
	for i, c := range s.Channels {
		segs := make([]state.Segment, 0, 4)
		for seg := range c.All() {
			with := *seg
			with.Unit = unit
			unit++
			segs = append(segs, with)
		}
		s.Channels[i] = state.NewChannel(c.Key, segs...)
	}
	return s
}

var _ = Describe("Head", func() {
	DescribeTable(
		"Should decode the state that it encodes",
		func(s *state.Snapshot) {
			b := MustSucceed(encode(db, generation, s))
			h, got := MustSucceed2(decode(b))
			Expect(h.DB).To(Equal(uint64(db)))
			Expect(h.Generation).To(Equal(uint64(generation)))
			Expect(got.Sequence).To(Equal(s.Sequence))
			Expect(got.Limits).To(Equal(s.Limits))
			Expect(got.Channels).To(HaveLen(len(s.Channels)))
			for i, c := range s.Channels {
				Expect(*got.Channels[i]).To(Equal(*c))
			}
			Expect(got.Intents).To(Equal(s.Intents))
			Expect(encode(db, generation, got)).To(Equal(b))
		},
		Entry("a small state", sample(2)),
		Entry("a state over three chunks", sample(4000)),
		Entry("an empty state", &state.Snapshot{Sequence: 1}),
		Entry("a state with units", withUnits(sample(2))),
		Entry("a state with an old data file", &state.Snapshot{
			Sequence: 1,
			Limits:   state.Limits{Segments: 3, Alignments: 2},
			Channels: []*state.Channel{state.NewChannel(5, state.Segment{
				ID: 2, Clock: 5, File: 513, DataType: 7, Sealed: true, Length: 24,
				Pointers: state.NewPointers(state.Pointer{
					First: 10, Last: 30, Alignment: telem.NewAlignment(1, 0),
					Offset: 0, Length: 24, Samples: 3,
				}),
			})},
		}),
	)

	It("Should lay out the header sector, the sections, and both tables", func() {
		b := MustSucceed(encode(db, generation, sample(2)))
		Expect(b[:8]).To(Equal([]byte("CSCHKPT\x00")))
		Expect(binary.LittleEndian.Uint16(b[8:])).To(Equal(uint16(1)))
		Expect(b[10]).To(Equal(uint8(4)))
		wants := []uint64{db, generation, 77, 64, 1 << 20, 3, uint64(len(b))}
		for i, want := range wants {
			Expect(binary.LittleEndian.Uint64(b[16+8*i:])).To(Equal(want))
		}
		table := binary.LittleEndian.Uint64(b[72:])
		Expect(binary.LittleEndian.Uint32(b[80:])).To(Equal(uint32(9)))
		chunks := binary.LittleEndian.Uint64(b[88:])
		Expect(chunks).To(Equal(table + 9*24))
		Expect(uint64(len(b))).To(Equal(chunks + 4))
		Expect(b[100 : 100+9*24]).To(Equal(b[table:chunks]))
		Expect(b[100+9*24 : 508]).To(Equal(make([]byte, 408-9*24)))
		Expect(b[512 : 512+len(b)-int(chunks)]).To(Equal(b[chunks:]))
		Expect(b[512+len(b)-int(chunks) : 4096]).
			To(Equal(make([]byte, 3584-(len(b)-int(chunks)))))
		Expect(binary.LittleEndian.Uint32(b[508:])).
			To(Equal(place.Head(db, generation, 0, 1).Sum(b[:508])))
		Expect(binary.LittleEndian.Uint32(b[96:])).
			To(Equal(place.Head(db, generation, chunks, 1).Sum(b[chunks:])))
		Expect(binary.LittleEndian.Uint32(b[chunks:])).
			To(Equal(place.Head(db, generation, 4096, 1).Sum(b[4096:chunks])))
		sizes := []uint32{48, 1, 24, 32, 32, 36, 96, 4, 4}
		counts := []uint64{0, 0, 0, 3, 5, 5, 0, 2, 2}
		for kind := 1; kind <= 9; kind++ {
			e := b[table+uint64(kind-1)*24:]
			Expect(binary.LittleEndian.Uint16(e)).To(Equal(uint16(kind)))
			Expect(binary.LittleEndian.Uint16(e[2:])).To(Equal(uint16(1)))
			Expect(binary.LittleEndian.Uint32(e[4:])).To(Equal(sizes[kind-1]))
			off, count := section(b, kind)
			Expect(off % 8).To(BeZero())
			Expect(count).To(Equal(counts[kind-1]), "section %d", kind)
		}
	})

	It("Should write each record with the fields of the format in order", func() {
		b := MustSucceed(encode(db, generation, sample(2)))
		chans, _ := section(b, 4)
		Expect(b[chans+32 : chans+64]).
			To(Equal(le32(6, 2, 0xFFFFFFFF, 0xFFFFFFFF, 0, 0, 0, 0)))
		segs, _ := section(b, 5)
		want := binary.LittleEndian.AppendUint64(nil, 12)
		want = append(want, le32(5, 80, 0xABCD, 1)...)
		want = binary.LittleEndian.AppendUint16(want, 1)
		want = append(want, 7, 0, 0, 0, 0, 0)
		Expect(b[segs+32 : segs+64]).To(Equal(want))
		Expect(b[segs+27]).To(Equal(uint8(1)), "the first segment is sealed")
		ptrs, _ := section(b, 6)
		want = binary.LittleEndian.AppendUint64(nil, 1010)
		want = binary.LittleEndian.AppendUint64(want, 1014)
		want = binary.LittleEndian.AppendUint64(want, 11<<32)
		want = append(want, le32(40, 40, 5)...)
		Expect(b[ptrs+72 : ptrs+108]).To(Equal(want))
		clocks, _ := section(b, 8)
		Expect(b[clocks : clocks+8]).To(Equal(le32(5, 7)))
		intents, _ := section(b, 9)
		Expect(b[intents : intents+8]).To(Equal(le32(2, 6)))
	})

	It("Should write the unit of a segment in the last two bytes of its record, which "+
		"are zero with no unit", func() {
		none := MustSucceed(encode(db, generation, sample(2)))
		segs, n := section(none, 5)
		for i := range n {
			Expect(none[segs+32*i+30 : segs+32*i+32]).To(Equal([]byte{0, 0}))
		}
		b := MustSucceed(encode(db, generation, withUnits(sample(2))))
		for i := range n {
			Expect(binary.LittleEndian.Uint16(b[segs+32*i+30:])).
				To(Equal(uint16(0x0100 + i)))
			Expect(b[segs+32*i : segs+32*i+30]).
				To(Equal(none[segs+32*i : segs+32*i+30]))
		}
	})

	It("Should write the check flag of a segment beside its sealed flag", func() {
		ptr := state.Pointer{
			First: 10, Last: 30, Alignment: telem.NewAlignment(1, 0), Length: 24,
			Samples: 3,
		}
		s := &state.Snapshot{
			Sequence: 1,
			Limits:   state.Limits{Segments: 9, Alignments: 9},
			Channels: []*state.Channel{state.NewChannel(5,
				state.Segment{
					ID: 2, Clock: 5, DataType: 7, Sealed: true, Checked: true,
					Length: 24, Pointers: state.NewPointers(ptr),
				},
				state.Segment{
					ID: 3, Clock: 5, DataType: 7, Sealed: true, Length: 24,
					Pointers: state.NewPointers(ptr),
				},
			)},
		}
		b := MustSucceed(encode(db, generation, s))
		segs, _ := section(b, 5)
		Expect(b[segs+27]).To(Equal(uint8(0b11)))
		Expect(b[segs+32+27]).To(Equal(uint8(0b01)))
		_, got := MustSucceed2(decode(b))
		Expect(*got.Channels[0]).To(Equal(*s.Channels[0]))
	})

	It("Should encode the segments and pointers of a snapshot to fixed bytes", func() {
		b := MustSucceed(encode(db, generation, sample(3)))
		segments := strings.Join([]string{
			"0200000000000000050000001800000034120000000000000100070100000000",
			"0c000000000000000500000078000000cdab0000010000000100070000000000",
			"0300000000000000050000000c00000009000000040000000100040000000000",
			"0400000000000000050000000000000000000000050000000100010100000000",
			"1400000000000000070000000800000000000000050000000100010000000000",
		}, "")
		pointers := strings.Join([]string{
			"0a000000000000001e000000000000000000000001000000000000001800000003000000",
			"e803000000000000ec03000000000000000000000a000000000000002800000005000000",
			"f203000000000000f603000000000000000000000b000000280000002800000005000000",
			"fc030000000000000004000000000000000000000c000000500000002800000005000000",
			"0a000000000000001e000000000000000000000001000000000000000c00000003000000",
			"320000000000000032000000000000000700000002000000000000000800000001000000",
		}, "")
		segs, n := section(b, 5)
		Expect(hex.EncodeToString(b[segs : segs+32*n])).To(Equal(segments))
		ptrs, m := section(b, 6)
		Expect(hex.EncodeToString(b[ptrs : ptrs+36*m])).To(Equal(pointers))
	})

	It("Should keep the Kept mark of a segment record in flag bit 2", func() {
		seg := func(id uint64, kept bool) state.Segment {
			return state.Segment{
				ID: id, Clock: 5, Version: 1, DataType: 7, Sealed: true, Kept: kept,
				Length: 8,
				Pointers: state.NewPointers(state.Pointer{
					First:     telem.TimeStamp(id),
					Last:      telem.TimeStamp(id),
					Alignment: telem.NewAlignment(uint32(id), 0),
					Length:    8,
					Samples:   1,
				}),
			}
		}
		b := MustSucceed(encode(db, generation, &state.Snapshot{
			Sequence: 77,
			Limits:   state.Limits{Segments: 64, Alignments: 1 << 20, Parts: 3},
			Channels: []*state.Channel{
				state.NewChannel(5, seg(2, true), seg(3, false)),
			},
		}))
		segs, _ := section(b, 5)
		Expect(b[segs+27]).To(Equal(byte(5)))
		Expect(b[segs+32+27]).To(Equal(byte(1)))
		_, got := MustSucceed2(decode(b))
		var kept []bool
		for s := range got.Channels[0].All() {
			kept = append(kept, s.Kept)
		}
		Expect(kept).To(Equal([]bool{true, false}))
	})

	It("Should encode one state to the same bytes every time", func() {
		Expect(encode(db, generation, sample(300))).
			To(Equal(MustSucceed(encode(db, generation, sample(300)))))
	})

	It("Should report a zero header sector as incomplete", func() {
		b := MustSucceed(encode(db, generation, sample(2)))
		clear(b[:512])
		Expect(decode(b)).Error().To(MatchError(checkpoint.ErrIncomplete))
	})

	DescribeTable("Should report a file shorter than its header sector by its bytes",
		func(b []byte, want error) {
			Expect(decode(b)).Error().To(MatchError(want))
		},
		Entry("as incomplete when it is empty", []byte{}, checkpoint.ErrIncomplete),
		Entry("as incomplete when it holds only zeros", make([]byte, 100),
			checkpoint.ErrIncomplete),
		Entry("as corrupt when a byte is set", append(make([]byte, 99), 1),
			place.ErrCorrupt),
	)

	DescribeTable(
		"Should refuse a head whose bytes fail a checksum",
		func(at func(b []byte) int, msg string) {
			b := MustSucceed(encode(db, generation, sample(4000)))
			b[at(b)] ^= 0x10
			Expect(decode(b)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("header sector", func([]byte) int { return 30 }, "header sector fails"),
		Entry("first chunk", func([]byte) int { return 4096 }, "chunk at 4096 fails"),
		Entry("third chunk", func([]byte) int { return 4096 + 2*65_536 + 5 },
			"chunk at 135168 fails"),
		Entry("section table", func(b []byte) int {
			return int(binary.LittleEndian.Uint64(b[72:])) + 3
		}, "chunk at 135168 fails"),
		Entry("chunk table", func(b []byte) int { return len(b) - 1 },
			"chunk table fails"),
	)
})

// withRecord returns head b with record added at the end of section kind, the later
// sections and tables moved to fit, and every checksum set again.
func withRecord(b []byte, kind int, record []byte) []byte {
	off, count := section(b, kind)
	size := uint64(len(record))
	at := off + count*size
	grow := (size + 7) &^ 7
	grown := slices.Concat(b[:at], record, make([]byte, grow-size), b[at:])
	tab := binary.LittleEndian.Uint64(grown[72:]) + grow
	for k := 1; k <= 9; k++ {
		e := tab + uint64(k-1)*24
		switch {
		case k == kind:
			binary.LittleEndian.PutUint64(grown[e+16:], count+1)
		case k > kind:
			o := binary.LittleEndian.Uint64(grown[e+8:])
			binary.LittleEndian.PutUint64(grown[e+8:], o+grow)
		}
	}
	chunks := tab + 9*24
	body := chunks - bodyStart
	n := (body + chunkSize - 1) / chunkSize
	grown = append(grown[:chunks], make([]byte, 4*n)...)
	binary.LittleEndian.PutUint64(grown[64:], uint64(len(grown)))
	binary.LittleEndian.PutUint64(grown[72:], tab)
	binary.LittleEndian.PutUint64(grown[88:], chunks)
	return reseal(grown)
}

// decode writes the head bytes b to a memory file system and reads them back.
func decode(b []byte) (checkpoint.Header, *state.Snapshot, error) {
	fs := xfs.NewMem()
	f, err := fs.Open(checkpoint.Name(generation), os.O_CREATE|os.O_RDWR)
	if err != nil {
		return checkpoint.Header{}, nil, err
	}
	if _, err = f.Write(b); err != nil {
		return checkpoint.Header{}, nil, err
	}
	if err = f.Close(); err != nil {
		return checkpoint.Header{}, nil, err
	}
	return checkpoint.Read(fs, generation)
}

func le32(vs ...uint32) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return b
}

var _ = Describe("Head checks", func() {
	DescribeTable(
		"Should refuse a head that breaks a rule of the format",
		func(mutate func(b []byte) []byte, wraps error, msg string) {
			b := reseal(mutate(MustSucceed(encode(db, generation, sample(2)))))
			kind := Not(MatchError(place.ErrCorrupt))
			if wraps != nil {
				kind = MatchError(wraps)
			}
			Expect(decode(b)).Error().To(SatisfyAll(
				MatchError(ContainSubstring(msg)),
				kind,
			))
		},
		headRefusalEntries(),
	)

	It("Should refuse segment records that no channel names", func() {
		empty := MustSucceed(encode(db, generation, &state.Snapshot{
			Limits: state.Limits{Segments: 9},
		}))
		record := binary.LittleEndian.AppendUint64(nil, 1)
		record = append(record, make([]byte, 16)...)
		record = binary.LittleEndian.AppendUint16(record, 1)
		record = append(record, make([]byte, 6)...)
		Expect(decode(withRecord(empty, 5, record))).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("1 segment records, but no channel record")),
		))
	})

	It("Should refuse pointer records in a head with no segment record", func() {
		empty := MustSucceed(encode(db, generation, &state.Snapshot{}))
		Expect(decode(withRecord(empty, 6, make([]byte, 36)))).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("1 pointer records, but no segment record")),
		))
	})

	// kill returns a kill record of key with flags, segment, and generation.
	kill := func(key, flags uint32, segment, generation uint64) []byte {
		return binary.LittleEndian.AppendUint64(
			binary.LittleEndian.AppendUint64(le32(key, flags), segment),
			generation,
		)
	}

	It("Should read the kills of a head", func() {
		empty := MustSucceed(encode(db, generation, &state.Snapshot{Sequence: 1}))
		b := withRecord(withRecord(empty, 3, kill(5, 0, 7, 2)), 3, kill(6, 1, 0, 3))
		_, s := MustSucceed2(decode(b))
		Expect(s.Kills).To(Equal([]state.Kill{
			{Key: 5, Segment: 7, Generation: 2},
			{Key: 6, All: true, Generation: 3},
		}))
	})

	It("Should refuse a kill with a flag that the format does not define", func() {
		empty := MustSucceed(encode(db, generation, &state.Snapshot{Sequence: 1}))
		Expect(decode(withRecord(empty, 3, kill(5, 2, 7, 2)))).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("kill 0 has unknown flags 0x2")),
		))
	})

	It("Should refuse a section table inside the first 4 KiB", func() {
		b := MustSucceed(encode(db, generation, &state.Snapshot{}))
		tab := binary.LittleEndian.Uint64(b[72:])
		moved := slices.Concat(b[:4088], b[tab:tab+9*24], make([]byte, 4))
		binary.LittleEndian.PutUint64(moved[64:], uint64(len(moved)))
		binary.LittleEndian.PutUint64(moved[72:], 4088)
		binary.LittleEndian.PutUint64(moved[88:], 4088+9*24)
		Expect(decode(reseal(moved))).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(
				ContainSubstring("section table at 4088 and chunk table at 4304"),
			),
		))
	})

	It("Should refuse a gap before the section table", func() {
		b := MustSucceed(encode(db, generation, sample(2)))
		tab := binary.LittleEndian.Uint64(b[72:])
		grown := slices.Concat(b[:tab], make([]byte, 8), b[tab:])
		binary.LittleEndian.PutUint64(grown[64:], uint64(len(grown)))
		binary.LittleEndian.PutUint64(grown[72:], tab+8)
		binary.LittleEndian.PutUint64(grown[88:], tab+8+9*24)
		Expect(decode(reseal(grown))).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("does not follow the last section")),
		))
	})
})
