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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Edge stamps", func() {
	It(
		"Should take the stamps of an edge that reaches past the deleted range from the "+
			"records of the clock in parts",
		func() {
			// early and late hold the stamps 10 and 20 to 30 of segment 3 of key 6.
			// Part 7 holds both, and the state holds neither.
			stamps := func(id uint64, p state.Pointer) state.Segment {
				return state.Segment{
					ID:       id,
					Clock:    5,
					Version:  1,
					DataType: 7,
					Sealed:   true,
					Length:   p.Length,
					TailCRC:  1,
					Part:     7,
					Pointers: state.NewPointers(p),
				}
			}
			early := stamps(1, pointer(1, 0, 10, 10, 0, 8, 1))
			late := stamps(2, pointer(1, 1, 20, 30, 0, 16, 2))
			var (
				s     *state.State
				loads []state.Needs
			)
			a := &appended{}
			cfg := config(a)
			cfg.Preload = func(
				_ []state.Preload, needs state.Needs,
			) ([]state.Preload, error) {
				needs.Keys = slices.Clone(needs.Keys)
				needs.Users = slices.Clone(needs.Users)
				loads = append(loads, needs)
				pre := make([]state.Preload, len(needs.Keys))
				for i, key := range needs.Keys {
					pre[i] = state.Preload{Key: key, Parts: s.Channel(key).Parts}
					if slices.Contains(needs.Users, key) {
						pre[i].UserParts = s.Parts()
					}
					for _, seg := range []state.Segment{early, late} {
						_, ok := seg.Pointers.Reaching(needs.First, needs.Last)
						if key == 5 && ok {
							pre[i].Segments = append(pre[i].Segments, seg)
						}
					}
				}
				return pre, nil
			}
			s = MustSucceed(state.Open(cfg, sample(func(d *draft) {
				d.five = d.five[1:]
			})))
			a.s, a.seq = s, 9
			run(s)
			Expect(s.Parted(
				5,
				nil,
				[]state.PartRange{{Key: 5, Oldest: 7, Newest: 7}},
				[]state.Part{{ID: 7}},
				nil,
				func(uint64) {},
			)).To(Succeed())
			MustSucceed(s.Snapshot())
			d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 25, 28))
			Expect(d.Ends).To(HaveLen(1))
			want := []state.Ref{
				{Segment: early, Pointer: early.Pointers.At(0)},
				{Segment: late, Pointer: late.Pointers.At(0)},
			}
			Expect(d.Ends[0].Left.Stamps).To(Equal(want))
			Expect(d.Ends[0].Right.Stamps).To(Equal(want))
			Expect(loads).To(HaveExactElements(
				state.Needs{
					Keys: []uint32{6}, Users: []uint32{6}, First: 25, Last: 27,
				},
				state.Needs{
					Keys: []uint32{5, 6}, Users: []uint32{6}, First: 10, Last: 30,
				},
			))
			Expect(d.Release()).To(Succeed())
		},
	)
})
