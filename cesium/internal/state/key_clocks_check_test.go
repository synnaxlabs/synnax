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

const ckClocksKey uint32 = 50

var ckClocksType = uint8(telem.CodeOf(telem.Float64T))

// ckClocksSegment returns a sealed segment of ckClocksKey on clock, with one pointer of
// ten samples from first.
func ckClocksSegment(id uint64, clock uint32, first telem.TimeStamp) state.Segment {
	return state.Segment{
		ID:       id,
		Clock:    clock,
		Version:  1,
		DataType: ckClocksType,
		Sealed:   true,
		Length:   80,
		Pointers: state.NewPointers(state.Pointer{
			First:     first,
			Last:      first + 9,
			Alignment: telem.NewAlignment(uint32(id), 0),
			Length:    80,
			Samples:   10,
		}),
	}
}

// ckClocksOpen opens and runs a state whose head holds ckClocksKey with a segment of
// clock 9, one of clock 4, and another of clock 9, and then more.
func ckClocksOpen(more ...state.Segment) *state.State {
	GinkgoHelper()
	h := head(1000, 1000)
	h.Sequence = 1
	h.Channels = []*state.Channel{state.NewChannel(ckClocksKey, append([]state.Segment{
		ckClocksSegment(1, 9, 100),
		ckClocksSegment(2, 4, 200),
		ckClocksSegment(3, 9, 300),
	}, more...)...)}
	a := &appended{}
	cfg := config(a)
	cfg.Executor = func(f func()) { f() }
	// A take back gives out a dead segment, which a state with no OnDead drops.
	cfg.OnDead = nil
	a.s, a.seq = MustSucceed(state.Open(cfg, h)), h.Sequence
	DeferCleanup(func() {
		for _, records := range a.all() {
			Expect(records).To(HaveEach(BeAssignableToTypeOf(&log.Reserve{})))
		}
	})
	run(a.s)
	return a.s
}

// ckClocksWriter opens a writer of ckClocksKey on clock, whose claim starts at start,
// and gives it a new segment.
func ckClocksWriter(
	ctx context.Context,
	s *state.State,
	clock uint32,
	start telem.TimeStamp,
) *state.Writer {
	GinkgoHelper()
	w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
		Keys:    []state.WriterKey{{Key: ckClocksKey, DataType: ckClocksType}},
		Clock:   clock,
		Start:   start,
		Bounded: true,
	}))
	DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
	MustSucceed(w.NewSegment(ckClocksKey))
	return w
}

var _ = Describe("Clocks of a key", func() {
	It("Should name each clock of the segments once, in rising order", func() {
		segs := []state.Segment{
			ckClocksSegment(1, 9, 100),
			ckClocksSegment(2, 4, 200),
			ckClocksSegment(3, 9, 300),
		}
		Expect(state.NewChannel(ckClocksKey, segs...).Clocks()).
			To(Equal([]uint32{4, 9}))
		Expect(state.NewChannel(ckClocksKey).Clocks()).To(BeEmpty())
		s := ckClocksOpen()
		Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
		snap := MustSucceed(s.Snapshot())
		Expect(snap.Channels).To(HaveLen(1))
		Expect(snap.Channels[0].Clocks()).To(Equal([]uint32{4, 9}))
	})

	It(
		"Should add the clock of a new segment and leave a held Channel as it was",
		func(ctx SpecContext) {
			s := ckClocksOpen()
			held := s.Channel(ckClocksKey)
			ckClocksWriter(ctx, s, 6, 1000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 6, 9}))
			Expect(held.Clocks()).To(Equal([]uint32{4, 9}))
			held = s.Channel(ckClocksKey)
			ckClocksWriter(ctx, s, 2, 2000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{2, 4, 6, 9}))
			Expect(held.Clocks()).To(Equal([]uint32{4, 6, 9}))
			ckClocksWriter(ctx, s, 9, 3000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{2, 4, 6, 9}))
		},
	)

	It(
		"Should drop the clock of a taken back segment that no other segment names",
		func(ctx SpecContext) {
			s := ckClocksOpen()
			w := ckClocksWriter(ctx, s, 6, 1000)
			held := s.Channel(ckClocksKey)
			Expect(held.Clocks()).To(Equal([]uint32{4, 6, 9}))
			MustSucceed2(w.TakeBack())
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
			Expect(held.Clocks()).To(Equal([]uint32{4, 6, 9}))
		},
	)

	It(
		"Should keep the clock of a taken back segment that another segment names",
		func(ctx SpecContext) {
			s := ckClocksOpen()
			w := ckClocksWriter(ctx, s, 4, 1000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
			MustSucceed2(w.TakeBack())
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
		},
	)

	It(
		"Should leave a held Channel as it was when a clock joins after a removal",
		func(ctx SpecContext) {
			s := ckClocksOpen()
			w := ckClocksWriter(ctx, s, 6, 1000)
			MustSucceed2(w.TakeBack())
			held := s.Channel(ckClocksKey)
			Expect(held.Clocks()).To(Equal([]uint32{4, 9}))
			ckClocksWriter(ctx, s, 2, 2000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{2, 4, 9}))
			Expect(held.Clocks()).To(Equal([]uint32{4, 9}))
			held = s.Channel(ckClocksKey)
			ckClocksWriter(ctx, s, 5, 3000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{2, 4, 5, 9}))
			Expect(held.Clocks()).To(Equal([]uint32{2, 4, 9}))
		},
	)
})

var _ = Describe("Variable types of a key", func() {
	text := func(id uint64, first telem.TimeStamp) state.Segment {
		seg := ckClocksSegment(id, 9, first)
		seg.DataType = uint8(telem.CodeOf(telem.StringT))
		return seg
	}

	DescribeTable("Should report a segment of a variable type beside any other",
		func(expected bool, segs ...state.Segment) {
			Expect(
				state.NewChannel(ckClocksKey, segs...).Variable(),
			).To(Equal(expected))
		},
		Entry("no segment", false),
		Entry("a fixed type", false, ckClocksSegment(1, 9, 100)),
		Entry("a variable type", true, text(1, 100)),
		Entry("a variable type, then a fixed one", true,
			text(1, 100), ckClocksSegment(2, 9, 200)),
		Entry("a fixed type, then a variable one", true,
			ckClocksSegment(1, 9, 100), text(2, 200)),
	)

	It("Should report a variable type that the state opens with", func() {
		s := ckClocksOpen(text(4, 400))
		Expect(s.Channel(ckClocksKey).Variable()).To(BeTrue())
	})

	It("Should follow the segments of a writer of a variable type", func(
		ctx SpecContext,
	) {
		s := ckClocksOpen()
		held := s.Channel(ckClocksKey)
		Expect(held.Variable()).To(BeFalse())
		w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
			Keys: []state.WriterKey{{
				Key: ckClocksKey, DataType: uint8(telem.CodeOf(telem.StringT)),
			}},
			Clock:   9,
			Start:   1000,
			Bounded: true,
		}))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		MustSucceed(w.NewSegment(ckClocksKey))
		Expect(s.Channel(ckClocksKey).Variable()).To(BeTrue())
		Expect(held.Variable()).To(BeFalse())
		MustSucceed2(w.TakeBack())
		Expect(s.Channel(ckClocksKey).Variable()).To(BeFalse())
	})
})
