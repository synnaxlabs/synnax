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
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// smallestEntry is the entry limit of a log at the smallest log file.
var smallestEntry = log.EntryLimitAt(log.MinDeleteReserve)

// rewriting returns the config of a state that names the candidates of a rewrite above
// a dead share of 0.2, with the entry limit of the smallest log file.
func rewriting(a *appended) state.Config {
	cfg := config(a)
	cfg.Threshold = 0.2
	cfg.EntryLimit = smallestEntry
	return cfg
}

// candidates returns the candidates of a rewrite in a snapshot of s.
func candidates(s *state.State) []uint64 {
	GinkgoHelper()
	return MustSucceed(s.Snapshot()).Candidates
}

var (
	// sealThree seals segment 3 of key 6 in sample() at its 12 bytes.
	sealThree = &log.Seal{Segment: 3, Length: 12, TailCRC: 3}
	// cutThree takes the middle sample out of segment 3, which leaves 8 of its 12
	// bytes.
	cutThree = &log.Tombstone{
		Key: 6, Start: 15, End: 25, Left: cutOf(1, 10), Right: cutOf(2, 30),
	}
	// createNine creates segment 9 of key 6 on clock 5, as the copy of segment 3.
	createNine = &log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 4}
)

// replaceThree returns a Replace of segment 3 by segment 9 that packs the two live
// samples that cutThree leaves, changed by edit.
func replaceThree(edit func(r *log.Replace)) *log.Replace {
	r := &log.Replace{Old: 3, New: 9, Length: 8, TailCRC: 7, Pointers: []log.Pointer{
		{
			Length: 4, Samples: 1, Alignment: uint64(telem.NewAlignment(1, 0)),
			First: 10, Last: 10,
		},
		{
			Offset: 4, Length: 4, Samples: 1,
			Alignment: uint64(telem.NewAlignment(1, 2)), First: 30, Last: 30,
		},
	}}
	if edit != nil {
		edit(r)
	}
	return r
}

