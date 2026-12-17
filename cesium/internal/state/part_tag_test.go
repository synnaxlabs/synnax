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

var _ = Describe("Part tags", func() {
	var s *state.State
	BeforeEach(func() {
		s = MustSucceed(state.Open(config(&appended{}), sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		run(s)
	})
	// segment returns the visible record of segment 3 of key 6 once the owner ran every
	// queued request.
	segment := func() state.Segment {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		return segments(s.Channel(6))[0]
	}
	// rangeOf returns the first range of key 6 in time order.
	rangeOf := func() state.Range {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		return MustBeOk(s.Channel(6).At(0))
	}

	// parted hands tags to s as the tags of the head of generation 1.
	parted := func(tags ...state.Tag) error {
		return s.Parted(1, tags, nil, nil, nil, func(uint64) {})
	}

	It("Should tag a sealed segment whose record its part holds", func() {
		before := s.Channel(6)
		tags := []state.Tag{{Part: 7, Segment: segment()}}
		initial := s.Count()
		var published uint64
		Expect(s.Parted(1, tags, nil, nil, nil, func(count uint64) {
			published = count
		})).To(Succeed())
		Expect(segment().Part).To(Equal(uint64(7)))
		Expect(published).To(Equal(s.Count()))
		Expect(published).To(BeNumerically(">", initial))
		Expect(MustBeOk(before.At(0)).Segment.Part).To(BeZero())
		Expect(rangeOf().Segment.Part).To(Equal(uint64(7)))
	})

	It("Should clear the tag of a segment whose record differs from its part's",
		func() {
			Expect(parted(state.Tag{Part: 7, Segment: segment()})).To(Succeed())
			other := segment()
			other.TailCRC++
			Expect(parted(state.Tag{Part: 8, Segment: other})).To(Succeed())
			Expect(segment().Part).To(BeZero())
		})

	It("Should refuse a tag when only a pointer differs", func() {
		other := segment()
		p := other.Pointers.At(0)
		p.First++
		other.Pointers = state.NewPointers(p)
		Expect(parted(state.Tag{Part: 7, Segment: other})).To(Succeed())
		Expect(segment().Part).To(BeZero())
	})

	It("Should not tag a segment that is not sealed", func() {
		open := segments(s.Channel(5))[1]
		Expect(open.Sealed).To(BeFalse())
		Expect(parted(state.Tag{Part: 7, Segment: open})).To(Succeed())
		MustSucceed(s.Snapshot())
		Expect(segments(s.Channel(5))[1].Part).To(BeZero())
	})

	It("Should clear the tag of a segment that a tombstone cuts, so a reader takes "+
		"its own pointers", func() {
		Expect(parted(state.Tag{Part: 7, Segment: segment()})).To(Succeed())
		Expect(segment().Part).To(Equal(uint64(7)))
		Expect(s.Durable(11, []log.Record{&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(Succeed())
		seg := segment()
		Expect(seg.Part).To(BeZero())
		Expect(pointerList(seg.Pointers)).To(Equal([]state.Pointer{
			pointer(1, 0, 10, 10, 0, 4, 1),
			pointer(1, 2, 30, 30, 8, 4, 1),
		}))
	})
})

var _ = Describe("Parted size", func() {
	var (
		s      *state.State
		record state.Segment
	)
	BeforeEach(func() {
		cfg := config(&appended{})
		cfg.Generation = 4
		s = MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		run(s)
		MustSucceed(s.Snapshot())
		record = segments(s.Channel(6))[0]
	})
	// parted hands s the head of generation, where part holds the record of segment 3
	// of key 6 as it was before a cut.
	parted := func(generation, part uint64) {
		GinkgoHelper()
		Expect(s.Parted(
			generation,
			[]state.Tag{{Part: part, Segment: record}},
			[]state.PartRange{{Key: 6, Oldest: part, Newest: part, Size: 12}},
			[]state.Part{{ID: part}},
			nil,
			func(uint64) {},
		)).To(Succeed())
	}
	// cut takes one of the three samples out of segment 3.
	cut := func() {
		GinkgoHelper()
		Expect(s.Durable(11, []log.Record{&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(Succeed())
	}
	// sizes returns the parted size of key 6, and its whole size.
	sizes := func() [2]telem.Size {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		ch := s.Channel(6)
		return [2]telem.Size{ch.PartedSize, ch.Size()}
	}

	It("Should count a segment that a part holds once", func() {
		Expect(sizes()).To(Equal([2]telem.Size{0, 12}))
		parted(4, 7)
		Expect(sizes()).To(Equal([2]telem.Size{12, 12}))
	})

	It("Should not count a record that a tombstone ends, until a head folds its kill",
		func() {
			parted(3, 7)
			cut()
			Expect(sizes()).To(Equal([2]telem.Size{0, 8}))
			Expect(s.Parted(5, nil, nil, nil, nil, func(uint64) {})).To(Succeed())
			Expect(sizes()).To(Equal([2]telem.Size{0, 8}))
		})

	It("Should not count a record that a tombstone ended after the snapshot of its "+
		"head", func() {
		cut()
		parted(4, 7)
		Expect(sizes()).To(Equal([2]telem.Size{0, 8}))
	})

	It("Should count off once a record that a head moved to a new part before its "+
		"kill reached a head", func() {
		parted(3, 7)
		cut()
		parted(4, 8)
		Expect(sizes()).To(Equal([2]telem.Size{0, 8}))
	})

	It("Should not count a record that a kill of the opened head ends", func() {
		kills := []state.Kill{{Key: 6, Segment: 9, Generation: 3}}
		cfg := config(&appended{})
		cfg.Generation = 4
		s = MustSucceed(state.Open(cfg, sample(func(d *draft) { d.Kills = kills })))
		Expect(s.Replay(10, []log.Record{
			&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		})).To(Succeed())
		run(s)
		Expect(s.Parted(
			4,
			[]state.Tag{{Part: 7, Segment: record}},
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7, Size: 20}},
			[]state.Part{{ID: 7}},
			kills,
			func(uint64) {},
		)).To(Succeed())
		Expect(sizes()).To(Equal([2]telem.Size{12, 12}))
	})

	It("Should not count a record whose kill a head carries", func() {
		cut()
		parted(4, 7)
		Expect(s.Parted(
			5,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7, Size: 12}},
			[]state.Part{{ID: 7}},
			[]state.Kill{{Key: 6, Segment: 3, Generation: 4}},
			func(uint64) {},
		)).To(Succeed())
		Expect(sizes()).To(Equal([2]telem.Size{0, 8}))
	})
})

var _ = Describe("WithRecords", func() {
	It("Should take the records in place of the tagged segments, and keep the cuts, "+
		"range, parts, and kills", func() {
		tagged := state.Segment{
			ID: 2, Clock: 5, Version: 1, DataType: 7, Sealed: true, Length: 24,
			TailCRC: 1, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 24, 3)),
		}
		untagged := state.Segment{
			ID: 4, Clock: 5, Version: 1, DataType: 7, Length: 16, TailCRC: 2,
			Pointers: state.NewPointers(pointer(2, 0, 40, 50, 0, 16, 2)),
		}
		ch := state.NewChannel(6, tagged, untagged)
		ch.Cuts, ch.Oldest, ch.Newest = 2, 7, 7
		ch.Parts = []state.Part{{ID: 7}}
		ch.PartedSize = 24
		Expect(ch.Size()).To(Equal(telem.Size(40)))
		ch.Kills = []state.Kill{{Key: 6, Segment: 9, Generation: 3}}
		record := tagged
		record.Part = 0
		read := ch.WithRecords([]state.Segment{record})
		Expect(segments(read)).To(Equal([]state.Segment{record, untagged}))
		Expect(MustBeOk(read.At(0)).Segment.Part).To(BeZero())
		Expect(read.Size()).To(Equal(telem.Size(40)))
		Expect(read.Cuts).To(Equal(uint64(2)))
		Expect(read.Oldest).To(Equal(uint64(7)))
		Expect(read.Newest).To(Equal(uint64(7)))
		Expect(read.Parts).To(Equal(ch.Parts))
		Expect(read.Kills).To(Equal(ch.Kills))
		Expect(segments(ch)).To(Equal([]state.Segment{tagged, untagged}))
	})
})
