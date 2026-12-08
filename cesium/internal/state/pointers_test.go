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
		Expect(ps.Slice()).To(BeNil())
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
			Expect(ps.Slice()).To(Equal(want))
		},
		Entry("one pointer", []state.Pointer{a}),
		Entry("several pointers", []state.Pointer{a, b, c}),
	)

	It("Should panic at an index that it holds no pointer at", func() {
		ps := state.NewPointers(a, b)
		Expect(func() { ps.At(2) }).To(Panic())
		Expect(func() { state.NewPointers().At(0) }).To(Panic())
	})

	It("Should keep its pointers when the slice it was made of changes", func() {
		in := []state.Pointer{a, b, c}
		ps := state.NewPointers(in...)
		in[0], in[2] = c, a
		Expect(ps.Slice()).To(Equal([]state.Pointer{a, b, c}))
	})

	It("Should give its pointers in a new slice", func() {
		ps := state.NewPointers(a, b, c)
		ps.Slice()[0] = c
		Expect(ps.At(0)).To(Equal(a))
	})
})