var _ = Describe("Candidates", func() {
	// open opens sample() with cfg, replays records, and runs it.
	open := func(cfg state.Config, records ...log.Record) *state.State {
		GinkgoHelper()
		s := MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, records)).To(Succeed())
		run(s)
		return s
	}

	It("Should name a sealed segment that a Tombstone leaves above the dead share",
		func() {
			Expect(candidates(open(rewriting(&appended{}), sealThree, cutThree))).
				To(Equal([]uint64{3}))
		})

	It("Should name a segment that the replay creates, seals, and cuts", func() {
		Expect(candidates(open(
			rewriting(&appended{}),
			createNine,
			commit(1, 3, 0, 60, 60, slot(9, 4)),
			commit(1, 3, 1, 70, 70, slot(9, 8)),
			&log.Seal{Segment: 9, Length: 8, TailCRC: 24},
			&log.Tombstone{Key: 6, Start: 60, End: 61, Right: &log.Cut{
				Segment:   9,
				Offset:    4,
				Alignment: uint64(telem.NewAlignment(3, 1)),
				Stamp:     70,
			}},
		))).To(Equal([]uint64{9}))
	})

	DescribeTable(
		"Should name no segment at or below the dead share",
		func(threshold float32) {
			cfg := rewriting(&appended{})
			cfg.Threshold = threshold
			Expect(candidates(open(cfg, sealThree, cutThree))).To(BeEmpty())
		},
		Entry("above the dead share", float32(0.5)),
		Entry("with no threshold", float32(0)),
		Entry("with a threshold of one", float32(1)),
	)

	DescribeTable(
		"Should name a segment that a Tombstone cut while open once it seals",
		func(sealing log.Record) {
			s := open(rewriting(&appended{}), cutThree)
			Expect(candidates(s)).To(BeEmpty())
			Expect(s.Durable(11, []log.Record{sealing})).To(Succeed())
			Expect(candidates(s)).To(Equal([]uint64{3}))
		},
		Entry("by a Seal", sealThree),
		Entry("by a Restart", &log.Restart{}),
	)

	It("Should name a segment of the head above the dead share at open", func() {
		s := MustSucceed(state.Open(rewriting(&appended{}), sample(func(d *draft) {
			d.five[0].Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
		})))
		run(s)
		Expect(candidates(s)).To(Equal([]uint64{2}))
	})

	Describe("A segment that a part holds", func() {
		// short is sample() with segment 2 above the dead share.
		short := func(d *draft) {
			d.five[0].Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
		}
		// parted hands s the head of generation 5 with tags.
		parted := func(s *state.State, tags ...state.Tag) {
			GinkgoHelper()
			Expect(s.Parted(5, tags, nil, nil, nil, func(uint64) {})).To(Succeed())
		}

		It("Should name no segment that a part holds at open", func() {
			s := MustSucceed(state.Open(rewriting(&appended{}), sample(
				short,
				func(d *draft) { d.five[0].Part = 1 },
			)))
			run(s)
			Expect(candidates(s)).To(BeEmpty())
		})

		It("Should take a segment out of the candidates once a part holds it, and "+
			"name it again once the tag clears", func() {
			s := MustSucceed(state.Open(rewriting(&appended{}), sample(short)))
			run(s)
			Expect(candidates(s)).To(Equal([]uint64{2}))
			parted(s, state.Tag{Part: 1, Segment: segments(s.Channel(5))[0]})
			Expect(candidates(s)).To(BeEmpty())
			parted(s, state.Tag{Part: 2, Segment: state.Segment{ID: 2}})
			Expect(candidates(s)).To(Equal([]uint64{2}))
		})
	})

	DescribeTable(
		"Should name a segment only when the entry of its Replace fits in the entry "+
			"limit of the smallest log file",
		func(n int, named bool) {
			s := MustSucceed(state.Open(rewriting(&appended{}), sample(func(d *draft) {
				ptrs := make([]state.Pointer, n)
				for i := range n {
					at := int64(10 + i)
					ptrs[i] = pointer(1, uint32(i), at, at, uint32(32*i), 8, 1)
				}
				d.five = d.five[:1]
				d.five[0].Length = uint32(32 * n)
				d.five[0].Pointers = state.NewPointers(ptrs...)
			})))
			run(s)
			if named {
				Expect(candidates(s)).To(Equal([]uint64{2}))
				return
			}
			Expect(candidates(s)).To(BeEmpty())
		},
		Entry("at the most pointers", log.ReplacePointers(smallestEntry), true),
		Entry("past the most pointers", log.ReplacePointers(smallestEntry)+1, false),
	)

	DescribeTable(
		"Should compare a segment with the format version of its data type",
		func(version uint16, named bool) {
			cfg := rewriting(&appended{})
			cfg.Versions = set.New[uint16](1, 4)
			cfg.Version = func(dataType uint8) uint16 {
				if dataType == 4 {
					return 4
				}
				return 1
			}
			s := MustSucceed(state.Open(cfg, sample(func(d *draft) {
				d.six[0].Version = version
			})))
			Expect(s.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
			run(s)
			if named {
				Expect(candidates(s)).To(Equal([]uint64{3}))
				return
			}
			Expect(candidates(s)).To(BeEmpty())
		},
		Entry("of that version", uint16(4), true),
		Entry("of the version of another type", uint16(1), false),
	)

	It("Should not name a segment of another format version", func() {
		cfg := rewriting(&appended{})
		cfg.Versions = set.New[uint16](1, 2)
		s := MustSucceed(state.Open(cfg, sample(func(d *draft) {
			d.five[0].Version = 2
			d.five[0].Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
		})))
		run(s)
		Expect(candidates(s)).To(BeEmpty())
	})

	DescribeTable(
		"Should take out a candidate that leaves the state",
		func(leave log.Record) {
			s := open(rewriting(&appended{}), sealThree, cutThree)
			Expect(s.Durable(11, []log.Record{leave})).To(Succeed())
			Expect(candidates(s)).To(BeEmpty())
		},
		Entry("by a Tombstone that empties it",
			&log.Tombstone{Key: 6, Start: 0, End: 100}),
		Entry("by a Drop of its key", &log.Drop{Key: 6}),
	)

	It("Should name the candidates in the snapshot of a switch", func() {
		a := &appended{}
		s := MustSucceed(state.Open(rewriting(a), sample()))
		Expect(s.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
		Expect(s.Switch(2)).To(Succeed())
		Eventually(a.switched).Should(HaveLen(1))
		Expect(a.switched()[0].Candidates).To(Equal([]uint64{3}))
	})
})

