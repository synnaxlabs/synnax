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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// draft is a head before sample builds the Channels of keys 5 and 6 from five and six.
type draft struct {
	*state.Snapshot
	five, six []state.Segment
}

// sample is a durable state: clock 5 with a sealed and an open segment, and key 6 on
// clock 5. Each edit changes the draft before sample builds the Channels.
func sample(edits ...func(d *draft)) *state.Snapshot {
	d := &draft{Snapshot: &state.Snapshot{
		Sequence: 9,
		Limits:   state.Limits{Segments: 20, Alignments: 10},
		Intents:  []uint32{8},
	}}
	d.five = []state.Segment{
		{
			ID: 2, Clock: 5, Version: 1, DataType: 7, Sealed: true,
			Length: 24, TailCRC: 1,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 24, 3)),
		},
		{
			ID: 4, Clock: 5, Version: 1, DataType: 7, Length: 16, TailCRC: 2,
			Pointers: state.NewPointers(pointer(2, 0, 40, 50, 0, 16, 2)),
		},
	}
	d.six = []state.Segment{{
		ID: 3, Clock: 5, Version: 1, DataType: 4, Length: 12, TailCRC: 3,
		Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
	}}
	for _, e := range edits {
		e(d)
	}
	d.Channels = []*state.Channel{
		state.NewChannel(5, d.five...),
		state.NewChannel(6, d.six...),
	}
	return d.Snapshot
}

