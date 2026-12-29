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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// encoding returns the config of a state that names the candidates of a rewrite and of
// encoding, with blocks of block bytes, and reads the versions of sealed segments.
func encoding(a *appended, block uint32) state.Config {
	cfg := rewriting(a)
	cfg.Block = block
	cfg.Versions = set.New[uint16](0, 1, 2, 5)
	return cfg
}

// copyTwo is the copy of the pointer of segment 2 of key 5 in sample().
var copyTwo = []log.Pointer{{
	Length: 24, Samples: 3, Alignment: uint64(telem.NewAlignment(1, 0)),
	First: 10, Last: 30,
}}

// cutTwo takes the middle sample out of segment 2 of key 5 in sample(), once cutThree
// took out the one of segment 3 that names it.
var cutTwo = &log.Tombstone{
	Key: 5, Start: 15, End: 25,
	Left: &log.Cut{
		Segment: 2, Offset: 8, Stamp: 10,
		Alignment: uint64(telem.NewAlignment(1, 1)),
	},
	Right: &log.Cut{
		Segment: 2, Offset: 16, Stamp: 30,
		Alignment: uint64(telem.NewAlignment(1, 2)),
	},
}

// encodeTwo returns the Replace of segment 2 by its progressions in segment id, which
// hold its stamps in 10 bytes.
func encodeTwo(id uint64) *log.Replace {
	return &log.Replace{Old: 2, New: id, Length: 10, TailCRC: 5, Pointers: copyTwo}
}

// createV2 creates segment id of key on clock 5 at format version 2.
func createV2(id uint64, key uint32, dataType uint8) *log.Create {
	return &log.Create{
		Segment: id, Key: key, Clock: 5, Version: 2, DataType: dataType,
	}
}

// waiting returns the candidates of encoding of s, the next one to try first.
func waiting(s *state.State) []state.Candidate {
	GinkgoHelper()
	var found []state.Candidate
	for range MustSucceed(s.Waiting()).Segments {
		cand, ok, err := s.NextEncodable()
		Expect(err).To(Succeed())
		if !ok {
			break
		}
		found = append(found, cand)
	}
	return found
}

func noDraft(*draft) {}

func noConfig(*state.Config) {}

// kept returns whether the state holds segment id of the clock 5 with a Kept mark.
func kept(s *state.State, id uint64) bool {
	GinkgoHelper()
	i := slices.IndexFunc(segments(s.Channel(5)), func(seg state.Segment) bool {
		return seg.ID == id
	})
	Expect(i).To(BeNumerically(">=", 0))
	return segments(s.Channel(5))[i].Kept
}

var _ = Describe("Candidates of encoding", func() {
	It("Should name a sealed raw clock segment with 2 blocks or more live", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		run(s)
		Expect(candidates(s)).To(Equal([]uint64{2}))
		Expect(waiting(s)).To(HaveExactElements(SatisfyAll(
			HaveField("Key", uint32(5)),
			HaveField("Segment.ID", uint64(2)),
			HaveField("Encodable", true),
			HaveField("Reclaimable", false),
		)))
	})

	It("Should name anew what a rewrite does after a record that changes it", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		run(s)
		does := func(encodable, reclaimable bool) OmegaMatcher {
			return HaveExactElements(SatisfyAll(
				HaveField("Segment.ID", uint64(2)),
				HaveField("Encodable", encodable),
				HaveField("Reclaimable", reclaimable),
			))
		}
		Expect(waiting(s)).To(does(true, false))
		Expect(s.Reclaimable()).To(BeEmpty())
		Expect(s.Durable(10, []log.Record{cutThree, cutTwo})).To(Succeed())
		Expect(waiting(s)).To(does(true, true))
		Expect(s.Reclaimable()).To(does(true, true))
		Expect(s.Durable(11, []log.Record{&log.Kept{Segment: 2}})).To(Succeed())
		Expect(waiting(s)).To(BeEmpty())
		Expect(s.Reclaimable()).To(does(false, true))
	})

	DescribeTable("Should not name a segment",
		func(edit func(d *draft), change func(c *state.Config), records ...log.Record) {
			cfg := encoding(&appended{}, 8)
			if change != nil {
				change(&cfg)
			}
			s := MustSucceed(state.Open(cfg, sample(edit)))
			Expect(s.Replay(10, records)).To(Succeed())
			run(s)
			Expect(candidates(s)).To(BeEmpty())
		},
		Entry("with fewer than 2 blocks live", func(*draft) {},
			func(c *state.Config) { c.Block = 16 }),
		Entry("with a Kept mark", func(d *draft) { d.five[0].Kept = true }, nil),
		Entry("of a state with no threshold", func(*draft) {},
			func(c *state.Config) { c.Threshold = 0 }),
		Entry("of format version 2", func(d *draft) { d.five[0].Version = 2 }, nil),
		Entry("of a key that is not its clock", func(d *draft) {
			d.five[0].Kept = true
		}, func(c *state.Config) { c.Block = 4 }, sealThree),
	)

	DescribeTable("Should pad the live bytes to whole blocks in the freed share",
		func(block uint32, want []uint64) {
			s := MustSucceed(state.Open(
				encoding(&appended{}, block),
				sample(func(d *draft) { d.five[0].Kept = true }),
			))
			Expect(s.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
			run(s)
			Expect(candidates(s)).To(Equal(want))
		},
		Entry("with no block", uint32(0), []uint64{3}),
		Entry("with blocks that the live bytes fill", uint32(4), []uint64{3}),
		Entry("with a block that pads the live bytes to the length", uint32(6),
			[]uint64(nil)),
	)
})

