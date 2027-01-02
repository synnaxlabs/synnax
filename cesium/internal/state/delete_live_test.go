// Copyright 2027 Synnax Labs, Inc.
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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("A delete while a writer records", func() {
	var (
		a *appended
		s *state.State
		// w records clock 5 and keys 6, 7, and 8 from 100, in segments c5, c6, and c7
		// and stretch n. Key 6 has a sample at each stamp from 100 to 130, of which the
		// one at 130 is not durable. Key 7 has one at 100 only, and key 8 has none.
		w          *state.Writer
		c5, c6, c7 uint64
		n          uint32
		// late is the commit of the samples at 130.
		late *log.Commit
	)
	start := func(h *state.Snapshot, opts ...func(*state.Config)) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		for _, opt := range opts {
			opt(&cfg)
		}
		s = MustSucceed(state.Open(cfg, h))
		a.s, a.seq = s, h.Sequence
		run(s)
	}
	durable := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		Expect(s.Err()).To(Succeed())
	}
	open := func(ctx context.Context, cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(ctx, cfg))
	}
	// against returns the config of a writer of key 9 that times its samples by the
	// stored stamps of clock 5 from start.
	against := func(start telem.TimeStamp) state.WriterConfig {
		return state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 9, DataType: 4}},
			Clock: 5,
			Start: start,
		}
	}
	record := func(ctx context.Context, h *state.Snapshot) {
		GinkgoHelper()
		start(h)
		w = open(ctx, clockWriter(100, false, 5, 6, 7, 8))
		c5, c6 = MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
		c7 = MustSucceed(w.NewSegment(7))
		n = MustSucceed(w.NewAlignment())
		first := commit(1, n, 0, 100, 100, slot(c5, 8), slot(c6, 4), slot(c7, 4))
		Expect(w.Commit(nil, first)).Error().To(Succeed())
		next := commit(2, n, 1, 110, 120, slot(c5, 24), slot(c6, 12))
		Expect(w.Commit(nil, next)).Error().To(Succeed())
		durable(create(c5, 5, 5), create(c6, 6, 5), create(c7, 7, 5), first, next)
		late = commit(1, n, 3, 130, 130, slot(c5, 32), slot(c6, 16))
		Expect(w.Commit(nil, late)).Error().To(Succeed())
	}
	all := telem.TimeRange{Start: 0, End: 1000}

	Describe("Of one key", func() {
		BeforeEach(func(ctx SpecContext) { record(ctx, head(20, 10)) })

		DescribeTable("Should take what is durable up to the newest such sample",
			func(tr telem.TimeRange, end int64) {
				expectEnd(s, 6, tr, telem.TimeStamp(end))
			},
			Entry("for all time", all, int64(120)),
			Entry("for the oldest samples",
				telem.TimeRange{Start: 0, End: 105}, int64(105)),
			Entry("for samples in the middle",
				telem.TimeRange{Start: 105, End: 115}, int64(115)),
			Entry("for a range that ends just after the newest durable sample",
				telem.TimeRange{Start: 0, End: 121}, int64(120)),
			Entry("for a range that ends at the first sample that is not durable",
				telem.TimeRange{Start: 0, End: 130}, int64(120)),
			Entry("for a range that starts at the newest durable sample",
				telem.TimeRange{Start: 120, End: 1000}, int64(120)),
			Entry("for a range with no durable sample",
				telem.TimeRange{Start: 125, End: 1000}, int64(125)),
			Entry("for a range before the writer",
				telem.TimeRange{Start: 0, End: 100}, int64(100)),
			Entry("for a range after the samples of the writer",
				telem.TimeRange{Start: 131, End: 1000}, int64(1000)),
		)

		It("Should keep the kept sample and the ones after it when the delete is "+
			"durable", func() {
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 1000))
			cut := &log.Cut{
				Segment:   c6,
				Offset:    8,
				Alignment: uint64(telem.NewAlignment(n, 2)),
				Stamp:     120,
			}
			Expect(d.Log([]*log.Tombstone{{Key: 6, Start: 0, End: 120, Right: cut}})).
				To(Succeed())
			durable(late)
			left := segments(MustSucceed(s.Snapshot()).Channels[1])
			Expect(left).To(HaveLen(1))
			Expect(pointerList(left[0].Pointers)).
				To(Equal([]state.Pointer{pointer(n, 2, 120, 130, 8, 8, 2)}))
		})

		It("Should let the writer commit after the range while the delete is in "+
			"flight, and end the range where it began", func() {
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, 1000))
			more := commit(1, n, 4, 140, 140, slot(c5, 40), slot(c6, 20))
			Expect(w.Commit(nil, more)).Error().To(Succeed())
			durable(late, more)
			Expect(endOf(d, 6)).To(Equal(telem.TimeStamp(120)))
			Expect(d.Release()).To(Succeed())
			expectEnd(s, 6, all, 140)
		})

		It("Should keep the newest durable sample of the writer before, after a move "+
			"to a writer with no commit", func(ctx SpecContext) {
			cfg := clockWriter(131, false, 5, 6)
			cfg.Inheriting = true
			next := open(ctx, cfg)
			Expect(w.MoveTo(ctx, next, []uint32{5, 6})).To(BeTrue())
			expectEnd(s, 6, all, 120)
			durable(late)
			expectEnd(s, 6, all, 130)
		})

		It("Should keep the newest sample of a writer that took over an open segment "+
			"and has not committed", func(ctx SpecContext) {
			durable(late)
			Expect(w.Close()).To(Succeed())
			expectEnd(s, 6, all, all.End)
			w = open(ctx, clockWriter(200, false, 5, 6))
			expectEnd(s, 6, all, 130)
		})

		It("Should keep only the newest sample after a move to a writer whose stretch "+
			"began before the samples", func(ctx SpecContext) {
			durable(late)
			cfg := clockWriter(50, false, 9, 6)
			cfg.Inheriting = true
			next := open(ctx, cfg)
			Expect(w.MoveTo(ctx, next, []uint32{6})).To(BeTrue())
			c9, m := MustSucceed(next.NewSegment(9)), MustSucceed(next.NewAlignment())
			Expect(next.Commit(nil, commit(1, m, 0, 50, 50, slot(c9, 8)))).Error().
				To(Succeed())
			expectEnd(s, 6, all, 130)
		})

		It("Should take all samples of a key that an idle writer lists", func(
			ctx SpecContext,
		) {
			durable(late)
			Expect(w.Close()).To(Succeed())
			cfg := clockWriter(200, false, 5, 6)
			cfg.Idle = true
			open(ctx, cfg)
			expectEnd(s, 6, all, all.End)
		})

		It("Should delete the other keys when one has no durable sample to give",
			func() {
				d := MustSucceed(beginDelete(
					s,
					[]uint32{8, 7, 6}, s.Drops(), 0, 1000,
				))
				Expect(d.Ends).To(HaveExactElements(HaveField("Key", uint32(6))))
				Expect(endOf(d, 7)).To(Equal(telem.TimeStamp(100)))
				Expect(d.Release()).To(Succeed())
			})

		It("Should claim nothing of a key with nothing to give", func() {
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 125, 1000))
			Expect(d.Ends).To(BeEmpty())
			back := commit(1, n, 4, 140, 140, slot(c5, 40), slot(c6, 20))
			Expect(w.Commit(nil, back)).Error().To(Succeed())
			Expect(d.Release()).To(Succeed())
		})
	})

	Describe("With newer data on the key", func() {
		BeforeEach(func(ctx SpecContext) {
			h := head(20, 10)
			h.Channels = []*state.Channel{
				state.NewChannel(6, state.Segment{
					ID: 1, Clock: 9, Version: 1, DataType: 4, Length: 8, Sealed: true,
					Pointers: state.NewPointers(pointer(1, 0, 500, 510, 0, 8, 2)),
				}),
				state.NewChannel(9, state.Segment{
					ID: 2, Clock: 9, Version: 1, DataType: 7, Length: 16, Sealed: true,
					Pointers: state.NewPointers(pointer(1, 0, 500, 510, 0, 16, 2)),
				}),
			}
			record(ctx, h)
		})

		It("Should refuse a range that covers both, and claim nothing", func() {
			Expect(beginDelete(s, []uint32{7, 6}, s.Drops(), 0, 1000)).Error().To(
				SatisfyAll(
					MatchError(validate.ErrValidation),
					Not(MatchError(claim.ErrHeld)),
					MatchError(ContainSubstring("channel <6>")),
					MatchError(ContainSubstring(
						"while a writer records the channel, because the channel "+
							"also holds newer data from "+
							telem.TimeStamp(500).String(),
					)),
				),
			)
			expectEnd(s, 7, all, 100)
		})

		Describe("After a move of the key to a writer that goes on before that data",
			func() {
				var (
					next *state.Writer
					c9   uint64
					m    uint32
				)
				BeforeEach(func(ctx SpecContext) {
					cfg := clockWriter(50, false, 9, 6)
					cfg.Inheriting = true
					next = open(ctx, cfg)
					c9 = MustSucceed(next.NewSegment(9))
					m = MustSucceed(next.NewAlignment())
					first := commit(1, m, 0, 50, 50, slot(c9, 8))
					Expect(next.Commit(nil, first)).Error().To(Succeed())
					Expect(w.MoveTo(ctx, next, []uint32{6})).To(BeTrue())
					durable(late, create(c9, 9, 9), first)
				})

				It("Should refuse the range, and keep the newest sample of the writer",
					func() {
						moved := MustSucceed(next.NewSegment(6))
						on := commit(2, m, 1, 140, 150, slot(c9, 24), slot(moved, 8))
						Expect(next.Commit(nil, on)).Error().To(Succeed())
						durable(create(moved, 6, 9), on)
						Expect(beginDelete(s, []uint32{6}, s.Drops(), 0, 1000)).Error().
							To(MatchError(ContainSubstring(
								"the channel also holds newer data",
							)))
						expectEnd(s, 6, telem.TimeRange{Start: 0, End: 500}, 150)
					})

				It(
					"Should keep the stamps that samples a commit withheld can still need",
					func() {
						on := commit(2, m, 1, 140, 150, slot(c9, 24))
						Expect(next.Commit([]uint32{6}, on)).Error().To(Succeed())
						durable(on)
						expectEnd(s, 9, telem.TimeRange{Start: 0, End: 500}, 50)
					},
				)
			})

		DescribeTable("Should take a range that covers one of them",
			func(tr telem.TimeRange, end int64) {
				expectEnd(s, 6, tr, telem.TimeStamp(end))
			},
			Entry("up to the newer data",
				telem.TimeRange{Start: 0, End: 500}, int64(120)),
			Entry("from the newer data on",
				telem.TimeRange{Start: 500, End: 1000}, int64(1000)),
			Entry("up to a part of the newer data",
				telem.TimeRange{Start: 200, End: 505}, int64(505)),
			Entry("inside the samples of the writer",
				telem.TimeRange{Start: 0, End: 115}, int64(115)),
		)
	})

	Describe("Of a clock", func() {
		BeforeEach(func(ctx SpecContext) { record(ctx, head(20, 10)) })

		ends := func(keys ...uint32) map[uint32]telem.TimeStamp {
			GinkgoHelper()
			d := MustSucceed(beginDelete(s, keys, s.Drops(), 0, 1000))
			out := make(map[uint32]telem.TimeStamp, len(keys))
			for _, key := range keys {
				out[key] = endOf(d, key)
			}
			Expect(d.Release()).To(Succeed())
			return out
		}

		It("Should keep the stamp of each sample that a slower key keeps", func() {
			durable(late)
			Expect(ends(5, 6, 7)).To(Equal(map[uint32]telem.TimeStamp{
				5: 100, 6: 130, 7: 100,
			}))
			Expect(ends(5, 6)).To(Equal(map[uint32]telem.TimeStamp{5: 130, 6: 130}))
		})

		It("Should free the stamps between the samples that the keys keep", func() {
			d := MustSucceed(beginDelete(s, []uint32{6, 7}, s.Drops(), 0, 1000, 5))
			Expect(d.Free).To(HaveExactElements(SatisfyAll(
				HaveField("TimeRange.Start", telem.TimeStamp(101)),
				HaveField("TimeRange.End", telem.TimeStamp(120)),
			)))
			Expect(d.Release()).To(Succeed())
		})

		It("Should keep the stamps that samples a commit withheld can still need",
			func() {
				durable(late)
				held := commit(1, n, 4, 140, 140, slot(c5, 40), slot(c6, 20))
				Expect(w.Commit([]uint32{7}, held)).Error().To(Succeed())
				more := commit(1, n, 5, 150, 150, slot(c5, 48), slot(c6, 24))
				Expect(w.Commit([]uint32{7}, more)).Error().To(Succeed())
				durable(held, more)
				Expect(ends(5, 6)).To(Equal(map[uint32]telem.TimeStamp{
					5: 101, 6: 150,
				}))
				Expect(w.Commit(nil, commit(1, n, 4, 140, 140, slot(c7, 8)))).Error().
					To(Succeed())
				Expect(ends(5, 6)).To(Equal(map[uint32]telem.TimeStamp{
					5: 150, 6: 150,
				}))
			})

		It("Should keep them when the writer went back in time before the commit",
			func(ctx SpecContext) {
				Expect(w.ClaimFrom(ctx, 50)).To(Succeed())
				back := commit(
					2,
					MustSucceed(w.NewAlignment()),
					0,
					50,
					60,
					slot(c5, 48),
					slot(c6, 24),
				)
				Expect(w.Commit([]uint32{7}, back)).Error().To(Succeed())
				durable(late, back)
				d := MustSucceed(beginDelete(s, []uint32{5, 6}, s.Drops(), 0, 100))
				Expect(endOf(d, 6)).To(Equal(telem.TimeStamp(60)))
				Expect(endOf(d, 5)).To(Equal(telem.TimeStamp(50)))
				Expect(d.Release()).To(Succeed())
			})

		It("Should keep the stamps from the start of a writer against them on", func(
			ctx SpecContext,
		) {
			durable(late)
			open(ctx, against(110))
			Expect(ends(5, 6)).To(Equal(map[uint32]telem.TimeStamp{5: 110, 6: 130}))
		})
	})

	Describe("A commit that reaches the delete", func() {
		BeforeEach(func(ctx SpecContext) { record(ctx, head(20, 10)) })

		// waits runs call beside a delete of key from start to end, and expects it to
		// return nil only after the delete ends.
		waits := func(key uint32, start, end telem.TimeStamp, call func() error) {
			GinkgoHelper()
			d := MustSucceed(beginDelete(s, []uint32{key}, s.Drops(), start, end))
			Expect(endOf(d, key)).To(Equal(end))
			ended := make(chan error, 1)
			go func() { ended <- call() }()
			Consistently(ended, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(ended).Should(Receive(BeNil()))
		}

		It("Should wait for the delete when the writer goes back in time", func() {
			m := MustSucceed(w.NewAlignment())
			back := commit(1, m, 0, 50, 50, slot(c5, 40), slot(c6, 20))
			waits(6, 0, 105, func() error {
				_, err := w.Commit(nil, back)
				return err
			})
		})

		It("Should wait for the delete in a bounded writer", func(ctx SpecContext) {
			b := open(ctx, clockWriter(200, true, 9))
			id, m := MustSucceed(b.NewSegment(9)), MustSucceed(b.NewAlignment())
			c := commit(2, m, 0, 200, 210, slot(id, 16))
			waits(9, 205, 300, func() error {
				_, err := b.Commit(nil, c)
				return err
			})
		})
	})

	It("Should keep the newest sample when a part of the log head holds it", func(
		ctx SpecContext,
	) {
		var parted state.Segment
		h := head(20, 10)
		parted = state.Segment{
			ID: 1, Clock: 5, Version: 1, DataType: 4, Length: 12, Sealed: true,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		ch := state.NewChannel(6)
		ch.Oldest, ch.Newest, ch.PartedLast = 7, 7, 30
		h.Channels = []*state.Channel{ch}
		start(h, func(cfg *state.Config) {
			cfg.Parts = []state.Part{{ID: 7}}
			cfg.Preload = preloadOf(&s, &parted)
		})
		expectEnd(s, 6, all, all.End)
		open(ctx, clockWriter(100, false, 5, 6))
		expectEnd(s, 6, all, 30)
	})

	It("Should keep the stamp of the newest sample of a slower key that a part of the "+
		"log head holds", func(ctx SpecContext) {
		h := head(20, 10)
		parted := state.Segment{
			ID: 1, Clock: 5, Version: 1, DataType: 4, Length: 12, Sealed: true, Part: 7,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}
		slow := state.NewChannel(6)
		slow.Oldest, slow.Newest, slow.PartedLast = 7, 7, 30
		h.Channels = []*state.Channel{
			state.NewChannel(5, state.Segment{
				ID: 2, Clock: 5, Version: 1, DataType: 4, Length: 48, Sealed: true,
				Pointers: state.NewPointers(pointer(1, 0, 10, 60, 0, 48, 6)),
			}),
			slow,
		}
		start(h, func(cfg *state.Config) {
			cfg.Parts = []state.Part{{ID: 7}}
			load := preloadOf(&s, &parted)
			cfg.Preload = func(
				pre []state.Preload,
				needs state.Needs,
			) ([]state.Preload, error) {
				pre, err := load(pre, needs)
				for i := range pre {
					if pre[i].Key == 5 {
						pre[i].Users = []state.User{{Key: 6, Segment: parted}}
					}
				}
				return pre, err
			}
		})
		open(ctx, clockWriter(100, false, 5, 6))
		d := MustSucceed(beginDelete(s, []uint32{5, 6}, s.Drops(), 0, 1000))
		Expect(endOf(d, 6)).To(Equal(telem.TimeStamp(30)))
		Expect(endOf(d, 5)).To(Equal(telem.TimeStamp(30)))
		Expect(d.Release()).To(Succeed())
	})

	It("Should keep the stamps of the samples that a clock keeps on a clock of its own",
		func(ctx SpecContext) {
			// Key 6 is on clock 5 up to 30. Key 5 then moved to clock 9, and key 6 to
			// clock 8.
			sealed := func(id uint64, clock uint32, p state.Pointer) state.Segment {
				return state.Segment{
					ID: id, Clock: clock, Version: 1, DataType: 4, Length: 24,
					Sealed: true, Pointers: state.NewPointers(p),
				}
			}
			old := pointer(1, 0, 10, 30, 0, 24, 3)
			moved := pointer(2, 0, 40, 60, 0, 24, 3)
			h := head(20, 10)
			h.Channels = []*state.Channel{
				state.NewChannel(5, sealed(1, 5, old), sealed(2, 9, moved)),
				state.NewChannel(6, sealed(3, 5, old)),
				state.NewChannel(9, sealed(4, 9, moved)),
			}
			start(h)
			open(ctx, clockWriter(100, false, 8, 6))
			d := MustSucceed(beginDelete(s, []uint32{9, 5, 6}, s.Drops(), 0, 1000))
			Expect(endOf(d, 6)).To(Equal(telem.TimeStamp(30)))
			Expect(endOf(d, 5)).To(Equal(telem.TimeStamp(30)))
			Expect(endOf(d, 9)).To(Equal(telem.TimeStamp(40)))
			Expect(d.Release()).To(Succeed())
		})
})
