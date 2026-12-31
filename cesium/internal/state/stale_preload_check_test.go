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
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A step loads part records on the goroutine of its caller, so a delete can bury a
// record of the load before the owner runs the step that takes it, in the same head.
var _ = Describe("Check: a preload that a delete makes stale in its head", func() {
	var (
		s *state.State
		// loads counts the calls of Preload, and between runs once, after the next one
		// and before the step that takes its records.
		loads   int
		between func()
	)
	// bury writes the tombstone t of key 6, whose samples at 10, 20, and 30 the record
	// holds.
	bury := func(t *log.Tombstone) {
		GinkgoHelper()
		d := MustSucceed(beginDelete(
			s,
			[]uint32{6},
			s.Drops(),
			telem.TimeStamp(t.Start),
			telem.TimeStamp(t.End),
		))
		Expect(d.Log([]*log.Tombstone{t})).To(Succeed())
	}
	BeforeEach(func() {
		loads, between = 0, nil
		s = openParted(&loads, &between)
	})
	// left expects that the steps and the delete between them made n loads, and that
	// the state holds one sample of key 6 at each of stamps, and no other sample.
	left := func(n int, stamps []telem.TimeStamp) {
		GinkgoHelper()
		Expect(loads).To(Equal(n))
		MustSucceed(s.Snapshot())
		var found []telem.TimeStamp
		for _, seg := range segments(s.Channel(6)) {
			for _, p := range seg.Pointers.All() {
				Expect(p.First).To(Equal(p.Last))
				found = append(found, p.First)
			}
		}
		Expect(found).To(ConsistOf(stamps))
	}
	// whole buries every sample of the record, so the step needs no second load. middle
	// buries the sample at 20 alone, so the step must load again.
	whole := &log.Tombstone{Key: 6, End: 100}
	middle := &log.Tombstone{
		Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
	}

	DescribeTable("Should open a writer inside the buried samples, and keep them out",
		func(t *log.Tombstone, n int, stamps ...telem.TimeStamp) {
			between = func() { bury(t) }
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 20,
			}))
			Expect(w.Close()).To(Succeed())
			left(n, stamps)
		},
		Entry("of the whole record", whole, 2),
		Entry("of the middle of the record", middle, 3,
			telem.TimeStamp(10), telem.TimeStamp(30)),
	)

	DescribeTable("Should give a delete inside the buried samples no end",
		func(t *log.Tombstone, n int, stamps ...telem.TimeStamp) {
			between = func() { bury(t) }
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 16, 24))
			Expect(d.Ends).To(BeEmpty())
			Expect(d.Release()).To(Succeed())
			left(n, stamps)
		},
		Entry("of the whole record", whole, 2),
		Entry("of the middle of the record", middle, 3,
			telem.TimeStamp(10), telem.TimeStamp(30)),
	)
})

// openParted opens a state whose segment of key 6 is in part 7, so only a load gives
// the record of the segment. Each call of Preload adds one to loads, and the next one
// then runs between once, before the step that takes its records.
func openParted(loads *int, between *func()) *state.State {
	GinkgoHelper()
	var (
		s      *state.State
		record state.Segment
	)
	a := &appended{}
	cfg := config(a)
	cfg.Preload = func(
		pre []state.Preload,
		needs state.Needs,
	) ([]state.Preload, error) {
		*loads++
		pre = pre[:0]
		for _, key := range needs.Keys {
			ch := s.Channel(key)
			p := state.Preload{Key: key, Parts: ch.Parts, Kills: ch.Kills}
			if key == 6 && len(ch.Kills) == 0 {
				p.Segments = []state.Segment{record}
			}
			// No key has key 6 as its clock, so the load has no users of it.
			if slices.Contains(needs.Users, key) {
				Expect(key).To(Equal(uint32(6)))
				p.UserParts = s.Parts()
			}
			pre = append(pre, p)
		}
		if f := *between; f != nil {
			*between = nil
			f()
		}
		return pre, nil
	}
	s = MustSucceed(state.Open(cfg, sample()))
	Expect(s.Replay(10, []log.Record{
		&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
	})).To(Succeed())
	a.s, a.seq = s, 10
	run(s)
	MustSucceed(s.Snapshot())
	record = segments(s.Channel(6))[0]
	Expect(s.Parted(
		5,
		[]state.Tag{{Part: 7, Segment: record}},
		[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7, Size: 12}},
		[]state.Part{{ID: 7}},
		nil,
		func(uint64) {},
	)).To(Succeed())
	MustSucceed(s.Snapshot())
	// The state no longer holds the segment, so only a load can give the record.
	Expect(s.Channel(6).Oldest).To(Equal(uint64(7)))
	Expect(segments(s.Channel(6))).To(BeEmpty())
	return s
}
