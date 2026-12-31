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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clock users in parts", func() {
	var (
		a *appended
		s *state.State
		// user is the record of segment 3 of key 6, on the stamps of clock 5, which
		// part 7 holds and the state does not.
		user state.Segment
		// loads counts the calls of Preload. after runs once, after the next call and
		// before the step that uses it.
		loads int
		after func()
		// stamps are the records of key 5 that Preload returns.
		stamps []state.Segment
		// load gives user and stamps.
		load func(state.Needs) []state.Preload
	)
	// parted hands s the head of generation, whose part 7 holds user.
	parted := func(generation uint64) {
		GinkgoHelper()
		Expect(s.Parted(
			generation,
			nil,
			[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
	}
	// open opens a state of a sample with edits whose steps use preload. Its key 6
	// holds segment 7, after user.
	open := func(
		preload func([]state.Preload, state.Needs) ([]state.Preload, error),
		edits ...func(*draft),
	) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		cfg.Preload = preload
		s = MustSucceed(state.Open(cfg, sample(func(d *draft) {
			d.six = []state.Segment{{
				ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 4,
				Pointers: state.NewPointers(pointer(2, 0, 40, 40, 0, 4, 1)),
			}}
			for _, edit := range edits {
				edit(d)
			}
		})))
		a.s, a.seq = s, 9
		run(s)
		parted(5)
	}
	// openLoading opens a state as open does, with the Preload that load gives.
	openLoading := func(edits ...func(*draft)) {
		GinkgoHelper()
		open(func(_ []state.Preload, needs state.Needs) ([]state.Preload, error) {
			return load(needs), nil
		}, edits...)
	}
	BeforeEach(func() {
		user = state.Segment{
			ID: 3, Clock: 5, Version: 1, DataType: 4, Sealed: true,
			Length: 12, TailCRC: 3, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		loads, after, stamps = 0, nil, nil
		load = func(needs state.Needs) []state.Preload {
			GinkgoHelper()
			loads++
			// A record in a part of key 6 could name key 6 as its clock.
			Expect(needs.Users).To(ConsistOf(needs.Keys))
			pre := make([]state.Preload, len(needs.Keys))
			for i, key := range needs.Keys {
				ch := s.Channel(key)
				pre[i] = state.Preload{
					Key:       key,
					Parts:     ch.Parts,
					Kills:     ch.Kills,
					UserParts: s.Parts(),
				}
				if key == 5 {
					pre[i].Segments = stamps
					pre[i].Users = []state.User{{Key: 6, Segment: user}}
				} else {
					pre[i].Segments = []state.Segment{user}
				}
			}
			if after != nil {
				f := after
				after = nil
				f()
			}
			return pre
		}
		openLoading()
	})
	// begin claims the stamps from 15 to 25 of keys for a delete.
	begin := func(keys ...uint32) (*state.Delete, error) {
		return beginDelete(s, keys, s.Drops(), 15, 25)
	}
	// clockCut returns the Tombstone of the stamp 20 of clock 5, and dataCut that of
	// the sample of key 6 on it.
	clockCut := func() *log.Tombstone {
		cut := func(i uint32, stamp int64) *log.Cut {
			return &log.Cut{
				Segment:   2,
				Offset:    8 * i,
				Alignment: uint64(telem.NewAlignment(1, i)),
				Stamp:     stamp,
			}
		}
		return &log.Tombstone{
			Key: 5, Start: 15, End: 25, Left: cut(1, 10), Right: cut(2, 30),
		}
	}
	dataCut := func() *log.Tombstone {
		return &log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}
	}

	It("Should refuse a delete of stamps that a record in a part uses", func() {
		d := MustSucceed(begin(5))
		Expect(d.Log([]*log.Tombstone{clockCut()})).To(MatchError(ContainSubstring(
			"tombstone of clock 5 from 15 to 25, which key 6 uses from 10 to 30",
		)))
	})

	It("Should refuse a delete of stamps that a record in a part uses when the state "+
		"holds no segment of the clock", func() {
		openLoading(func(d *draft) { d.five, d.six = d.five[:1], nil })
		stamps = segments(s.Channel(5))
		Expect(s.Parted(
			6,
			[]state.Tag{{Part: 7, Segment: stamps[0]}},
			[]state.PartRange{
				{Key: 5, Oldest: 7, Newest: 7},
				{Key: 6, Oldest: 7, Newest: 7},
			},
			[]state.Part{{ID: 7}},
			nil,
			func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
		Expect(segments(s.Channel(5))).To(BeEmpty())
		stamps[0].Part = 7
		d := MustSucceed(begin(5))
		Expect(d.Log([]*log.Tombstone{clockCut()})).To(MatchError(ContainSubstring(
			"tombstone of clock 5 from 15 to 25, which key 6 uses from 10 to 30",
		)))
	})

	It("Should delete the stamps with the samples of the record on them", func() {
		d := MustSucceed(begin(5, 6))
		Expect(d.Log([]*log.Tombstone{dataCut(), clockCut()})).To(Succeed())
	})

	It("Should load no users for a delete of a key on another clock with no records "+
		"in parts", func() {
		Expect(s.Parted(
			6, nil, nil, []state.Part{{ID: 7}}, nil, func(uint64) {},
		)).To(Succeed())
		MustSucceed(s.Snapshot())
		d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 40, 45))
		Expect(d.Ends).ToNot(BeEmpty())
		Expect(loads).To(BeZero())
		Expect(d.Release()).To(Succeed())
	})

	It("Should delete stamps that a record used before a cut of it", func() {
		Expect(MustSucceed(begin(6)).Log([]*log.Tombstone{dataCut()})).
			To(Succeed())
		Expect(MustSucceed(begin(5)).Log([]*log.Tombstone{clockCut()})).
			To(Succeed())
	})

	It("Should delete stamps that a record used before a cut of it in another delete "+
		"that began later", func() {
		d := MustSucceed(begin(5))
		Expect(MustSucceed(begin(6)).Log([]*log.Tombstone{dataCut()})).
			To(Succeed())
		// The next head holds the cut, so the state drops the kill of the record.
		parted(20)
		Expect(d.Log([]*log.Tombstone{clockCut()})).To(Succeed())
	})

	DescribeTable("Should delete stamps that only a dropped key used",
		func(early bool) {
			var d *state.Delete
			if early {
				d = MustSucceed(begin(5))
			}
			Expect(a.durable([]log.Record{&log.Drop{Key: 6}})).To(Succeed())
			MustSucceed(s.Snapshot())
			if !early {
				d = MustSucceed(begin(5))
			}
			Expect(d.Log([]*log.Tombstone{clockCut()})).To(Succeed())
		},
		Entry("before the delete began", false),
		Entry("after the delete began", true),
	)

	It("Should delete stamps that a key used before a Drop of it, although a writer "+
		"creates the key again", func() {
		d := MustSucceed(begin(5))
		Expect(a.durable([]log.Record{&log.Drop{Key: 6}})).To(Succeed())
		MustSucceed(s.Snapshot())
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 31,
			Drops: s.Drops(),
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		Expect(d.Log([]*log.Tombstone{clockCut()})).To(Succeed())
	})

	It("Should load the users of a clock again when a head changes the parts", func() {
		after = func() { parted(6) }
		d := MustSucceed(begin(5))
		Expect(loads).To(Equal(2))
		Expect(d.Log([]*log.Tombstone{clockCut()})).To(MatchError(
			ContainSubstring("which key 6 uses from 10 to 30"),
		))
	})

	It("Should load a clock again when a head gives it its first part range during "+
		"the load", func() {
		var stamps state.Segment
		open(func(_ []state.Preload, needs state.Needs) ([]state.Preload, error) {
			loads++
			ch := s.Channel(5)
			if loads == 1 {
				Expect(s.Parted(
					6,
					[]state.Tag{{Part: 8, Segment: stamps}},
					[]state.PartRange{{Key: 5, Oldest: 8, Newest: 8}},
					[]state.Part{{ID: 8}},
					nil,
					func(uint64) {},
				)).To(Succeed())
				MustSucceed(s.Snapshot())
			}
			p := state.Preload{
				Key: 5, Parts: ch.Parts, Kills: ch.Kills, UserParts: s.Parts(),
			}
			if ch.Oldest != 0 {
				p.Segments = []state.Segment{stamps}
			}
			return []state.Preload{p}, nil
		})
		stamps = segments(s.Channel(5))[0]
		d := MustSucceed(begin(5))
		Expect(d.Ends).To(HaveLen(1))
		Expect(d.Release()).To(Succeed())
	})

	It("Should refuse a delete with no Preload while a head names parts", func() {
		open(nil)
		Expect(begin(5)).Error().To(SatisfyAll(
			refused(),
			MatchError(ContainSubstring("no preload of key 5")),
		))
	})
})
