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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// lost is a lost commit of samples from first to last with pieces.
func lost(samples uint32, first, last int64, pieces ...state.Piece) state.LostCommit {
	return state.LostCommit{
		Samples: samples,
		First:   telem.TimeStamp(first),
		Last:    telem.TimeStamp(last),
		Pieces:  pieces,
	}
}

func piece(id uint64, offset, length uint32) state.Piece {
	return state.Piece{Segment: id, Offset: offset, Length: length}
}

var _ = Describe("ReplayEach", func() {
	var s *state.State
	BeforeEach(func() { s = MustSucceed(state.Open(config(&appended{}), sample())) })

	It(
		"Should apply each record that passes and return each that breaks a rule",
		func() {
			badSeal := &log.Seal{Segment: 4, Length: 20, TailCRC: 2}
			noIntent := &log.Intent{Key: 9, Cleared: true}
			Expect(s.ReplayEach(10, []log.Record{
				create(7, 9, 5),
				badSeal,
				commit(2, 3, 0, 60, 70, slot(4, 24), slot(7, 8)),
				noIntent,
				&log.Intent{Key: 8, Cleared: true},
			})).To(SatisfyAll(
				HaveLen(2),
				HaveEach(HaveField("Reason", MatchError(state.ErrRefused))),
				HaveExactElements(
					SatisfyAll(
						HaveField("Record", BeIdenticalTo(badSeal)),
						HaveField("Reason", MatchError(ContainSubstring(
							"seal of segment 4 at length 20",
						))),
					),
					SatisfyAll(
						HaveField("Record", BeIdenticalTo(noIntent)),
						HaveField("Reason", MatchError(ContainSubstring(
							"intent of key 9 cleared, but it has none",
						))),
					),
				),
			))
			snap := s.EndReplay()
			Expect(snap.Sequence).To(Equal(uint64(10)))
			Expect(snap.Intents).To(BeNil())
			Expect(segments(snap.Channels[0])[1]).To(Equal(state.Segment{
				ID: 4, Clock: 5, Version: 1, DataType: 7, Length: 24, TailCRC: 72,
				Pointers: state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(3, 0, 60, 70, 16, 8, 2),
				),
			}))
			Expect(snap.Channels[2]).To(Equal(state.NewChannel(9, state.Segment{
				ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 8, TailCRC: 24,
				Pointers: state.NewPointers(pointer(3, 0, 60, 70, 0, 8, 2)),
			})))
		},
	)

	It("Should apply a Tombstone alone", func() {
		Expect(s.ReplayEach(10, []log.Record{&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(BeEmpty())
		Expect(pointerList(segments(s.EndReplay().Channels[1])[0].Pointers)).To(Equal(
			[]state.Pointer{
				pointer(1, 0, 10, 10, 0, 4, 1),
				pointer(1, 2, 30, 30, 8, 4, 1),
			},
		))
	})

	It(
		"Should apply each slot of a commit but the one of a segment that no create made",
		func() {
			c := commit(2, 3, 0, 60, 70, slot(3, 20), slot(4, 24), slot(7, 8))
			Expect(s.ReplayEach(10, []log.Record{c})).To(HaveExactElements(SatisfyAll(
				HaveField("Record", BeIdenticalTo(c)),
				HaveField("Reason", MatchError(ContainSubstring(
					"commit names segment 7, which no create made",
				))),
				HaveField("Pieces", BeEmpty()),
			)))
			Expect(s.EndReplay()).To(Equal(sample(func(d *draft) {
				d.Sequence = 10
				d.five[1].Length, d.five[1].TailCRC = 24, 72
				d.five[1].Pointers = state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(3, 0, 60, 70, 16, 8, 2),
				)
				d.six[0].Length, d.six[0].TailCRC = 20, 60
				d.six[0].Pointers = state.NewPointers(
					pointer(1, 0, 10, 30, 0, 12, 3),
					pointer(3, 0, 60, 70, 12, 8, 2),
				)
			})))
		},
	)

	It(
		"Should leave out the slot of data that overlaps a pointer, and move its segment "+
			"to its length",
		func() {
			held := func(d *draft) {
				d.six[0].Length = 20
				d.six[0].Pointers = state.NewPointers(
					pointer(1, 0, 10, 30, 0, 12, 3),
					pointer(5, 0, 65, 75, 12, 8, 2),
				)
			}
			s = MustSucceed(state.Open(config(&appended{}), sample(held)))
			overlap := MatchError(ContainSubstring(
				"commit of key 6 from 60 to 70 overlaps its pointer from 65 to 75",
			))
			Expect(s.ReplayEach(10, []log.Record{
				commit(2, 3, 0, 60, 70, slot(3, 28), slot(4, 24)),
			})).To(HaveExactElements(SatisfyAll(
				HaveField("Reason", overlap),
				HaveField("Pieces", HaveExactElements(SatisfyAll(
					HaveField("Piece", Equal(piece(3, 20, 8))),
					HaveField("Reason", overlap),
				))),
			)))
			Expect(s.EndReplay()).To(Equal(sample(held, func(d *draft) {
				d.Sequence = 10
				d.five[1].Length, d.five[1].TailCRC = 24, 72
				d.five[1].Pointers = state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(3, 0, 60, 70, 16, 8, 2),
				)
				d.six[0].Length, d.six[0].TailCRC = 28, 84
			})))
		},
	)

	DescribeTable(
		"Should leave out every slot of a commit, and move each open segment "+
			"to its length",
		func(c *log.Commit, reason string, pieces ...state.Piece) {
			broken := MatchError(ContainSubstring(reason))
			Expect(s.ReplayEach(10, []log.Record{c})).To(HaveExactElements(SatisfyAll(
				HaveField("Reason", broken),
				HaveField("Pieces", WithTransform(
					func(out []state.Unplaced) []state.Piece {
						in := make([]state.Piece, len(out))
						for i, u := range out {
							Expect(u.Reason).To(broken)
							in[i] = u.Piece
						}
						return in
					},
					Equal(pieces),
				)),
			)))
			Expect(s.EndReplay()).To(Equal(sample(func(d *draft) {
				d.Sequence = 10
				d.five[1].Length, d.five[1].TailCRC = 24, 72
				d.six[0].Length, d.six[0].TailCRC = 20, 60
			})))
		},
		Entry("whose clock slot overlaps a pointer",
			commit(2, 3, 0, 45, 70, slot(3, 20), slot(4, 24)),
			"commit of key 5 from 45 to 70 overlaps its pointer from 40 to 50",
			piece(3, 12, 8), piece(4, 16, 8)),
		Entry("whose clock slot names a sealed segment",
			commit(2, 3, 0, 60, 70, slot(2, 32), slot(3, 20), slot(4, 24)),
			"commit names segment 2, which is sealed",
			piece(3, 12, 8), piece(4, 16, 8)),
		Entry("of no sample",
			commit(0, 3, 0, 60, 70, slot(3, 20), slot(4, 24)),
			"commit of 0 samples from 60 to 70",
			piece(3, 12, 8), piece(4, 16, 8)),
		Entry("whose slots do not rise",
			commit(2, 3, 0, 60, 70, slot(4, 24), slot(3, 20)),
			"commit slot 1 names segment 3, not above segment 4",
			piece(4, 16, 8), piece(3, 12, 8)),
	)

	It("Should keep the length of a segment that a slot does not raise", func() {
		Expect(s.ReplayEach(10, []log.Record{
			commit(2, 3, 0, 60, 70, slot(3, 12), slot(4, 8)),
		})).To(HaveExactElements(SatisfyAll(
			HaveField("Reason", MatchError(ContainSubstring(
				"commit gives segment 3 length 12, not above 12",
			))),
			HaveField("Pieces", BeEmpty()),
		)))
		Expect(s.EndReplay()).To(Equal(sample(func(d *draft) { d.Sequence = 10 })))
	})

	It(
		"Should hold the slots of a commit with no slot of its clock to one clock",
		func() {
			Expect(s.ReplayEach(10, []log.Record{
				create(7, 9, 6),
				commit(2, 3, 0, 60, 70, slot(3, 20), slot(7, 8)),
			})).To(HaveExactElements(SatisfyAll(
				HaveField("Reason", MatchError(ContainSubstring(
					"commit names segments of clocks 5 and 6",
				))),
				HaveField("Pieces", HaveExactElements(
					HaveField("Piece", Equal(piece(7, 0, 8))),
				)),
			)))
			snap := s.EndReplay()
			Expect(segments(snap.Channels[1])[0].Pointers).To(Equal(state.NewPointers(
				pointer(1, 0, 10, 30, 0, 12, 3),
				pointer(3, 0, 60, 70, 12, 8, 2),
			)))
			Expect(segments(snap.Channels[2])[0].Pointers.Len()).To(BeZero())
		},
	)

	It("Should skip a stale commit that breaks no rule, in its place in the entry",
		func() {
			stale := commit(2, 3, 0, 60, 70, slot(4, 24))
			Expect(s.ReplayEach(10, []log.Record{
				stale,
				commit(2, 4, 0, 80, 90, slot(4, 32)),
			}, stale)).To(Equal([]state.Skipped{{
				Record: stale,
				Pieces: []state.Unplaced{{Piece: piece(4, 16, 8)}},
			}}))
			Expect(s.EndReplay()).To(Equal(sample(func(d *draft) {
				d.Sequence = 10
				d.five[1].Length, d.five[1].TailCRC = 32, 96
				d.five[1].Pointers = state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(4, 0, 80, 90, 24, 8, 2),
				)
			})))
		})

	It("Should refuse an entry that does not follow the last one", func() {
		records := []log.Record{&log.Intent{Key: 6}}
		Expect(s.ReplayEach(11, records)).Error().To(SatisfyAll(
			MatchError(state.ErrRefused),
			MatchError(ContainSubstring("entry 11 follows entry 9")),
		))
		Expect(s.EndReplay()).To(Equal(sample()))
	})

	It("Should fail on a record that this binary does not apply", func() {
		Expect(s.ReplayEach(10, []log.Record{
			&log.Create{Segment: 7, Key: 9, Clock: 5, Version: 3, DataType: 4},
		})).Error().To(SatisfyAll(
			MatchError(log.ErrUnknown),
			MatchError(ContainSubstring("entry 10")),
		))
	})
})

