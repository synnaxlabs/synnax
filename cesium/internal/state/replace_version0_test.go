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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// oldRewriting returns the config of a state that rewrites version 0 segments, in
// blocks of 8 bytes, and hands its records to a.
func oldRewriting(a *appended) state.Config {
	cfg := rewriting(a)
	cfg.Version0Rewritable = true
	cfg.Versions = set.New[uint16](0, 1, 2)
	cfg.Block = 8
	return cfg
}

// replaceOld returns a Replace by segment id of segment 3 of key 6 in converted().
func replaceOld(id uint64) *log.Replace {
	return &log.Replace{
		Old:     3,
		New:     id,
		Length:  16,
		TailCRC: 7,
		Pointers: []log.Pointer{{
			Length: 12, Samples: 3, Alignment: uint64(telem.NewAlignment(1, 0)),
			First: 10, Last: 30,
		}},
	}
}

var _ = Describe("OldCandidate", func() {
	DescribeTable("Should name a version 0 segment that a Replace takes, and what a "+
		"rewrite of it does", func(
		key uint32,
		edit func(*state.Config, *state.Segment),
		names, encodable bool,
	) {
		cfg := oldRewriting(&appended{})
		seg := state.Segment{
			ID: 3, Clock: 5, Sealed: true, File: 1, Length: 24, Checked: true,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 16, 2)),
		}
		edit(&cfg, &seg)
		s := MustSucceed(state.Open(cfg, converted()))
		cand, ok := s.OldCandidate(key, seg)
		Expect(ok).To(Equal(names))
		Expect(cand).To(Equal(state.Candidate{
			Key: key, Segment: seg, Encodable: encodable, Reclaimable: names,
		}))
	},
		Entry("with its checks", uint32(6),
			func(*state.Config, *state.Segment) {}, true, false),
		Entry("of a clock with 2 blocks live", uint32(5),
			func(*state.Config, *state.Segment) {}, true, true),
		Entry("of a clock with less than 2 blocks live", uint32(5),
			func(_ *state.Config, seg *state.Segment) {
				seg.Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
			}, true, false),
		Entry("without its checks", uint32(6),
			func(_ *state.Config, seg *state.Segment) { seg.Checked = false },
			false, false),
		Entry("of version 1", uint32(6),
			func(_ *state.Config, seg *state.Segment) { seg.Version = 1 },
			false, false),
		Entry(
			"with an undo that needs the old files",
			uint32(6),
			func(cfg *state.Config, _ *state.Segment) { cfg.Version0Rewritable = false },
			false,
			false,
		),
		Entry("with no rewrites", uint32(6),
			func(cfg *state.Config, _ *state.Segment) { cfg.Threshold = 0 },
			false, false),
		Entry("with more pointers than an entry holds", uint32(6),
			func(_ *state.Config, seg *state.Segment) {
				ptrs := make([]state.Pointer, log.ReplacePointers(smallestEntry)+1)
				for i := range ptrs {
					at := int64(i)
					ptrs[i] = pointer(1, uint32(2*i), at, at, uint32(16*i), 8, 1)
				}
				seg.Pointers = state.NewPointers(ptrs...)
			}, false, false),
	)
})