var _ = Describe("Config", func() {
	DescribeTable(
		"Should refuse a config with a field that is not set",
		func(change func(*state.Config), field string) {
			cfg := config(&appended{})
			change(&cfg)
			Expect(state.Open(cfg, head(1, 1))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("version", func(c *state.Config) { c.Version = nil }, "version"),
		Entry(
			"a version it does not read",
			func(c *state.Config) { c.Version = testutil.Version(2) },
			"versions",
		),
		Entry(
			"a version of one data type that it does not read",
			func(c *state.Config) {
				c.Version = func(dataType uint8) uint16 {
					if dataType == 17 {
						return 4
					}
					return 1
				}
			},
			"data type 17",
		),
		Entry("append", func(c *state.Config) { c.Append = nil }, "append"),
		Entry("on head", func(c *state.Config) { c.OnHead = nil }, "on_head"),
		Entry(
			"a negative length bound",
			func(c *state.Config) { c.Bounds.Length = -1 },
			"bounds",
		),
		Entry(
			"a negative pointer bound",
			func(c *state.Config) { c.Bounds.Pointers = -1 },
			"bounds",
		),
		Entry(
			"a negative span bound",
			func(c *state.Config) { c.Bounds.Span = -1 },
			"bounds",
		),
		Entry(
			"a negative open pointer count",
			func(c *state.Config) { c.OpenPointers = -1 },
			"open_pointers",
		),
		Entry(
			"a negative threshold",
			func(c *state.Config) { c.Threshold = -0.1 },
			"threshold",
		),
		Entry(
			"a threshold above one",
			func(c *state.Config) { c.Threshold = 1.5 },
			"threshold",
		),
		Entry(
			"a threshold with no entry limit",
			func(c *state.Config) { c.Threshold = 0.2 },
			"entry_limit",
		),
	)

	It("Should give the bounds with each zero field set to its default", func() {
		cfg := config(&appended{})
		cfg.Bounds = state.Bounds{Length: 8}
		s := MustSucceed(state.Open(cfg, head(1, 1)))
		run(s)
		Expect(s.Bounds()).To(Equal(state.Bounds{
			Length:   8,
			Pointers: 4096,
			Span:     7 * telem.Day,
		}))
	})
})

var _ = Describe("Load", func() {
	It("Should open on a head and give back the same durable state", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(MustSucceed(s.Snapshot())).To(Equal(sample()))
		ch := s.Channel(5)
		Expect(segments(ch)).To(Equal(segments(sample().Channels[0])))
		Expect(s.Channel(7)).To(BeNil())
	})

	DescribeTable(
		"Should refuse a head whose values break a rule",
		func(change func(d *draft), wraps types.GomegaMatcher, msg string) {
			h := sample(change)
			Expect(state.Open(config(&appended{}), h)).Error().To(SatisfyAll(
				wraps,
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("an alignment number limit above stored data", func(d *draft) {
			d.Limits.Alignments = 1<<31 + 1
		}, refused(), "alignment number limit 2147483649"),
		Entry("segment 0", func(d *draft) {
			d.six[0].ID = 0
		}, refused(), "head names segment 0"),
		Entry("a segment at the limit", func(d *draft) {
			d.six[0].ID = 20
		}, refused(), "segment 20, not from 1 to below the limit 20"),
		Entry("a segment in two keys", func(d *draft) {
			d.six[0].ID = 2
		}, refused(), "head names segment 2 twice"),
		Entry("a sealed segment with no pointer", func(d *draft) {
			d.six[0].Sealed, d.six[0].Pointers = true, state.Pointers{}
		}, refused(), "head names segment 3, sealed with no pointer"),
		Entry("a version this binary does not read", func(d *draft) {
			d.six[0].Version = 2
		}, MatchError(log.ErrUnknown), "segment 3 has format version 2"),
		Entry("a version 0 segment that is not sealed", func(d *draft) {
			d.six[0].Version, d.six[0].File = 0, 4
		}, refused(), "segment 3 of version 0 is not a sealed old file"),
		Entry("a version 0 segment with no old file", func(d *draft) {
			d.six[0].Version, d.six[0].Sealed = 0, true
		}, refused(), "segment 3 of version 0 is not a sealed old file"),
		Entry("a version 1 segment that names an old file", func(d *draft) {
			d.six[0].File = 4
		}, refused(), "segment 3 of version 1 names old file 4"),
		Entry("a pointer of no samples", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 0))
		}, refused(), "a pointer of 0 samples"),
		Entry("fewer bytes than samples", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(1, 0, 10, 30, 0, 2, 3))
		}, refused(), "a pointer of 3 samples in 2 bytes"),
		Entry("a first stamp after the last", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(1, 0, 31, 30, 0, 12, 3))
		}, refused(), "from 31 to 30"),
		Entry("one sample with two stamps", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(1, 0, 10, 30, 0, 4, 1))
		}, refused(), "a pointer of 1 samples in 4 bytes from 10 to 30"),
		Entry("pointers that share stream bytes", func(d *draft) {
			d.five[1].Pointers = state.NewPointers(
				pointer(2, 0, 40, 50, 0, 16, 2),
				pointer(3, 0, 60, 70, 8, 8, 2),
			)
		}, refused(), "a pointer at 8, before the end 16"),
		Entry("alignment number 0", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(0, 0, 10, 30, 0, 12, 3))
		}, refused(), "with alignment 0 of 3 samples"),
		Entry("an alignment number at the limit", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(10, 0, 10, 30, 0, 12, 3))
		}, refused(), "with alignment 42949672960"),
		Entry("a sample index past its stretch", func(d *draft) {
			d.six[0].Pointers = state.NewPointers(pointer(1, 1<<32-2, 10, 30, 0, 12, 3))
		}, refused(), "of 3 samples"),
		Entry("a pointer past the length", func(d *draft) {
			d.six[0].Length = 11
		}, refused(), "segment 3 has a pointer past its length 11"),
		Entry("pointers of one key that overlap", func(d *draft) {
			d.five[1].Pointers = state.NewPointers(pointer(2, 0, 30, 50, 0, 16, 2))
		}, refused(), "key 5 has pointers that overlap at 30"),
	)
})

var _ = Describe("Run", func() {
	It("Should return the error that fails the state, and refuse later calls with it",
		func() {
			s := MustSucceed(state.Open(config(&appended{}), head(1, 1)))
			ran := make(chan error, 1)
			go func() { ran <- s.Run(context.Background()) }()
			Expect(s.Durable(5, nil)).To(Succeed())
			Eventually(ran).Should(Receive(MatchError(ContainSubstring(
				"entry 5 follows entry 0",
			))))
			Expect(s.Snapshot()).Error().To(MatchError(ContainSubstring("entry 5")))
		})
})