var _ = Describe("Rebuild", func() {
	var s *state.State
	BeforeEach(func() { s = MustSucceed(state.Open(config(&appended{}), sample())) })

	// ends gives segments 3 and 4 the bytes from 12 and 16 to 40.
	ends := []log.Slot{slot(3, 40), slot(4, 40)}
	withEight := []log.Slot{slot(3, 40), slot(4, 40), slot(8, 16)}
	onlyFour := []log.Slot{slot(4, 40)}

	It("Should place each lost commit at the next fresh alignment and end each segment",
		func() {
			Expect(s.Rebuild(state.Rebuild{
				Sequence: 12,
				Limits:   state.Limits{Segments: 25, Alignments: 14},
				Creates:  []log.Create{*create(7, 9, 5)},
				Commits: []state.LostCommit{
					lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 8), piece(7, 0, 8)),
					lost(3, 80, 90, piece(4, 24, 12), piece(3, 20, 12)),
				},
				Ends: append(ends, slot(7, 16)),
			})).To(BeEmpty())
			snap := s.EndReplay()
			Expect(snap.Sequence).To(Equal(uint64(12)))
			Expect(snap.Limits).To(Equal(state.Limits{Segments: 25, Alignments: 16}))
			Expect(segments(snap.Channels[0])[1]).To(Equal(state.Segment{
				ID: 4, Clock: 5, Version: 1, DataType: 7, Length: 40, TailCRC: 120,
				Pointers: state.NewPointers(
					pointer(2, 0, 40, 50, 0, 16, 2),
					pointer(14, 0, 60, 70, 16, 8, 2),
					pointer(15, 0, 80, 90, 24, 12, 3),
				),
			}))
			Expect(segments(snap.Channels[1])).To(Equal([]state.Segment{{
				ID: 3, Clock: 5, Version: 1, DataType: 4, Length: 40, TailCRC: 120,
				Pointers: state.NewPointers(
					pointer(1, 0, 10, 30, 0, 12, 3),
					pointer(14, 0, 60, 70, 12, 8, 2),
					pointer(15, 0, 80, 90, 20, 12, 3),
				),
			}}))
			Expect(snap.Channels[2]).To(Equal(state.NewChannel(9, state.Segment{
				ID: 7, Clock: 5, Version: 1, DataType: 4, Length: 16, TailCRC: 48,
				Pointers: state.NewPointers(pointer(14, 0, 60, 70, 0, 8, 2)),
			})))
		},
	)

	It("Should place a lost commit at the alignment that it names, with no fresh one",
		func() {
			lc := lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 8))
			lc.Alignment = telem.NewAlignment(2, 2)
			Expect(s.Rebuild(state.Rebuild{
				Sequence: 10,
				Limits:   state.Limits{Segments: 20, Alignments: 14},
				Commits:  []state.LostCommit{lc},
				Ends:     ends,
			})).To(BeEmpty())
			snap := s.EndReplay()
			Expect(snap.Limits.Alignments).To(Equal(uint64(14)))
			Expect(pointerList(segments(snap.Channels[0])[1].Pointers)).
				To(ContainElement(pointer(2, 2, 60, 70, 16, 8, 2)))
			Expect(pointerList(segments(snap.Channels[1])[0].Pointers)).
				To(ContainElement(pointer(2, 2, 60, 70, 12, 8, 2)))
		},
	)

	It("Should keep its limits when they are above those of the rebuild", func() {
		Expect(s.Rebuild(state.Rebuild{
			Sequence: 10,
			Limits:   state.Limits{Segments: 5, Alignments: 3},
			Commits:  []state.LostCommit{lost(2, 60, 70, piece(4, 16, 8))},
			Ends:     ends,
		})).To(BeEmpty())
		snap := s.EndReplay()
		Expect(snap.Limits).To(Equal(state.Limits{Segments: 20, Alignments: 11}))
		Expect(pointerList(segments(snap.Channels[0])[1].Pointers)).
			To(ContainElement(pointer(10, 0, 60, 70, 16, 8, 2)))
	})

	It("Should let a later entry commit after the rebuilt end, below the raised limit",
		func() {
			Expect(s.Rebuild(state.Rebuild{
				Sequence: 10,
				Limits:   state.Limits{Segments: 20, Alignments: 14},
				Ends:     []log.Slot{slot(3, 40), slot(4, 40)},
			})).To(BeEmpty())
			Expect(s.ReplayEach(11, []log.Record{
				commit(1, 13, 0, 60, 60, slot(3, 44), slot(4, 44)),
			})).To(BeEmpty())
			snap := s.EndReplay()
			Expect(snap.Limits).To(Equal(state.Limits{Segments: 20, Alignments: 14}))
			Expect(pointerList(segments(snap.Channels[1])[0].Pointers)).
				To(ContainElement(pointer(13, 0, 60, 60, 40, 4, 1)))
		},
	)

	DescribeTable(
		"Should leave out each piece that breaks a rule of a commit",
		func(
			edits []func(d *draft),
			creates []log.Create,
			ends []log.Slot,
			lc state.LostCommit,
			placed []state.Piece,
			reason string,
		) {
			s = MustSucceed(state.Open(config(&appended{}), sample(edits...)))
			unplaced := MustSucceed(s.Rebuild(state.Rebuild{
				Sequence: 10,
				Creates:  creates,
				Commits:  []state.LostCommit{lc},
				Ends:     ends,
			}))
			Expect(unplaced).ToNot(BeEmpty())
			for _, u := range unplaced {
				Expect(u.Reason).To(SatisfyAll(
					MatchError(state.ErrRefused),
					MatchError(ContainSubstring(reason)),
				))
				Expect(placed).ToNot(ContainElement(u.Piece))
			}
			Expect(len(unplaced) + len(placed)).To(Equal(len(lc.Pieces)))
			snap := s.EndReplay()
			for _, pc := range lc.Pieces {
				matcher := ContainElement(HaveField("Offset", pc.Offset))
				if !slices.Contains(placed, pc) {
					matcher = Not(matcher)
				}
				Expect(pointersOf(snap, pc.Segment)).To(matcher)
			}
		},
		Entry(
			"no piece of a clock segment",
			nil, nil, ends,
			lost(2, 60, 70, piece(3, 12, 8)),
			nil,
			"lost commit holds no piece of a clock segment",
		),
		Entry(
			"pieces of two clock segments",
			nil, []log.Create{*create(8, 10, 10)}, withEight,
			lost(2, 60, 70, piece(4, 16, 8), piece(8, 0, 8)),
			nil,
			"lost commit holds pieces of clock segments 4 and 8",
		),
		Entry(
			"a clock piece that starts before the end of its segment",
			nil, nil, ends,
			lost(2, 60, 70, piece(4, 8, 8), piece(3, 12, 8)),
			nil,
			"piece of segment 4 starts at 8, before 16",
		),
		Entry(
			"a clock piece that shares a stamp with a pointer of its key",
			nil, nil, ends,
			lost(2, 45, 70, piece(4, 16, 8), piece(3, 12, 8)),
			nil,
			"piece of key 5 from 45 to 70 overlaps its pointer from 40 to 50",
		),
		Entry(
			"a piece of a segment that no create made",
			nil, nil, onlyFour,
			lost(2, 60, 70, piece(4, 16, 8), piece(9, 0, 8)),
			[]state.Piece{piece(4, 16, 8)},
			"piece of segment 9, which no create made",
		),
		Entry(
			"a piece of a sealed segment",
			[]func(d *draft){func(d *draft) { d.six[0].Sealed = true }},
			nil, onlyFour,
			lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 8)),
			[]state.Piece{piece(4, 16, 8)},
			"piece of segment 3, which is sealed",
		),
		Entry(
			"a piece of a segment on another clock",
			nil, []log.Create{*create(8, 11, 10)}, withEight,
			lost(2, 60, 70, piece(4, 16, 8), piece(8, 0, 8)),
			[]state.Piece{piece(4, 16, 8)},
			"piece of segment 8 of clock 10 in a commit of clock 5",
		),
		Entry(
			"two pieces of one key",
			nil, []log.Create{*create(8, 6, 5)}, withEight,
			lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 8), piece(8, 0, 8)),
			[]state.Piece{piece(4, 16, 8), piece(3, 12, 8)},
			"lost commit holds two pieces of key 6",
		),
		Entry(
			"a piece that starts before the end of its segment",
			nil, nil, ends,
			lost(2, 60, 70, piece(4, 16, 8), piece(3, 4, 8)),
			[]state.Piece{piece(4, 16, 8)},
			"piece of segment 3 starts at 4, before 12",
		),
		Entry(
			"a piece that ends past the end of its gap",
			nil, nil, ends,
			lost(2, 60, 70, piece(4, 16, 8), piece(3, 36, 8)),
			[]state.Piece{piece(4, 16, 8)},
			"piece of segment 3 ends past the end of its gap",
		),
		Entry(
			"a piece of fewer bytes than samples",
			nil, nil, ends,
			lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 1)),
			[]state.Piece{piece(4, 16, 8)},
			"segment 3 of key 6 has a pointer of 2 samples in 1 bytes",
		),
	)

	It("Should refuse a piece that starts inside a piece placed before it", func() {
		Expect(s.Rebuild(state.Rebuild{
			Sequence: 10,
			Commits: []state.LostCommit{
				lost(2, 60, 70, piece(4, 16, 8)),
				lost(2, 80, 90, piece(4, 20, 8)),
			},
			Ends: ends,
		})).To(HaveExactElements(SatisfyAll(
			HaveField("Piece", piece(4, 20, 8)),
			HaveField("Reason", MatchError(ContainSubstring(
				"piece of segment 4 starts at 20, before 24",
			))),
		)))
	})

	It("Should leave out a piece of a segment with no end in the rebuild", func() {
		Expect(s.Rebuild(state.Rebuild{
			Sequence: 10,
			Commits: []state.LostCommit{
				lost(2, 60, 70, piece(4, 16, 8), piece(3, 12, 8)),
			},
			Ends: []log.Slot{slot(4, 40)},
		})).To(HaveExactElements(SatisfyAll(
			HaveField("Piece", piece(3, 12, 8)),
			HaveField("Reason", MatchError(ContainSubstring(
				"piece of segment 3 ends past the end of its gap",
			))),
		)))
	})

	DescribeTable(
		"Should refuse a rebuild that breaks a rule",
		func(r state.Rebuild, reason string) {
			Expect(s.Rebuild(r)).Error().To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring(reason)),
			))
		},
		Entry(
			"through an entry before the last one",
			state.Rebuild{Sequence: 8},
			"rebuild through entry 8, before entry 9",
		),
		Entry(
			"with lost commits past the alignment number limit",
			state.Rebuild{
				Sequence: 10,
				Limits:   state.Limits{Alignments: uint64(telem.LeadingDomain)},
				Commits:  []state.LostCommit{lost(2, 60, 70, piece(4, 16, 8))},
			},
			"rebuild of 1 commits above the alignment number limit",
		),
		Entry(
			"with a create of a segment that exists",
			state.Rebuild{Sequence: 10, Creates: []log.Create{*create(3, 6, 5)}},
			"create of segment 3, which exists",
		),
		Entry(
			"with an end of a segment that no create made",
			state.Rebuild{Sequence: 10, Ends: []log.Slot{slot(9, 8)}},
			"end of segment 9, which no create made",
		),
		Entry(
			"with an end of a sealed segment",
			state.Rebuild{Sequence: 10, Ends: []log.Slot{slot(2, 40)}},
			"end of segment 2, which is sealed",
		),
		Entry(
			"with an end below the length of its segment",
			state.Rebuild{Sequence: 10, Ends: []log.Slot{slot(4, 8)}},
			"end of segment 4 at 8, below its length 16",
		),
	)
})

