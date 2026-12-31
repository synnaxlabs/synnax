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
	"math/rand/v2"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// clockError returns the ClockError that err wraps, or a zero one.
func clockError(err error) state.ClockError {
	ce, _ := errors.AsType[state.ClockError](err)
	return ce
}

// cutOf returns a cut of segment 3 of key 6 in sample() at sample index i, whose stamps
// are 10, 20, and 30 at offsets 0, 4, and 8, with stamp.
func cutOf(i uint32, stamp int64) *log.Cut {
	return &log.Cut{
		Segment:   3,
		Offset:    4 * i,
		Alignment: uint64(telem.NewAlignment(1, i)),
		Stamp:     stamp,
	}
}

var _ = Describe("Tombstone", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
	})

	// pointersOf runs s and returns the visible pointers of the first segment of key.
	pointersOf := func(key uint32) []state.Pointer {
		GinkgoHelper()
		run(s)
		MustSucceed(s.Snapshot())
		return pointerList(segments(s.Channel(key))[0].Pointers)
	}

	DescribeTable(
		"Should take the samples of the range out of the pointers of the key",
		func(t *log.Tombstone, want []state.Pointer) {
			Expect(s.Replay(10, []log.Record{t})).To(Succeed())
			Expect(pointersOf(6)).To(Equal(want))
			Expect(
				pointerList(
					segments(MustSucceed(s.Snapshot()).Channels[1])[0].Pointers,
				),
			).
				To(Equal(want))
		},
		Entry("the middle of a pointer",
			&log.Tombstone{
				Key: 6, Start: 15, End: 25, Left: cutOf(1, 10),
				Right: cutOf(2, 30),
			},
			[]state.Pointer{
				pointer(1, 0, 10, 10, 0, 4, 1),
				pointer(1, 2, 30, 30, 8, 4, 1),
			}),
		Entry("the head of a pointer",
			&log.Tombstone{Key: 6, Start: 0, End: 25, Right: cutOf(2, 30)},
			[]state.Pointer{pointer(1, 2, 30, 30, 8, 4, 1)}),
		Entry("the tail of a pointer",
			&log.Tombstone{Key: 6, Start: 15, End: 100, Left: cutOf(1, 10)},
			[]state.Pointer{pointer(1, 0, 10, 10, 0, 4, 1)}),
		Entry("a gap between samples, which splits the pointer",
			&log.Tombstone{
				Key: 6, Start: 21, End: 25, Left: cutOf(2, 20),
				Right: cutOf(2, 30),
			},
			[]state.Pointer{
				pointer(1, 0, 10, 20, 0, 8, 2),
				pointer(1, 2, 30, 30, 8, 4, 1),
			}),
		Entry("the whole pointer, which keeps its open segment",
			&log.Tombstone{Key: 6, Start: 0, End: 100}, nil),
		Entry("the samples past a left cut of a pointer that the range holds whole",
			&log.Tombstone{Key: 6, Start: 0, End: 100, Left: cutOf(1, 10)},
			[]state.Pointer{pointer(1, 0, 10, 10, 0, 4, 1)}),
	)

	// clockCut returns a cut of segment 2 of clock 5 in sample() at sample index i,
	// with stamp.
	clockCut := func(i uint32, stamp int64) *log.Cut {
		return &log.Cut{
			Segment:   2,
			Offset:    8 * i,
			Alignment: uint64(telem.NewAlignment(1, i)),
			Stamp:     stamp,
		}
	}
	// stamped opens s on sample() with the stamps of the first pointer of clock 5 and
	// of key 6 bounded by first and last.
	stamped := func(first, last int64) {
		GinkgoHelper()
		snap := sample()
		for i, ch := range snap.Channels[:2] {
			segs := segments(ch)
			ps := pointerList(segs[0].Pointers)
			ps[0].First, ps[0].Last = telem.TimeStamp(first), telem.TimeStamp(last)
			segs[0].Pointers = state.NewPointers(ps...)
			snap.Channels[i] = state.NewChannel(ch.Key, segs...)
		}
		s = MustSucceed(state.Open(config(&appended{}), snap))
	}

	DescribeTable("Should cut the samples of a clock and of a key that it times by "+
		"alignment where their stamps repeat",
		func(first, last int64, at uint32, clock, data []state.Pointer) {
			stamped(first, last)
			Expect(s.Replay(10, []log.Record{
				&log.Tombstone{
					Key:   6,
					Start: last,
					End:   last + 1,
					Left:  cutOf(at, last),
				},
				&log.Tombstone{
					Key: 5, Start: last, End: last + 1,
					Left: clockCut(at, last),
				},
			})).To(Succeed())
			run(s)
			MustSucceed(s.Snapshot())
			Expect(pointerList(segments(s.Channel(5))[0].Pointers)).To(Equal(clock))
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(data))
		},
		Entry("a repeat of the last stamp", int64(10), int64(20), uint32(2),
			[]state.Pointer{pointer(1, 0, 10, 20, 0, 16, 2)},
			[]state.Pointer{pointer(1, 0, 10, 20, 0, 8, 2)}),
		Entry("a pointer whose samples all share one stamp, which keeps one",
			int64(10), int64(10), uint32(1),
			[]state.Pointer{pointer(1, 0, 10, 10, 0, 8, 1)},
			[]state.Pointer{pointer(1, 0, 10, 10, 0, 4, 1)}),
	)

	DescribeTable("Should count the Tombstones of one key whose ranges fall from the "+
		"first one", func(ts []*log.Tombstone, want int) {
		Expect(state.Falling(ts)).To(Equal(want))
	},
		Entry("with none", nil, 0),
		Entry("with one", []*log.Tombstone{{Key: 6, Start: 30, End: 40}}, 1),
		Entry("when each ends at the start of the one before it",
			[]*log.Tombstone{
				{Key: 6, Start: 30, End: 40},
				{Key: 6, Start: 20, End: 30},
				{Key: 6, Start: 10, End: 20},
			}, 3),
		Entry("when one ends at the right cut of the one before it",
			[]*log.Tombstone{
				{Key: 6, Start: 30, End: 60, Right: cutOf(2, 50)},
				{Key: 6, Start: 20, End: 50},
			}, 2),
		Entry("up to one that starts after the one before it",
			[]*log.Tombstone{
				{Key: 6, Start: 30, End: 40},
				{Key: 6, Start: 20, End: 30},
				{Key: 6, Start: 25, End: 30},
			}, 2),
		Entry("up to one that ends past the end of the one before it",
			[]*log.Tombstone{
				{Key: 6, Start: 107, End: 108},
				{Key: 6, Start: 107, End: 112},
			}, 1),
		Entry("up to one that ends past the right cut of the one before it",
			[]*log.Tombstone{
				{Key: 6, Start: 30, End: 60, Right: cutOf(2, 50)},
				{Key: 6, Start: 20, End: 55},
			}, 1),
	)

	Describe("A cut of a pointer whose clock fell back", func() {
		// fallen is converted() with the stamps 10, 50, 20, 60, 30, and 70. Key 6 has
		// them in two pointers, and the first ends at 30, the stamp of its last sample.
		fallen := func(edits ...func(*state.Segment)) *state.Snapshot {
			snap := converted(append([]func(*state.Segment){func(s *state.Segment) {
				s.Length = 24
				s.Pointers = state.NewPointers(
					pointer(1, 0, 10, 30, 0, 20, 5),
					pointer(1, 5, 70, 70, 20, 4, 1),
				)
			}}, edits...)...)
			clock := segments(snap.Channels[0])
			clock[0].Length = 48
			clock[0].Pointers = state.NewPointers(pointer(1, 0, 10, 70, 0, 48, 6))
			snap.Channels[0] = state.NewChannel(5, clock...)
			return snap
		}
		// first and second are the Tombstones of key 6 for the two falls, at 20 and at
		// 30.
		first := func() *log.Tombstone {
			return &log.Tombstone{
				Key: 6, Start: 30, End: 60, Left: cutOf(2, 50), Right: cutOf(3, 60),
			}
		}
		second := func() *log.Tombstone {
			return &log.Tombstone{Key: 6, Start: 30, End: 70, Left: cutOf(4, 60)}
		}
		versionOne := func(s *state.Segment) { s.Version, s.File = 1, 0 }
		// want are the pointers of key 6 after both.
		want := []state.Pointer{
			pointer(1, 0, 10, 50, 0, 8, 2),
			pointer(1, 3, 60, 60, 12, 4, 1),
			pointer(1, 5, 70, 70, 20, 4, 1),
		}

		DescribeTable(
			"Should end each piece at the last stamp that it keeps, the same "+
				"from a live entry and from a replay of it",
			func(entries [][]*log.Tombstone, edits ...func(*state.Segment)) {
				live := &appended{seq: converted().Sequence}
				s := MustSucceed(state.Open(oldConfig(live), fallen(edits...)))
				live.s = s
				run(s)
				for _, ts := range entries {
					d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 10, 71))
					Expect(d.Log(ts)).To(Succeed())
				}
				got := segments(s.Channel(6))
				Expect(got).To(HaveLen(1))
				Expect(pointerList(got[0].Pointers)).To(Equal(want))
				again := MustSucceed(
					state.Open(oldConfig(&appended{}), fallen(edits...)),
				)
				for i, records := range live.all() {
					Expect(again.Replay(converted().Sequence+1+uint64(i), records)).
						To(Succeed())
				}
				run(again)
				MustSucceed(again.Snapshot())
				Expect(segments(again.Channel(6))).To(Equal(got))
				// A head that holds the pieces loads.
				MustSucceed(state.Open(
					oldConfig(&appended{}),
					MustSucceed(s.Snapshot()),
				))
			},
			Entry("in a segment with no check file",
				[][]*log.Tombstone{{second()}, {first()}}),
			Entry("in a segment with its check file",
				[][]*log.Tombstone{{second()}, {first()}}, checked),
			Entry("in a version 1 segment",
				[][]*log.Tombstone{{second()}, {first()}}, versionOne),
			Entry("in one entry for both cuts",
				[][]*log.Tombstone{{second(), first()}}),
		)

		DescribeTable(
			"Should keep each sample whose stamp rises when the cuts go last "+
				"first, in one entry and in an entry for each",
			func(stored []state.Pointer, ts []*log.Tombstone, want []state.Pointer) {
				snapshot := func() *state.Snapshot {
					snap := converted(func(s *state.Segment) {
						s.Length, s.Pointers = 28, state.NewPointers(stored...)
					})
					clock := segments(snap.Channels[0])
					clock[0].Length = 56
					clock[0].Pointers = state.NewPointers(
						pointer(1, 0, 10, 140, 0, 56, 7),
					)
					snap.Channels[0] = state.NewChannel(5, clock...)
					return snap
				}
				together := make([]log.Record, len(ts))
				for i, t := range ts {
					together[i] = t
				}
				for _, entries := range [][][]log.Record{
					{together},
					slices.Collect(slices.Chunk(together, 1)),
				} {
					s := MustSucceed(
						state.Open(oldConfig(&appended{}), snapshot()),
					)
					for i, records := range entries {
						Expect(s.Replay(10+uint64(i), records)).To(Succeed())
					}
					run(s)
					MustSucceed(s.Snapshot())
					Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
						To(Equal(want))
				}
			},
			Entry(
				"of the stamps 10, 50, 20, 60, 30, 40, and 80, where the first pointer "+
					"ends in the last fall",
				[]state.Pointer{
					pointer(1, 0, 10, 30, 0, 20, 5),
					pointer(1, 5, 40, 80, 20, 8, 2),
				},
				[]*log.Tombstone{
					{
						Key: 6, Start: 30, End: 80,
						Left: cutOf(4, 60), Right: cutOf(6, 80),
					},
					{
						Key: 6, Start: 30, End: 60,
						Left: cutOf(2, 50), Right: cutOf(3, 60),
					},
				},
				[]state.Pointer{
					pointer(1, 0, 10, 50, 0, 8, 2),
					pointer(1, 3, 60, 60, 12, 4, 1),
					pointer(1, 6, 80, 80, 24, 4, 1),
				},
			),
			Entry(
				"of the stamps 70, 50, 120, 80, 110, 140, and 110, where the second "+
					"pointer starts and ends inside the first range",
				[]state.Pointer{
					pointer(1, 0, 70, 80, 0, 16, 4),
					pointer(1, 4, 110, 110, 16, 12, 3),
				},
				[]*log.Tombstone{
					{Key: 6, Start: 110, End: 141, Left: cutOf(6, 140)},
					{
						Key: 6, Start: 80, End: 140,
						Left: cutOf(3, 120), Right: cutOf(5, 140),
					},
					{
						Key: 6, Start: 71, End: 120,
						Left: cutOf(1, 70), Right: cutOf(2, 120),
					},
				},
				[]state.Pointer{
					pointer(1, 0, 70, 70, 0, 4, 1),
					pointer(1, 2, 120, 120, 8, 4, 1),
					pointer(1, 5, 140, 140, 20, 4, 1),
				},
			),
			Entry(
				"of the stamps 20, 20, 60, and 70, where the pointer starts at the "+
					"second 20",
				[]state.Pointer{pointer(1, 1, 20, 70, 4, 12, 3)},
				[]*log.Tombstone{{Key: 6, Start: 20, End: 60, Right: cutOf(2, 60)}},
				[]state.Pointer{pointer(1, 2, 60, 70, 8, 8, 2)},
			),
		)

		It(
			"Should raise the last stamp of a pointer to the stamp of its right cut",
			func() {
				s := MustSucceed(state.Open(oldConfig(&appended{}), fallen()))
				// The search of a delete up to 25 finds the sample at 60.
				Expect(s.Replay(10, []log.Record{
					&log.Tombstone{Key: 6, Start: 0, End: 25, Right: cutOf(3, 60)},
				})).To(Succeed())
				run(s)
				MustSucceed(s.Snapshot())
				Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
					To(Equal([]state.Pointer{
						pointer(1, 3, 60, 60, 12, 8, 2),
						pointer(1, 5, 70, 70, 20, 4, 1),
					}))
			},
		)

		DescribeTable("Should refuse a cut stamp that reaches a later stamp of the key",
			func(t *log.Tombstone, side string, edits ...func(*state.Segment)) {
				s := MustSucceed(state.Open(oldConfig(&appended{}), fallen(edits...)))
				Expect(s.Replay(10, []log.Record{t})).To(SatisfyAll(
					refused(),
					MatchError(
						ContainSubstring("tombstone of key 6 has a "+side+" cut"),
					),
					MatchError(ContainSubstring("outside its pointer from 10 to 30")),
				))
			},
			Entry("at a left cut that reaches the next pointer",
				&log.Tombstone{Key: 6, Start: 30, End: 70, Left: cutOf(4, 70)},
				"left"),
			Entry("at a left cut of a version 1 segment that reaches the next pointer",
				&log.Tombstone{Key: 6, Start: 30, End: 70, Left: cutOf(4, 70)},
				"left", versionOne),
			Entry("at a right cut that reaches the next pointer",
				&log.Tombstone{Key: 6, Start: 0, End: 60, Right: cutOf(3, 70)},
				"right"),
			Entry("at a right cut of a version 1 segment that reaches the next pointer",
				&log.Tombstone{Key: 6, Start: 0, End: 60, Right: cutOf(3, 70)},
				"right", versionOne),
			Entry("at a left cut that reaches the right cut",
				&log.Tombstone{
					Key: 6, Start: 30, End: 60, Left: cutOf(2, 60), Right: cutOf(3, 60),
				}, "left"),
		)

		It("Should apply Tombstones in ReplayEach, as Replay does, when the state "+
			"refuses the first of them alone", func() {
			// The stamps of the samples are 10, 20, 70, 80, 30, and 60. Without the
			// sample at 30, the piece from 10 to 80 reaches the one at 60. The second
			// Tombstone cuts that piece at 20.
			entry := []log.Record{
				&log.Tombstone{
					Key: 6, Start: 25, End: 35, Left: cutOf(4, 80), Right: cutOf(5, 60),
				},
				&log.Tombstone{
					Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 70),
				},
			}
			open := func() *state.State {
				GinkgoHelper()
				snap := fallen(func(s *state.Segment) {
					s.Pointers = state.NewPointers(pointer(1, 0, 10, 60, 0, 24, 6))
				})
				clock := segments(snap.Channels[0])
				clock[0].Pointers = state.NewPointers(pointer(1, 0, 10, 60, 0, 48, 6))
				snap.Channels[0] = state.NewChannel(5, clock...)
				return MustSucceed(state.Open(oldConfig(&appended{}), snap))
			}
			each, whole := open(), open()
			Expect(each.ReplayEach(10, entry)).To(BeEmpty())
			Expect(whole.Replay(10, entry)).To(Succeed())
			got := segments(each.EndReplay().Channels[1])
			Expect(got).To(Equal(segments(whole.EndReplay().Channels[1])))
			Expect(pointerList(got[0].Pointers)).To(HaveLen(3))
			Expect(open().ReplayEach(10, entry[:1])).To(HaveLen(1))
			next := &log.Tombstone{Key: 99, Start: 15, End: 25}
			group := []log.Record{entry[0], entry[1], next}
			skipped := MustSucceed(open().ReplayEach(10, group))
			Expect(skipped).To(HaveLen(1))
			Expect(skipped[0].Record).To(BeIdenticalTo(next))
		})

		It("Should return each Tombstone of a group that the state refuses", func() {
			entry := []log.Record{
				&log.Tombstone{Key: 99, Start: 25, End: 35},
				&log.Tombstone{Key: 99, Start: 15, End: 25},
			}
			s := MustSucceed(state.Open(oldConfig(&appended{}), fallen()))
			skipped := MustSucceed(s.ReplayEach(converted().Sequence+1, entry))
			Expect(skipped).To(HaveLen(2))
			for i, sk := range skipped {
				Expect(sk.Record).To(BeIdenticalTo(entry[i]))
				Expect(sk.Reason).To(MatchError(state.ErrRefused))
			}
		})

		Describe("Beside a pointer of another segment in the time of a raise", func() {
			// beside is fallen() with segment 4 of key 6, which holds the stamp 40.
			// raise takes out only the sample at 30, and its left cut raises the first
			// pointer of segment 3 to 60, past the stamp 40 that its range leaves.
			raise := func() *log.Tombstone {
				return &log.Tombstone{Key: 6, Start: 30, End: 31, Left: cutOf(4, 60)}
			}
			beside := func() *state.Snapshot {
				snap := fallen()
				six := append(segments(snap.Channels[1]), state.Segment{
					ID: 4, Clock: 5, DataType: 4, Sealed: true, File: 1, Length: 4,
					Pointers: state.NewPointers(pointer(2, 0, 40, 40, 0, 4, 1)),
				})
				snap.Channels[1] = state.NewChannel(6, six...)
				return snap
			}
			fell := SatisfyAll(
				MatchError(ContainSubstring("tombstone of key 6 has a left cut")),
				MatchError(ContainSubstring("outside its pointer from 10 to 30")),
			)
			// open runs a state of beside() that logs.
			open := func() *state.State {
				GinkgoHelper()
				live := &appended{seq: converted().Sequence}
				s := MustSucceed(state.Open(oldConfig(live), beside()))
				live.s = s
				run(s)
				return s
			}

			It("Should refuse the raise in a replay", func() {
				s := MustSucceed(state.Open(oldConfig(&appended{}), beside()))
				Expect(s.Replay(10, []log.Record{raise()})).
					To(SatisfyAll(refused(), fell))
			})

			It("Should refuse the raise of a delete with a FallError", func() {
				s := open()
				d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 10, 71))
				Expect(d.Log([]*log.Tombstone{raise()})).To(SatisfyAll(
					refused(),
					fell,
					WithTransform(func(err error) telem.TimeRange {
						fe, _ := errors.AsType[state.FallError](err)
						return fe.TimeRange
					}, Equal(telem.TimeRange{Start: 30, End: 31})),
				))
			})

			It("Should answer the raise of the cuts of a check as stale", func() {
				s := open()
				d := MustSucceed(s.BeginCuts([]uint32{6}, s.Drops(), 10, 71))
				Expect(d.Log([]*log.Tombstone{raise()})).To(SatisfyAll(
					MatchError(state.ErrStale),
					Not(MatchError(state.ErrRefused)),
					fell,
				))
			})
		})

		Describe("In a raise that a later Tombstone of the entry splits", func() {
			// entry takes out the sample at 30 and raises the first pointer of segment
			// 3 to last. Its second Tombstone then takes out sample 2 of that pointer.
			entry := func(last int64) []*log.Tombstone {
				return []*log.Tombstone{
					{Key: 6, Start: 30, End: 31, Left: cutOf(4, last)},
					{
						Key:   6,
						Start: 30,
						End:   31,
						Left:  cutOf(2, 40),
						Right: cutOf(3, 50),
					},
				}
			}
			// open runs a state of fallen() that logs.
			open := func() *state.State {
				GinkgoHelper()
				live := &appended{seq: converted().Sequence}
				s := MustSucceed(state.Open(oldConfig(live), fallen()))
				live.s = s
				run(s)
				return s
			}

			It("Should take the raise when its pieces reach no other pointer", func() {
				s := open()
				d := MustSucceed(s.BeginCuts([]uint32{6}, s.Drops(), 10, 71))
				Expect(d.Log(entry(60))).To(Succeed())
				got := segments(s.Channel(6))
				Expect(got).To(HaveLen(1))
				Expect(pointerList(got[0].Pointers)).To(Equal([]state.Pointer{
					pointer(1, 0, 10, 40, 0, 8, 2),
					pointer(1, 3, 50, 60, 12, 4, 1),
					pointer(1, 5, 70, 70, 20, 4, 1),
				}))
			})

			It(
				"Should answer as stale when the piece after the split reaches the next "+
					"pointer",
				func() {
					s := open()
					d := MustSucceed(s.BeginCuts([]uint32{6}, s.Drops(), 10, 76))
					Expect(d.Log(entry(75))).To(SatisfyAll(
						MatchError(state.ErrStale),
						MatchError(
							ContainSubstring("outside its pointer from 10 to 30"),
						),
					))
				},
			)
		})
	})

	Describe("Several Tombstones of one key in one entry", func() {
		const samples = 60
		// spread is converted() with samples stamps in clock 5, 10 apart from 10, and
		// with a sample of key 6 at each, in pointers that start at the samples starts.
		spread := func(starts ...int) *state.Snapshot {
			ps := make([]state.Pointer, 0, len(starts))
			for i, from := range starts {
				to := samples
				if i+1 < len(starts) {
					to = starts[i+1]
				}
				n := uint32(to - from)
				ps = append(
					ps,
					pointer(1, uint32(from), int64(10*from+10), int64(10*to),
						uint32(4*from), 4*n, n),
				)
			}
			snap := converted(func(s *state.Segment) {
				s.Length, s.Pointers = 4*samples, state.NewPointers(ps...)
			})
			clock := segments(snap.Channels[0])
			clock[0].Length = 8 * samples
			clock[0].Pointers = state.NewPointers(
				pointer(1, 0, 10, 10*samples, 0, 8*samples, samples),
			)
			snap.Channels[0] = state.NewChannel(5, clock...)
			return snap
		}
		// tombstoneOf returns the Tombstone of key, whose pointers start at the samples
		// starts, for the samples from from to below to.
		tombstoneOf := func(key uint32, starts []int, from, to int) *log.Tombstone {
			cut, inside := cutOf, func(i int) bool {
				return i < samples && !slices.Contains(starts, i)
			}
			if key == 5 {
				cut = clockCut
			}
			t := &log.Tombstone{
				Key:   key,
				Start: int64(10*from + 1),
				End:   int64(10*to + 1),
			}
			if inside(from) {
				t.Left = cut(uint32(from), int64(10*from))
			}
			if inside(to) {
				t.Right = cut(uint32(to), int64(10*to+10))
			}
			return t
		}

		It("Should leave the pointers that an entry for each of them leaves", func() {
			r := rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 0))
			for range 50 {
				starts := []int{0}
				for i := 1; i < samples; i++ {
					if r.IntN(6) == 0 {
						starts = append(starts, i)
					}
				}
				var data, clock []log.Record
				for from := r.IntN(4); from < samples; {
					to := min(from+1+r.IntN(8), samples)
					data = append(data, tombstoneOf(6, starts, from, to))
					clock = append(clock, tombstoneOf(5, []int{0}, from, to))
					from = to + 1 + r.IntN(4)
				}
				slices.Reverse(data)
				slices.Reverse(clock)
				one := MustSucceed(
					state.Open(oldConfig(&appended{}), spread(starts...)),
				)
				for i, six := range data {
					Expect(one.Replay(10+uint64(i), []log.Record{six, clock[i]})).
						To(Succeed())
				}
				all := MustSucceed(
					state.Open(oldConfig(&appended{}), spread(starts...)),
				)
				Expect(all.Replay(10, slices.Concat(data, clock))).To(Succeed())
				run(one)
				run(all)
				want, got := MustSucceed(one.Snapshot()), MustSucceed(all.Snapshot())
				for i, ch := range want.Channels {
					Expect(segments(got.Channels[i])).To(Equal(segments(ch)),
						"pointers of key 6 from samples %v", starts)
				}
			}
		})

		It("Should log them in one entry, the data before its clock", func() {
			live := &appended{seq: converted().Sequence}
			s := MustSucceed(state.Open(oldConfig(live), spread(0, 20)))
			live.s = s
			run(s)
			d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 10, 601))
			Expect(d.Log([]*log.Tombstone{
				tombstoneOf(6, []int{0, 20}, 15, 30),
				tombstoneOf(6, []int{0, 20}, 5, 8),
				tombstoneOf(5, []int{0}, 15, 30),
				tombstoneOf(5, []int{0}, 5, 8),
			})).To(Succeed())
			Expect(live.all()).To(HaveLen(1))
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
				To(Equal([]state.Pointer{
					pointer(1, 0, 10, 50, 0, 20, 5),
					pointer(1, 8, 90, 150, 32, 28, 7),
					pointer(1, 30, 310, 600, 120, 120, 30),
				}))
		})

		DescribeTable("Should refuse the entry of a delete, and cut nothing",
			func(msg string, cuts func() []*log.Tombstone) {
				live := &appended{seq: converted().Sequence}
				s := MustSucceed(state.Open(oldConfig(live), spread(0)))
				live.s = s
				run(s)
				d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 10, 601))
				Expect(d.Log(cuts())).
					To(SatisfyAll(refused(), MatchError(ContainSubstring(msg))))
				Expect(live.all()).To(BeEmpty())
				Expect(segments(s.Channel(6))[0].Pointers.Len()).To(Equal(1))
			},
			Entry(
				"when a range starts after the one before it",
				"key 6 from 151 to 301 comes after one that starts at 51 and keeps the "+
					"samples from 401 on",
				func() []*log.Tombstone {
					return []*log.Tombstone{
						tombstoneOf(6, []int{0}, 5, 40),
						tombstoneOf(6, []int{0}, 15, 30),
					}
				},
			),
			Entry(
				"when a range ends past the end of the one before it",
				"key 6 from 51 to 411 comes after one that starts at 151 and keeps the "+
					"samples from 401 on",
				func() []*log.Tombstone {
					return []*log.Tombstone{
						tombstoneOf(6, []int{0}, 15, 40),
						tombstoneOf(6, []int{0}, 5, 41),
					}
				},
			),
			Entry(
				"when a range ends past the right cut of the one before it",
				"key 6 from 51 to 251 comes after one that starts at 151 and keeps the "+
					"samples from 200 on",
				func() []*log.Tombstone {
					first := tombstoneOf(6, []int{0}, 15, 30)
					first.Right.Stamp = 200
					return []*log.Tombstone{first, tombstoneOf(6, []int{0}, 5, 25)}
				},
			),
			Entry("when a left cut reaches the samples that the one before it keeps",
				"key 6 has a left cut at offset 20",
				func() []*log.Tombstone {
					second := tombstoneOf(6, []int{0}, 5, 15)
					second.Left.Stamp, second.Right = 310, nil
					return []*log.Tombstone{tombstoneOf(6, []int{0}, 15, 30), second}
				}),
			Entry("when the second one has a stale cut",
				"key 6 has a stale right cut in segment 3",
				func() []*log.Tombstone {
					second := tombstoneOf(6, []int{0}, 5, 8)
					second.Right = cutOf(16, 90)
					return []*log.Tombstone{tombstoneOf(6, []int{0}, 15, 30), second}
				}),
			Entry("when the Tombstones of a key lie apart",
				"tombstones of key 6 lie apart in their entry",
				func() []*log.Tombstone {
					return []*log.Tombstone{
						tombstoneOf(6, []int{0}, 15, 30),
						tombstoneOf(5, []int{0}, 15, 30),
						tombstoneOf(6, []int{0}, 5, 8),
					}
				}),
			Entry("when a key keeps a sample in the second range of its clock",
				"clock 5 from 151 to 301, which key 6 uses from 90 to 600",
				func() []*log.Tombstone {
					return []*log.Tombstone{
						tombstoneOf(6, []int{0}, 5, 8),
						tombstoneOf(5, []int{0}, 15, 30),
						tombstoneOf(5, []int{0}, 5, 8),
					}
				}),
		)
	})

	It("Should refuse a clock tombstone that leaves a sample of a key that it times "+
		"past its cut by alignment", func() {
		stamped(10, 20)
		Expect(s.Replay(10, []log.Record{&log.Tombstone{
			Key: 5, Start: 20, End: 21,
			Left: clockCut(2, 20),
		}})).To(SatisfyAll(
			refused(),
			MatchError(ContainSubstring("clock 5 from 20 to 21, which key 6 uses "+
				"from 10 to 20")),
		))
	})

	It("Should take a clock tombstone of a range that a dropped key used", func() {
		Expect(s.Replay(10, []log.Record{
			&log.Drop{Key: 6},
			&log.Tombstone{Key: 5, Start: 0, End: 35},
		})).To(Succeed())
		Expect(
			pointersOf(5),
		).To(Equal([]state.Pointer{pointer(2, 0, 40, 50, 0, 16, 2)}))
	})

	It("Should remove a sealed segment that no live pointer is left in", func() {
		Expect(s.Replay(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 100},
			&log.Tombstone{Key: 5, Start: 0, End: 35},
		})).To(Succeed())
		run(s)
		MustSucceed(s.Snapshot())
		Expect(segments(s.Channel(5))).To(HaveLen(1))
		Expect(segments(s.Channel(5))[0].ID).To(Equal(uint64(4)))
		Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(2, 5, 10)))
		Expect(a.takeDead(s)).To(BeEmpty())
	})

	// Each of these empties, or seals, the open segment of its key in sample().
	var (
		emptyThree = &log.Tombstone{Key: 6, Start: 0, End: 100}
		emptyFour  = &log.Tombstone{Key: 5, Start: 35, End: 60}
		sealFour   = &log.Seal{Segment: 4, Length: 16, TailCRC: 2}
	)

	DescribeTable(
		"Should bury a segment that a Tombstone empties and a record seals, in "+
			"replay as at runtime",
		func(segment uint64, key uint32, left []uint64, records ...log.Record) {
			Expect(s.Replay(10, records)).To(Succeed())
			run(s)
			Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(segment, key, 10)))
			ch := s.Channel(key)
			Expect(ch).ToNot(BeNil())
			kept := segments(ch)
			ids := make([]uint64, len(kept))
			for i, seg := range kept {
				ids[i] = seg.ID
			}
			Expect(ids).To(Equal(left))
		},
		Entry("a Tombstone, then the Seal", uint64(3), uint32(6), []uint64{},
			emptyThree, sealThree),
		Entry("a Tombstone, then a Restart", uint64(3), uint32(6), []uint64{},
			emptyThree, &log.Restart{}),
		Entry("the Seal, then a Tombstone", uint64(3), uint32(6), []uint64{},
			sealThree, emptyThree),
		Entry("a Tombstone, then the Seal, of a key that keeps a segment",
			uint64(4), uint32(5), []uint64{2}, emptyFour, sealFour),
		Entry("the Seal, then a Tombstone, of a key that keeps a segment",
			uint64(4), uint32(5), []uint64{2}, sealFour, emptyFour),
	)

	It("Should seal an open segment that a durable Tombstone empties, and report the "+
		"segment once its Seal takes it out", func() {
		a = &appended{}
		dead := make(chan []state.Dead, 4)
		cfg := config(a)
		cfg.OnDead = func(d []state.Dead) { dead <- d }
		s = MustSucceed(state.Open(cfg, sample()))
		run(s)
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 100},
		})).To(Succeed())
		seal := log.Seal{Segment: 3, Length: 12, TailCRC: 3}
		Eventually(a.seals).Should(Equal([]log.Seal{seal}))
		Expect(s.Durable(11, []log.Record{&seal})).To(Succeed())
		Eventually(dead).Should(Receive(HaveExactElements(deadSegment(3, 6, 11))))
	})

	DescribeTable(
		"Should refuse a tombstone that breaks a rule",
		func(t *log.Tombstone, msg string) {
			Expect(s.Replay(10, []log.Record{t})).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("an empty range", &log.Tombstone{Key: 6, Start: 5, End: 5}, "is empty"),
		Entry("a key with no segment", &log.Tombstone{Key: 9, Start: 0, End: 5},
			"key 9, which holds no segment"),
		Entry("a clock that another key uses",
			&log.Tombstone{Key: 5, Start: 0, End: 35, Left: nil},
			"clock 5 from 0 to 35, which key 6 uses from 10 to 30"),
		Entry("no left cut", &log.Tombstone{Key: 6, Start: 15, End: 100},
			"no left cut, but segment 3 holds that end"),
		Entry("no right cut", &log.Tombstone{Key: 6, Start: 0, End: 25},
			"no right cut, but segment 3 holds that end"),
		Entry("a stale cut", &log.Tombstone{
			Key:   6,
			Start: 15,
			End:   100,
			Left: &log.Cut{
				Segment: 7,
				Offset:  4,
				Alignment: uint64(telem.NewAlignment(1,
					1)),
				Stamp: 10,
			},
		}, "stale left cut in segment 7"),
		Entry("a cut in a pointer outside the range",
			&log.Tombstone{Key: 6, Start: 40, End: 100, Left: cutOf(1, 10)},
			"stale left cut in segment 3"),
		Entry("a cut at the first sample", &log.Tombstone{
			Key: 6, Start: 15, End: 100,
			Left: cutOf(0, 10),
		}, "left cut at offset 0"),
		Entry("a cut stamp outside the pointer", &log.Tombstone{
			Key: 6, Start: 15,
			End: 100, Left: cutOf(1, 5),
		}, "left cut at offset 4"),
		Entry("a right cut before the left one", &log.Tombstone{
			Key: 6, Start: 15,
			End: 25, Left: cutOf(2, 20), Right: cutOf(1, 30),
		}, "cuts its right end"),
	)

	It("Should claim the range of each key of a delete, and give the durable "+
		"pointers at the ends of the range of each key with data in it, with the "+
		"pointers of their clock in the same domain", func() {
		run(s)
		d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 15, 25))
		Expect(d.Ends).To(HaveLen(2))
		six, five := d.Ends[0], d.Ends[1]
		Expect(six.Key).To(Equal(uint32(6)))
		Expect(six.Left.Segment.ID).To(Equal(uint64(3)))
		Expect(six.Left.Pointer).To(Equal(pointer(1, 0, 10, 30, 0, 12, 3)))
		Expect(six.Right).To(Equal(six.Left))
		Expect(five.Key).To(Equal(uint32(5)))
		Expect(five.Left.Segment.ID).To(Equal(uint64(2)))
		Expect(five.Left.Pointer).To(Equal(pointer(1, 0, 10, 30, 0, 24, 3)))
		Expect(five.Right).To(Equal(five.Left))
		Expect(five.Left.Stamps).To(Equal([]state.Ref{five.Left.Ref}))
		Expect(six.Left.Stamps).To(Equal(five.Left.Stamps))
		Expect(d.Release()).To(Succeed())
		d = MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 100))
		Expect(d.Ends).To(Equal([]state.Ends{
			{Key: 6, TimeRange: telem.TimeRange{Start: 0, End: 100}},
		}))
		Expect(d.Release()).To(Succeed())
		d = MustSucceed(beginDelete(s, []uint32{6, 7}, s.Drops(), 100, 200))
		Expect(d.Ends).To(BeEmpty())
		Expect(d.Release()).To(Succeed())
	})

	It("Should refuse a delete that reaches the claim of a bounded writer or another "+
		"delete, and claim none of its keys", func() {
		run(s)
		MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
			Clock:   5,
			Start:   40,
			Bounded: true,
		}))
		Expect(beginDelete(s, []uint32{6}, s.Drops(), 35, 45)).Error().To(SatisfyAll(
			held(
				6,
				telem.TimeRange{Start: 40, End: 41},
				telem.TimeRange{Start: 40, End: 41},
				false,
				BeNil(),
			),
			MatchError(
				ContainSubstring("reaches the claim of another writer from 40"),
			),
		))
		d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 35, 40))
		Expect(beginDelete(s, []uint32{5, 6}, s.Drops(), 39, 40)).Error().To(SatisfyAll(
			held(
				6,
				telem.TimeRange{Start: 35, End: 40},
				telem.TimeRange{Start: 39, End: 40},
				false,
			),
			MatchError(ContainSubstring("reaches the claim of a delete from 35")),
		))
		Expect(MustSucceed(beginDelete(s, []uint32{5}, s.Drops(), 39, 40)).Release()).
			To(Succeed())
		Expect(d.Release()).To(Succeed())
		Expect(MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 39, 40)).Release()).
			To(Succeed())
	})

	It(
		"Should refuse a delete that reaches samples of an earlier stretch of a bounded "+
			"writer that are not durable",
		func() {
			a := &appended{}
			h := head(5, 3)
			s := MustSucceed(state.Open(config(a), h))
			a.s, a.seq = s, h.Sequence
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:    []state.WriterKey{{Key: 5, DataType: 4}},
				Clock:   5,
				Start:   1000,
				Bounded: true,
			}))
			id := MustSucceed(w.NewSegment(5))
			first := MustSucceed(w.NewAlignment())
			Expect(w.Commit(nil, commit(1, first, 0, 1000, 1000, slot(id, 8)))).Error().
				To(Succeed())
			second := MustSucceed(w.NewAlignment())
			Expect(
				w.Commit(nil, commit(1, second, 0, 2000, 2000, slot(id, 16))),
			).Error().
				To(Succeed())
			Expect(
				beginDelete(s, []uint32{5}, s.Drops(), 1000, 1500),
			).Error().
				To(MatchError(
					ContainSubstring(
						"reaches samples of another writer that are not durable, " +
							"from 1000",
					),
				))
		},
	)

	It("Should let a writer delete over its own claim, and refuse it over the claim "+
		"of another writer or a delete", func() {
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		other := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 7, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		d := MustSucceed(w.BeginDelete([]uint32{6}, s.Drops(), 35, 45))
		Expect(w.BeginDelete([]uint32{6}, s.Drops(), 39, 40)).Error().To(MatchError(
			ContainSubstring("reaches the claim of a delete from 35"),
		))
		Expect(d.Release()).To(Succeed())
		Expect(w.BeginDelete([]uint32{6, 7}, s.Drops(), 35, 45)).Error().To(SatisfyAll(
			held(
				7,
				telem.TimeRange{Start: 40, End: telem.TimeStampMax},
				telem.TimeRange{Start: 40, End: 45},
				false,
				BeNil(),
			),
			MatchError(
				ContainSubstring("reaches the claim of another writer from 40"),
			),
		))
		Expect(other.Close()).To(Succeed())
		Expect(w.Close()).To(Succeed())
	})

	It("Should release a delete that claims no key once the state stops", func() {
		stop := run(s)
		d := MustSucceed(beginDelete(s, []uint32{7}, s.Drops(), 0, 100))
		stop()
		Expect(d.Release()).To(Succeed())
	})

	Describe("The log of a delete", func() {
		BeforeEach(func() {
			a.s, a.seq = s, sample().Sequence
			run(s)
		})

		// both returns the Tombstones of first and second from 0 to 35, in order.
		both := func(first, second uint32) []*log.Tombstone {
			return []*log.Tombstone{
				{Key: first, Start: 0, End: 35},
				{Key: second, Start: 0, End: 35},
			}
		}

		// released expects a new delete of keys from 0 to 35 to claim them.
		released := func(keys ...uint32) {
			GinkgoHelper()
			Expect(MustSucceed(beginDelete(s, keys, s.Drops(), 0, 35)).Release()).
				To(Succeed())
		}

		It("Should log the Tombstones in one entry, apply them, and release the "+
			"claims once the entry is durable", func() {
			d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 0, 35))
			Expect(d.Log(both(6, 5))).To(Succeed())
			Expect(a.tombstones()).To(Equal([][]log.Tombstone{{
				{Key: 6, Start: 0, End: 35},
				{Key: 5, Start: 0, End: 35},
			}}))
			Expect(segments(s.Channel(6))).
				To(HaveEach(HaveField("Pointers.Len()", BeZero())))
			Expect(a.seals()).
				To(Equal([]log.Seal{{Segment: 3, Length: 12, TailCRC: 3}}))
			Expect(segments(s.Channel(5))).To(HaveExactElements(HaveField("ID",
				uint64(4))))
			released(6, 5)
		})

		It("Should check each Tombstone after the ones before it, and refuse a "+
			"clock range that a later key uses, with nothing logged", func() {
			d := MustSucceed(beginDelete(s, []uint32{5, 6}, s.Drops(), 0, 35))
			Expect(d.Log(both(5, 6))).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring("tombstone of clock 5 from 0 to 35, "+
					"which key 6 uses from 10 to 30")),
				WithTransform(clockError, SatisfyAll(
					HaveField("Clock", uint32(5)),
					HaveField("Key", uint32(6)),
				)),
			))
			Expect(a.tombstones()).To(BeEmpty())
			Expect(segments(s.Channel(6))).To(HaveLen(1))
			released(5, 6)
		})

		DescribeTable("Should refuse a Tombstone of a key that went since the "+
			"delete began, with nothing logged", func(gone []log.Record) {
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 35))
			Expect(a.durable(gone)).To(Succeed())
			Expect(d.Log([]*log.Tombstone{{Key: 6, Start: 0, End: 35}})).To(SatisfyAll(
				MatchError(channel.ErrNotFound),
				MatchError(ContainSubstring("channel <6>")),
			))
			Expect(a.tombstones()).To(BeEmpty())
		},
			Entry("with a delete intent", []log.Record{&log.Intent{Key: 6}}),
			Entry("with a Drop", []log.Record{
				&log.Intent{Key: 6},
				&log.Drop{Key: 6},
			}),
			Entry("with a Drop and a create of the key again", []log.Record{
				&log.Intent{Key: 6},
				&log.Drop{Key: 6},
				&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 8},
			}),
		)

		It("Should refuse a Tombstone of a key that the delete does not claim, with "+
			"nothing logged", func() {
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 35))
			Expect(d.Log(both(6, 5))).To(SatisfyAll(
				MatchError(channel.ErrNotFound),
				MatchError(ContainSubstring("channel <5>")),
			))
			Expect(a.tombstones()).To(BeEmpty())
			released(6, 5)
		})

		It("Should refuse a Tombstone of a key that only another delete claims, with "+
			"nothing logged", func() {
			other := MustSucceed(beginDelete(s, []uint32{5}, s.Drops(), 0, 35))
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 35))
			Expect(d.Log(both(6, 5))).To(MatchError(channel.ErrNotFound))
			Expect(a.tombstones()).To(BeEmpty())
			Expect(other.Release()).To(Succeed())
			released(6, 5)
		})

		It("Should end a delete with no Tombstone at once", func() {
			d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 0, 35))
			Expect(d.Log(nil)).To(Succeed())
			Expect(a.tombstones()).To(BeEmpty())
			released(6, 5)
		})

		It("Should end a delete whose entry the log refuses with the error of the "+
			"log, and release its claims", func() {
			a.refuse(errors.New("log is full"))
			d := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 0, 35))
			Expect(d.Log(both(6, 5))).To(MatchError("log is full"))
			Expect(segments(s.Channel(6))).To(HaveLen(1))
			released(6, 5)
		})
	})

	It(
		"Should keep a commit that reaches a delete in flight waiting until its release",
		func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 35, 45))
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 300,
			}))
			seg, ok := MustSucceed2(w.Held(6))
			Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
			// The writer writes against the stamp of clock 5 at 40.
			backfill := commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4))
			committed := make(chan error, 1)
			go func() {
				_, err := w.Commit(nil, backfill)
				committed <- err
			}()
			Consistently(committed, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(committed).Should(Receive(BeNil()))
		},
	)

	Describe("A BeginCuts in flight", func() {
		// waits runs call beside a BeginCuts of keys 5 and 6 from 35 to 45, and expects
		// it to wait for the release.
		waits := func(call func() error) {
			GinkgoHelper()
			d := MustSucceed(s.BeginCuts([]uint32{6, 5}, s.Drops(), 35, 45))
			ended := make(chan error, 1)
			go func() { ended <- call() }()
			Consistently(ended).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(ended).Should(Receive(BeNil()))
		}
		BeforeEach(func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
		})

		It("Should make a delete that reaches its range wait", func() {
			waits(func() error {
				d, err := beginDelete(s, []uint32{6}, s.Drops(), 40, 50)
				if err != nil {
					return err
				}
				return d.Release()
			})
		})

		It("Should make a commit that reaches its range wait", func() {
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 300,
			}))
			seg, ok := MustSucceed2(w.Held(6))
			Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
			waits(func() error {
				_, err := w.Commit(
					nil,
					commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4)),
				)
				return err
			})
		})

		It("Should make a writer against the stored stamps of its clock wait when the "+
			"writer starts before its end", func() {
			open := func(start telem.TimeStamp) (*state.Writer, error) {
				return s.OpenWriter(context.Background(), state.WriterConfig{
					Keys:    []state.WriterKey{{Key: 7, DataType: 4}},
					Clock:   5,
					Start:   start,
					Bounded: true,
				})
			}
			waits(func() error {
				w, err := open(20)
				if err != nil {
					return err
				}
				return w.Close()
			})
			d := MustSucceed(s.BeginCuts([]uint32{6, 5}, s.Drops(), 35, 45))
			Expect(MustSucceed(open(45)).Close()).To(Succeed())
			Expect(d.Release()).To(Succeed())
		})
	})

	It(
		"Should refuse a BeginCuts while a writer against the stored stamps of its clock "+
			"is open from before its end",
		func() {
			a.s, a.seq = s, sample().Sequence
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:    []state.WriterKey{{Key: 7, DataType: 4}},
				Clock:   5,
				Start:   20,
				Bounded: true,
			}))
			Expect(s.BeginCuts([]uint32{5}, s.Drops(), 35, 45)).Error().To(SatisfyAll(
				MatchError(claim.ErrHeld),
				MatchError(
					ContainSubstring("reaches the claim of another writer from 20"),
				),
			))
			Expect(MustSucceed(s.BeginCuts([]uint32{5}, s.Drops(), 15, 20)).Release()).
				To(Succeed())
			// A delete of the same range takes out only stamps that the claim does not
			// reach.
			Expect(
				MustSucceed(beginDelete(s, []uint32{5}, s.Drops(), 35, 45)).Release(),
			).
				To(Succeed())
			Expect(w.Close()).To(Succeed())
		},
	)

	It("Should take the commit of a writer on a key with a delete in flight", func() {
		a.s, a.seq = s, sample().Sequence
		run(s)
		d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		seg, ok := MustSucceed2(w.Held(6))
		Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
		Expect(
			w.Commit(nil, commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4))),
		).Error().
			To(Succeed())
		Expect(d.Release()).To(Succeed())
	})

	Describe("A writer open that reaches a delete in flight", func() {
		type opened struct {
			W   *state.Writer
			Err error
		}
		var (
			d    *state.Delete
			stop func()
		)
		BeforeEach(func() {
			stop = run(s)
			d = MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 100, 200))
		})

		// open opens a writer of key 6 from start in the background.
		open := func(
			ctx context.Context,
			start telem.TimeStamp,
			bounded bool,
		) chan opened {
			ch := make(chan opened, 1)
			go func() {
				w, err := s.OpenWriter(ctx, state.WriterConfig{
					Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
					Clock:   5,
					Start:   start,
					Bounded: bounded,
				})
				ch <- opened{W: w, Err: err}
			}()
			return ch
		}

		// release releases d, and returns the writer that ch then gets.
		release := func(ch chan opened) *state.Writer {
			GinkgoHelper()
			Consistently(ch, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			var o opened
			Eventually(ch).Should(Receive(&o))
			Expect(o.Err).ToNot(HaveOccurred())
			return o.W
		}

		It("Should make a bounded writer that starts in the range wait until the "+
			"release, and open one that starts before the range at once", func() {
			before := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:    []state.WriterKey{{Key: 6, DataType: 4}},
				Clock:   5,
				Start:   50,
				Bounded: true,
			}))
			Expect(before.Close()).To(Succeed())
			Expect(release(open(context.Background(), 150, true)).Close()).
				To(Succeed())
		})

		It("Should make a writer that is not bounded and starts before the range wait "+
			"until the release", func() {
			Expect(release(open(context.Background(), 50, false)).Close()).
				To(Succeed())
		})

		It(
			"Should return the error of ctx when ctx ends during the wait, and "+
				"leave no claim",
			func() {
				ctx, cancel := context.WithCancel(context.Background())
				ch := open(ctx, 150, true)
				Consistently(ch, 50*time.Millisecond).ShouldNot(Receive())
				cancel()
				Eventually(
					ch,
				).Should(Receive(HaveField("Err", MatchError(context.Canceled))))
				Expect(d.Release()).To(Succeed())
				again := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 100, 200))
				Expect(again.Release()).To(Succeed())
			},
		)

		It("Should end the wait when the state closes", func() {
			ch := open(context.Background(), 150, true)
			Consistently(ch, 50*time.Millisecond).ShouldNot(Receive())
			stop()
			Eventually(ch).Should(Receive(HaveField(
				"Err",
				MatchError(ContainSubstring("state is closed")),
			)))
		})
	})

	Describe("A delete of a key with another delete in flight", func() {
		// seq is the sequence of the last entry that the spec made durable. The log of
		// the spec keeps each entry until the spec applies it.
		var (
			seq  uint64
			stop func()
		)
		// clockCut returns a cut of segment 2 of clock 5 in sample() at sample index i,
		// whose stamps are 10, 20, and 30 at offsets 0, 8, and 16, with stamp.
		clockCut := func(i uint32, stamp int64) *log.Cut {
			return &log.Cut{
				Segment:   2,
				Offset:    8 * i,
				Alignment: uint64(telem.NewAlignment(1, i)),
				Stamp:     stamp,
			}
		}
		// begin begins a delete of keys from start to end on its own goroutine, and
		// returns the channel that gets the delete once it begins.
		begin := func(keys []uint32, start, end telem.TimeStamp) chan *state.Delete {
			begun := make(chan *state.Delete, 1)
			go func() {
				defer GinkgoRecover()
				begun <- MustSucceed(beginDelete(s, keys, s.Drops(), start, end))
			}()
			return begun
		}
		// apply makes the entry of ts durable, as the log does once it takes the entry.
		apply := func(ts ...*log.Tombstone) {
			GinkgoHelper()
			records := make([]log.Record, len(ts))
			for i, t := range ts {
				records[i] = t
			}
			seq++
			Expect(s.Durable(seq, records)).To(Succeed())
		}
		// logDurable logs ts for d and makes the entry durable once the log has it.
		logDurable := func(d *state.Delete, entries int, ts ...*log.Tombstone) {
			GinkgoHelper()
			logged := make(chan error, 1)
			go func() { logged <- d.Log(ts) }()
			Eventually(a.tombstones).Should(HaveLen(entries))
			Consistently(logged).
				WithTimeout(100*time.Millisecond).
				ShouldNot(Receive(), "the entry waits in the log")
			apply(ts...)
			Eventually(logged).Should(Receive(BeNil()))
		}
		BeforeEach(func() {
			seq = sample().Sequence
			stop = run(s)
		})

		It("Should begin once the other delete ends, from the durable view that it "+
			"leaves, and replay the two to the same state", func() {
			first := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
			cutA := &log.Tombstone{
				Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
			}
			logged := make(chan error, 1)
			go func() { logged <- first.Log([]*log.Tombstone{cutA}) }()
			Eventually(a.tombstones).Should(HaveLen(1))
			begun := begin([]uint32{6}, 25, 35)
			Consistently(begun).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())
			apply(cutA)
			Eventually(logged).Should(Receive(BeNil()))
			var second *state.Delete
			Eventually(begun).Should(Receive(&second))
			Expect(second.Ends).To(
				Equal(
					[]state.Ends{
						{Key: 6, TimeRange: telem.TimeRange{Start: 25, End: 35}},
					},
				),
				"the pointer left lies inside the range",
			)
			cutB := &log.Tombstone{Key: 6, Start: 25, End: 35}
			logDurable(second, 2, cutB)
			Expect(s.Err()).To(Succeed())
			live := MustSucceed(s.Snapshot())
			replayed := MustSucceed(state.Open(config(&appended{}), sample()))
			start := sample().Sequence
			Expect(replayed.Replay(start+1, []log.Record{cutA})).To(Succeed())
			Expect(replayed.Replay(start+2, []log.Record{cutB})).To(Succeed())
			run(replayed)
			Expect(MustSucceed(replayed.Snapshot()).Channels).To(Equal(live.Channels))
		})

		It("Should finish two deletes of two keys whose ranges meet on both keys, "+
			"begun in opposite key orders", func() {
			first := MustSucceed(beginDelete(s, []uint32{6, 5}, s.Drops(), 15, 25))
			begun := begin([]uint32{5, 6}, 25, 35)
			Consistently(begun).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())
			logDurable(
				first,
				1,
				&log.Tombstone{
					Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
				},
				&log.Tombstone{
					Key:   5,
					Start: 15,
					End:   25,
					Left:  clockCut(1, 10),
					Right: clockCut(2, 30),
				},
			)
			var second *state.Delete
			Eventually(begun).Should(Receive(&second))
			tr := telem.TimeRange{Start: 25, End: 35}
			Expect(second.Ends).To(Equal([]state.Ends{
				{Key: 5, TimeRange: tr},
				{Key: 6, TimeRange: tr},
			}))
			logDurable(
				second,
				2,
				&log.Tombstone{Key: 6, Start: 25, End: 35},
				&log.Tombstone{Key: 5, Start: 25, End: 35},
			)
			Expect(s.Err()).To(Succeed())
		})

		It("Should check again, when it begins, the claim of a writer that opened "+
			"while it waited", func() {
			first := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
			begun := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(begun)
				expectEnd(s, 6, telem.TimeRange{Start: 25, End: 35}, 30)
			}()
			Consistently(begun).
				WithTimeout(100 * time.Millisecond).
				ShouldNot(BeClosed())
			MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 31,
			}))
			Expect(first.Release()).To(Succeed())
			Eventually(begun).Should(BeClosed())
		})

		It("Should refuse a key that a Drop took after the caller read the channels, "+
			"and claim nothing", func() {
			drops := s.Drops()
			seq++
			Expect(s.Durable(seq, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
			Expect(beginDelete(s, []uint32{5, 6}, drops, 15, 25)).Error().
				To(MatchError(channel.ErrNotFound))
			again := MustSucceed(beginDelete(s, []uint32{5}, s.Drops(), 15, 25))
			Expect(again.Release()).To(Succeed(), "the refused delete claims no key")
		})

		It("Should refuse, after the wait, a key that a Drop took and a create made "+
			"again with another data type, and claim nothing", func() {
			first := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
			drops := s.Drops()
			begun := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(begun)
				Expect(beginDelete(s, []uint32{6}, drops, 25, 35)).Error().
					To(MatchError(channel.ErrNotFound))
			}()
			Consistently(begun).
				WithTimeout(100 * time.Millisecond).
				ShouldNot(BeClosed())
			seq++
			Expect(s.Durable(seq, []log.Record{
				&log.Drop{Key: 6},
				&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 8},
			})).To(Succeed())
			Expect(first.Release()).To(Succeed())
			Eventually(begun).Should(BeClosed())
			again := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 25, 35))
			Expect(again.Release()).To(Succeed(), "the refused delete claims no key")
		})

		It("Should fail a delete that waits for another delete when the state closes",
			func() {
				MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 15, 25))
				begun := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(begun)
					Expect(beginDelete(s, []uint32{6}, s.Drops(), 25, 35)).Error().
						To(MatchError(ContainSubstring("state is closed")))
				}()
				Consistently(begun).
					WithTimeout(200 * time.Millisecond).
					ShouldNot(BeClosed())
				stop()
				Eventually(begun).Should(BeClosed())
			})
	})

	It("Should log no Seal of a segment that a writer sealed in view when a Tombstone "+
		"cuts its durable pointers, and apply the writer's Seal after its commit",
		func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 40,
			}))
			seg, ok := MustSucceed2(w.Held(6))
			Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
			c := commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			seal := MustSucceed(w.Seal(6))
			Expect(a.durable([]log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 35},
			})).To(Succeed())
			MustSucceed(s.Snapshot())
			Expect(a.seals()).To(BeEmpty())
			Expect(a.durable([]log.Record{c, &seal})).To(Succeed())
			MustSucceed(s.Snapshot())
			Expect(s.Err()).To(Succeed())
			Expect(segments(s.Channel(6))).To(HaveLen(1))
			Expect(pointerList(segments(s.Channel(6))[0].Pointers)).
				To(Equal([]state.Pointer{pointer(2, 0, 40, 40, 12, 4, 1)}))
			Expect(a.takeDead(s)).To(BeEmpty())
		})

	It("Should apply a Seal that a writer logs again after a Tombstone of its "+
		"segment, and replay the two to the same state", func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		a.s, a.seq = s, sample().Sequence
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		_, ok := MustSucceed2(w.Held(6))
		Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
		seal := MustSucceed(w.Seal(6))
		cut := &log.Tombstone{Key: 6, Start: 0, End: 35}
		Expect(a.durable([]log.Record{cut})).To(Succeed())
		Expect(a.durable([]log.Record{&seal})).To(Succeed())
		live := MustSucceed(s.Snapshot())
		Expect(s.Err()).To(Succeed())
		replayed := MustSucceed(state.Open(config(&appended{}), sample()))
		Expect(replayed.Replay(sample().Sequence+1, []log.Record{cut})).To(Succeed())
		Expect(replayed.Replay(sample().Sequence+2, []log.Record{&seal})).To(Succeed())
		run(replayed)
		Expect(MustSucceed(replayed.Snapshot()).Channels).To(Equal(live.Channels))
	})

	It("Should log no Seal of a segment that a Tombstone empties after the writer "+
		"that sealed it in view closes with its Seal not logged, and bury it at the "+
		"next restart", func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		MustSucceed(w.Seal(6))
		Expect(w.Close()).To(Succeed())
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 35},
		})).To(Succeed())
		snap := MustSucceed(s.Snapshot())
		Expect(a.seals()).To(BeEmpty())
		b := &appended{}
		next := MustSucceed(state.Open(config(b), snap))
		Expect(next.Replay(11, []log.Record{&log.Restart{}})).To(Succeed())
		run(next)
		Expect(b.takeDead(next)).To(HaveExactElements(deadSegment(3, 6, 11)))
	})

	Describe("A Seal that the log refused", func() {
		// sealRefused seals segment 3 of key 6 with a writer whose entry the log
		// refuses, closes the writer, and returns the Seal.
		sealRefused := func() log.Seal {
			GinkgoHelper()
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 40,
			}))
			seal := MustSucceed(w.Seal(6))
			Expect(s.Refused([]log.Record{&seal}, errors.New("log file is full"))).
				To(Succeed())
			Expect(w.Close()).To(Succeed())
			return seal
		}

		empty := func() {
			GinkgoHelper()
			Expect(a.durable([]log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 35},
			})).To(Succeed())
		}
		DescribeTable("Should go to the log once when the state logs it before its "+
			"writer takes back",
			func(before, after func()) {
				a = &appended{}
				s = MustSucceed(state.Open(config(a), sample()))
				a.s, a.seq = s, sample().Sequence
				run(s)
				w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
					Clock: 5,
					Start: 40,
				}))
				before()
				seal := MustSucceed(w.Seal(6))
				Expect(s.Refused([]log.Record{&seal}, errors.New("log file is full"))).
					To(Succeed())
				after()
				Expect(s.Settle()).To(Succeed())
				Expect(a.seals()).To(HaveExactElements(seal))
				Expect(w.TakeBack()).To(BeEmpty())
				Expect(a.durable([]log.Record{&seal})).To(Succeed())
				MustSucceed(s.Snapshot())
				Expect(w.Close()).To(Succeed())
				Expect(s.Err()).To(Succeed())
			},
			Entry("at once, for a segment that a delete emptied", empty, func() {}),
			Entry("with the delete that empties its segment", func() {}, empty),
			Entry("in the first entry of the next log", func() {}, func() {
				Expect(s.Switch(4)).To(Succeed())
			}),
		)

		It("Should not go to the log with a delete before the take back of its "+
			"samples, and go at its durable length at the take back, which leaves its "+
			"segment empty", func() {
			a = &appended{}
			s = MustSucceed(state.Open(rewriting(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 40,
			}))
			seg, ok := MustSucceed2(w.Held(6))
			Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
			c := commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			seal := MustSucceed(w.Seal(6))
			Expect(s.Refused([]log.Record{c, &seal}, errors.New("log file is full"))).
				To(Succeed())
			// The delete leaves 4 live bytes of 16, enough dead ones for a rewrite.
			empty()
			Expect(s.Settle()).To(Succeed())
			Expect(a.seals()).To(BeEmpty())
			seals, taken := MustSucceed2(w.TakeBack())
			Expect(seals).To(BeEmpty())
			Expect(taken).To(Equal([]state.Taken{
				{Key: 6, TimeRange: telem.TimeRange{Start: 40, End: 41}},
			}))
			Expect(a.seals()).To(HaveExactElements(*sealThree))
			Expect(a.durable([]log.Record{sealThree})).To(Succeed())
			Expect(a.takeDead(s)).To(HaveExactElements(deadSegment(3, 6, a.last())))
			Expect(w.Close()).To(Succeed())
			Expect(s.Err()).To(Succeed())
		})

		It("Should go to the log with the delete that empties its segment", func() {
			seal := sealRefused()
			Expect(s.Durable(10, []log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 35},
			})).To(Succeed())
			MustSucceed(s.Snapshot())
			Expect(a.seals()).To(HaveExactElements(seal))
		})

		It("Should not go to the log at a switch while its key has a live delete "+
			"intent", func() {
			sealRefused()
			Expect(s.Durable(10, []log.Record{&log.Intent{Key: 6}})).To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(BeEmpty())
		})

		It("Should go to the log at once when a delete emptied its segment while a "+
			"writer held it, and wait for the next log when the log refuses it again",
			func() {
				a = &appended{}
				s = MustSucceed(state.Open(config(a), sample()))
				run(s)
				w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
					Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
					Clock: 5,
					Start: 40,
				}))
				Expect(s.Durable(10, []log.Record{
					&log.Tombstone{Key: 6, Start: 0, End: 35},
				})).To(Succeed())
				seal := MustSucceed(w.Seal(6))
				full := errors.New("log file is full")
				Expect(s.Refused([]log.Record{&seal}, full)).To(Succeed())
				Expect(w.Close()).To(Succeed())
				MustSucceed(s.Snapshot())
				Expect(a.seals()).To(HaveExactElements(seal))
				Expect(s.Refused([]log.Record{&seal}, full)).To(Succeed())
				MustSucceed(s.Snapshot())
				Expect(a.seals()).To(HaveExactElements(seal))
				Expect(s.Switch(4)).To(Succeed())
				Eventually(a.switched).Should(HaveLen(1))
				Expect(a.seals()).To(HaveExactElements(seal, seal))
			})

		It("Should not go back to the log at once, nor at a switch, when a Tombstone "+
			"emptied its segment and its key now has a live delete intent", func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			run(s)
			Expect(s.Durable(10, []log.Record{
				&log.Tombstone{Key: 6, Start: 0, End: 100},
			})).To(Succeed())
			seal := log.Seal{Segment: 3, Length: 12, TailCRC: 3}
			Eventually(a.seals).Should(Equal([]log.Seal{seal}))
			Expect(s.Durable(11, []log.Record{&log.Intent{Key: 6}})).To(Succeed())
			Expect(s.Refused([]log.Record{&seal}, errors.New("log file is full"))).
				To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(a.seals()).To(HaveExactElements(seal))
		})

		It("Should go to the log once, in the first entry of the next log", func() {
			seal := sealRefused()
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(s.Switch(5)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(2))
			Expect(a.seals()).To(HaveExactElements(seal))
		})
	})

	It("Should seal a held segment that a durable Tombstone emptied for its writer to "+
		"log, and no held segment that keeps a pointer", func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		Expect(w.SealReclaimable(nil)).To(BeEmpty())
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 35},
		})).To(Succeed())
		seals, kept := MustSucceed2(w.SealReclaimable(nil))
		Expect(seals).To(HaveExactElements(
			log.Seal{Segment: 3, Length: 12, TailCRC: 3},
		))
		Expect(kept).To(BeEmpty())
		_, held := MustSucceed2(w.Held(6))
		Expect(held).To(BeFalse())
		Expect(segments(s.Channel(6))).To(ContainElement(SatisfyAll(
			HaveField("ID", uint64(3)),
			HaveField("Sealed", BeTrue()),
		)))
		Expect(w.SealReclaimable(nil)).To(BeEmpty())
		Expect(w.Close()).To(Succeed())
		MustSucceed(s.Snapshot())
		Expect(a.seals()).To(BeEmpty())
	})

	It("Should keep a held segment that a durable Tombstone emptied unsealed while a "+
		"commit that is not yet durable points into it", func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		a.s, a.seq = s, sample().Sequence
		run(s)
		w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 40,
		}))
		seg, held := MustSucceed2(w.Held(6))
		Expect(held).To(BeTrue())
		Expect(a.durable([]log.Record{
			&log.Tombstone{Key: 6, Start: 0, End: 35},
		})).To(Succeed())
		Expect(
			w.Commit(nil, commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4))),
		).Error().
			To(Succeed())
		Expect(w.SealReclaimable(nil)).To(BeEmpty())
		_, held = MustSucceed2(w.Held(6))
		Expect(held).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	})

	It("Should apply a durable tombstone to what readers see", func() {
		run(s)
		MustSucceed(s.Snapshot())
		Expect(s.Durable(10, []log.Record{&log.Tombstone{
			Key: 6, Start: 0, End: 25,
			Right: cutOf(2, 30),
		}})).To(Succeed())
		Eventually(
			func() []state.Pointer { return pointerList(segments(s.Channel(6))[0].Pointers) },
		).
			Should(Equal([]state.Pointer{pointer(1, 2, 30, 30, 8, 4, 1)}))
		Expect(s.Err()).To(Succeed())
	})
})

var _ = Describe("HoldsCut", func() {
	// p holds the samples at indices 2 to 5 of domain 1, in bytes 8 to 24.
	p := pointer(1, 2, 20, 50, 8, 16, 4)
	DescribeTable("Should hold a cut past its first sample and inside its bytes",
		func(a telem.Alignment, offset uint32, want bool) {
			Expect(p.HoldsCut(&log.Cut{Offset: offset, Alignment: uint64(a)})).
				To(Equal(want))
		},
		Entry("past its first sample", telem.NewAlignment(1, 3), uint32(12), true),
		Entry("at its last sample", telem.NewAlignment(1, 5), uint32(20), true),
		Entry("at its first sample", telem.NewAlignment(1, 2), uint32(12), false),
		Entry("past its last sample", telem.NewAlignment(1, 6), uint32(20), false),
		Entry("in another domain", telem.NewAlignment(2, 3), uint32(12), false),
		Entry("at the first byte", telem.NewAlignment(1, 3), uint32(8), false),
		Entry("past its bytes", telem.NewAlignment(1, 3), uint32(24), false),
	)
})