var _ = Describe("Replace", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		cfg := rewriting(a)
		cfg.Versions = set.New[uint16](1, 2, 3)
		s = MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
	})
	// expectReplaced expects segment 9 in place of segment 3, in its time order too.
	expectReplaced := func() {
		GinkgoHelper()
		Expect(a.takeDead(s)).To(ConsistOf(deadSegment(3, 6, 11)))
		ch := s.Channel(6)
		Expect(segments(ch)).To(Equal([]state.Segment{{
			ID: 9, Clock: 5, Version: 1, DataType: 4, Sealed: true, Length: 8,
			TailCRC: 7, Pointers: state.NewPointers(
				pointer(1, 0, 10, 10, 0, 4, 1),
				pointer(1, 2, 30, 30, 4, 4, 1),
			),
		}}))
		r := MustBeOK(ch.At(1))
		Expect(r.Segment.ID).To(Equal(uint64(9)))
		Expect(r.Pointer).To(Equal(pointer(1, 2, 30, 30, 4, 4, 1)))
		Expect(ch.At(2)).To(BeZero())
		Expect(candidates(s)).To(BeEmpty())
	}

	It("Should seal the new segment with the copied pointers in place of the old one",
		func() {
			run(s)
			Expect(candidates(s)).To(Equal([]uint64{3}))
			Expect(s.Durable(11, []log.Record{createNine, replaceThree(nil)})).
				To(Succeed())
			expectReplaced()
		})

	It("Should apply a Replace in replay as at runtime", func() {
		Expect(s.Replay(11, []log.Record{createNine, replaceThree(nil)})).
			To(Succeed())
		run(s)
		expectReplaced()
	})

	It("Should name the new segment when its copy leaves it above the dead share",
		func() {
			Expect(s.Replay(11, []log.Record{
				createNine,
				replaceThree(func(r *log.Replace) { r.Length = 12 }),
			})).To(Succeed())
			run(s)
			Expect(candidates(s)).To(Equal([]uint64{9}))
		})

	DescribeTable(
		"Should refuse a Replace that breaks a rule of the copy",
		func(before []log.Record, edit func(r *log.Replace), message string) {
			records := append(slices.Clone(before), replaceThree(edit))
			Expect(s.Replay(11, records)).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("by a new segment of another key",
			[]log.Record{
				&log.Create{Segment: 9, Key: 5, Clock: 5, Version: 1, DataType: 4},
			}, nil,
			"replace of segment 3 by 9, which differs in key, clock, type, "+
				"unit, or version"),
		Entry("by a new segment of another clock",
			[]log.Record{
				&log.Create{Segment: 9, Key: 6, Clock: 8, Version: 1, DataType: 4},
			}, nil,
			"replace of segment 3 by 9, which differs in key, clock, type, "+
				"unit, or version"),
		Entry("by a new segment of another data type",
			[]log.Record{
				&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 7},
			}, nil,
			"replace of segment 3 by 9, which differs in key, clock, type, "+
				"unit, or version"),
		Entry("by a new segment of another unit",
			[]log.Record{&log.Create{
				Segment: 9, Key: 6, Clock: 5, Version: 1, DataType: 4, Unit: 1,
			}}, nil,
			"replace of segment 3 by 9, which differs in key, clock, type, "+
				"unit, or version"),
		Entry("by a new segment of another version",
			[]log.Record{
				&log.Create{Segment: 9, Key: 6, Clock: 5, Version: 3, DataType: 4},
			}, nil,
			"replace of segment 3 by 9, which differs in key, clock, type, "+
				"unit, or version"),
		Entry("by a segment that no Create made", nil, nil,
			"replace of segment 3 by 9, which is not a new segment"),
		Entry("by a new segment that holds bytes",
			[]log.Record{createNine, commit(1, 3, 0, 60, 60, slot(9, 4))}, nil,
			"replace of segment 3 by 9, which is not a new segment"),
		Entry("of an unknown old segment", []log.Record{createNine},
			func(r *log.Replace) { r.Old = 99 },
			"replace of segment 99, which is not sealed"),
		Entry("of an open old segment", []log.Record{createNine},
			func(r *log.Replace) { r.Old = 4 },
			"replace of segment 4, which is not sealed"),
		Entry("by other samples in a pointer", []log.Record{createNine},
			func(r *log.Replace) { r.Pointers[1].Samples = 2 },
			"replace of segment 3, whose pointers differ from the copy"),
		Entry("by other stamps in a pointer", []log.Record{createNine},
			func(r *log.Replace) { r.Pointers[0].Last = 11 },
			"replace of segment 3, whose pointers differ from the copy"),
		Entry("by another alignment in a pointer", []log.Record{createNine},
			func(r *log.Replace) {
				r.Pointers[1].Alignment = uint64(telem.NewAlignment(1, 1))
			},
			"replace of segment 3, whose pointers differ from the copy"),
		Entry("by another length in a pointer", []log.Record{createNine},
			func(r *log.Replace) { r.Pointers[1].Length = 3 },
			"replace of segment 3, whose pointers differ from the copy"),
		Entry("by another count of pointers", []log.Record{createNine},
			func(r *log.Replace) { r.Pointers = r.Pointers[:1] },
			"replace of segment 3, whose pointers differ from the copy"),
		Entry("by pointers that overlap", []log.Record{createNine},
			func(r *log.Replace) { r.Pointers[1].Offset = 2 },
			"segment 9 has a pointer at 2, before the end 4 of the one before"),
		Entry("by pointers out of stream order", []log.Record{createNine},
			func(r *log.Replace) {
				r.Pointers[0].Offset, r.Pointers[1].Offset = 4, 0
			},
			"segment 9 has a pointer at 0, before the end 8 of the one before"),
		Entry("by pointers that end past its length", []log.Record{createNine},
			func(r *log.Replace) { r.Length = 7 },
			"replace of segment 3: segment 9 has a pointer past its length 7"),
	)

	DescribeTable(
		"Should refuse the Create of a segment that a writer made, when it differs "+
			"from the segment",
		func(edit func(r *log.Create)) {
			a.s, a.seq = s, 10
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Clock: 5,
				Start: 100,
				Keys:  []state.WriterKey{{Key: 6, DataType: 4, Unit: 2}},
			}))
			id := MustSucceed(w.NewSegment(6))
			r := &log.Create{
				Segment: id, Key: 6, Clock: 5, Version: 1, DataType: 4, Unit: 2,
			}
			edit(r)
			Expect(a.durable([]log.Record{r})).To(Succeed())
			Eventually(s.Err).Should(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(fmt.Sprintf(
					"create of segment %d differs from the segment it names",
					id,
				))),
			))
		},
		Entry("in its key", func(r *log.Create) { r.Key = 7 }),
		Entry("in its clock", func(r *log.Create) { r.Clock = 7 }),
		Entry("in its data type", func(r *log.Create) { r.DataType = 7 }),
		Entry("in its unit", func(r *log.Create) { r.Unit = 0 }),
	)

	DescribeTable(
		"Should refuse a Replace by a segment that a writer made",
		func(closed bool) {
			a.s, a.seq = s, 10
			run(s)
			w := MustSucceed(s.OpenWriter(context.Background(), state.WriterConfig{
				Clock: 5,
				Start: 100,
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			}))
			id := MustSucceed(w.NewSegment(6))
			records := make([]log.Record, 0, 2)
			if closed {
				Expect(w.Close()).To(Succeed())
			} else {
				records = append(records, &log.Create{
					Segment: id, Key: 6, Clock: 5, Version: 1, DataType: 4,
				})
			}
			records = append(records, replaceThree(func(r *log.Replace) { r.New = id }))
			Expect(a.durable(records)).To(Succeed())
			Eventually(s.Err).Should(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(fmt.Sprintf(
					"replace of segment 3 by %d, which is not a new segment",
					id,
				))),
			))
		},
		Entry("that holds it", false),
		Entry("that closed with no Create of it", true),
	)
})

