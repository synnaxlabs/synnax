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
	"encoding/binary"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/x/testutil"
)

// decodeAll decodes the entry at the start of b and returns copies of its records.
func decodeAll(b []byte) ([]any, error) {
	GinkgoHelper()
	var d log.Decoder
	if _, err := d.Reset(b); err != nil {
		return nil, err
	}
	var out []any
	for {
		r, ok, err := d.Next()
		if err != nil {
			return nil, err
		}
		if !ok {
			return out, nil
		}
		out = append(out, valueOf(r))
	}
}

// valueOf returns a copy of r as a value that shares no memory with r.
func valueOf(r log.Record) any {
	GinkgoHelper()
	switch v := r.(type) {
	case *log.Reserve:
		return *v
	case *log.Create:
		return *v
	case *log.Commit:
		c := *v
		c.Slots = append([]log.Slot(nil), v.Slots...)
		return c
	case *log.Seal:
		return *v
	case *log.Tombstone:
		return tombstoneOf(v)
	case *log.Replace:
		c := *v
		c.Pointers = append([]log.Pointer(nil), v.Pointers...)
		return c
	case *log.Drop:
		return *v
	case *log.Restart:
		return *v
	case *log.Check:
		return *v
	case *log.Intent:
		return *v
	case *log.Kept:
		return *v
	default:
		Fail(fmt.Sprintf("decoded a record of unknown type %T", v))
		return nil
	}
}

// tombstoneOf returns a copy of a decoded tombstone whose cuts the decoder does not
// own.
func tombstoneOf(v *log.Tombstone) log.Tombstone {
	t := log.Tombstone{Key: v.Key, Start: v.Start, End: v.End}
	if v.Left != nil {
		left := *v.Left
		t.Left = &left
	}
	if v.Right != nil {
		right := *v.Right
		t.Right = &right
	}
	return t
}

// entryOf returns the bytes of an entry that holds records.
func entryOf(records ...log.Record) []byte {
	var e log.Entry
	for _, r := range records {
		e.Add(r)
	}
	return e.Bytes()
}

// raw is a record given as its type and body, with no checks.
type raw struct {
	t    uint16
	body []byte
}

// rawEntry returns an entry of records.
func rawEntry(records ...raw) []byte {
	var body []byte
	for _, r := range records {
		body = binary.LittleEndian.AppendUint16(body, r.t)
		body = binary.LittleEndian.AppendUint16(body, 0)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(r.body)))
		body = append(body, r.body...)
	}
	out := binary.LittleEndian.AppendUint32(nil, uint32(len(body)))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(records)))
	return append(out, body...)
}

func le32(vs ...uint32) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	return b
}

func le64(vs ...uint64) []byte {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint64(b, v)
	}
	return b
}

func concat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

var commit = log.Commit{
	Samples:   3,
	Alignment: 5<<32 | 7,
	First:     100,
	Last:      300,
	Slots: []log.Slot{
		{Segment: 2, Length: 24, TailCRC: 0xAABBCCDD},
		{Segment: 9, Length: 12, TailCRC: 0x11223344},
	},
}

var (
	tombstone = log.Tombstone{
		Key:   4,
		Start: 100,
		End:   200,
		Left:  &log.Cut{Segment: 2, Offset: 16, Alignment: 5<<32 | 2, Stamp: 99},
		Right: &log.Cut{Segment: 3, Offset: 8, Alignment: 6<<32 | 1, Stamp: 200},
	}
	replace = log.Replace{
		Old:     2,
		New:     11,
		Length:  65_536,
		TailCRC: 9,
		Pointers: []log.Pointer{
			{Offset: 0, Length: 24, Samples: 3, Alignment: 5 << 32, First: 1, Last: 3},
			{Offset: 32, Length: 8, Samples: 1, Alignment: 6 << 32, First: 9, Last: 9},
		},
	}
)