var _ = Describe("RewrittenLength", func() {
	// Segment 2 of key 5 holds 24 bytes in blocks of 8.
	DescribeTable("Should return the length of the file once live bytes are left",
		func(
			live, want int,
			edit func(d *draft),
			change func(c *state.Config),
		) {
			cfg := encoding(&appended{}, 8)
			change(&cfg)
			s := MustSucceed(state.Open(cfg, sample(edit)))
			run(s)
			seg := segments(s.Channel(5))[0]
			Expect(seg.ID).To(Equal(uint64(2)))
			Expect(s.RewrittenLength(&seg, int64(live), 24)).To(Equal(int64(want)))
		},
		Entry("of a copy with whole blocks", 16, 16, noDraft, noConfig),
		Entry("of a copy that pads its last block", 3, 8, noDraft, noConfig),
		Entry("when the padded copy frees nothing", 17, 24, noDraft, noConfig),
		Entry("when the copy frees no more than the threshold", 16, 24, noDraft,
			func(c *state.Config) { c.Threshold = 0.5 }),
		Entry("with no threshold", 8, 24, noDraft,
			func(c *state.Config) { c.Threshold = 0 }),
		Entry("of format version 2", 8, 24,
			func(d *draft) { d.five[0].Version = 2 }, noConfig),
	)
})