// pointersOf returns the pointers of segment id in snap.
func pointersOf(snap *state.Snapshot, id uint64) []state.Pointer {
	for _, ch := range snap.Channels {
		for _, seg := range segments(ch) {
			if seg.ID == id {
				return pointerList(seg.Pointers)
			}
		}
	}
	return nil
}

var _ = Describe("ReplaySnapshot", func() {
	It("Should return the durable state that replay has left", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		Expect(s.Replay(10, []log.Record{
			commit(2, 3, 0, 60, 70, slot(4, 24)),
		})).To(Succeed())
		snap := s.ReplaySnapshot()
		Expect(snap.Sequence).To(Equal(uint64(10)))
		Expect(segments(snap.Channels[0])[1].Length).To(Equal(uint32(24)))
		Expect(s.EndReplay()).To(Equal(snap))
	})
})

var _ = Describe("ReplaySegments", func() {
	It("Should return the durable segments of a key that replay has left", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		Expect(s.Replay(10, []log.Record{
			commit(2, 3, 0, 60, 70, slot(4, 24)),
		})).To(Succeed())
		segs := s.ReplaySegments(5)
		Expect(segs).To(Equal(segments(s.ReplaySnapshot().Channels[0])))
		Expect(segs).To(HaveExactElements(
			HaveField("ID", uint64(2)),
			SatisfyAll(HaveField("ID", uint64(4)), HaveField("Length", uint32(24))),
		))
		Expect(s.ReplaySegments(9)).To(BeEmpty())
	})
})

