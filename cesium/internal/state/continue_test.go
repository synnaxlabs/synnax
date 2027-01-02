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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Clock continuation", func() {
	var (
		s *state.State
		a *appended
	)

	sample := func(id uint64, clock uint32, at int64) state.Segment {
		return state.Segment{
			ID: id, Clock: clock, Version: 1, DataType: 4, Length: 4,
			Pointers: state.NewPointers(pointer(uint32(id), 0, at, at, 0, 4, 1)),
		}
	}
	BeforeEach(func() {
		h := head(100, 100)
		latest, older := sample(4, 40, 40), sample(5, 35, 35)
		latest.Sealed, older.Sealed = true, true
		h.Channels = []*state.Channel{
			state.NewChannel(1, sample(1, 10, 20)),
			state.NewChannel(2, sample(2, 20, 30)),
			state.NewChannel(3, sample(3, 20, 30)),
			state.NewChannel(4, latest, older, sample(6, 20, 30), sample(7, 10, 20)),
			state.NewChannel(5, sample(8, 30, 30)),
			state.NewChannel(6, sample(9, 90, 10)),
			state.NewChannel(7, sample(11, 10, 20)),
			state.NewChannel(8, sample(12, 20, 30)),
			state.NewChannel(9, sample(13, 35, 15)),
			state.NewChannel(10, sample(10, 10, 20)),
			state.NewChannel(14, sample(14, 20, 30)),
			state.NewChannel(15, sample(15, 20, 30)),
			state.NewChannel(20, sample(20, 20, 30)),
			state.NewChannel(30, sample(30, 30, 30)),
			state.NewChannel(35, sample(34, 35, 15), sample(35, 35, 35)),
			state.NewChannel(40, sample(40, 40, 40)),
		}
		a = &appended{}
		s = MustSucceed(state.Open(config(a), h))
		a.s = s
		run(s)
	})

	writer := func(clock uint32, start telem.TimeStamp) state.WriterConfig {
		return state.WriterConfig{
			Clock: clock, Start: start,
			Keys: []state.WriterKey{{Key: clock, DataType: 4}},
		}
	}

	pick := func(ctx context.Context, keys ...uint32) uint32 {
		GinkgoHelper()
		return MustSucceed(s.PickClocks(ctx, [][]uint32{keys}, nil, nil, 60, false))[0]
	}
	open := func(ctx context.Context, cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		w := MustSucceed(s.OpenWriter(ctx, cfg))
		DeferCleanup(w.Close)
		return w
	}
	durable := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		Expect(MustSucceed(s.Snapshot()).Sequence).To(Equal(a.last()))
	}

	DescribeTable(
		"Choosing clocks",
		func(
			ctx SpecContext,
			groups [][]uint32,
			taken []uint32,
			start int,
			want []uint32,
		) {
			Expect(
				MustSucceed(
					s.PickClocks(
						ctx,
						groups,
						taken,
						nil,
						telem.TimeStamp(start),
						false,
					),
				),
			).To(Equal(want))
		},
		Entry(
			"Should give the larger vote the first choice",
			[][]uint32{{1, 2}, {3, 8}},
			nil,
			60,
			[]uint32{10, 20},
		),
		Entry("Should break a group tie by position", [][]uint32{{2}, {3, 7}},
			nil, 60, []uint32{20, 10}),
		Entry(
			"Should rank the remaining offers again",
			[][]uint32{{1}, {2, 3, 7}, {8, 14, 15}},
			nil,
			60,
			[]uint32{10, 0, 20},
		),
		Entry("Should count more keys before a later stamp", [][]uint32{{1, 7, 2}},
			nil, 60, []uint32{10}),
		Entry("Should prefer the latest clock stamp", [][]uint32{{2, 1}},
			nil, 60, []uint32{20}),
		Entry("Should compare clock stamps even when the key stopped earlier",
			[][]uint32{{9, 2}}, nil, 60, []uint32{35}),
		Entry("Should reject a later clock even when its key stopped earlier",
			[][]uint32{{9}}, nil, 31, []uint32{0}),
		Entry("Should prefer the lower clock on a stamp tie", [][]uint32{{5, 2}},
			nil, 60, []uint32{20}),
		Entry("Should use the newest sample despite later backfills", [][]uint32{{4}},
			nil, 60, []uint32{40}),
		Entry("Should skip both a skipped directory and an explicit clock",
			[][]uint32{{2, 3, 1, 5}}, []uint32{20, 30}, 60, []uint32{10}),
		Entry("Should drop a skipped clock without substituting", [][]uint32{{4}},
			[]uint32{40}, 60, []uint32{0}),
		Entry("Should drop a key of its own group", [][]uint32{{1, 10, 2}},
			nil, 60, []uint32{20}),
		Entry("Should drop a clock at the start", [][]uint32{{1, 2}},
			nil, 30, []uint32{10}),
		Entry("Should drop clocks past the start", [][]uint32{{1, 2}},
			nil, 19, []uint32{0}),
		Entry(
			"Should need leases for missing segments or clocks",
			[][]uint32{{99}, {6}},
			nil,
			60,
			[]uint32{0, 0},
		),
	)

	It("Should substitute the newest open segment whose clock is free", func(
		ctx SpecContext,
	) {
		open(ctx, writer(40, 45))
		Expect(pick(ctx, 4)).To(Equal(uint32(20)))
		open(ctx, writer(20, 45))
		Expect(pick(ctx, 4)).To(Equal(uint32(10)))
		open(ctx, writer(10, 45))
		Expect(pick(ctx, 4)).To(BeZero())
	})

	It("Should ignore a pin with no underlying clock segments", func(ctx SpecContext) {
		open(ctx, state.WriterConfig{Clock: 90, Start: 40})
		Expect(pick(ctx, 6)).To(BeZero())
	})

	It("Should distinguish an empty segment from a key without segments", func() {
		ch := state.NewChannel(1)
		_, ok := ch.NewestClock()
		Expect(ok).To(BeFalse())
		ch = state.NewChannel(1, state.Segment{ID: 1, Clock: 20},
			state.Segment{ID: 2, Clock: 10})
		clock := MustBeOK(ch.NewestClock())
		Expect(clock).To(Equal(uint32(10)))
	})

	It("Should allow a clock pinned for its stored stamps", func(ctx SpecContext) {
		open(ctx, state.WriterConfig{Clock: 10, Start: 40})
		cfg := writer(pick(ctx, 1), 60)
		Expect(cfg.Clock).To(Equal(uint32(10)))
		cfg.Continuing = true
		open(ctx, cfg)
	})

	It("Should check data before a lease without taking a claim", func(
		ctx SpecContext,
	) {
		cfg := writer(1, 20)
		cfg.Clock = 0
		Expect(s.CheckOpen(ctx, cfg)).To(conflict())
		cfg.Start = 60
		Expect(s.CheckOpen(ctx, cfg)).To(Succeed())
		cfg.Clock = 10
		cfg.Keys = append(cfg.Keys, state.WriterKey{Key: 10, DataType: 4})
		cfg.Continuing = true
		Expect(s.CheckOpen(ctx, cfg)).To(Succeed())
		w := open(ctx, cfg)
		seg, ok := MustSucceed2(w.Held(1))
		Expect(ok).To(BeTrue())
		Expect(seg.ID).To(Equal(uint64(1)))
	})

	It("Should repick when a bounded writer claims another range", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1, 2), 60)
		cfg.Continuing = true
		Expect(s.CheckOpen(ctx, cfg)).To(Succeed())
		other := writer(20, 40)
		other.Bounded = true
		open(ctx, other)
		Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(state.ErrClockTaken))
		Expect(pick(ctx, 1, 2)).To(Equal(uint32(10)))
		cfg.Continuing = false
		open(ctx, cfg)
	})

	It("Should keep a live writer from inheriting a stale clock", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Continuing, cfg.Inheriting = true, true
		open(ctx, writer(10, 40))
		Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(state.ErrClockTaken))
	})

	It("Should admit an idle key even when the open time reaches stored data", func(
		ctx SpecContext,
	) {
		cfg := writer(10, 30)
		cfg.Keys = append(
			cfg.Keys,
			state.WriterKey{Key: 1, DataType: 4},
			state.WriterKey{Key: 2, DataType: 4},
		)
		cfg.Continuing = true
		Expect(s.CheckOpen(ctx, cfg)).To(conflict())
		cfg.Idle = true
		Expect(s.CheckOpen(ctx, cfg)).To(Succeed())
		w := open(ctx, cfg)
		_, held := MustSucceed2(w.Held(2))
		Expect(held).To(BeFalse())
		Expect(w.ClaimFrom(ctx, 60)).To(Succeed())
	})

	DescribeTable("Choosing clocks for an idle writer",
		func(ctx SpecContext, groups [][]uint32, want []uint32) {
			Expect(MustSucceed(s.PickClocks(ctx, groups, nil, nil, 60, true))).
				To(Equal(want))
		},
		Entry("Should continue a clock whose last stamp is of a key of the group",
			[][]uint32{{1}}, []uint32{10}),
		Entry("Should not continue a clock whose last stamp is of no key of the group",
			[][]uint32{{9}}, []uint32{0}),
		Entry("Should fall back to a clock whose last stamp is of a key of the group",
			[][]uint32{{9, 2}}, []uint32{20}),
	)

	It("Should refuse an idle open whose clock gained a later stamp of another key",
		func(ctx SpecContext) {
			cfg := writer(pick(ctx, 1), 60)
			cfg.Keys = append(cfg.Keys, state.WriterKey{Key: 1, DataType: 4})
			cfg.Continuing, cfg.Idle = true, true
			w := MustSucceed(s.OpenWriter(ctx, writer(10, 40)))
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 50, 50, slot(10, 8))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			durable(c)
			Expect(w.Close()).To(Succeed())
			Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(state.ErrClockTaken))
			cfg.Idle = false
			open(ctx, cfg)
		})

	It("Should abandon a queued pick and preflight when the caller cancels", func(
		ctx SpecContext,
	) {
		waiting := MustSucceed(state.Open(config(&appended{}), head(10, 10)))
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		Expect(
			waiting.PickClocks(canceled, [][]uint32{{1}}, nil, nil, 60, false),
		).Error().
			To(MatchError(context.Canceled))
		Expect(waiting.CheckOpen(canceled, writer(1, 60))).
			To(MatchError(context.Canceled))
		run(waiting)
		w := MustSucceed(waiting.OpenWriter(ctx, writer(1, 60)))
		Expect(w.Close()).To(Succeed())
	})

	It("Should hold an idle clock but no time until the first write", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Keys = append(cfg.Keys, state.WriterKey{Key: 1, DataType: 4})
		cfg.Continuing, cfg.Idle = true, true
		w := open(ctx, cfg)
		Expect(pick(ctx, 1)).To(BeZero())
		release := func() {
			GinkgoHelper()
			d := MustSucceed(beginDelete(s, []uint32{10}, s.Drops(), 50, 80))
			Expect(d.Release()).To(Succeed())
		}
		release()
		Expect(w.ClaimFrom(ctx, 90)).To(Succeed())
		release()
		expectClaimFrom(ctx, s, 10, 90)
	})

	It("Should repick after an intervening clock commit even at idle open", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Idle, cfg.Continuing = true, true
		w := MustSucceed(s.OpenWriter(ctx, writer(10, 40)))
		n := MustSucceed(w.NewAlignment())
		c := commit(1, n, 0, 70, 70, slot(10, 8))
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		durable(c)
		Expect(w.Close()).To(Succeed())
		Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(state.ErrClockTaken))
		Expect(pick(ctx, 1)).To(BeZero())
	})

	It("Should give a selected clock to only one concurrent open", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Keys = append(cfg.Keys, state.WriterKey{Key: 1, DataType: 4})
		cfg.Continuing, cfg.Idle, cfg.Bounded = true, true, true
		type result struct {
			w   *state.Writer
			err error
		}
		done := make(chan result, 2)
		for range 2 {
			go func() {
				w, err := s.OpenWriter(ctx, cfg)
				done <- result{w, err}
			}()
		}
		var first, second result
		Eventually(done).Should(Receive(&first))
		Eventually(done).Should(Receive(&second))
		if first.err != nil {
			first, second = second, first
		}
		Expect(first.err).ToNot(HaveOccurred())
		Expect(second.err).To(MatchError(state.ErrClockTaken))
		Expect(first.w.Close()).To(Succeed())
		Expect(pick(ctx, 1)).To(Equal(cfg.Clock))
	})

	It("Should repick after the selected clock is dropped and recreated", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 5), 60)
		cfg.Continuing = true
		durable(&log.Drop{Key: 5}, &log.Drop{Key: 30}, create(31, 30, 30))
		Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(state.ErrClockTaken))
		cfg.Drops = s.Drops()
		Expect(s.CheckOpen(ctx, cfg)).To(Succeed())
	})

	It("Should repick on a clock delete intent", func(ctx SpecContext) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Continuing = true
		durable(&log.Intent{Key: 10})
		Expect(s.CheckOpen(ctx, cfg)).To(MatchError(state.ErrClockTaken))
		Expect(pick(ctx, 1)).To(BeZero())
	})

	It("Should report a dropped data key without retrying its clock", func(
		ctx SpecContext,
	) {
		cfg := writer(pick(ctx, 1), 60)
		cfg.Continuing = true
		cfg.Keys = append(cfg.Keys, state.WriterKey{Key: 1, DataType: 4})
		durable(&log.Drop{Key: 1})
		Expect(s.OpenWriter(ctx, cfg)).Error().To(MatchError(channel.ErrNotFound))
	})
})