var _ = Describe("Replace across a switch", func() {
	// across seals segment 3 of key 6, applies before, and starts the switch to head 2.
	// It then applies r live, replays r from the snapshot of the switch, and expects
	// both to apply r.
	across := func(before []log.Record, r *log.Replace) {
		GinkgoHelper()
		a := &appended{}
		s := MustSucceed(state.Open(rewriting(a), sample()))
		Expect(s.Replay(10, append([]log.Record{sealThree}, before...))).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
		Expect(s.Switch(2)).To(Succeed())
		Eventually(a.switched).Should(HaveLen(1))
		snap := a.switched()[0]
		Expect(a.durable([]log.Record{createNine, r})).To(Succeed())
		replay := MustSucceed(state.Open(rewriting(&appended{}), snap))
		Expect(
			replay.Replay(snap.Sequence+1, []log.Record{createNine, r}),
		).To(Succeed())
		MustSucceed(s.Snapshot())
	}

	It("Should apply, live and in replay, a Replace of a segment that is no "+
		"candidate", func() {
		across(nil, &log.Replace{
			Old: 3, New: 9, Length: 12, TailCRC: 3,
			Pointers: []log.Pointer{{
				Length: 12, Samples: 3, Alignment: uint64(telem.NewAlignment(1, 0)),
				First: 10, Last: 30,
			}},
		})
	})

	It("Should apply, live and in replay, a Replace of a candidate", func() {
		across([]log.Record{cutThree}, replaceThree(nil))
	})
})