var _ = Describe("ReplaySegment", func() {
	var s *state.State
	BeforeEach(func() { s = MustSucceed(state.Open(config(&appended{}), sample())) })

	It("Should return the durable segment of an identity, with its key", func() {
		Expect(s.Replay(10, []log.Record{
			commit(2, 3, 0, 60, 70, slot(4, 24)),
		})).To(Succeed())
		key, seg, ok := s.ReplaySegment(4)
		Expect(ok).To(BeTrue())
		Expect(key).To(Equal(uint32(5)))
		Expect(seg).To(Equal(segments(s.ReplaySnapshot().Channels[0])[1]))
		Expect(seg.Length).To(Equal(uint32(24)))
	})

	It("Should return false for an identity that the state does not hold", func() {
		key, seg, ok := s.ReplaySegment(9)
		Expect(ok).To(BeFalse())
		Expect(key).To(BeZero())
		Expect(seg).To(BeZero())
	})
})

var _ = Describe("Remove", func() {
	var s *state.State
	BeforeEach(func() { s = MustSucceed(state.Open(config(&appended{}), sample())) })

	It("Should take a segment out of the state with no dead segment", func() {
		dead := &appended{}
		s = MustSucceed(state.Open(config(dead), sample()))
		Expect(s.Remove(6, 3)).To(Succeed())
		Expect(s.Remove(5, 2)).To(Succeed())
		Expect(s.Replay(10, nil)).To(Succeed())
		snap := s.EndReplay()
		Expect(snap.Kills).To(BeEmpty())
		Expect(snap.Channels).To(HaveLen(1))
		Expect(segments(snap.Channels[0])).To(HaveExactElements(
			HaveField("ID", uint64(4)),
		))
		Expect(dead.dead).To(BeEmpty())
	})

	DescribeTable("Should refuse a segment that the key does not hold",
		func(key uint32, id uint64) {
			Expect(s.Remove(key, id)).To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring("key %d holds no segment %d", key, id)),
			))
		},
		Entry("no such segment", uint32(5), uint64(9)),
		Entry("a segment of another key", uint32(5), uint64(3)),
	)
})

