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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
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

	It(
		"Should kill the record that a part holds of the segment, so that a reader takes "+
			"the checked one",
		func() {
			cfg := oldConfig(&appended{})
			cfg.Generation = 4
			s := MustSucceed(state.Open(cfg, converted()))
			run(s)
			record := segments(s.Channel(6))[0]
			Expect(s.Parted(
				4,
				[]state.Tag{{Part: 7, Segment: record}},
				[]state.PartRange{{Key: 6, Oldest: 7, Newest: 7}},
				nil,
				nil,
				func(uint64) {},
			)).To(Succeed())
			MustSucceed(s.Snapshot())
			Expect(segments(s.Channel(6))[0].Part).To(Equal(uint64(7)))
			Expect(s.Durable(10, []log.Record{&log.Check{Segment: 3, Key: 6}})).
				To(Succeed())
			want := []state.Kill{{Key: 6, Segment: 3, Generation: 4}}
			Expect(MustSucceed(s.Snapshot()).Kills).To(Equal(want))
			ch := s.Channel(6)
			Expect(ch.Kills).To(Equal(want))
			Expect(segments(ch)[0].Checked).To(BeTrue())
			Expect(segments(ch)[0].Part).To(BeZero())
		},
	)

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

var _ = Describe("State.Check", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(oldConfig(a), converted()))
		s.EndReplay()
		a.s, a.seq = s, 9
		run(s)
	})
	// checkEntries returns the records of each appended entry that holds a Check, in
	// order.
	checkEntries := func() [][]log.Record {
		return slices.DeleteFunc(a.all(), func(records []log.Record) bool {
			return !slices.ContainsFunc(records, func(r log.Record) bool {
				_, ok := r.(*log.Check)
				return ok
			})
		})
	}
	// checking starts the Check of segment of key at the stamp at, waits until it is
	// the nth entry of the log that holds a Check, and returns its records and the
	// channel of its result.
	checking := func(
		segment uint64,
		key uint32,
		at int64,
		n int,
	) ([]log.Record, chan error) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- s.Check(&log.Check{Segment: segment, Key: key, At: at}) }()
		Eventually(checkEntries).Should(HaveLen(n))
		return checkEntries()[n-1], done
	}
	stale := func(message string) OmegaMatcher {
		return SatisfyAll(
			MatchError(state.ErrStale),
			MatchError(ContainSubstring(message)),
		)
	}

	It("Should log the Check in its own entry, and return once the entry applies",
		func() {
			records, done := checking(3, 6, 30, 1)
			Expect(records).To(Equal([]log.Record{
				&log.Check{Segment: 3, Key: 6, At: 30},
			}))
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			Expect(segments(s.Channel(6))[0].Checked).To(BeFalse())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(segments(s.Channel(6))[0].Checked).To(BeTrue())
		})

	It("Should return the error of the log that refused its entry", func() {
		errFull := errors.New("disk full")
		records, done := checking(3, 6, 30, 1)
		Expect(s.Refused(records, errFull)).To(Succeed())
		Eventually(done).Should(Receive(MatchError(errFull)))
		Expect(segments(s.Channel(6))[0].Checked).To(BeFalse())
	})

	It("Should refuse as stale a segment that the state took out", func() {
		Expect(a.durable([]log.Record{&log.Tombstone{Key: 6, Start: 0, End: 100}})).
			To(Succeed())
		Expect(s.Check(&log.Check{Segment: 3, Key: 6, At: 30})).
			To(stale("segment 3 is not live"))
		Expect(checkEntries()).To(BeEmpty())
	})

	It("Should refuse as stale a Check whose segment no longer reaches its stamp, "+
		"then check the segment at its new last stamp", func() {
		Expect(a.durable([]log.Record{&log.Tombstone{
			Key: 6, Start: 25, End: 35, Left: cutOf(2, 20),
		}})).To(Succeed())
		done := make(chan error, 1)
		go func() { done <- s.Check(&log.Check{Segment: 3, Key: 6, At: 30}) }()
		Eventually(done).Should(Receive(stale("segment 3 no longer reaches 30")))
		Expect(checkEntries()).To(BeEmpty())
		records, done := checking(3, 6, 20, 1)
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(segments(s.Channel(6))[0].Checked).To(BeTrue())
	})

	It("Should refuse as stale a segment whose key has a delete intent", func() {
		Expect(a.durable([]log.Record{&log.Intent{Key: 6}})).To(Succeed())
		Expect(s.Check(&log.Check{Segment: 3, Key: 6, At: 30})).
			To(stale("key 6 of segment 3 has a delete intent"))
		Expect(checkEntries()).To(BeEmpty())
	})

	It("Should refuse as stale a segment that the claim of a delete of its key "+
		"reaches", func() {
		d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 20, 21))
		Expect(s.Check(&log.Check{Segment: 3, Key: 6, At: 30})).
			To(stale("a delete of key 6 reaches segment 3"))
		Expect(checkEntries()).To(BeEmpty())
		Expect(d.Release()).To(Succeed())
	})

	It("Should log the Check of a segment that the claim of a delete of its key "+
		"does not reach", func() {
		d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 100, 200))
		records, done := checking(3, 6, 30, 1)
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(d.Release()).To(Succeed())
	})

	It("Should refuse a Check that breaks a rule of a Check, and log nothing", func() {
		Expect(s.Check(&log.Check{Segment: 3, Key: 5, At: 30})).To(SatisfyAll(
			MatchError(state.ErrRefused),
			Not(MatchError(state.ErrStale)),
			MatchError(ContainSubstring(
				"check of segment 3 of key 5, which holds key 6",
			)),
		))
		Expect(checkEntries()).To(BeEmpty())
	})

	It("Should hold a second Check until the one in flight applies, then check it "+
		"on the state that the first leaves", func() {
		records, done := checking(3, 6, 30, 1)
		second := make(chan error, 1)
		go func() { second <- s.Check(&log.Check{Segment: 3, Key: 6, At: 30}) }()
		Consistently(second, 20*time.Millisecond).ShouldNot(Receive())
		Expect(checkEntries()).To(HaveLen(1))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Eventually(second).Should(Receive(MatchError(ContainSubstring(
			"check of segment 3, which has its checks",
		))))
		Expect(checkEntries()).To(HaveLen(1))
	})

	DescribeTable(
		"Should hold a delete of the key or the clock of the segment until the Check "+
			"applies",
		func(key uint32) {
			records, done := checking(3, 6, 30, 1)
			began := make(chan *state.Delete, 1)
			go func() {
				defer GinkgoRecover()
				began <- MustSucceed(s.BeginDelete([]uint32{key}, s.Drops(), 0, 100))
			}()
			Consistently(began, 20*time.Millisecond).ShouldNot(Receive())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			var d *state.Delete
			Eventually(began).Should(Receive(&d))
			Expect(d.Release()).To(Succeed())
		},
		Entry("of its key", uint32(6)),
		Entry("of its clock", uint32(5)),
	)
})

