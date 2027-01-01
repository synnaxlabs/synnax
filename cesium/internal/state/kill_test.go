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

var _ = Describe("Kills", func() {
	var s *state.State
	BeforeEach(func() {
		cfg := config(&appended{})
		cfg.Generation = 4
		s = MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		run(s)
	})
	// kills returns the kills of the snapshot once the owner ran every queued request.
	kills := func() []state.Kill {
		GinkgoHelper()
		return MustSucceed(s.Snapshot()).Kills
	}
	// parted hands ranges to s as the ranges of the head of generation.
	parted := func(generation uint64, ranges ...state.PartRange) {
		GinkgoHelper()
		Expect(
			s.Parted(generation, nil, ranges, nil, nil, func(uint64) {}),
		).To(Succeed())
	}
	cut := &log.Tombstone{
		Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
	}

	It("Should kill a sealed segment that a tombstone cuts, with the generation of "+
		"its log", func() {
		Expect(s.Durable(11, []log.Record{cut})).To(Succeed())
		want := []state.Kill{{Key: 6, Segment: 3, Generation: 4}}
		Expect(kills()).To(Equal(want))
		Expect(s.Channel(6).Kills).To(Equal(want))
	})

	It("Should not kill an open segment that a tombstone cuts", func() {
		Expect(s.Durable(11, []log.Record{
			&log.Tombstone{Key: 5, Start: 35, End: 60},
		})).To(Succeed())
		Expect(kills()).To(BeEmpty())
	})

	It("Should make no kill for a Kept mark, which names no segment that a part "+
		"holds", func() {
		Expect(s.Durable(11, []log.Record{&log.Kept{Segment: 2}})).To(Succeed())
		Expect(kills()).To(BeEmpty())
	})

	It("Should kill the old segment of a Replace", func() {
		Expect(s.Durable(11, []log.Record{cut})).To(Succeed())
		Expect(s.Switch(5)).To(Succeed())
		parted(5)
		Expect(kills()).To(BeEmpty())
		Expect(s.Durable(12, []log.Record{createNine, replaceThree(nil)})).To(Succeed())
		Expect(kills()).To(Equal([]state.Kill{{Key: 6, Segment: 3, Generation: 5}}))
	})

	It("Should kill every segment of a dropped key", func() {
		Expect(s.Durable(11, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Expect(kills()).To(Equal([]state.Kill{{Key: 6, All: true, Generation: 4}}))
	})

	It("Should stamp a kill after a switch with the generation of the new log", func() {
		Expect(s.Switch(5)).To(Succeed())
		Expect(s.Durable(11, []log.Record{cut})).To(Succeed())
		Expect(kills()).To(Equal([]state.Kill{{Key: 6, Segment: 3, Generation: 5}}))
	})

	It("Should drop the kills from before the generation of a committed head and keep "+
		"the rest", func() {
		Expect(s.Durable(11, []log.Record{cut})).To(Succeed())
		Expect(s.Switch(5)).To(Succeed())
		Expect(s.Durable(12, []log.Record{
			&log.Tombstone{Key: 6, Start: 30, End: 31},
		})).To(Succeed())
		parted(5)
		want := []state.Kill{{Key: 6, Segment: 3, Generation: 5}}
		Expect(kills()).To(Equal(want))
		Expect(s.Channel(6).Kills).To(Equal(want))
	})

	It("Should keep the drop of a key until a head after it is committed", func() {
		Expect(s.Durable(11, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		parted(4)
		Expect(kills()).To(Equal([]state.Kill{{Key: 6, All: true, Generation: 4}}))
		parted(5)
		Expect(kills()).To(BeEmpty())
	})

	It("Should give each key its part range and the parts of the head, and take the "+
		"range of a key that a later head leaves out", func() {
		var before *state.Channel
		var count uint64
		onCount := func(c uint64) { before, count = s.Channel(6), c }
		parts := []state.Part{{ID: 2}, {ID: 3, Dead: []byte{1}}}
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 2, Newest: 3}},
			parts,
			nil,
			onCount,
		)).To(Succeed())
		MustSucceed(s.Snapshot())
		// The owner counts before it publishes the ranges that name the parts.
		Expect(before.Oldest).To(BeZero())
		Expect(count).To(BeNumerically(">", 0))
		ch := s.Channel(6)
		Expect(ch.Oldest).To(Equal(uint64(2)))
		Expect(ch.Newest).To(Equal(uint64(3)))
		Expect(ch.Parts).To(Equal(parts))
		// The Channel shares the list of the head, so a read sees its dead marks.
		Expect(&ch.Parts[0]).To(BeIdenticalTo(&parts[0]))
		parted(6)
		MustSucceed(s.Snapshot())
		Expect(s.Channel(6).Oldest).To(BeZero())
		Expect(s.Channel(6).Newest).To(BeZero())
	})

	It("Should keep a kill that the head carries, and drop it at the first later head "+
		"that folds it", func() {
		Expect(s.Durable(11, []log.Record{cut})).To(Succeed())
		want := []state.Kill{{Key: 6, Segment: 3, Generation: 4}}
		Expect(s.Parted(5, nil, nil, nil, want, func(uint64) {})).To(Succeed())
		Expect(kills()).To(Equal(want))
		Expect(s.Channel(6).Kills).To(Equal(want))
		parted(6)
		Expect(kills()).To(BeEmpty())
	})

	It("Should give in a snapshot the generation of the head of the last Parted",
		func() {
			Expect(MustSucceed(s.Snapshot()).Parted).To(BeZero())
			parted(5)
			Expect(MustSucceed(s.Snapshot()).Parted).To(Equal(uint64(5)))
		})

	It("Should give no range to a key that a drop recreated after the snapshot of the "+
		"head", func() {
		Expect(s.Durable(11, []log.Record{
			&log.Drop{Key: 6},
			&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 8},
		})).To(Succeed())
		parted(4, state.PartRange{Key: 6, Oldest: 2, Newest: 3})
		MustSucceed(s.Snapshot())
		// A range would publish the recreated key, which nothing else has published.
		Expect(s.Channel(6)).To(BeNil())
		parted(5, state.PartRange{Key: 6, Oldest: 2, Newest: 3})
		MustSucceed(s.Snapshot())
		Expect(s.Channel(6).Oldest).To(Equal(uint64(2)))
	})

	It("Should give the range of the head to a key that a drop recreated before its "+
		"snapshot, also when the head carries the kill of the drop", func() {
		Expect(s.Durable(11, []log.Record{
			&log.Drop{Key: 6},
			&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 8},
		})).To(Succeed())
		drop := []state.Kill{{Key: 6, All: true, Generation: 4}}
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 3, Newest: 3}},
			nil,
			drop,
			func(uint64) {},
		)).To(Succeed())
		Expect(kills()).To(Equal(drop))
		Expect(s.Channel(6).Oldest).To(Equal(uint64(3)))
	})
})

var _ = Describe("Head kills", func() {
	It("Should give each key the kills that its head keeps, and keep the kills of a "+
		"dropped key", func() {
		kills := []state.Kill{
			{Key: 6, Segment: 3, Generation: 2},
			{Key: 7, All: true, Generation: 2},
		}
		s := MustSucceed(state.Open(
			config(&appended{}),
			sample(func(d *draft) { d.Kills = kills }),
		))
		run(s)
		Expect(s.Channel(6).Kills).To(Equal(kills[:1]))
		Expect(MustSucceed(s.Snapshot()).Kills).To(Equal(kills))
	})

	It("Should keep a kill of a segment of a key that the head holds no segment of",
		func() {
			kills := []state.Kill{{Key: 9, Segment: 3, Generation: 2}}
			s := MustSucceed(state.Open(
				config(&appended{}),
				sample(func(d *draft) { d.Kills = kills }),
			))
			run(s)
			Expect(s.Channel(9).Kills).To(Equal(kills))
			Expect(MustSucceed(s.Snapshot()).Kills).To(Equal(kills))
		})
})
