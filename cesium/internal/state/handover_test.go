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
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A key whose samples move to another clock and back", func() {
	var (
		a *appended
		s *state.State
		// parted is the segment of key 6 that the parts hold.
		parted state.Segment
	)
	start := func(h *state.Snapshot, parts ...state.Part) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		cfg.Parts = parts
		cfg.Preload = preloadOf(&s, &parted)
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

	// earlier is the open segment 1 of key 6 on clock 5, with stamps 100 and 110.
	earlier := state.Segment{
		ID: 1, Clock: 5, Version: 1, DataType: 4, Length: 8,
		Pointers: state.NewPointers(pointer(1, 0, 100, 110, 0, 8, 2)),
	}
	// other is a segment of key 6 on clock 7 with one sample at stamp at.
	other := func(at int64) state.Segment {
		return state.Segment{
			ID: 2, Clock: 7, Version: 1, DataType: 4, Length: 4, Sealed: true,
			Pointers: state.NewPointers(pointer(2, 0, at, at, 0, 4, 1)),
		}
	}

	DescribeTable("Should give a writer against a stored clock an open segment only "+
		"when the key stores nothing between, and a writer of the clock always", func(
		ctx SpecContext,
		partedLast telem.TimeStamp,
		held bool,
		stored ...state.Segment,
	) {
		h := head(5, 3)
		parted = other(int64(partedLast))
		ch := state.NewChannel(6, stored...)
		if partedLast != 0 {
			ch.Oldest, ch.Newest, ch.PartedLast = 7, 7, partedLast
		}
		h.Channels = []*state.Channel{ch}
		start(h, state.Part{ID: 7})
		holds := func(ctx context.Context, cfg state.WriterConfig) bool {
			GinkgoHelper()
			w := open(ctx, cfg)
			_, ok := MustSucceed2(w.Held(6))
			Expect(w.Close()).To(Succeed())
			return ok
		}
		clocked := clockWriter(200, false, 5, 6)
		against := clocked
		against.Keys = clocked.Keys[1:]
		Expect(holds(ctx, against)).To(Equal(held))
		Expect(holds(ctx, clocked)).To(BeTrue())
	},
		Entry("nothing after it", telem.TimeStamp(0), true, earlier),
		Entry("a sample after the start", telem.TimeStamp(0), true, earlier,
			other(300)),
		Entry("a sample between", telem.TimeStamp(0), false, earlier, other(150)),
		Entry("a part with earlier samples", telem.TimeStamp(90), true, earlier),
		Entry("a part with a later sample", telem.TimeStamp(300), false, earlier),
	)

	It("Should let a later writer go on with a stretch of its clock after the key "+
		"stored on another clock", func(ctx SpecContext) {
		start(head(5, 3))
		clock := open(ctx, clockWriter(100, false, 5))
		c5, n := MustSucceed(clock.NewSegment(5)), MustSucceed(clock.NewAlignment())
		stamp := commit(1, n, 0, 100, 100, slot(c5, 8))
		Expect(clock.Commit(nil, stamp)).Error().To(Succeed())
		on5 := func(at telem.TimeStamp) state.WriterConfig {
			return state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: at,
			}
		}
		w := open(ctx, on5(100))
		first := MustSucceed(w.NewSegment(6))
		sample := commit(1, n, 0, 100, 100, slot(first, 8))
		Expect(w.Commit(nil, sample)).Error().To(Succeed())
		durable(create(c5, 5, 5), create(first, 6, 5), stamp, sample)
		Expect(w.Close()).To(Succeed())

		between := open(ctx, clockWriter(150, false, 7, 6))
		c7 := MustSucceed(between.NewSegment(7))
		d7 := MustSucceed(between.NewSegment(6))
		m := MustSucceed(between.NewAlignment())
		Expect(between.Commit(
			nil, commit(1, m, 0, 150, 150, slot(c7, 8), slot(d7, 8)),
		)).Error().To(Succeed())
		Expect(between.Close()).To(Succeed())

		Expect(
			clock.Commit(nil, commit(1, n, 1, 200, 200, slot(c5, 16))),
		).Error().To(Succeed())
		later := open(ctx, on5(200))
		next := MustSucceed(later.NewSegment(6))
		Expect(
			later.Commit(nil, commit(1, n, 1, 200, 200, slot(next, 8))),
		).Error().To(Succeed())
		Expect(later.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		ch := s.Channel(6)
		starts := make([]telem.TimeStamp, 3)
		for i := range starts {
			starts[i] = MustBeOK(ch.At(i)).Start
		}
		Expect(starts).To(Equal([]telem.TimeStamp{100, 150, 200}))
	})

	It("Should store on the first clock again after a sealed segment on it and "+
		"samples on another clock", func(ctx SpecContext) {
		start(head(5, 3))
		clock := open(ctx, clockWriter(200, false, 8))
		c8, n := MustSucceed(clock.NewSegment(8)), MustSucceed(clock.NewAlignment())
		Expect(
			clock.Commit(nil, commit(1, n, 0, 200, 200, slot(c8, 8))),
		).Error().To(Succeed())
		between := open(ctx, clockWriter(300, false, 12))
		c12 := MustSucceed(between.NewSegment(12))
		m := MustSucceed(between.NewAlignment())
		Expect(
			between.Commit(nil, commit(3, m, 0, 300, 320, slot(c12, 24))),
		).Error().To(Succeed())
		Expect(between.Close()).To(Succeed())
		w := open(ctx, state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 11, DataType: 4}},
			Clock: 8,
			Start: 200,
		})
		store := func(c *log.Commit) {
			GinkgoHelper()
			c.Slots = []log.Slot{slot(MustSucceed(w.NewSegment(11)), c.Samples*8)}
			Expect(w.Commit(nil, c)).Error().To(Succeed())
		}
		store(commit(1, n, 0, 200, 200))
		MustSucceed(w.Seal(11))
		Expect(w.MoveClock(ctx, 12, 300)).To(Succeed())
		store(commit(3, m, 0, 300, 320))
		Expect(
			clock.Commit(nil, commit(1, n, 1, 400, 400, slot(c8, 16))),
		).Error().To(Succeed())
		Expect(w.MoveClock(ctx, 8, 400)).To(Succeed())
		store(commit(1, n, 1, 400, 400))
		Expect(MustBeOK(s.Channel(11).At(2)).Start).To(Equal(telem.TimeStamp(400)))
		Expect(w.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})
})