var _ = Describe("Replay", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
	})

	replay := func(records ...log.Record) error { return s.Replay(10, records) }

	It(
		"Should replay creates, commits, seals, drops, and intents into the state",
		func() {
			Expect(s.Replay(10, []log.Record{
				create(7, 9, 5),
				commit(2, 3, 0, 60, 70, slot(4, 24), slot(7, 8)),
				commit(1, 3, 2, 80, 80, slot(4, 28), slot(7, 12)),
				commit(1, 5, 0, 90, 90, slot(4, 32), slot(7, 16)),
				&log.Seal{Segment: 4, Length: 32, TailCRC: 96},
				&log.Intent{Key: 6},
				&log.Intent{Key: 8, Cleared: true},
			})).To(Succeed())
			Expect(s.Replay(11, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
			run(s)
			snap := MustSucceed(s.Snapshot())
			Expect(snap.Sequence).To(Equal(uint64(11)))
			Expect(snap.Intents).To(BeNil())
			Expect(snap.Channels).To(HaveLen(2))
			Expect(segments(snap.Channels[0])[1]).To(Equal(state.Segment{
				ID: 4, Clock: 5, Version: 1, DataType: 7, Sealed: true, Length: 32,
				TailCRC: 96,
				Pointers: state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(3, 0, 60, 80, 16, 12, 3),
					pointer(5, 0, 90, 90, 28, 4, 1),
				),
			}))
			Expect(snap.Channels[1]).To(Equal(state.NewChannel(9, state.Segment{
				ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 16, TailCRC: 48,
				Pointers: state.NewPointers(
					pointer(3, 0, 60, 80, 0, 12, 3),
					pointer(5, 0, 90, 90, 12, 4, 1),
				),
			})))
			Expect(segments(s.Channel(9))).To(Equal(segments(snap.Channels[1])))
			Expect(s.Channel(6)).To(BeNil())
		},
	)

	It("Should give the unsealed segments that Replay left, before EndReplay", func() {
		Expect(replay(
			create(7, 9, 5),
			commit(2, 3, 0, 60, 70, slot(7, 8)),
			&log.Seal{Segment: 4, Length: 16, TailCRC: 2},
		)).To(Succeed())
		var (
			keys []uint32
			segs []state.Segment
		)
		for key, seg := range s.Unsealed() {
			keys = append(keys, key)
			segs = append(segs, seg)
		}
		Expect(keys).To(Equal([]uint32{6, 9}))
		Expect(segs).To(Equal([]state.Segment{
			{ID: 3, Clock: 5, Version: 1, DataType: 4, Length: 12, TailCRC: 3},
			{ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 8, TailCRC: 24},
		}))
		Expect(s.Channel(9)).To(BeNil())
	})

	It("Should show readers the replayed state at EndReplay, before Run", func() {
		Expect(s.Channel(9)).To(BeNil())
		Expect(s.Replay(10, []log.Record{
			create(7, 9, 5),
			commit(2, 3, 0, 60, 70, slot(7, 8)),
		})).To(Succeed())
		Expect(s.Channel(9)).To(BeNil())
		s.EndReplay()
		Expect(segments(s.Channel(9))).To(HaveLen(1))
		Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
		run(s)
		Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
	})

	It("Should keep the pointers that replay added to an open segment in the views "+
		"of readers when a writer that takes it over adds one", func() {
		records := make([]log.Record, 0, 7)
		records = append(records, create(7, 9, 9))
		for i := range uint32(6) {
			at := int64(60 + 10*i)
			records = append(records, commit(1, 3+i, 0, at, at, slot(7, 4*(i+1))))
		}
		Expect(replay(records...)).To(Succeed())
		s.EndReplay()
		a.s, a.seq = s, 10
		run(s)
		old := s.Channel(9)
		want := pointerList(segments(old)[0].Pointers)
		Expect(want).To(HaveLen(6))
		w := MustSucceed(s.OpenWriter(context.Background(), clockWriter(120, false, 9)))
		held := MustBeOK(MustSucceed2(w.Held(9)))
		Expect(held.ID).To(Equal(uint64(7)))
		n := MustSucceed(w.NewAlignment())
		Expect(
			w.Commit(nil, commit(1, n, 0, 120, 120, slot(7, 28))),
		).Error().
			To(Succeed())
		Expect(pointerList(segments(old)[0].Pointers)).To(Equal(want))
		Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(Equal(append(
			slices.Clone(want),
			pointer(n, 0, 120, 120, 24, 4, 1),
		)))
		Expect(w.Close()).To(Succeed())
	})

	It("Should give a Channel the clocks of its segments, and drop a clock with its "+
		"last segment", func() {
		Expect(replay(create(7, 9, 5), create(8, 9, 8))).To(Succeed())
		s.EndReplay()
		a.s, a.seq = s, 10
		run(s)
		both := s.Channel(9)
		Expect(both.Clocks()).To(Equal([]uint32{5, 8}))
		Expect(a.durable([]log.Record{&log.Seal{Segment: 8}})).To(Succeed())
		Expect(MustSucceed(s.Snapshot()).Sequence).To(Equal(uint64(11)))
		Expect(s.Err()).To(Succeed())
		Expect(s.Channel(9).Clocks()).To(Equal([]uint32{5}))
		Expect(both.Clocks()).To(Equal([]uint32{5, 8}), "a published Channel")
	})

	It("Should return the head at a replay switch before readers see it",
		func() {
			Expect(s.Replay(10, []log.Record{
				create(7, 9, 5),
				commit(2, 3, 0, 60, 70, slot(7, 8)),
			})).To(Succeed())
			var ch *state.Channel
			Expect(s.ReplaySwitch(2).Channels).
				To(ContainElement(HaveField("Key", uint32(9)), &ch))
			Expect(segments(ch)).To(HaveLen(1))
			Expect(s.ReplaySnapshot().Channels).
				To(ContainElement(HaveField("Key", uint32(9)), &ch))
			Expect(segments(ch)).To(HaveLen(1))
			Expect(s.Channel(9)).To(BeNil())
		})

	It("Should keep kills on each side of a replay switch until its head covers them",
		func() {
			Expect(replay(
				&log.Seal{Segment: 3, Length: 12, TailCRC: 3},
				&log.Tombstone{
					Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
				},
			)).To(Succeed())
			before := state.Kill{Key: 6, Segment: 3, Generation: 1}
			after := state.Kill{Key: 6, Segment: 3, Generation: 5}
			head := s.ReplaySwitch(5)
			Expect(s.Replay(11, []log.Record{&log.Restart{}})).To(Succeed())
			Expect(s.EndReplay().Sequence).To(Equal(uint64(11)))
			Expect(head.Sequence).To(Equal(uint64(10)))
			Expect(head.Kills).To(HaveExactElements(before))
			run(s)
			Expect(s.Parted(1, nil, nil, nil, nil, func(uint64) {})).To(Succeed())
			Expect(s.Durable(12, []log.Record{
				&log.Tombstone{Key: 6, Start: 30, End: 31},
			})).To(Succeed())
			Expect(MustSucceed(s.Snapshot()).Kills).To(HaveExactElements(before, after))
			Expect(s.Parted(5, nil, nil, nil, nil, func(uint64) {})).To(Succeed())
			Expect(MustSucceed(s.Snapshot()).Kills).To(HaveExactElements(after))
			Expect(s.Switch(6)).To(Succeed())
			Expect(s.Parted(6, nil, nil, nil, nil, func(uint64) {})).To(Succeed())
			Expect(MustSucceed(s.Snapshot()).Kills).To(BeEmpty())
			Expect(a.switched()).To(HaveLen(1))
			Expect(a.switched()[0].Kills).To(HaveExactElements(after))
		})

	It("Should seal every open segment at a restart", func() {
		Expect(replay(&log.Restart{})).To(Succeed())
		run(s)
		snap := MustSucceed(s.Snapshot())
		for _, ch := range snap.Channels {
			for seg := range ch.All() {
				Expect(seg.Sealed).To(BeTrue())
			}
		}
	})

	DescribeTable("Should bury a segment that a record seals with no durable pointer",
		func(sealing log.Record) {
			Expect(replay(create(7, 9, 5), sealing)).To(Succeed())
			run(s)
			Expect(MustSucceed(s.Snapshot()).Channels).To(HaveLen(2))
			Expect(s.Channel(9)).To(emptyChannel())
			Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(7, 9, 10)))
			Expect(a.takeDead(s)).To(BeEmpty())
		},
		Entry("a Seal", &log.Seal{Segment: 7}),
		Entry("a Restart", &log.Restart{}),
	)

	It("Should raise the limits with a reserve", func() {
		Expect(replay(&log.Reserve{Segments: 40, Alignments: 100})).To(Succeed())
		run(s)
		Expect(MustSucceed(s.Snapshot()).Limits).
			To(Equal(state.Limits{Segments: 40, Alignments: 100}))
	})

	It("Should refuse a commit over stored data that a backfill wrote earlier in its "+
		"segment", func() {
		Expect(replay(
			commit(1, 3, 0, 32, 32, slot(4, 20)),
			commit(1, 4, 0, 32, 32, slot(4, 24)),
		)).To(SatisfyAll(
			refused(),
			MatchError(
				ContainSubstring("from 32 to 32 overlaps its pointer from 32 to "+
					"32"),
			),
		))
	})

	It("Should refuse a writer that starts inside data that replay committed", func() {
		Expect(replay(commit(2, 3, 0, 60, 70, slot(4, 32)))).To(Succeed())
		run(s)
		Expect(s.OpenWriter(context.Background(), clockWriter(65, true, 5))).Error().
			To(SatisfyAll(
				conflict(),
				MatchError(ContainSubstring("inside its stored data "+between(60, 70))),
			))
	})

	It("Should open again on the head of a state that replayed a backfill", func() {
		Expect(replay(commit(1, 3, 0, 32, 32, slot(4, 20)))).To(Succeed())
		run(s)
		snap := MustSucceed(s.Snapshot())
		MustSucceed(state.Open(config(&appended{}), snap))
	})

	It("Should refuse an entry that does not follow the last one", func() {
		Expect(s.Replay(11, []log.Record{&log.Restart{}})).
			To(MatchError(ContainSubstring("entry 11 follows entry 9")))
	})

	DescribeTable(
		"Should refuse a record that breaks a rule",
		func(r log.Record, wraps types.GomegaMatcher, msg string) {
			Expect(replay(r)).To(SatisfyAll(
				wraps,
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("a reserve above stored data", &log.Reserve{
			Segments:   20,
			Alignments: 1<<31 + 1,
		}, refused(), "alignment number limit 2147483649"),
		Entry("a reserve below the limits", &log.Reserve{Segments: 19, Alignments: 10},
			refused(), "reserve of limits 19 and 10, below 20 and 10"),
		Entry("a create of segment 0", create(0, 9, 5), refused(),
			"create of segment 0"),
		Entry("a create at the limit", create(20, 9, 5), refused(),
			"create of segment 20, not from 1 to below the limit 20"),
		Entry("a create of a segment that exists", create(3, 9, 5), refused(),
			"create of segment 3, which exists"),
		Entry(
			"a create of a version this binary does not read",
			&log.Create{
				Segment: 7,
				Key:     9,
				Clock:   5,
				Version: 2,
			},
			MatchError(log.ErrUnknown),
			"segment 7 has format version 2",
		),
		Entry(
			"a create of version 0",
			&log.Create{Segment: 7, Key: 9, Clock: 5},
			refused(),
			"create of segment 7 of version 0",
		),
		Entry("a commit with no slot", commit(1, 3, 0, 60, 60), refused(),
			"commit with no slot"),
		Entry("a commit of no samples", commit(0, 3, 0, 60, 60, slot(4, 20)),
			refused(), "commit of 0 samples"),
		Entry("a commit that ends before it starts", commit(2, 3, 0, 60, 59,
			slot(4, 20)), refused(), "commit of 2 samples from 60 to 59"),
		Entry("one sample with two stamps", commit(1, 3, 0, 60, 61, slot(4, 20)),
			refused(), "commit of 1 samples from 60 to 61"),
		Entry("alignment number 0", commit(1, 0, 0, 60, 60, slot(4, 20)),
			refused(), "alignment number 0"),
		Entry("an alignment number at the limit", commit(1, 10, 0, 60, 60, slot(4, 20)),
			refused(), "alignment number 10, not from 1 to below the limit 10"),
		Entry("a sample index past its stretch", commit(2, 3, 1<<32-1, 60, 61,
			slot(4, 20)), refused(), "commit of 2 samples from sample index"),
		Entry("slots out of order", commit(1, 3, 0, 60, 60, slot(4, 20), slot(3, 16)),
			refused(), "slot 1 names segment 3, not above segment 4"),
		Entry("a segment no create made", commit(1, 3, 0, 60, 60, slot(11, 4)),
			refused(), "names segment 11, which no create made"),
		Entry("a sealed segment", commit(1, 3, 0, 60, 60, slot(2, 28)),
			refused(), "names segment 2, which is sealed"),
		Entry("a length that does not grow", commit(1, 3, 0, 60, 60, slot(4, 16)),
			refused(), "gives segment 4 length 16, not above 16"),
		Entry("a commit over stored data", commit(1, 3, 0, 45, 45, slot(4, 20)),
			refused(), "commit of key 5 from 45 to 45 overlaps its pointer"),
		Entry("a commit whose stamps go back inside its stretch",
			commit(1, 2, 2, 35, 35, slot(4, 20)), refused(),
			"commit of key 5 at 35 goes back inside its stretch, which reaches 50"),
		Entry("a commit of fewer bytes than samples",
			commit(4, 3, 0, 60, 70, slot(4, 18)), refused(),
			"segment 4 of key 5 has a pointer of 4 samples in 2 bytes"),
		Entry("a seal of a segment no create made", &log.Seal{Segment: 11},
			refused(), "seal of segment 11, which no create made"),
		Entry("a seal of a sealed segment", &log.Seal{
			Segment: 2, Length: 24,
			TailCRC: 1,
		}, refused(), "seal of segment 2, which is sealed"),
		Entry("a seal at another length", &log.Seal{Segment: 4, Length: 12, TailCRC: 2},
			refused(), "seal of segment 4 at length 12"),
		Entry("a seal with another tail", &log.Seal{Segment: 4, Length: 16, TailCRC: 9},
			refused(), "seal of segment 4 at length 16 and tail 0x9"),
		Entry("a drop of a clock that a kept segment names", &log.Drop{Key: 5},
			refused(), "drop of key 5, the clock of segment 3 of key 6"),
		Entry("a clear of a key with no intent", &log.Intent{Key: 9, Cleared: true},
			refused(), "intent of key 9 cleared, but it has none"),
		Entry("a replace by a segment that no create made",
			&log.Replace{Old: 2, New: 5}, refused(),
			"replace of segment 2 by 5, which is not a new segment"),
		Entry(
			"a check of a version 1 segment",
			&log.Check{Segment: 2, Key: 5},
			refused(),
			"check of segment 2, which is not a sealed version 0 segment",
		),
	)

	It("Should refuse a commit that names segments of two clocks", func() {
		Expect(replay(create(7, 9, 6))).To(Succeed())
		Expect(s.Replay(11, []log.Record{
			commit(1, 3, 0, 60, 60, slot(4, 20), slot(7, 4)),
		})).To(MatchError(ContainSubstring("segments of clocks 5 and 6")))
	})

	It("Should refuse a commit that names two segments of one key", func() {
		Expect(replay(create(7, 6, 5))).To(Succeed())
		Expect(s.Replay(11, []log.Record{
			commit(1, 3, 0, 60, 60, slot(3, 16), slot(7, 4)),
		})).To(MatchError(ContainSubstring("names two segments of key 6")))
	})

	It("Should refuse a segment version that the config does not read", func() {
		cfg := config(&appended{})
		cfg.Versions = set.New[uint16](2)
		cfg.Version = testutil.Version(2)
		Expect(state.Open(cfg, sample())).Error().To(MatchError(log.ErrUnknown))
	})
})