var _ = Describe("Kept", func() {
	It("Should mark the segment and take it out of the candidates", func() {
		a := &appended{}
		s := MustSucceed(state.Open(encoding(a, 8), sample()))
		a.s, a.seq = s, 9
		run(s)
		Expect(s.Durable(10, []log.Record{&log.Kept{Segment: 2}})).To(Succeed())
		Expect(candidates(s)).To(BeEmpty())
		Expect(kept(s, 2)).To(BeTrue())
		snap := MustSucceed(s.Snapshot())
		Expect(segments(snap.Channels[0])[0].Kept).To(BeTrue())
	})

	It("Should apply a Kept in replay as at runtime", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		Expect(s.Replay(10, []log.Record{&log.Kept{Segment: 2}})).To(Succeed())
		run(s)
		Expect(kept(s, 2)).To(BeTrue())
		Expect(candidates(s)).To(BeEmpty())
	})

	It("Should apply a Kept of a segment that is no candidate of encoding", func() {
		cfg := encoding(&appended{}, 16)
		s := MustSucceed(state.Open(cfg, sample()))
		Expect(s.Replay(10, []log.Record{&log.Kept{Segment: 2}})).To(Succeed())
		run(s)
		Expect(kept(s, 2)).To(BeTrue())
	})

	It("Should mark a segment of a key that is not its clock", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		Expect(s.Replay(10, []log.Record{sealThree, &log.Kept{Segment: 3}})).
			To(Succeed())
		run(s)
		Expect(segments(s.Channel(6))).To(ConsistOf(SatisfyAll(
			HaveField("ID", uint64(3)), HaveField("Kept", true),
		)))
		snap := MustSucceed(s.Snapshot())
		loaded := MustSucceed(state.Open(encoding(&appended{}, 8), snap))
		run(loaded)
		Expect(segments(loaded.Channel(6))[0].Kept).To(BeTrue())
	})

	It("Should keep the Kept mark across a Replace of the segment", func() {
		s := MustSucceed(state.Open(rewriting(&appended{}), sample(func(d *draft) {
			d.five[0].Kept = true
			d.five[0].Pointers = state.NewPointers(pointer(1, 0, 10, 10, 0, 8, 1))
		})))
		Expect(s.Replay(10, []log.Record{
			&log.Create{Segment: 9, Key: 5, Clock: 5, Version: 1, DataType: 7},
			&log.Replace{
				Old: 2, New: 9, Length: 8, TailCRC: 4, Pointers: []log.Pointer{{
					Length: 8, Samples: 1,
					Alignment: uint64(telem.NewAlignment(1, 0)), First: 10, Last: 10,
				}},
			},
		})).To(Succeed())
		run(s)
		Expect(kept(s, 9)).To(BeTrue())
	})

	DescribeTable("Should refuse a Kept that breaks a rule",
		func(records []log.Record, message string) {
			s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
			Expect(s.Replay(10, records)).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("of an open segment", []log.Record{&log.Kept{Segment: 4}},
			"kept of segment 4, which is not sealed"),
		Entry("of an unknown segment", []log.Record{&log.Kept{Segment: 99}},
			"kept of segment 99, which is not sealed"),
		Entry("of a kept segment",
			[]log.Record{&log.Kept{Segment: 2}, &log.Kept{Segment: 2}},
			"kept of segment 2, which is no raw segment without a Kept mark"),
		Entry("of a segment of version 2",
			[]log.Record{createV2(9, 5, 7), encodeTwo(9), &log.Kept{Segment: 9}},
			"kept of segment 9, which is no raw segment without a Kept mark"),
		Entry("of a segment of version 5",
			[]log.Record{
				sealThree, createPacked(9, 6, 4), packThree(3, 9),
				&log.Kept{Segment: 9},
			},
			"kept of segment 9, which is no raw segment without a Kept mark"),
	)

	It("Should refuse a Kept of a segment that a part holds", func() {
		s := MustSucceed(state.Open(
			encoding(&appended{}, 8),
			sample(func(d *draft) { d.five[0].Part = 1 }),
		))
		Expect(s.Replay(10, []log.Record{&log.Kept{Segment: 2}})).To(SatisfyAll(
			refused(),
			MatchError(ContainSubstring("kept of segment 2, which part 1 holds")),
		))
	})
})

var _ = Describe("Replace by progressions", func() {
	It("Should apply a Replace whose pointers end past the new length", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		Expect(s.Replay(10, []log.Record{createV2(9, 5, 7), encodeTwo(9)})).
			To(Succeed())
		run(s)
		Expect(segments(s.Channel(5))).To(ContainElement(state.Segment{
			ID: 9, Clock: 5, Version: 2, DataType: 7, Sealed: true, Length: 10,
			TailCRC:  5,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 24, 3)),
		}))
		Expect(candidates(s)).To(BeEmpty())
	})

	DescribeTable("Should refuse a Replace by progressions",
		func(records []log.Record, message string) {
			s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
			Expect(s.Replay(10, records)).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("of a segment of another clock",
			[]log.Record{sealThree, createV2(9, 6, 4), &log.Replace{
				Old: 3, New: 9, Length: 4, TailCRC: 3, Pointers: []log.Pointer{{
					Length: 12, Samples: 3,
					Alignment: uint64(telem.NewAlignment(1, 0)), First: 10, Last: 30,
				}},
			}},
			"replace of segment 3 by the progressions of 9, which need a raw clock "+
				"segment without a Kept mark"),
		Entry("of a kept segment",
			[]log.Record{&log.Kept{Segment: 2}, createV2(9, 5, 7), encodeTwo(9)},
			"replace of segment 2 by the progressions of 9, which need a raw clock "+
				"segment without a Kept mark"),
	)

	DescribeTable("Should refuse a head",
		func(edit func(d *draft), message string) {
			Expect(state.Open(encoding(&appended{}, 8), sample(edit))).Error().To(
				SatisfyAll(refused(), MatchError(ContainSubstring(message))),
			)
		},
		Entry("with a kept open segment", func(d *draft) { d.five[1].Kept = true },
			"head names segment 4 of version 1 with the Kept mark, which only a "+
				"sealed raw segment has"),
		Entry("with a segment of version 2 on another clock", func(d *draft) {
			d.six[0].Sealed, d.six[0].Version = true, 2
		}, "head names segment 3 of version 2, which is no sealed clock segment"),
		Entry("with a kept segment of version 2", func(d *draft) {
			d.five[0].Kept, d.five[0].Version = true, 2
		}, "head names segment 2 of version 2 with the Kept mark, which only a "+
			"sealed raw segment has"),
	)

	It("Should load a segment of version 2 whose pointers end past its length",
		func() {
			s := MustSucceed(state.Open(encoding(&appended{}, 8), sample(
				func(d *draft) { d.five[0].Version, d.five[0].Length = 2, 10 },
			)))
			run(s)
			Expect(segments(s.Channel(5))[0].Length).To(Equal(uint32(10)))
		})
})

