// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
)

var _ = Describe("WithRecords", func() {
	It("Should drop parted segments, merge the records, and keep the fields", func() {
		ch := state.NewChannel(
			7,
			state.Segment{ID: 1, Sealed: true},
			state.Segment{ID: 3, Sealed: true, Part: 2},
			state.Segment{ID: 5, Sealed: true},
		)
		ch.Cuts = 4
		ch.Oldest, ch.Newest = 2, 3
		ch.Parts = []state.Part{{ID: 2}, {ID: 3}}
		ch.Kills = []state.Kill{{Key: 7, Segment: 9, Generation: 1}}
		out := testutil.WithRecords(ch, []state.Segment{
			{ID: 4, Sealed: true, Part: 3},
			{ID: 2, Sealed: true, Part: 2},
		})
		Expect(out.Key).To(Equal(uint32(7)))
		ids := lo.Map(collect(out), func(s state.Segment, _ int) uint64 { return s.ID })
		Expect(ids).To(Equal([]uint64{1, 2, 4, 5}))
		Expect(out.Cuts).To(Equal(uint64(4)))
		Expect(out.Oldest).To(Equal(uint64(2)))
		Expect(out.Newest).To(Equal(uint64(3)))
		Expect(out.Parts).To(Equal(ch.Parts))
		Expect(out.Kills).To(Equal(ch.Kills))
	})
})

func collect(ch *state.Channel) []state.Segment {
	var segs []state.Segment
	for seg := range ch.All() {
		segs = append(segs, *seg)
	}
	return segs
}