var _ = Describe("Replace of a version 0 segment", func() {
	var (
		a *appended
		s *state.State
		// record is the record of segment 3 of key 6 that a part holds.
		record state.Segment
	)
	open := func(edit func(*state.Config), edits ...func(*state.Segment)) {
		GinkgoHelper()
		a = &appended{}
		cfg := oldRewriting(a)
		cfg.Generation = 4
		cfg.Preload = preloadOf(&s, &record)
		if edit != nil {
			edit(&cfg)
		}
		s = MustSucceed(state.Open(cfg, converted(edits...)))
		s.EndReplay()
		a.s, a.seq = s, 9
		run(s)
		MustSucceed(s.Snapshot())
		record = segments(s.Channel(6))[0]
	}
	// held returns the segments of key 6 that s holds.
	held := func() []state.Segment {
		GinkgoHelper()
		MustSucceed(s.Snapshot())
		return segments(s.Channel(6))
	}
	// replacing starts replace, waits until its entry is in the log, and returns the
	// records of the entry and the channel of its result.
	replacing := func(replace func() error) ([]log.Record, chan error) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() { done <- replace() }()
		Eventually(a.replaceEntries).Should(HaveLen(1))
		return a.replaceEntries()[0], done
	}
	// copied matches the one segment that the copy id of segment 3 leaves.
	copied := func(id uint64) OmegaMatcher {
		return ConsistOf(SatisfyAll(
			HaveField("ID", id),
			HaveField("Version", uint16(1)),
			HaveField("File", uint16(0)),
			HaveField("Part", uint64(0)),
			HaveField("Length", uint32(16)),
		))
	}

	It("Should make a segment of the version of new segments, and give the old one to "+
		"OnDead with its file and its checks", func() {
		open(nil, checked)
		id := MustSucceed(s.NewID())
		records, done := replacing(
			func() error { return s.Replace(6, 1, replaceOld(id)) },
		)
		Expect(records).To(Equal([]log.Record{
			&log.Create{Segment: id, Key: 6, Clock: 5, Version: 1, DataType: 4},
			replaceOld(id),
		}))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(held()).To(copied(id))
		Expect(a.takeDead(s)).To(HaveExactElements(SatisfyAll(
			HaveField("Segment", uint64(3)),
			HaveField("File", uint16(1)),
			HaveField("Checked", true),
		)))
	})

	It("Should take the progressions of a clock segment", func() {
		open(nil)
		Expect(a.durable([]log.Record{&log.Check{Segment: 2, Key: 5, At: 30}})).
			To(Succeed())
		id := MustSucceed(s.NewID())
		records, done := replacing(
			func() error { return s.Replace(5, 2, encodeTwo(id)) },
		)
		Expect(records).To(HaveExactElements(
			Equal(&log.Create{Segment: id, Key: 5, Clock: 5, Version: 2, DataType: 7}),
			Equal(encodeTwo(id)),
		))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		MustSucceed(s.Snapshot())
		Expect(segments(s.Channel(5))).To(ConsistOf(SatisfyAll(
			HaveField("ID", id),
			HaveField("Version", uint16(2)),
		)))
	})

	DescribeTable("Should refuse a segment that no Replace takes, and log nothing",
		func(edit func(*state.Config), edits ...func(*state.Segment)) {
			open(edit, edits...)
			id := MustSucceed(s.NewID())
			Expect(s.Replace(6, 1, replaceOld(id))).To(MatchError(ContainSubstring(
				"replace of segment 3, which is no candidate of a rewrite",
			)))
			Expect(a.replaceEntries()).To(BeEmpty())
		},
		Entry("without its checks", nil),
		Entry("with an undo that needs the old files",
			func(cfg *state.Config) { cfg.Version0Rewritable = false }, checked),
	)

	It("Should refuse the progressions of a data segment, and log nothing", func() {
		open(nil, checked)
		id := MustSucceed(s.NewID())
		Expect(s.Replace(6, 2, replaceOld(id))).To(MatchError(ContainSubstring(
			"which is no candidate of encoding",
		)))
		Expect(a.replaceEntries()).To(BeEmpty())
	})

	Describe("that only a part holds", func() {
		BeforeEach(func() {
			open(nil, checked)
			partSix(s, &record, 5, 0, state.Part{ID: 7})
			Expect(held()).To(BeEmpty())
		})

		It("Should put back its record, and end the record in the part", func() {
			id := MustSucceed(s.NewID())
			records, done := replacing(func() error {
				return s.Replace(6, 1, replaceOld(id))
			})
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(held()).To(copied(id))
			Expect(s.Channel(6).Kills).To(ContainElement(SatisfyAll(
				HaveField("Key", uint32(6)),
				HaveField("Segment", uint64(3)),
			)))
			Expect(a.takeDead(s)).To(HaveExactElements(SatisfyAll(
				HaveField("Segment", uint64(3)),
				HaveField("File", uint16(1)),
				HaveField("Checked", true),
			)))
		})

		It("Should refuse as stale, and log nothing, when a delete cut it after its "+
			"copy", func() {
			id := MustSucceed(s.NewID())
			record.Pointers = state.NewPointers(pointer(1, 0, 10, 20, 0, 8, 2))
			Expect(s.Replace(6, 1, replaceOld(id))).To(SatisfyAll(
				MatchError(state.ErrStale),
				MatchError(ContainSubstring("segment 3 changed after its copy")),
			))
			Expect(a.replaceEntries()).To(BeEmpty())
		})
	})

	It("Should return the error of the preload, and log nothing", func() {
		errRead := errors.New("part 7 cannot be read")
		open(func(cfg *state.Config) {
			cfg.Preload = func([]state.Preload, state.Needs) ([]state.Preload, error) {
				return nil, errRead
			}
		}, checked)
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		id := MustSucceed(s.NewID())
		Expect(s.Replace(6, 1, replaceOld(id))).To(MatchError(errRead))
		Expect(a.replaceEntries()).To(BeEmpty())
	})

	It("Should keep the segment of a Replace in flight when a head names its part, "+
		"until the Replace applies", func() {
		open(nil, checked)
		id := MustSucceed(s.NewID())
		records, done := replacing(
			func() error { return s.Replace(6, 1, replaceOld(id)) },
		)
		partSix(s, &record, 5, 0, state.Part{ID: 7})
		Expect(held()).To(ConsistOf(HaveField("ID", uint64(3))))
		Expect(a.durable(records)).To(Succeed())
		Eventually(done).Should(Receive(Succeed()))
		Expect(held()).To(copied(id))
	})

	Describe("Replay", func() {
		var (
			next  *state.State
			after *appended
			loads int
		)
		// The head that s leaves names part 7, which holds segment 3. No option of the
		// reopen lets a rewrite take the segment.
		BeforeEach(func() {
			open(nil, checked)
			partSix(s, &record, 5, 0, state.Part{ID: 7})
			head := MustSucceed(s.Snapshot())
			Expect(segments(head.Channels[1])).To(BeEmpty())
			head.Channels[1].Oldest, head.Channels[1].Newest = 7, 7
			head.Channels[1].PartedSize = 12
			after, loads = &appended{}, 0
			cfg := oldConfig(after)
			cfg.Generation = 5
			cfg.Parts = s.Parts()
			preload := preloadOf(&next, &record)
			cfg.Preload = func(
				pre []state.Preload, needs state.Needs,
			) ([]state.Preload, error) {
				loads++
				return preload(pre, needs)
			}
			next = MustSucceed(state.Open(cfg, head))
		})
		entry := []log.Record{
			&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 4},
			replaceOld(9),
		}
		// live returns the segments of key 6 in next, and the kills of the key.
		live := func() ([]state.Segment, []state.Kill) {
			GinkgoHelper()
			run(next)
			MustSucceed(next.Snapshot())
			return segments(next.Channel(6)), next.Channel(6).Kills
		}

		It("Should put back the record that only a part holds, and replace it", func() {
			Expect(next.Replay(10, entry)).To(Succeed())
			segs, kills := live()
			Expect(segs).To(copied(9))
			Expect(next.Channel(6).Size()).To(Equal(telem.Size(12)))
			Expect(kills).To(ContainElement(HaveField("Segment", uint64(3))))
			Expect(after.takeDead(next)).To(HaveExactElements(SatisfyAll(
				HaveField("Segment", uint64(3)),
				HaveField("File", uint16(1)),
			)))
		})

		It("Should read no part for a segment that Gone marked, and end its record",
			func() {
				next.Gone(3)
				Expect(next.Replay(10, entry)).To(Succeed())
				Expect(loads).To(BeZero())
				segs, kills := live()
				Expect(segs).To(copied(9))
				Expect(kills).To(ContainElement(HaveField("Segment", uint64(3))))
				Expect(after.takeDead(next)).To(BeEmpty())
			})

		It("Should refuse the Replace of a segment that neither the state nor its "+
			"part holds", func() {
			record.ID = 4
			Expect(next.Replay(10, slices.Clone(entry))).To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring("replace of segment 3")),
			))
		})
	})
})