// stringType is the data type code of strings, a variable-density type.
var stringType = uint8(telem.CodeOf(telem.StringT))

// createPacked creates segment id of key on clock 5 at format version 5.
func createPacked(id uint64, key uint32, dataType uint8) *log.Create {
	return &log.Create{
		Segment: id, Key: key, Clock: 5, Version: 5, DataType: dataType,
	}
}

// packThree returns the Replace of segment old, which holds the samples of segment 3 of
// sample(), by its packed blocks in segment id, which take 10 bytes.
func packThree(old, id uint64) *log.Replace {
	return &log.Replace{
		Old:     old,
		New:     id,
		Length:  10,
		TailCRC: 5,
		Pointers: []log.Pointer{{
			Length: 12, Samples: 3, Alignment: uint64(telem.NewAlignment(1, 0)),
			First: 10, Last: 30,
		}},
	}
}

var _ = Describe("Replace by packed blocks", func() {
	// packed is segment id of key 6 once packThree seals it.
	packed := func(id uint64) state.Segment {
		return state.Segment{
			ID: id, Clock: 5, Version: 5, DataType: 4, Sealed: true, Length: 10,
			TailCRC:  5,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
	}

	DescribeTable("Should apply a Replace whose pointers end past the new length",
		func(edit func(d *draft), records ...log.Record) {
			s := MustSucceed(state.Open(
				encoding(&appended{}, 4),
				sample(func(d *draft) { d.six[0].Sealed = true }, edit),
			))
			Expect(s.Replay(10, append(records,
				createPacked(9, 6, 4), packThree(3, 9),
			))).To(Succeed())
			run(s)
			Expect(segments(s.Channel(6))).To(Equal([]state.Segment{packed(9)}))
			Expect(candidates(s)).ToNot(ContainElement(uint64(9)))
		},
		Entry("of a raw segment", noDraft),
		Entry("of a version 0 segment", func(d *draft) {
			d.six[0].Version, d.six[0].File = 0, 1
		}),
	)

	It("Should take a raw clock segment", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		Expect(s.Replay(10, []log.Record{createPacked(9, 5, 7), encodeTwo(9)})).
			To(Succeed())
		run(s)
		Expect(segments(s.Channel(5))).To(ContainElement(SatisfyAll(
			HaveField("ID", uint64(9)), HaveField("Version", uint16(5)),
		)))
	})

	It("Should take a segment that is packed already", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 4), sample()))
		Expect(s.Replay(10, []log.Record{
			sealThree, createPacked(9, 6, 4), packThree(3, 9),
			createPacked(10, 6, 4), packThree(9, 10),
		})).To(Succeed())
		run(s)
		Expect(segments(s.Channel(6))).To(Equal([]state.Segment{packed(10)}))
	})

	It("Should load a head with a segment whose pointers end past its length", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 4), sample()))
		Expect(s.Replay(10, []log.Record{
			sealThree, createPacked(9, 6, 4), packThree(3, 9),
		})).To(Succeed())
		run(s)
		snap := MustSucceed(s.Snapshot())
		loaded := MustSucceed(state.Open(encoding(&appended{}, 4), snap))
		run(loaded)
		Expect(segments(loaded.Channel(6))).To(Equal([]state.Segment{packed(9)}))
	})

	It("Should cut the pointers of a packed segment at their raw offsets", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 4), sample()))
		Expect(s.Replay(10, []log.Record{
			sealThree, createPacked(9, 6, 4), packThree(3, 9), &log.Tombstone{
				Key: 6, Start: 15, End: 25,
				Left: &log.Cut{
					Segment: 9, Offset: 4, Stamp: 10,
					Alignment: uint64(telem.NewAlignment(1, 1)),
				},
				Right: &log.Cut{
					Segment: 9, Offset: 8, Stamp: 30,
					Alignment: uint64(telem.NewAlignment(1, 2)),
				},
			},
		})).To(Succeed())
		run(s)
		Expect(pointerList(segments(s.Channel(6))[0].Pointers)).To(Equal(
			[]state.Pointer{
				pointer(1, 0, 10, 10, 0, 4, 1),
				pointer(1, 2, 30, 30, 8, 4, 1),
			},
		))
	})

	DescribeTable("Should refuse a Replace",
		func(edit func(d *draft), records []log.Record) {
			s := MustSucceed(state.Open(encoding(&appended{}, 4), sample(
				func(d *draft) { d.six[0].Sealed = true }, edit,
			)))
			Expect(s.Replay(10, records)).To(SatisfyAll(
				refused(),
				MatchError(ContainSubstring(" by the packed blocks of 9, which need a "+
					"raw or packed segment of a fixed-density type without a Kept mark")),
			))
		},
		Entry("of a kept segment", noDraft, []log.Record{
			&log.Kept{Segment: 3}, createPacked(9, 6, 4), packThree(3, 9),
		}),
		Entry("of a segment of version 2",
			func(d *draft) { d.five[0].Version = 2 },
			[]log.Record{createPacked(9, 5, 7), encodeTwo(9)}),
		Entry("of a segment of a variable-density type",
			func(d *draft) { d.six[0].DataType = stringType },
			[]log.Record{createPacked(9, 6, stringType), packThree(3, 9)}),
	)

	It("Should refuse the progressions of a packed clock segment", func() {
		s := MustSucceed(state.Open(encoding(&appended{}, 8), sample()))
		Expect(s.Replay(10, []log.Record{
			createPacked(9, 5, 7), encodeTwo(9), createV2(10, 5, 7),
			&log.Replace{Old: 9, New: 10, Length: 10, Pointers: copyTwo},
		})).To(SatisfyAll(refused(), MatchError(ContainSubstring(
			"replace of segment 9 by the progressions of 10, which need a raw clock "+
				"segment without a Kept mark",
		))))
	})

	DescribeTable("Should refuse a head",
		func(edit func(d *draft), message string) {
			Expect(state.Open(encoding(&appended{}, 8), sample(edit))).Error().To(
				SatisfyAll(refused(), MatchError(ContainSubstring(message))),
			)
		},
		Entry("with an open segment", func(d *draft) { d.six[0].Version = 5 },
			"head names segment 3 of version 5, which is no sealed segment of a "+
				"fixed-density type"),
		Entry("with a segment of a variable-density type", func(d *draft) {
			d.six[0].Sealed, d.six[0].Version, d.six[0].DataType = true, 5, stringType
		}, "head names segment 3 of version 5, which is no sealed segment of a "+
			"fixed-density type"),
		Entry("with a kept segment", func(d *draft) {
			d.six[0].Sealed, d.six[0].Version, d.six[0].Kept = true, 5, true
		}, "head names segment 3 of version 5 with the Kept mark, which only a sealed "+
			"raw segment has"),
	)
})

