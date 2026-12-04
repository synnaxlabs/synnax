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
)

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
	})

	DescribeTable("Should give the stamp of the last sample of its pointers", func(
		segs []state.Segment,
		last telem.TimeStamp,
	) {
		Expect(state.NewChannel(5, segs...).Last()).To(Equal(last))
	},
		Entry("no segment", nil, telem.TimeStampMin),
		Entry(
			"segments with no pointer",
			[]state.Segment{{ID: 1, Sealed: true}, {ID: 2}},
			telem.TimeStampMin,
		),
		Entry(
			"the greatest Last across sealed and open segments",
			[]state.Segment{
				{ID: 1, Sealed: true, Pointers: []state.Pointer{{First: 1, Last: 9}}},
				{ID: 2, Pointers: []state.Pointer{
					{First: 10, Last: 12},
					{First: 3, Last: 4},
				}},
			},
			telem.TimeStamp(12),
		),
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
			"DataType",
			"Sealed",
			"Length",
			"TailCRC",
			"Pointers",
		}))
	})
})