var _ = Describe("SetPointers", func() {
	var s *state.State
	BeforeEach(func() { s = MustSucceed(state.Open(config(&appended{}), sample())) })

	It("Should keep the parts of the pointers that it gets, and the length", func() {
		left := pointer(1, 0, 10, 15, 0, 4, 1)
		right := pointer(1, 2, 30, 30, 8, 4, 1)
		Expect(s.SetPointers(3, []state.Pointer{left, right})).To(Succeed())
		snap := s.EndReplay()
		Expect(segments(snap.Channels[1])).To(HaveExactElements(SatisfyAll(
			HaveField("ID", uint64(3)),
			HaveField("Length", uint32(12)),
			HaveField("Pointers", state.NewPointers(left, right)),
		)))
		Expect(segments(snap.Channels[0])).To(Equal(segments(sample().Channels[0])))
	})

	It("Should leave a segment with no pointer in the state", func() {
		Expect(s.SetPointers(3, nil)).To(Succeed())
		_, seg, ok := s.ReplaySegment(3)
		Expect(ok).To(BeTrue())
		Expect(seg.Pointers.Len()).To(BeZero())
		Expect(seg.Length).To(Equal(uint32(12)))
	})

	It("Should refuse a segment that the state does not hold", func() {
		Expect(s.SetPointers(9, nil)).To(SatisfyAll(
			MatchError(state.ErrRefused),
			MatchError(ContainSubstring("no key holds segment 9")),
		))
	})
})