var _ = Describe("Encode and Keep", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(encoding(a, 8), sample()))
		a.s, a.seq = s, 9
		run(s)
	})
	// logged waits until the log holds an entry with a record that match matches, and
	// returns the records of that entry.
	logged := func(match func(log.Record) bool) []log.Record {
		GinkgoHelper()
		var out []log.Record
		Eventually(func() bool {
			for _, records := range a.all() {
				if slices.ContainsFunc(records, match) {
					out = records
					return true
				}
			}
			return false
		}).Should(BeTrue())
		return out
	}
	// tried returns the durable record of segment 2, which a try reads.
	tried := func() state.Segment {
		GinkgoHelper()
		cands := waiting(s)
		i := slices.IndexFunc(cands, func(cand state.Candidate) bool {
			return cand.Segment.ID == 2
		})
		Expect(i).To(BeNumerically(">=", 0))
		return cands[i].Segment
	}
	isKept := func(r log.Record) bool {
		_, ok := r.(*log.Kept)
		return ok
	}
	stale := func(message string) OmegaMatcher {
		return SatisfyAll(
			MatchError(state.ErrStale),
			MatchError(ContainSubstring(message)),
		)
	}

	Describe("Replace at an encoded version", func() {
		It("Should log the Create of a segment of version 2 and the Replace in one "+
			"entry", func() {
			id := MustSucceed(s.NewID())
			done := make(chan error, 1)
			go func() { done <- s.Replace(5, 2, encodeTwo(id)) }()
			Eventually(a.replaceEntries).Should(HaveLen(1))
			records := a.replaceEntries()[0]
			Expect(records).To(Equal([]log.Record{createV2(id, 5, 7), encodeTwo(id)}))
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(segments(s.Channel(5))).To(ContainElement(SatisfyAll(
				HaveField("ID", id),
				HaveField("Version", uint16(2)),
				HaveField("Length", uint32(10)),
			)))
			Expect(candidates(s)).To(BeEmpty())
		})

		It("Should refuse a candidate of a rewrite that is no candidate of encoding",
			func() {
				Expect(a.durable([]log.Record{sealThree, cutThree})).To(Succeed())
				Expect(candidates(s)).To(Equal([]uint64{2, 3}))
				id := MustSucceed(s.NewID())
				Expect(
					s.Replace(6, 2, replaceThree(func(r *log.Replace) { r.New = id })),
				).
					To(SatisfyAll(
						Not(MatchError(state.ErrStale)),
						MatchError(ContainSubstring("replace of segment 3 by one of "+
							"version 2, which is no candidate of encoding")),
					))
				Expect(a.replaceEntries()).To(BeEmpty())
			})
	})

	Describe("Keep", func() {
		It("Should log a Kept of the segment and return once it applies", func() {
			seg, done := tried(), make(chan error, 1)
			go func() { done <- s.Keep(seg) }()
			records := logged(isKept)
			Expect(records).To(Equal([]log.Record{&log.Kept{Segment: 2}}))
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(kept(s, 2)).To(BeTrue())
			Expect(candidates(s)).To(BeEmpty())
		})

		It("Should return the error of the log that refused its entry", func() {
			errFull := errors.New("disk full")
			seg, done := tried(), make(chan error, 1)
			go func() { done <- s.Keep(seg) }()
			Expect(s.Refused(logged(isKept), errFull)).To(Succeed())
			Eventually(done).Should(Receive(MatchError(errFull)))
			Expect(kept(s, 2)).To(BeFalse())
			Expect(candidates(s)).To(Equal([]uint64{2}))
		})

		It("Should refuse as stale a segment that is no candidate of encoding",
			func() {
				Expect(s.Keep(state.Segment{ID: 4})).
					To(stale("segment 4 is no candidate of encoding"))
				Expect(s.Keep(state.Segment{ID: 99})).
					To(stale("segment 99 is no candidate of encoding"))
			})

		It("Should refuse as stale a segment that a delete cut during its try", func() {
			seg := tried()
			Expect(a.durable([]log.Record{cutThree, cutTwo})).To(Succeed())
			Expect(s.Keep(seg)).To(stale("segment 2 changed during its try"))
			Expect(kept(s, 2)).To(BeFalse())
			By("Marking it after a try of what the delete left")
			seg = tried()
			done := make(chan error, 1)
			go func() { done <- s.Keep(seg) }()
			Expect(a.durable(logged(isKept))).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(kept(s, 2)).To(BeTrue())
		})

		It("Should refuse as stale a segment whose key has a delete intent", func() {
			seg := tried()
			Expect(a.durable([]log.Record{&log.Intent{Key: 5}})).To(Succeed())
			Expect(s.Keep(seg)).To(stale("key 5 of segment 2 has a delete intent"))
		})

		It("Should refuse a Keep while a Replace is in flight", func() {
			seg, id := tried(), MustSucceed(s.NewID())
			done := make(chan error, 1)
			go func() { done <- s.Replace(5, 2, encodeTwo(id)) }()
			Eventually(a.replaceEntries).Should(HaveLen(1))
			Expect(s.Keep(seg)).To(SatisfyAll(
				Not(MatchError(state.ErrStale)),
				MatchError(ContainSubstring(
					"kept of segment 2 while the rewrite of segment 2 is in flight",
				)),
			))
			Expect(a.durable(a.replaceEntries()[0])).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
		})
	})
})