var _ = Describe("State.Check of a segment that a part holds", func() {
	var (
		a      *appended
		s      *state.State
		record state.Segment
		cfg    state.Config
	)
	BeforeEach(func() {
		a = &appended{}
		cfg = oldConfig(a)
		cfg.Generation = 4
		cfg.Preload = preloadOf(&s, &record)
		s = MustSucceed(state.Open(cfg, converted()))
		s.EndReplay()
		a.s, a.seq = s, 9
		run(s)
		MustSucceed(s.Snapshot())
		record = segments(s.Channel(6))[0]
	})
	// held returns the segments of key 6 that s holds.
	held := func() []state.Segment {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		return segments(s.Channel(6))
	}
	// checks returns the records of each appended entry that holds a Check, in order.
	checks := func() [][]log.Record {
		return slices.DeleteFunc(a.all(), func(records []log.Record) bool {
			return !slices.ContainsFunc(records, func(r log.Record) bool {
				_, ok := r.(*log.Check)
				return ok
			})
		})
	}
	// checking starts the Check of segment 3 of key 6 at its last stamp, waits until it
	// is the first entry of the log that holds a Check, and returns its records and the
	// channel of its result.
	checking := func() ([]log.Record, chan error) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- s.Check(&log.Check{Segment: 3, Key: 6, At: 30}) }()
		Eventually(checks).Should(HaveLen(1))
		return checks()[0], done
	}

	It("Should put back the record of the segment from its part, log the Check, and "+
		"turn on its checks with a kill of the record", func() {
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		Expect(held()).To(BeEmpty())
		records, done := checking()
		Expect(records).To(Equal([]log.Record{
			&log.Check{Segment: 3, Key: 6, At: 30},
		}))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(held()).To(ConsistOf(SatisfyAll(
			HaveField("ID", uint64(3)),
			HaveField("Checked", true),
			HaveField("Part", uint64(0)),
		)))
		Expect(s.Channel(6).Kills).To(ContainElement(
			HaveField("Segment", uint64(3)),
		))
	})

	It("Should refuse as stale, and log nothing, when the record of its key at its "+
		"stamp is another segment", func() {
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		record.ID = 4
		Expect(s.Check(&log.Check{Segment: 3, Key: 6, At: 30})).To(SatisfyAll(
			MatchError(state.ErrStale),
			MatchError(ContainSubstring("segment 3 is not live")),
		))
		Expect(checks()).To(BeEmpty())
		Expect(held()).To(BeEmpty())
	})

	It("Should return the error of the preload, and log nothing", func() {
		errRead := errors.New("part 7 cannot be read")
		cfg.Preload = func([]state.Preload, state.Needs) ([]state.Preload, error) {
			return nil, errRead
		}
		s = MustSucceed(state.Open(cfg, converted()))
		s.EndReplay()
		a.s = s
		run(s)
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		Expect(s.Check(&log.Check{Segment: 3, Key: 6, At: 30})).To(MatchError(errRead))
		Expect(checks()).To(BeEmpty())
	})

	It("Should keep the segment of a Check in flight when a head names its part, "+
		"until the Check applies", func() {
		records, done := checking()
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		Expect(held()).To(ConsistOf(HaveField("ID", uint64(3))))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(held()).To(ConsistOf(SatisfyAll(
			HaveField("ID", uint64(3)),
			HaveField("Checked", true),
			HaveField("Part", uint64(0)),
		)))
	})

	Describe("Replay", func() {
		// reopened returns a state opened on the head that s leaves after a head names
		// part 7, which holds segment 3.
		reopened := func() *state.State {
			GinkgoHelper()
			partSix(s, &record, 5, 0, state.Part{ID: 7})
			head := MustSucceed(s.Snapshot())
			Expect(segments(head.Channels[1])).To(BeEmpty())
			// The head, not the state, gives each key its part range.
			head.Channels[1].Oldest, head.Channels[1].Newest = 7, 7
			head.Channels[1].PartedSize = 12
			var next *state.State
			cfg := oldConfig(&appended{})
			cfg.Generation = 5
			cfg.Parts = s.Parts()
			cfg.Preload = preloadOf(&next, &record)
			next = MustSucceed(state.Open(cfg, head))
			return next
		}

		It("Should put back the record of a segment that only a part holds, and turn "+
			"on its checks", func() {
			next := reopened()
			Expect(next.Replay(10, []log.Record{
				&log.Check{Segment: 3, Key: 6, At: 30},
			})).To(Succeed())
			run(next)
			MustSucceed(next.Snapshot())
			Expect(segments(next.Channel(6))).To(ConsistOf(SatisfyAll(
				HaveField("ID", uint64(3)),
				HaveField("Checked", true),
			)))
		})

		It("Should refuse a Check of a segment that neither the state nor its part "+
			"holds", func() {
			next := reopened()
			record.ID = 4
			Expect(next.Replay(10, []log.Record{
				&log.Check{Segment: 3, Key: 6, At: 30},
			})).To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring("segment 3")),
			))
		})
	})
})