var _ = Describe("Gone", func() {
	var (
		s    *state.State
		dead *appended
	)
	BeforeEach(func() {
		dead = &appended{}
		s = MustSucceed(state.Open(config(dead), sample()))
	})
	create := &log.Create{Segment: 19, Key: 5, Clock: 5, Version: 1, DataType: 7}
	// replace returns a Replace of segment old by 19 with the one pointer of segment 4.
	replace := func(old uint64) *log.Replace {
		return &log.Replace{
			Old:     old,
			New:     19,
			Length:  16,
			TailCRC: 7,
			Pointers: []log.Pointer{{
				Length:    16,
				Samples:   2,
				Alignment: uint64(telem.NewAlignment(2, 0)),
				First:     40,
				Last:      50,
			}},
		}
	}
	copied := state.Segment{
		ID:       19,
		Clock:    5,
		Version:  1,
		DataType: 7,
		Sealed:   true,
		Length:   16,
		TailCRC:  7,
		Pointers: state.NewPointers(pointer(2, 0, 40, 50, 0, 16, 2)),
	}

	It("Should take an open old segment out of the state with no dead segment, and "+
		"give the copy the pointers of the Replace", func() {
		s.Gone(4)
		Expect(s.Replay(10, []log.Record{create, replace(4)})).To(Succeed())
		Expect(s.ReplaySegments(5)).To(HaveExactElements(
			segments(sample().Channels[0])[0],
			copied,
		))
		Expect(s.EndReplay().Kills).To(BeEmpty())
		Expect(dead.dead).To(BeEmpty())
	})

	It("Should give the copy the pointers of the Replace when the state no longer "+
		"holds the old segment", func() {
		Expect(s.Remove(5, 4)).To(Succeed())
		s.Gone(4)
		Expect(s.Replay(10, []log.Record{create, replace(4)})).To(Succeed())
		Expect(s.ReplaySegments(5)[1]).To(Equal(copied))
	})

	It("Should refuse a later Commit that shares a stamp with the copy when the state "+
		"no longer holds the old segment", func() {
		Expect(s.Remove(5, 4)).To(Succeed())
		s.Gone(4)
		Expect(s.Replay(10, []log.Record{create, replace(4)})).To(Succeed())
		Expect(s.Replay(11, []log.Record{
			&log.Create{Segment: 7, Key: 5, Clock: 5, Version: 1, DataType: 7},
			commit(1, 3, 0, 45, 45, slot(7, 8)),
		})).To(SatisfyAll(
			MatchError(state.ErrRefused),
			MatchError(ContainSubstring("overlaps its pointer from 40 to 50")),
		))
	})

	It("Should give the copy a pointer that shares stamps only with a segment whose "+
		"file is gone", func() {
		s.Gone(2)
		s.Gone(4)
		r := replace(4)
		r.Pointers[0].First = 25
		Expect(s.Replay(10, []log.Record{create, r})).To(Succeed())
		_, seg, ok := s.ReplaySegment(19)
		Expect(ok).To(BeTrue())
		Expect(
			seg.Pointers,
		).To(Equal(state.NewPointers(pointer(2, 0, 25, 50, 0, 16, 2))))
	})

	It("Should refuse the Replace of an open segment whose file is not gone", func() {
		Expect(s.Replay(10, []log.Record{create, replace(4)})).
			To(MatchError(ContainSubstring("replace of segment 4, which is not sealed")))
	})

	DescribeTable("Should skip a Replace that breaks a rule of the pointers of a "+
		"Commit, and change nothing",
		func(old uint64, edit func(r *log.Replace), reason string) {
			s.Gone(old)
			r := replace(old)
			edit(r)
			skipped := MustSucceed(s.ReplayEach(10, []log.Record{create, r}))
			Expect(skipped).To(HaveExactElements(SatisfyAll(
				HaveField("Record", r),
				HaveField("Reason", SatisfyAll(
					MatchError(state.ErrRefused),
					MatchError(ContainSubstring(reason)),
				)),
			)))
			_, seg, ok := s.ReplaySegment(old)
			Expect(ok).To(BeTrue())
			Expect(seg.Sealed).To(Equal(old == 2))
			_, seg, ok = s.ReplaySegment(19)
			Expect(ok).To(BeTrue())
			Expect(seg.Sealed).To(BeFalse())
		},
		Entry("a pointer that shares a stamp with one of another segment", uint64(4),
			func(r *log.Replace) { r.Pointers[0].First = 25 },
			"overlaps a pointer of key 5 from 10 to 30"),
		Entry("a pointer that shares a stamp with another of the copy", uint64(4),
			func(r *log.Replace) {
				r.Length = 32
				r.Pointers = append(r.Pointers, r.Pointers[0])
				r.Pointers[1].Offset = 16
			},
			"pointer from 40 to 50 overlaps a pointer of key 5 from 40 to 50"),
		Entry("a pointer past the length of the copy", uint64(4),
			func(r *log.Replace) { r.Length = 12 },
			"segment 19 has a pointer past its length 12"),
		Entry("pointers out of stream order", uint64(4),
			func(r *log.Replace) {
				r.Pointers = append(r.Pointers, r.Pointers[0])
			},
			"segment 19 has a pointer at 0, before the end 16 of the one before"),
		Entry("no pointer", uint64(4),
			func(r *log.Replace) { r.Pointers = nil },
			"replace of segment 4 by 19, which has no pointer"),
		Entry("a pointer with fewer bytes than samples", uint64(4),
			func(r *log.Replace) { r.Pointers[0].Length = 1 },
			"segment 19 of key 5 has a pointer of 2 samples in 1 bytes"),
		Entry("an old segment of another key", uint64(3),
			func(*log.Replace) {},
			"replace of segment 3 by 19, which differs in key"),
		Entry("a copy that is not a new segment", uint64(2),
			func(r *log.Replace) { r.New = 4 },
			"replace of segment 2 by 4, which is not a new segment"),
	)
})

