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
			Expect(MustBeOk(ps.Last())).To(Equal(want[len(want)-1]))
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

	It("Should panic at an index that it holds no pointer at", func() {
		ps := state.NewPointers(a, b)
		Expect(func() { ps.At(2) }).To(Panic())
		Expect(func() { state.NewPointers().At(0) }).To(Panic())
	})

	DescribeTable(
		"Should find the first pointer that shares a stamp with a range",
		func(first, last telem.TimeStamp, want state.Pointer) {
			ps := state.NewPointers(a, b, c)
			Expect(MustBeOk(ps.Reaching(first, last))).To(Equal(want))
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
			Expect(MustBeOk(state.NewPointers(b, c, a).Next(from))).To(Equal(want))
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

	DescribeTable(
		"Should report whether a pointer continues the stretch of another",
		func(next telem.Alignment, want bool) {
			prev := state.Pointer{Alignment: telem.NewAlignment(2, 5), Samples: 3}
			Expect(state.Pointer{Alignment: next}.Follows(prev)).To(Equal(want))
		},
		Entry("at the sample after its last", telem.NewAlignment(2, 8), true),
		Entry("with a sample missing between them", telem.NewAlignment(2, 9), false),
		Entry("over its last sample", telem.NewAlignment(2, 7), false),
		Entry("in another domain", telem.NewAlignment(3, 0), false),
	)

	It("Should keep its pointers when the slice it was made of changes", func() {
		in := []state.Pointer{a, b, c}
		ps := state.NewPointers(in...)
		in[0], in[2] = c, a
		Expect(pointerList(ps)).To(Equal([]state.Pointer{a, b, c}))
	})
})
