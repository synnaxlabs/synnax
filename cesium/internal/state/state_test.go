// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"reflect"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointer", func() {
	DescribeTable("Should report whether a sample of the pointer is at an alignment",
		func(at telem.Alignment, held bool) {
			p := state.Pointer{Alignment: telem.NewAlignment(2, 5), Samples: 3}
			Expect(p.Holds(at)).To(Equal(held))
		},
		Entry("before the first sample", telem.NewAlignment(2, 4), false),
		Entry("at the first sample", telem.NewAlignment(2, 5), true),
		Entry("at the last sample", telem.NewAlignment(2, 7), true),
		Entry("after the last sample", telem.NewAlignment(2, 8), false),
		Entry("in an earlier domain", telem.NewAlignment(1, 6), false),
		Entry("in a later domain", telem.NewAlignment(3, 6), false),
	)

	DescribeTable("Should start the time range of a pointer after the one before it",
		func(alignment telem.Alignment, start telem.TimeStamp) {
			prev := state.Pointer{
				First:     10,
				Last:      12,
				Alignment: telem.NewAlignment(1, 0),
				Samples:   3,
			}
			p := state.Pointer{First: 20, Last: 22, Alignment: alignment, Samples: 3}
			Expect(p.StartAfter(prev)).To(Equal(start))
		},
		Entry(
			"at the stamp after it when the samples go on",
			telem.NewAlignment(1, 3),
			telem.TimeStamp(13),
		),
		Entry(
			"at its own First after a gap in the samples",
			telem.NewAlignment(1, 4),
			telem.TimeStamp(20),
		),
		Entry(
			"at its own First in another alignment domain",
			telem.NewAlignment(2, 3),
			telem.TimeStamp(20),
		),
	)
})

