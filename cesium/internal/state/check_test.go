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
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

// converted is a durable state of version 0 segments: clock 5 as segment 2, and key 6
// on clock 5 as segment 3, both sealed. Each edit changes segment 3.
func converted(edits ...func(*state.Segment)) *state.Snapshot {
	six := state.Segment{
		ID: 3, Clock: 5, DataType: 4, Sealed: true, File: 1, Length: 12,
		Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
	}
	for _, e := range edits {
		e(&six)
	}
	return &state.Snapshot{
		Sequence: 9,
		Limits:   state.Limits{Segments: 20, Alignments: 10},
		Channels: []*state.Channel{
			state.NewChannel(5, state.Segment{
				ID: 2, Clock: 5, DataType: 7, Sealed: true, File: 1, Length: 24,
				Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 24, 3)),
			}),
			state.NewChannel(6, six),
		},
	}
}

// oldConfig returns a config that reads version 0 segments and hands its records to a.
func oldConfig(a *appended) state.Config {
	cfg := config(a)
	cfg.Versions = set.New[uint16](0, 1)
	return cfg
}

func checked(s *state.Segment) { s.Checked = true }

var _ = Describe("Check", func() {
	It("Should turn on the checks of a sealed version 0 segment", func() {
		s := MustSucceed(state.Open(oldConfig(&appended{}), converted()))
		Expect(s.Replay(10, []log.Record{&log.Check{Segment: 3, Key: 6}})).
			To(Succeed())
		s.EndReplay()
		Expect(segments(s.Channel(6))[0].Checked).To(BeTrue())
		Expect(segments(s.Channel(5))[0].Checked).To(BeFalse())
		run(s)
		snap := MustSucceed(s.Snapshot())
		Expect(snap.Sequence).To(Equal(uint64(10)))
		Expect(segments(snap.Channels[1])).To(Equal(segments(converted(checked).
			Channels[1])))
		Expect(segments(snap.Channels[0])[0].Checked).To(BeFalse())
	})

	It("Should publish the checked segment without changing the sealed views that an "+
		"earlier Channel shares", func() {
		s := MustSucceed(state.Open(oldConfig(&appended{}), converted()))
		before := s.Channel(6)
		Expect(s.Replay(10, []log.Record{&log.Check{Segment: 3, Key: 6}})).
			To(Succeed())
		Expect(segments(s.Channel(6))[0].Checked).To(BeTrue())
		Expect(segments(before)[0].Checked).To(BeFalse())
	})

	DescribeTable(
		"Should mark the dead record of a segment that has its checks, so its "+
			"check file goes with it",
		func(gone log.Record, checks bool) {
			a := &appended{}
			s := MustSucceed(state.Open(oldConfig(a), converted()))
			seq := uint64(10)
			if checks {
				Expect(s.Replay(seq, []log.Record{&log.Check{Segment: 3, Key: 6}})).
					To(Succeed())
				seq++
			}
			Expect(s.Replay(seq, []log.Record{gone})).To(Succeed())
			run(s)
			Expect(a.takeDead(s)).To(HaveExactElements(SatisfyAll(
				deadSegment(3, 6, seq),
				HaveField("Checked", Equal(checks)),
			)))
		},
		Entry("a Drop of a checked segment", &log.Drop{Key: 6}, true),
		Entry("a Tombstone that empties a checked segment",
			&log.Tombstone{Key: 6, Start: 0, End: 100}, true),
		Entry("a Drop of an unchecked segment", &log.Drop{Key: 6}, false),
	)

	It("Should open on a head whose version 0 segment has its checks", func() {
		s := MustSucceed(state.Open(oldConfig(&appended{}), converted(checked)))
		s.EndReplay()
		Expect(segments(s.Channel(6))[0].Checked).To(BeTrue())
	})

	DescribeTable("Should refuse a Check of a segment that cannot take one", func(
		head func() *state.Snapshot,
		records []log.Record,
		msg string,
	) {
		s := MustSucceed(state.Open(oldConfig(&appended{}), head()))
		Expect(s.Replay(10, records)).To(SatisfyAll(
			MatchError(state.ErrRefused),
			MatchError(ContainSubstring(msg)),
		))
	},
		Entry(
			"a segment that no create made",
			func() *state.Snapshot { return converted() },
			[]log.Record{&log.Check{Segment: 9, Key: 6}},
			"check of segment 9, which no create made",
		),
		Entry(
			"a segment of another key",
			func() *state.Snapshot { return converted() },
			[]log.Record{&log.Check{Segment: 3, Key: 5}},
			"check of segment 3 of key 5, which holds key 6",
		),
		Entry(
			"a version 1 segment",
			func() *state.Snapshot { return sample() },
			[]log.Record{&log.Check{Segment: 2, Key: 5}},
			"check of segment 2, which is not a sealed version 0 segment",
		),
		Entry(
			"a segment that has its checks",
			func() *state.Snapshot { return converted() },
			[]log.Record{
				&log.Check{Segment: 3, Key: 6},
				&log.Check{Segment: 3, Key: 6},
			},
			"check of segment 3, which has its checks",
		),
	)

	DescribeTable(
		"Should refuse a head that gives the check flag to a segment that "+
			"is not a sealed version 0 segment",
		func(head *state.Snapshot, msg string) {
			Expect(state.Open(oldConfig(&appended{}), head)).Error().To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry(
			"a version 1 segment",
			sample(func(d *draft) { d.five[0].Checked = true }),
			"head names segment 2 of version 1 with the check flag",
		),
		Entry(
			"an open version 0 segment",
			converted(checked, func(s *state.Segment) { s.Sealed = false }),
			"head names segment 3 of version 0 with the check flag",
		),
	)
})
