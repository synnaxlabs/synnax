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
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Put back", func() {
	var (
		a *appended
		s *state.State
		// parted is the record of segment 3 of key 6, which part 7 holds and the state
		// does not. held is segment 7 of key 6, which the state holds.
		parted, held state.Segment
	)
	BeforeEach(func() {
		parted = state.Segment{
			ID: 3, Clock: 5, Version: 1, DataType: 4, Sealed: true,
			Length: 12, TailCRC: 3, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		held = state.Segment{
			ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 4,
			Pointers: state.NewPointers(pointer(2, 0, 40, 40, 0, 4, 1)),
		}
		a = &appended{}
		cfg := config(a)
		cfg.Preload = func(
			_ []state.Preload, needs state.Needs,
		) ([]state.Preload, error) {
			Expect(needs.Keys).To(Equal([]uint32{6}))
			ch := s.Channel(6)
			return []state.Preload{{
				Key:       6,
				Parts:     ch.Parts,
				Kills:     ch.Kills,
				Segments:  []state.Segment{parted},
				UserParts: s.Parts(),
			}}, nil
		}
		s = MustSucceed(state.Open(cfg, sample(func(d *draft) {
			d.six = []state.Segment{held}
		})))
		a.s, a.seq = s, 9
		run(s)
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
	})
	// begin claims the stamps from 15 to 25 of key 6 for a delete, with the record that
	// part 7 holds.
	begin := func() *state.Delete {
		GinkgoHelper()
		return MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
	}
	// stored returns the durable segments of key 6.
	stored := func() []state.Segment {
		GinkgoHelper()
		return segments(MustSucceed(s.Snapshot()).Channels[1])
	}

	It("Should cut a record that only a part holds, and kill it in the part", func() {
		Expect(begin().Log([]*log.Tombstone{{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(Succeed())
		cut := parted
		cut.Part = 0
		cut.Pointers = state.NewPointers(
			pointer(1, 0, 10, 10, 0, 4, 1),
			pointer(1, 2, 30, 30, 8, 4, 1),
		)
		Expect(segments(s.Channel(6))).To(Equal([]state.Segment{cut, held}))
		Expect(stored()).To(Equal([]state.Segment{cut, held}))
		Expect(s.Channel(6).Kills).To(HaveExactElements(SatisfyAll(
			HaveField("Key", uint32(6)),
			HaveField("Segment", uint64(3)),
		)))
	})

	It("Should keep the part of a record that a delete cuts nothing from", func() {
		Expect(begin().Release()).To(Succeed())
		Expect(stored()).To(Equal([]state.Segment{parted, held}))
		Expect(s.Channel(6).Kills).To(BeEmpty())
	})

	It("Should put a record back once for two deletes that reach it", func() {
		Expect(begin().Release()).To(Succeed())
		Expect(begin().Release()).To(Succeed())
		Expect(stored()).To(Equal([]state.Segment{parted, held}))
	})
})
