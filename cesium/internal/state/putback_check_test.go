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

var _ = Describe("Check: a put-back record among the segments of its key", func() {
	It("Should keep the segments of the key in rising order of identity, as a head "+
		"needs", func() {
		// The state holds segments 3 and 15 of key 6, and part 7 holds segment 11.
		sealed := func(id uint64, p state.Pointer) state.Segment {
			return state.Segment{
				ID: id, Clock: 5, Version: 1, DataType: 4, Sealed: true, Length: 12,
				TailCRC: 3, Pointers: state.NewPointers(p),
			}
		}
		record := sealed(11, pointer(1, 0, 10, 30, 0, 12, 3))
		record.Part = 7
		var s *state.State
		cfg := config(&appended{})
		cfg.Preload = func(
			_ []state.Preload, needs state.Needs,
		) ([]state.Preload, error) {
			Expect(needs.Keys).To(Equal([]uint32{6}))
			ch := s.Channel(6)
			return []state.Preload{{
				Key: 6, Parts: ch.Parts, Kills: ch.Kills,
				Segments:  []state.Segment{record},
				UserParts: s.Parts(),
			}}, nil
		}
		snap := sample(func(d *draft) {
			d.six = []state.Segment{
				sealed(3, pointer(3, 0, 40, 60, 0, 12, 3)),
				sealed(15, pointer(4, 0, 70, 90, 0, 12, 3)),
			}
		})
		snap.Channels[1].PartedLast = 30
		s = MustSucceed(state.Open(cfg, snap))
		run(s)
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7, Size: 12}},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
		Expect(d.Release()).To(Succeed())
		Expect(segments(MustSucceed(s.Snapshot()).Channels[1])).To(HaveExactElements(
			HaveField("ID", uint64(3)),
			HaveField("ID", uint64(11)),
			HaveField("ID", uint64(15)),
		))
	})
})
