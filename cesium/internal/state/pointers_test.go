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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Pointers", func() {
	var (
		a = state.Pointer{First: 10, Last: 12, Length: 24, Samples: 3}
		b = state.Pointer{First: 20, Last: 21, Offset: 24, Length: 16, Samples: 2}
		c = state.Pointer{First: 30, Last: 30, Offset: 40, Length: 8, Samples: 1}
	)

	It("Should hold no pointer when made of none", func() {
		ps := state.NewPointers()
		Expect(ps).To(Equal(state.Pointers{}))
		Expect(ps.Len()).To(BeZero())
		Expect(ps.Last()).To(BeZero())
		Expect(ps.All()).To(BeEmpty())
	})

	DescribeTable(
		"Should give the pointers that it was made of, in order",
		func(want []state.Pointer) {
			ps := state.NewPointers(want...)
			Expect(ps.Len()).To(Equal(len(want)))
			Expect(MustBeOK(ps.Last())).To(Equal(want[len(want)-1]))
			var all []state.Pointer
			for i, p := range ps.All() {
				Expect(i).To(Equal(len(all)))
				Expect(ps.At(i)).To(Equal(p))
				all = append(all, p)
			}
			Expect(all).To(Equal(want))
		},
		Entry("one pointer", []state.Pointer{a}),
		Entry("several pointers", []state.Pointer{a, b, c}),
	)

	It("Should give the size of its samples", func() {
		Expect(state.NewPointers().Size()).To(BeZero())
		Expect(state.NewPointers(a, b, c).Size()).To(Equal(telem.Size(48)))
	})

	It("Should give the offset after its last sample", func() {
		Expect(state.NewPointers().End()).To(BeZero())
		Expect(state.NewPointers(a, c).End()).To(BeEquivalentTo(48))
	})

	DescribeTable(
		"Should give the time range of its samples",
		func(want telem.TimeRange, ps ...state.Pointer) {
			Expect(state.NewPointers(ps...).TimeRange()).To(Equal(want))
		},
		Entry("no pointer", telem.TimeRange{}),
		Entry("one pointer", telem.TimeRange{Start: 10, End: 13}, a),
		Entry("pointers in time order", telem.TimeRange{Start: 10, End: 31}, a, b, c),
		Entry("the last in time first", telem.TimeRange{Start: 10, End: 31}, c, a, b),
		Entry("the first in time last", telem.TimeRange{Start: 10, End: 31}, b, c, a),
		Entry(
			"a pointer over the time of the others",
			telem.TimeRange{Start: 5, End: 41},
			state.Pointer{First: 5, Last: 40, Samples: 2},
			a,
			b,
		),
		Entry("stamps before zero", telem.TimeRange{Start: -9, End: -1}, state.Pointer{
			First:   -9,
			Last:    -2,
			Samples: 2,
		}),
	)

	It("Should panic at an index that it holds no pointer at", func() {
		ps := state.NewPointers(a, b)
		Expect(func() { ps.At(2) }).To(Panic())
		Expect(func() { state.NewPointers().At(0) }).To(Panic())
	})

	DescribeTable(
		"Should find the first pointer that shares a stamp with a range",
		func(first, last telem.TimeStamp, want state.Pointer) {
			ps := state.NewPointers(a, b, c)
			Expect(MustBeOK(ps.Reaching(first, last))).To(Equal(want))
		},
		Entry("a range that ends on a first stamp", a.First-5, a.First, a),
		Entry("a range that starts on a last stamp", a.Last, a.Last+1, a),
		Entry("a range over every pointer", a.First, c.Last, a),
		Entry("a range inside a pointer", b.First, b.First, b),
		Entry("the last pointer", c.First, c.Last, c),
	)

	DescribeTable(
		"Should find no pointer for a range that shares no stamp with one",
		func(first, last telem.TimeStamp) {
			p, ok := state.NewPointers(a, b, c).Reaching(first, last)
			Expect(ok).To(BeFalse())
			Expect(p).To(BeZero())
		},
		Entry("before the first pointer", a.First-5, a.First-1),
		Entry("between two pointers", a.Last+1, b.First-1),
		Entry("after the last pointer", c.Last+1, c.Last+5),
	)

	DescribeTable(
		"Should give the first pointer in time that ends at or after a stamp",
		func(from telem.TimeStamp, want state.Pointer) {
			// A backfill puts a pointer after later ones in the stream.
			Expect(MustBeOK(state.NewPointers(b, c, a).Next(from))).To(Equal(want))
		},
		Entry("before the first pointer", a.First-5, a),
		Entry("on a last stamp", a.Last, a),
		Entry("between two pointers", a.Last+1, b),
		Entry("inside a pointer", b.Last, b),
		Entry("in the last pointer", c.Last, c),
	)

	It("Should give no pointer after the last stamp", func() {
		_, ok := state.NewPointers(b, c, a).Next(c.Last + 1)
		Expect(ok).To(BeFalse())
		_, ok = state.NewPointers().Next(0)
		Expect(ok).To(BeFalse())
	})

	Describe("Joined", func() {
		// on returns the pointer of ten samples and bytes at offset off, with a stamp
		// from off on for each sample.
		on := func(domain, index, off uint32) state.Pointer {
			return pointer(domain, index, int64(off), int64(off+9), off, 10, 10)
		}
		var (
			first  = on(1, 0, 0)
			second = on(1, 10, 10)
			// A stretch of the clock starts after second.
			third = on(2, 0, 20)
			// Ten bytes and samples between third and gapped went away.
			gapped = on(2, 20, 40)
			last   = on(2, 30, 50)
			// A backfill starts a stretch after last in the stream.
			early = pointer(3, 0, -10, -1, 60, 10, 10)
			ps    = state.NewPointers(first, second, third, gapped, last, early)
		)

		DescribeTable("Should give the pointers with no gap up to one",
			func(p state.Pointer, want ...state.Pointer) {
				Expect(ps.Joined(p)).To(Equal(want))
			},
			Entry("of the first one", first, first),
			Entry("over the start of a stretch", third, first, second, third),
			Entry("after a gap", gapped, gapped),
			Entry("up to a gap", last, gapped, last),
			Entry("after later samples", early, early),
		)
	})

	It("Should keep its pointers when the slice it was made of changes", func() {
		in := []state.Pointer{a, b, c}
		ps := state.NewPointers(in...)
		in[0], in[2] = c, a
		Expect(pointerList(ps)).To(Equal([]state.Pointer{a, b, c}))
	})
})
