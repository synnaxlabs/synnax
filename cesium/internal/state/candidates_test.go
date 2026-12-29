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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// dataSegment returns sealed segment id of clock 5, of n pointers with 10 samples of 4
// bytes each.
func dataSegment(id uint64, n int) state.Segment {
	pointers := make([]state.Pointer, n)
	for i := range pointers {
		at := int64(10 + 20*i)
		pointers[i] = pointer(uint32(i+1), 0, at, at+9, uint32(40*i), 40, 10)
	}
	return state.Segment{
		ID: id, Clock: 5, Version: 1, DataType: 4, Sealed: true, Length: uint32(40 * n),
		TailCRC: 9, Pointers: state.NewPointers(pointers...),
	}
}

// packing returns the config of a state that also names the segments of data type 4
// that packed blocks can take, with blocks of 8 bytes.
func packing(a *appended) state.Config {
	cfg := encoding(a, 8)
	cfg.Packable = func(dataType uint8) bool { return dataType == 4 }
	return cfg
}

// segmentIDs returns the identity of the segment of each of found.
func segmentIDs(found []state.Candidate) []uint64 {
	out := make([]uint64, len(found))
	for i, cand := range found {
		out[i] = cand.Segment.ID
	}
	return out
}

var _ = Describe("Candidates of packed blocks", func() {
	var (
		a *appended
		s *state.State
	)
	// Keys 6 to 9 hold segments 1 to 4, of 1, 3, 2, and 1 pointers. The records of a
	// segment take 32 bytes, and 36 for each pointer.
	four := func() *state.Snapshot {
		h := head(20, 10)
		for i, n := range []int{1, 3, 2, 1} {
			h.Channels = append(h.Channels, state.NewChannel(
				uint32(6+i), dataSegment(uint64(i+1), n),
			))
		}
		return h
	}
	open := func(cfg state.Config, h *state.Snapshot) {
		GinkgoHelper()
		s = MustSucceed(state.Open(cfg, h))
		a.s, a.seq = s, h.Sequence
		run(s)
	}
	BeforeEach(func() { a = &appended{} })

	DescribeTable("Should name a sealed raw segment",
		func(change func(cfg *state.Config), want []uint64) {
			cfg := packing(a)
			change(&cfg)
			open(cfg, four())
			Expect(segmentIDs(waiting(s))).To(Equal(want))
			Expect(s.Reclaimable()).To(BeEmpty())
		},
		Entry("of a type that packs", noConfig, []uint64{1, 2, 3, 4}),
		Entry("with 2 blocks or more live", func(cfg *state.Config) {
			cfg.Block = 40
		}, []uint64{2, 3}),
		Entry("of no type when none packs", func(cfg *state.Config) {
			cfg.Packable = nil
		}, []uint64{}),
		Entry("of no other type than those that pack", func(cfg *state.Config) {
			cfg.Packable = func(dataType uint8) bool { return dataType != 4 }
		}, []uint64{}),
	)

	Describe("Waiting", func() {
		It("Should add up the segments, their live samples, and their records", func() {
			open(packing(a), four())
			Expect(s.Waiting()).To(Equal(state.Waiting{
				Segments: 4, Live: 280, Records: 4*32 + 7*36,
			}))
		})

		It("Should follow each record that changes a segment", func() {
			open(packing(a), four())
			By("Marking segment 2")
			Expect(a.durable([]log.Record{&log.Kept{Segment: 2}})).To(Succeed())
			Expect(s.Waiting()).To(Equal(state.Waiting{
				Segments: 3, Live: 160, Records: 3*32 + 4*36,
			}))
			By("Cutting the last 5 samples of segment 1")
			Expect(a.durable([]log.Record{&log.Tombstone{
				Key: 6, Start: 15, End: 20, Left: &log.Cut{
					Segment: 1, Offset: 20, Stamp: 14,
					Alignment: uint64(telem.NewAlignment(1, 5)),
				},
			}})).To(Succeed())
			Expect(s.Waiting()).To(Equal(state.Waiting{
				Segments: 3, Live: 140, Records: 3*32 + 4*36,
			}))
			By("Deleting all of segment 3")
			Expect(a.durable([]log.Record{&log.Tombstone{Key: 8, Start: 0, End: 99}})).
				To(Succeed())
			Expect(s.Waiting()).To(Equal(state.Waiting{
				Segments: 2, Live: 60, Records: 2*32 + 2*36,
			}))
		})
	})

	Describe("NextEncodable", func() {
		It("Should return the one that waits longest", func() {
			open(packing(a), four())
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{1, 2, 3, 4}))
			Expect(MustBeOK(MustSucceed2(s.NextEncodable()))).
				To(HaveField("Segment.ID", uint64(1)))
			Expect(a.durable([]log.Record{&log.Kept{Segment: 3}})).To(Succeed())
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{2, 4, 1}))
		})

		It("Should return a segment that starts to wait after those that do", func() {
			h := four()
			last := dataSegment(5, 1)
			last.Sealed = false
			h.Channels = append(h.Channels, state.NewChannel(10, last))
			open(packing(a), h)
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{1, 2, 3, 4}))
			Expect(a.durable([]log.Record{
				&log.Seal{Segment: 5, Length: 40, TailCRC: 9},
			})).To(Succeed())
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{1, 2, 3, 4, 5}))
		})

		It("Should return the oldest first of those that a Restart seals", func() {
			h, want := head(40, 10), make([]uint64, 20)
			for i := range want {
				want[i] = uint64(i + 1)
				seg := dataSegment(want[i], 1)
				seg.Sealed = false
				h.Channels = append(h.Channels, state.NewChannel(uint32(6+i), seg))
			}
			open(packing(a), h)
			Expect(waiting(s)).To(BeEmpty())
			Expect(a.durable([]log.Record{&log.Restart{}})).To(Succeed())
			Expect(segmentIDs(waiting(s))).To(Equal(want))
		})

		It("Should leave out a segment whose key has a delete intent", func() {
			open(packing(a), four())
			Expect(a.durable([]log.Record{&log.Intent{Key: 7}})).To(Succeed())
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{1, 3, 4, 1}))
		})

		It("Should return none when none waits", func() {
			open(packing(a), head(20, 10))
			cand, ok := MustSucceed2(s.NextEncodable())
			Expect(ok).To(BeFalse())
			Expect(cand).To(BeZero())
		})
	})

	Describe("Excess", func() {
		DescribeTable("Should return those with the most pointers first",
			func(over telem.Size, n int, want []uint64) {
				open(packing(a), four())
				Expect(segmentIDs(MustSucceed(s.Excess(over, n)))).To(Equal(want))
			},
			Entry("up to the first that reaches the size", telem.Size(140), 9,
				[]uint64{2}),
			Entry("and the next past it", telem.Size(141), 9, []uint64{2, 3}),
			Entry("up to the most of them", telem.Size(1000), 2, []uint64{2, 3}),
			Entry("and none for no size", telem.Size(0), 9, []uint64{}),
		)

		DescribeTable("Should choose the oldest of those with the same number",
			func(n int, want []uint64) {
				h := head(40, 10)
				for i := range uint64(20) {
					h.Channels = append(h.Channels, state.NewChannel(
						uint32(6+i), dataSegment(i+1, 1),
					))
				}
				open(packing(a), h)
				Expect(segmentIDs(MustSucceed(s.Excess(telem.Megabyte, n)))).
					To(Equal(want))
			},
			Entry("when it returns a part of them", 3, []uint64{1, 2, 3}),
			Entry("when it returns each of them", 20, lo.RangeFrom(uint64(1), 20)),
		)

		It("Should leave out a segment whose key has a delete intent", func() {
			open(packing(a), four())
			Expect(a.durable([]log.Record{&log.Intent{Key: 7}})).To(Succeed())
			Expect(segmentIDs(MustSucceed(s.Excess(1, 9)))).To(Equal([]uint64{3}))
		})
	})

	Describe("Replace", func() {
		// packOne returns the Replace of segment old, with the samples of segment 1, by
		// its packed blocks in segment id.
		packOne := func(old, id uint64) *log.Replace {
			return &log.Replace{
				Old: old, New: id, Length: 10, TailCRC: 5, Pointers: []log.Pointer{{
					Length: 40, Samples: 10, First: 10, Last: 19,
					Alignment: uint64(telem.NewAlignment(1, 0)),
				}},
			}
		}

		It("Should log the Create of a segment of version 5", func() {
			open(packing(a), four())
			id, done := MustSucceed(s.NewID()), make(chan error, 1)
			go func() { done <- s.Replace(6, 5, packOne(1, id)) }()
			Eventually(a.replaceEntries).Should(HaveLen(1))
			records := a.replaceEntries()[0]
			Expect(records).To(Equal([]log.Record{
				createPacked(id, 6, 4), packOne(1, id),
			}))
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(segments(s.Channel(6))).To(HaveExactElements(SatisfyAll(
				HaveField("ID", id), HaveField("Version", uint16(5)),
			)))
			Expect(segmentIDs(waiting(s))).To(Equal([]uint64{2, 3, 4}))
		})

		It(
			"Should refuse version 5 for a segment of a type that does not pack",
			func() {
				cfg, h := packing(a), head(20, 10)
				cfg.Packable = nil
				// A cut of its second half makes the segment a candidate of a rewrite.
				seg := dataSegment(1, 2)
				seg.Pointers = state.NewPointers(seg.Pointers.At(0))
				h.Channels = []*state.Channel{state.NewChannel(6, seg)}
				open(cfg, h)
				Expect(segmentIDs(MustSucceed(s.Reclaimable()))).To(Equal([]uint64{1}))
				Expect(s.Replace(6, 5, packOne(1, MustSucceed(s.NewID())))).To(
					MatchError(
						ContainSubstring("replace of segment 1 by one of version 5, " +
							"which is no candidate of encoding"),
					),
				)
				Expect(a.replaceEntries()).To(BeEmpty())
			},
		)
	})

	// The file of packed segment 1 of key 6 takes 200 bytes for 100 samples of 4 bytes.
	// It holds left of them from stamp 10 on, and rest of them at the end.
	packed := func(left, rest int) *state.Snapshot {
		pointers := []state.Pointer{
			pointer(1, 0, 10, 10+int64(left)-1, 0, uint32(4*left), uint32(left)),
		}
		if rest > 0 {
			pointers = append(pointers, pointer(
				1, uint32(100-rest), 110-int64(rest), 109,
				uint32(400-4*rest), uint32(4*rest), uint32(rest),
			))
		}
		h := head(20, 10)
		h.Channels = []*state.Channel{state.NewChannel(6, state.Segment{
			ID: 1, Clock: 5, Version: 5, DataType: 4, Sealed: true, Length: 200,
			TailCRC: 9, Pointers: state.NewPointers(pointers...),
		})}
		return h
	}
	// large makes n bytes of samples take n + 100 at most.
	large := func(cfg *state.Config) {
		cfg.MaxPacked = func(n int64) int64 { return n + 100 }
	}

	DescribeTable("Should name a packed segment for a rewrite",
		func(left, rest int, change func(cfg *state.Config), want []uint64) {
			cfg := packing(a)
			change(&cfg)
			open(cfg, packed(left, rest))
			Expect(segmentIDs(MustSucceed(s.Reclaimable()))).To(Equal(want))
			Expect(waiting(s)).To(BeEmpty())
		},
		Entry("once its dead share before the last sample passes the threshold",
			78, 1, noConfig, []uint64{1}),
		Entry("and not while it only meets it", 79, 1, noConfig, []uint64{}),
		Entry("once the live samples free enough of the file even raw", 38, 0, noConfig,
			[]uint64{1}),
		Entry("and not while they only meet it there", 40, 0, noConfig, []uint64{}),
		Entry("by the most that they can take", 14, 0, large, []uint64{1}),
		Entry("and not by their raw size", 38, 0, large, []uint64{}),
	)

	DescribeTable("RewrittenLength should return the length of a packed file",
		func(now, left, rest int, want int64) {
			open(packing(a), packed(now, 0))
			h := packed(left, rest)
			after := segments(h.Channels[0])[0].Pointers
			seg := segments(s.Channel(6))[0]
			Expect(s.RewrittenLength(&seg, int64(after.Size()), after.End())).
				To(Equal(want))
		},
		Entry("as it is while a rewrite would free too little", 100, 79, 1, int64(200)),
		Entry("by the share of its samples that stay", 100, 49, 1, int64(104)),
		Entry("by that share also when its end goes", 100, 20, 0, int64(40)),
		Entry("by the most that they can take when its end went before", 30, 10, 0,
			int64(40)),
	)
})
