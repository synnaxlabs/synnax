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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Forget", func() {
	var (
		a      *appended
		s      *state.State
		record state.Segment
	)
	BeforeEach(func() {
		a = &appended{}
		cfg := config(a)
		cfg.Generation = 4
		cfg.Preload = preloadOf(&s, &record)
		s = MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
		MustSucceed(s.Snapshot())
		record = segments(s.Channel(6))[0]
	})
	// parted hands s the head of generation, which names parts and tags segment 3 of
	// key 6 with the last of them, or with tag when it is not zero.
	parted := func(generation, tag uint64, parts ...state.Part) {
		GinkgoHelper()
		partSix(s, &record, generation, tag, parts...)
	}
	// held returns the segments of key 6 that s holds.
	held := func() []state.Segment {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		return segments(s.Channel(6))
	}

	It("Should take a segment out of the state, and not as a dead one, once the head "+
		"names its part", func() {
		Expect(held()).To(HaveLen(1))
		parted(5, 0, state.Part{ID: 7})
		Expect(held()).To(BeEmpty())
		Expect(a.takeDead(s)).To(BeEmpty())
		ch := s.Channel(6)
		Expect([]uint64{ch.Oldest, ch.Newest}).To(Equal([]uint64{7, 7}))
		Expect(ch.PartedLast).To(Equal(telem.TimeStamp(30)))
		Expect(ch.Last()).To(Equal(telem.TimeStamp(30)))
	})

	It(
		"Should keep a segment with the tag of a part that the head does not name, until "+
			"a head names its new part",
		func() {
			parted(5, 9, state.Part{ID: 7})
			Expect(held()).To(ConsistOf(HaveField("Part", uint64(9))))
			parted(6, 0, state.Part{ID: 7}, state.Part{ID: 8})
			Expect(held()).To(BeEmpty())
		},
	)

	It("Should count in a pick the offer of a key that the state holds no segment of, "+
		"and ask for a new pick once its parts change", func(ctx SpecContext) {
		parted(5, 0, state.Part{ID: 7})
		MustSucceed(s.Snapshot())
		ch := s.Channel(6)
		offer := state.Offer{
			Key: 6, Clock: 5, Last: 30, Parts: ch.Parts, Kills: ch.Kills,
		}
		pick := func(offers ...state.Offer) ([]uint32, error) {
			return s.PickClocks(ctx, [][]uint32{{6}}, nil, offers, 60, false)
		}
		Expect(pick(offer)).To(Equal([]uint32{5}))
		noClock := offer
		noClock.Clock, noClock.Last = 0, 0
		Expect(pick(noClock)).To(Equal([]uint32{0}))
		Expect(pick()).Error().To(MatchError(state.ErrClockTaken))
		parted(6, 0, state.Part{ID: 7}, state.Part{ID: 8})
		Expect(pick(offer)).Error().To(MatchError(state.ErrClockTaken))
	})

	It("Should ask for a new pick when a head takes a segment into a part after the "+
		"caller read its offers", func(ctx SpecContext) {
		pick := func() ([]uint32, error) {
			return s.PickClocks(ctx, [][]uint32{{6}}, nil, nil, 60, false)
		}
		Expect(pick()).To(Equal([]uint32{5}))
		parted(5, 0, state.Part{ID: 7})
		Expect(pick()).Error().To(MatchError(state.ErrClockTaken))
	})

	reached := telem.TimeRange{Start: 15, End: 25}
	DescribeTable(
		"Should keep a segment that a delete in progress can read, until a head after "+
			"the delete",
		func(key uint32, tr telem.TimeRange, want int) {
			d := MustSucceed(beginDelete(s, []uint32{key}, s.Drops(), tr.Start, tr.End))
			parted(5, 0, state.Part{ID: 7})
			Expect(held()).To(HaveLen(want))
			Expect(d.Release()).To(Succeed())
			parted(6, 0, state.Part{ID: 7})
			Expect(held()).To(BeEmpty())
		},
		Entry("a delete of its samples", uint32(6), reached, 1),
		Entry("a delete of its stamps", uint32(5), reached, 1),
		Entry(
			"a delete of its key past its samples",
			uint32(6),
			telem.TimeRange{Start: 40, End: 50},
			0,
		),
		Entry(
			"a delete of its clock past its samples",
			uint32(5),
			telem.TimeRange{Start: 60, End: 70},
			0,
		),
	)
})