var _ = Describe("PutBack", func() {
	var (
		s *state.State
		// parted is the record of segment 3 of key 6 that part 7 holds.
		parted state.Segment
	)
	// openParted opens a head on cfg whose part 7 holds the records of key 6.
	openParted := func(cfg state.Config) {
		GinkgoHelper()
		cfg.Generation, cfg.Parts = 4, []state.Part{{ID: 7}}
		head := sample(func(d *draft) { d.six = nil })
		six := head.Channels[1]
		six.Oldest, six.Newest, six.PartedSize, six.PartedLast = 7, 7, 12, 30
		s = MustSucceed(state.Open(cfg, head))
	}
	BeforeEach(func() {
		parted = state.Segment{
			ID: 3, Clock: 5, Version: 1, DataType: 4, Sealed: true,
			Length: 12, TailCRC: 3, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		openParted(config(&appended{}))
	})
	putBack := func() {
		GinkgoHelper()
		Expect(s.PutBack(map[uint32][]state.Segment{6: {parted}})).To(Succeed())
	}
	killed := Equal([]state.Kill{{Key: 6, Segment: 3, Generation: 4}})

	It("Should hold each record with its part, and kill none", func() {
		putBack()
		Expect(s.ReplaySegments(6)).To(Equal([]state.Segment{parted}))
		Expect(s.ReplaySnapshot().Kills).To(BeEmpty())
	})

	It("Should let a replay cut a record with no preload", func() {
		putBack()
		Expect(s.Replay(10, []log.Record{&log.Tombstone{
			Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
		}})).To(Succeed())
		Expect(s.ReplaySegments(6)).To(HaveExactElements(SatisfyAll(
			HaveField("Part", uint64(0)),
			HaveField("Pointers", state.NewPointers(
				pointer(1, 0, 10, 10, 0, 4, 1),
				pointer(1, 2, 30, 30, 8, 4, 1),
			)),
		)))
		Expect(s.ReplaySnapshot().Kills).To(killed)
	})

	It("Should kill the record of a segment that Remove takes out", func() {
		putBack()
		Expect(s.Remove(6, 3)).To(Succeed())
		Expect(s.ReplaySegments(6)).To(BeEmpty())
		Expect(s.ReplaySnapshot().Kills).To(killed)
		Expect(s.Channel(6).PartedSize).To(BeZero())
	})

	It("Should kill the record of a segment that gets new pointers", func() {
		putBack()
		ps := []state.Pointer{pointer(1, 0, 10, 10, 0, 4, 1)}
		Expect(s.SetPointers(3, ps)).To(Succeed())
		Expect(s.ReplaySegments(6)).To(HaveExactElements(SatisfyAll(
			HaveField("Part", uint64(0)),
			HaveField("Pointers", state.NewPointers(ps...)),
		)))
		snap := s.ReplaySnapshot()
		Expect(snap.Kills).To(killed)
		Expect(snap.Channels).To(ContainElement(SatisfyAll(
			HaveField("Key", uint32(6)),
			HaveField("PartedSize", BeZero()),
		)))
	})

	It("Should hand a put back segment to OnDead when a Drop takes its key", func() {
		a := &appended{}
		openParted(config(a))
		putBack()
		Expect(s.Replay(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Expect(a.dead).To(HaveExactElements(deadSegment(3, 6, 10)))
	})

	It("Should refuse a record of a format version that it does not read", func() {
		parted.Version = 2
		Expect(s.PutBack(map[uint32][]state.Segment{6: {parted}})).To(SatisfyAll(
			MatchError(log.ErrUnknown),
			MatchError(ContainSubstring("segment 3 has format version 2")),
		))
	})

	DescribeTable("Should refuse a record that breaks a rule of a head",
		func(records func() []state.Segment, message string) {
			Expect(s.PutBack(map[uint32][]state.Segment{6: records()})).To(SatisfyAll(
				MatchError(state.ErrRefused),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("a segment that the head names", func() []state.Segment {
			parted.ID = 4
			return []state.Segment{parted}
		}, "names segment 4 twice"),
		Entry("two records that share a stamp", func() []state.Segment {
			other := parted
			other.ID = 8
			return []state.Segment{parted, other}
		}, "key 6 has pointers that overlap at 10"),
	)
})