var _ = Describe("Channel", func() {
	It("Should give the sealed and open segments in rising order of identity", func() {
		ch := state.NewChannel(
			5,
			state.Segment{ID: 1, Sealed: true},
			state.Segment{ID: 2},
			state.Segment{ID: 3, Sealed: true},
			state.Segment{ID: 4, Sealed: true},
			state.Segment{ID: 6},
		)
		Expect(ch.Key).To(Equal(uint32(5)))
		Expect(ch.Len()).To(Equal(5))
		Expect(segments(ch)).To(Equal([]state.Segment{
			{ID: 1, Sealed: true},
			{ID: 2},
			{ID: 3, Sealed: true},
			{ID: 4, Sealed: true},
			{ID: 6},
		}))
	})

	DescribeTable(
		"Should report whether a part can hold a live record of the key",
		func(ch *state.Channel, part uint64, may bool) {
			Expect(ch.MayHold(part)).To(Equal(may))
		},
		Entry("with no channel", nil, uint64(3), false),
		Entry("with no part", &state.Channel{}, uint64(0), false),
		Entry(
			"below the oldest",
			&state.Channel{Oldest: 3, Newest: 5},
			uint64(2),
			false,
		),
		Entry("at the oldest", &state.Channel{Oldest: 3, Newest: 5}, uint64(3), true),
		Entry("at the newest", &state.Channel{Oldest: 3, Newest: 5}, uint64(5), true),
		Entry(
			"above the newest",
			&state.Channel{Oldest: 3, Newest: 5},
			uint64(6),
			false,
		),
	)

	Describe("Time order", func() {
		// Pointer 20..22 goes on with the alignment of 10..12, so its range starts at
		// 13.
		ch := state.NewChannel(
			5,
			state.Segment{ID: 1, Sealed: true, Pointers: state.NewPointers(
				state.Pointer{
					First:     10,
					Last:      12,
					Alignment: telem.NewAlignment(1, 0),
					Samples:   3,
				},
			)},
			state.Segment{ID: 2, Pointers: state.NewPointers(
				state.Pointer{
					First:     20,
					Last:      22,
					Alignment: telem.NewAlignment(1, 3),
					Samples:   3,
				},
				state.Pointer{
					First:     40,
					Last:      41,
					Alignment: telem.NewAlignment(2, 0),
					Samples:   2,
				},
			)},
		)
		DescribeTable(
			"Should find the first pointer whose Last is at or after a stamp",
			func(t telem.TimeStamp, pos int) { Expect(ch.SearchGE(t)).To(Equal(pos)) },
			Entry("before the first", telem.TimeStamp(5), 0),
			Entry("at the Last of a pointer", telem.TimeStamp(12), 0),
			Entry("inside a pointer", telem.TimeStamp(21), 1),
			Entry("in a gap", telem.TimeStamp(30), 2),
			Entry("after the last", telem.TimeStamp(50), 3),
		)
		DescribeTable(
			"Should find the last pointer whose range starts at or before a stamp",
			func(t telem.TimeStamp, pos int) { Expect(ch.SearchLE(t)).To(Equal(pos)) },
			Entry("before the first", telem.TimeStamp(5), -1),
			Entry("at the start of a pointer that goes on", telem.TimeStamp(13), 1),
			Entry("before the First of a pointer that goes on", telem.TimeStamp(15), 1),
			Entry("in a gap", telem.TimeStamp(30), 1),
			Entry("after the last", telem.TimeStamp(50), 2),
		)
		DescribeTable(
			"Should find the first pointer whose First is after a stamp",
			func(t telem.TimeStamp, pos int) { Expect(ch.After(t)).To(Equal(pos)) },
			Entry("before the first", telem.TimeStamp(5), 0),
			Entry("at the First of a pointer", telem.TimeStamp(20), 2),
			Entry("just before the First of a pointer", telem.TimeStamp(19), 1),
			Entry("inside a pointer", telem.TimeStamp(21), 2),
			Entry("after the last", telem.TimeStamp(50), 3),
		)
		It("Should start a pointer that goes on from the one before it", func() {
			r := MustBeOK(ch.At(1))
			Expect(r.Segment.ID).To(Equal(uint64(2)))
			Expect(r.TimeRange()).To(Equal(telem.TimeRange{Start: 13, End: 23}))
			Expect(MustBeOK(ch.At(2)).TimeRange()).
				To(Equal(telem.TimeRange{Start: 40, End: 42}))
			Expect(ch.At(3)).To(BeZero())
			Expect(ch.At(-1)).To(BeZero())
		})
		It("Should find no pointer in a Channel with none", func() {
			empty := state.NewChannel(5)
			Expect(empty.SearchGE(0)).To(BeZero())
			Expect(empty.SearchLE(0)).To(Equal(-1))
			Expect(empty.At(0)).To(BeZero())
			Expect(state.Range{}.TimeRange()).To(BeZero())
		})
	})

	It("Should give the sealed segments alone", func() {
		ch := state.NewChannel(
			5,
			state.Segment{ID: 1, Sealed: true},
			state.Segment{ID: 2},
			state.Segment{ID: 3, Sealed: true},
		)
		Expect(ch.Sealed()).To(Equal([]state.Segment{
			{ID: 1, Sealed: true},
			{ID: 3, Sealed: true},
		}))
		Expect(state.NewChannel(5).Sealed()).To(BeEmpty())
	})

	It("Should stop at the first segment that the caller declines", func() {
		ch := state.NewChannel(5, state.Segment{ID: 1}, state.Segment{ID: 2})
		var ids []uint64
		for seg := range ch.All() {
			ids = append(ids, seg.ID)
			if seg.ID == 1 {
				break
			}
		}
		Expect(ids).To(Equal([]uint64{1}))
	})

	It("Should hold no segment when it has none", func() {
		ch := state.NewChannel(5)
		Expect(ch.Len()).To(BeZero())
		Expect(segments(ch)).To(BeEmpty())
		Expect(ch.Clocks()).To(BeEmpty())
	})

	It("Should give the stamp of its last sample in time order", func() {
		ch := state.NewChannel(
			5,
			state.Segment{ID: 1, Sealed: true, Pointers: state.NewPointers(
				state.Pointer{First: 40, Last: 42, Samples: 3},
			)},
			state.Segment{ID: 2, Pointers: state.NewPointers(
				state.Pointer{First: 10, Last: 12, Samples: 3},
			)},
		)
		Expect(ch.Last()).To(Equal(telem.TimeStamp(42)))
		Expect(state.NewChannel(5).Last()).To(Equal(telem.TimeStampMin))
	})

	It("Should give each clock that its segments name once, in rising order", func() {
		ch := state.NewChannel(
			5,
			state.Segment{ID: 1, Clock: 8, Sealed: true},
			state.Segment{ID: 2, Clock: 3, Sealed: true},
			state.Segment{ID: 3, Clock: 8},
		)
		Expect(ch.Clocks()).To(Equal([]uint32{3, 8}))
	})
})