var _ = Describe("Record", func() {
	It("Should decode every record that an entry holds, in order", func() {
		records := []log.Record{
			&log.Reserve{Segments: 17, Alignments: 1 << 20},
			&log.Create{Segment: 2, Key: 4, Clock: 4, Version: 1, DataType: 6},
			&commit,
			&log.Seal{Segment: 2, Length: 24, TailCRC: 0xAABBCCDD},
			&tombstone,
			&log.Tombstone{Key: 5, Start: 1, End: 2},
			&replace,
			&log.Drop{Key: 8},
			&log.Restart{},
			&log.Check{Segment: 12, Key: 4, At: -3},
			&log.Intent{Key: 8},
			&log.Intent{Key: 8, Cleared: true},
			&log.Kept{Segment: 13},
		}
		Expect(decodeAll(entryOf(records...))).To(Equal([]any{
			log.Reserve{Segments: 17, Alignments: 1 << 20},
			log.Create{Segment: 2, Key: 4, Clock: 4, Version: 1, DataType: 6},
			commit,
			log.Seal{Segment: 2, Length: 24, TailCRC: 0xAABBCCDD},
			tombstone,
			log.Tombstone{Key: 5, Start: 1, End: 2},
			replace,
			log.Drop{Key: 8},
			log.Restart{},
			log.Check{Segment: 12, Key: 4, At: -3},
			log.Intent{Key: 8},
			log.Intent{Key: 8, Cleared: true},
			log.Kept{Segment: 13},
		}))
	})

	DescribeTable(
		"Should encode each record in the layout of the format",
		func(r log.Record, want []byte) {
			Expect(entryOf(r)).To(Equal(concat(le32(uint32(len(want)), 1), want)))
		},
		Entry(
			"reserve",
			&log.Reserve{Segments: 17, Alignments: 9},
			concat([]byte{1, 0, 0, 0}, le32(16), le64(17, 9)),
		),
		Entry(
			"create",
			&log.Create{Segment: 2, Key: 4, Clock: 5, Version: 1, DataType: 6},
			concat(
				[]byte{2, 0, 0, 0},
				le32(24),
				le64(2),
				le32(4, 5),
				[]byte{1, 0, 6, 0, 0, 0, 0, 0},
			),
		),
		Entry(
			"commit",
			&commit,
			concat(
				[]byte{3, 0, 0, 0},
				le32(64),
				le32(2, 3),
				le64(5<<32|7, 100, 300),
				le64(2),
				le32(24, 0xAABBCCDD),
				le64(9),
				le32(12, 0x11223344),
			),
		),
		Entry(
			"seal",
			&log.Seal{Segment: 2, Length: 24, TailCRC: 7},
			concat([]byte{4, 0, 0, 0}, le32(16), le64(2), le32(24, 7)),
		),
		Entry(
			"drop",
			&log.Drop{Key: 8},
			concat([]byte{7, 0, 0, 0}, le32(8), le32(8, 0)),
		),
		Entry("restart", &log.Restart{}, concat([]byte{8, 0, 0, 0}, le32(0))),
		Entry(
			"intent",
			&log.Intent{Key: 8},
			concat([]byte{10, 0, 0, 0}, le32(8), le32(8, 0)),
		),
		Entry(
			"intent cleared",
			&log.Intent{Key: 8, Cleared: true},
			concat([]byte{10, 0, 0, 0}, le32(8), le32(8, 1)),
		),
		Entry(
			"tombstone with both cuts",
			&tombstone,
			concat(
				[]byte{5, 0, 0, 0},
				le32(88, 4, 3),
				le64(100, 200, 2),
				le32(16, 0),
				le64(5<<32|2, 99, 3),
				le32(8, 0),
				le64(6<<32|1, 200),
			),
		),
		Entry(
			"tombstone with a right cut only",
			&log.Tombstone{Key: 4, Start: 1, End: 2, Right: tombstone.Right},
			concat(
				[]byte{5, 0, 0, 0},
				le32(88, 4, 2),
				le64(1, 2),
				make([]byte, 32),
				le64(3),
				le32(8, 0),
				le64(6<<32|1, 200),
			),
		),
		Entry(
			"replace",
			&replace,
			concat(
				[]byte{6, 0, 0, 0},
				le32(112),
				le64(2, 11),
				le32(65_536, 9, 2, 0),
				le32(0, 24, 3, 0),
				le64(5<<32, 1, 3),
				le32(32, 8, 1, 0),
				le64(6<<32, 9, 9),
			),
		),
		Entry(
			"check",
			&log.Check{Segment: 12, Key: 4, At: 7},
			concat([]byte{9, 0, 0, 0}, le32(24), le64(12), le32(4, 0), le64(7)),
		),
		Entry(
			"kept",
			&log.Kept{Segment: 13},
			concat([]byte{11, 0, 0, 0}, le32(8), le64(13)),
		),
	)

	It(
		"Should return the length of the entry, so entries can follow one another",
		func() {
			first := entryOf(&log.Drop{Key: 1})
			b := append(append([]byte(nil), first...), entryOf(&log.Drop{Key: 2})...)
			var d log.Decoder
			Expect(d.Reset(b)).To(Equal(len(first)))
			Expect(decodeAll(b[len(first):])).To(Equal([]any{log.Drop{Key: 2}}))
		},
	)

	DescribeTable(
		"Should clone a record that the next record of its decoder leaves alone",
		func(r, next log.Record) {
			b := concat(entryOf(r), entryOf(next))
			var d log.Decoder
			n := MustSucceed(d.Reset(b))
			decoded := MustBeOk(MustSucceed2(d.Next()))
			clone := log.Clone(decoded)
			Expect(d.Reset(b[n:])).To(Equal(len(b) - n))
			Expect(valueOf(MustBeOk(MustSucceed2(d.Next())))).To(Equal(valueOf(next)))
			Expect(valueOf(clone)).To(Equal(valueOf(r)))
		},
		Entry(
			"reserve",
			&log.Reserve{Segments: 17, Alignments: 1 << 20},
			&log.Reserve{Segments: 18, Alignments: 1 << 21},
		),
		Entry(
			"create",
			&log.Create{Segment: 2, Key: 4, Clock: 4, Version: 1, DataType: 6},
			&log.Create{Segment: 3, Key: 5, Clock: 5, Version: 1, DataType: 7},
		),
		Entry("commit", &commit, &log.Commit{
			Samples:   1,
			Alignment: 6 << 32,
			First:     400,
			Last:      400,
			Slots: []log.Slot{
				{Segment: 7, Length: 8, TailCRC: 1},
				{Segment: 8, Length: 8, TailCRC: 2},
			},
		}),
		Entry(
			"seal",
			&log.Seal{Segment: 2, Length: 24, TailCRC: 0xAABBCCDD},
			&log.Seal{Segment: 3, Length: 8, TailCRC: 1},
		),
		Entry("tombstone", &tombstone, &log.Tombstone{
			Key:   9,
			Start: 300,
			End:   400,
			Left:  &log.Cut{Segment: 7, Offset: 8, Alignment: 7 << 32},
			Right: &log.Cut{Segment: 8, Offset: 16, Alignment: 8 << 32},
		}),
		Entry("replace", &replace, &log.Replace{
			Old:     3,
			New:     12,
			Length:  16,
			TailCRC: 1,
			Pointers: []log.Pointer{
				{
					Offset:    0,
					Length:    8,
					Samples:   1,
					Alignment: 7 << 32,
					First:     5,
					Last:      5,
				},
				{
					Offset:    8,
					Length:    8,
					Samples:   1,
					Alignment: 8 << 32,
					First:     6,
					Last:      6,
				},
			},
		}),
		Entry("drop", &log.Drop{Key: 8}, &log.Drop{Key: 9}),
		Entry("restart", &log.Restart{}, &log.Restart{}),
		Entry("check", &log.Check{Segment: 12, Key: 4}, &log.Check{Segment: 13}),
		Entry("intent", &log.Intent{Key: 8}, &log.Intent{Key: 9, Cleared: true}),
		Entry("kept", &log.Kept{Segment: 13}, &log.Kept{Segment: 14}),
	)

	It("Should decode an entry with no record", func() {
		var e log.Entry
		Expect(e.Bytes()).To(Equal(le32(0, 0)))
		Expect(decodeAll(e.Bytes())).To(BeEmpty())
	})

	It("Should count and reset the records of an entry", func() {
		var e log.Entry
		e.Add(&log.Drop{Key: 1})
		e.Add(&log.Restart{})
		Expect(e.Len()).To(Equal(2))
		e.Reset()
		Expect(e.Len()).To(BeZero())
		e.Add(&log.Drop{Key: 3})
		Expect(decodeAll(e.Bytes())).To(Equal([]any{log.Drop{Key: 3}}))
	})

	DescribeTable(
		"Should prepend the records of one entry to another, and empty it",
		func(own []log.Record, want []any) {
			var e, o log.Entry
			o.Add(&log.Drop{Key: 1})
			o.Add(&log.Seal{Segment: 2})
			for _, r := range own {
				e.Add(r)
			}
			e.Prepend(&o)
			Expect(o.Len()).To(BeZero())
			Expect(e.Len()).To(Equal(len(want)))
			Expect(decodeAll(e.Bytes())).To(Equal(want))
		},
		Entry(
			"onto an empty entry",
			nil,
			[]any{log.Drop{Key: 1}, log.Seal{Segment: 2}},
		),
		Entry(
			"ahead of the records of the entry",
			[]log.Record{&log.Drop{Key: 3}},
			[]any{log.Drop{Key: 1}, log.Seal{Segment: 2}, log.Drop{Key: 3}},
		),
	)

	It("Should leave an entry as it is when it prepends an empty entry", func() {
		var e, o log.Entry
		e.Add(&log.Drop{Key: 3})
		e.Prepend(&o)
		Expect(decodeAll(e.Bytes())).To(Equal([]any{log.Drop{Key: 3}}))
	})
	DescribeTable(
		"Should fit Tombstones in an entry limit only up to the most of the limit",
		func(limit int64, extra int, fits bool) {
			var e log.Entry
			for range log.Tombstones(limit) + extra {
				e.Add(&log.Tombstone{Left: new(log.Cut), Right: new(log.Cut)})
			}
			Expect(int64(len(e.Bytes())) <= limit).To(Equal(fits))
		},
		Entry("at the most of the smallest log file",
			log.EntryLimitAt(log.MinDeleteReserve), 0, true),
		Entry("past the most of the smallest log file",
			log.EntryLimitAt(log.MinDeleteReserve), 1, false),
	)

	DescribeTable(
		"Should fit a Create and a Replace in an entry limit only up to the most "+
			"Replace pointers of the limit",
		func(limit int64, extra int, fits bool) {
			var e log.Entry
			e.Add(&log.Create{Segment: 9, Key: 1, Clock: 1, Version: 1})
			e.Add(&log.Replace{
				Old:      2,
				New:      9,
				Pointers: make([]log.Pointer, log.ReplacePointers(limit)+extra),
			})
			Expect(int64(len(e.Bytes())) <= limit).To(Equal(fits))
		},
		Entry("at the most of the smallest log file",
			log.EntryLimitAt(log.MinDeleteReserve), 0, true),
		Entry("past the most of the smallest log file",
			log.EntryLimitAt(log.MinDeleteReserve), 1, false),
		Entry("at the most of the largest entry",
			log.EntryLimitAt(log.MaxDeleteReserve), 0, true),
		Entry("past the most of the largest entry",
			log.EntryLimitAt(log.MaxDeleteReserve), 1, false),
	)

	It("Should skip a record of an unknown type that an older binary may skip", func() {
		b := rawEntry(
			raw{1<<15 | 40, []byte{1, 2, 3, 4, 5, 6, 7, 8}},
			raw{7, le32(5, 0)},
		)
		Expect(decodeAll(b)).To(Equal([]any{log.Drop{Key: 5}}))
	})

	It(
		"Should refuse a record of an unknown type that an older binary may not skip",
		func() {
			Expect(decodeAll(rawEntry(raw{12, make([]byte, 8)}))).Error().
				To(SatisfyAll(
					MatchError(log.ErrUnknown),
					MatchError(ContainSubstring("record type 12")),
				))
		},
	)

	DescribeTable(
		"Should decode values that only the state can refuse",
		func(b []byte) {
			Expect(decodeAll(b)).To(HaveLen(1))
		},
		Entry(
			"a segment format version this binary does not know",
			rawEntry(
				raw{2, concat(le64(2), le32(4, 4), []byte{2, 0, 6, 0, 0, 0, 0, 0})},
			),
		),
		Entry(
			"a reserve above the alignment limit",
			rawEntry(raw{1, le64(1, 1<<31+1)}),
		),
		Entry(
			"a create of segment 0",
			rawEntry(raw{2, concat(le64(0), le32(1, 1), le64(1))}),
		),
		Entry(
			"a commit with no slot",
			rawEntry(raw{3, concat(le32(0, 1), le64(1, 1, 1))}),
		),
		Entry(
			"a commit that gains no samples",
			rawEntry(raw{3, concat(le32(1, 0), le64(1, 1, 1, 1), le32(1, 1))}),
		),
		Entry(
			"a commit that ends before it starts",
			rawEntry(raw{3, concat(le32(1, 1), le64(1, 5, 4, 1), le32(1, 1))}),
		),
		Entry(
			"commit slots out of order",
			rawEntry(raw{
				3,
				concat(le32(2, 1), le64(1, 1, 1, 4), le32(1, 1), le64(4), le32(1, 1)),
			}),
		),
		Entry("a seal of segment 0", rawEntry(raw{4, concat(le64(0), le32(1, 1))})),
	)

	DescribeTable(
		"Should refuse an entry that breaks the format",
		func(b []byte, message string) {
			Expect(decodeAll(b)).Error().To(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(message)),
			))
		},
		refusalEntries(entryRefusals),
	)

	It("Should decode a commit with no allocation", func() {
		b := entryOf(&commit, &commit)
		var (
			d   log.Decoder
			n   int
			err error
		)
		allocs := testing.AllocsPerRun(100, func() {
			if _, err = d.Reset(b); err != nil {
				return
			}
			for ok := true; ok && err == nil; {
				if _, ok, err = d.Next(); ok {
					n++
				}
			}
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(n).To(Equal(202))
		Expect(allocs).To(BeZero())
	})
})