var _ = Describe("Open segment", func() {
	ch := state.NewChannel(
		5,
		state.Segment{ID: 1, Sealed: true},
		state.Segment{ID: 2, Length: 8},
		state.Segment{ID: 6, Length: 4},
	)

	It("Should find an open segment by its identity", func() {
		Expect(MustBeOK(ch.OpenSegment(2))).To(Equal(state.Segment{ID: 2, Length: 8}))
		Expect(MustBeOK(ch.OpenSegment(6))).To(Equal(state.Segment{ID: 6, Length: 4}))
	})

	DescribeTable("Should find no open segment", func(id uint64) {
		Expect(ch.OpenSegment(id)).To(BeZero())
	},
		Entry("for a sealed segment", uint64(1)),
		Entry("for an identity between two open segments", uint64(4)),
		Entry("for an identity past the last segment", uint64(7)),
	)
})

var _ = Describe("Bounds", func() {
	b := state.Bounds{Length: 200, Pointers: 3, Span: 50}
	// seg returns a segment of length bytes with one pointer at each stamp of firsts.
	seg := func(length uint32, firsts ...telem.TimeStamp) state.Segment {
		ps := make([]state.Pointer, len(firsts))
		for i, f := range firsts {
			ps[i] = state.Pointer{First: f, Last: f}
		}
		return state.Segment{Length: length, Pointers: state.NewPointers(ps...)}
	}
	DescribeTable(
		"Should tell whether a segment is at a bound at a stamp",
		func(s state.Segment, at telem.TimeStamp, reached bool) {
			Expect(b.Reached(s, at)).To(Equal(reached))
		},
		Entry("below every bound", seg(100, 10, 20), telem.TimeStamp(59), false),
		Entry("at the length", seg(200, 10), telem.TimeStamp(10), true),
		Entry("past the length", seg(201, 10), telem.TimeStamp(10), true),
		Entry("at the pointer count", seg(100, 10, 20, 30), telem.TimeStamp(30), true),
		Entry(
			"at the span from the first stamp",
			seg(100, 10),
			telem.TimeStamp(60),
			true,
		),
		Entry("with no pointer, at any stamp", seg(100), telem.TimeStamp(1000), false),
	)
	DescribeTable(
		"Should fill each zero field with its default",
		func(in, out state.Bounds) { Expect(in.OrDefault()).To(Equal(out)) },
		Entry(
			"with no field set",
			state.Bounds{},
			state.Bounds{Length: 1 << 30, Pointers: 4096, Span: 7 * telem.Day},
		),
		Entry(
			"with only the length set",
			state.Bounds{Length: 8},
			state.Bounds{Length: 8, Pointers: 4096, Span: 7 * telem.Day},
		),
		Entry(
			"with only the pointer count set",
			state.Bounds{Pointers: 2},
			state.Bounds{Length: 1 << 30, Pointers: 2, Span: 7 * telem.Day},
		),
		Entry(
			"with only the span set",
			state.Bounds{Span: 5},
			state.Bounds{Length: 1 << 30, Pointers: 4096, Span: 5},
		),
		Entry("with every field set", b, b),
	)
})

var _ = Describe("Segment", func() {
	// The invariant check compares segments field by field, so a new field must join
	// that compare.
	It("Should hold the fields that the invariant check compares", func() {
		t := reflect.TypeFor[state.Segment]()
		names := make([]string, t.NumField())
		for i := range names {
			names[i] = t.Field(i).Name
		}
		Expect(names).To(Equal([]string{
			"ID",
			"Clock",
			"Version",
			"File",
			"DataType",
			"Unit",
			"Sealed",
			"Checked",
			"Length",
			"TailCRC",
			"Pointers",
			"Part",
			"Kept",
		}))
	})
})
