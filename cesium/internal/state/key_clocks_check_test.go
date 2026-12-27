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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/set"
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

// ckClocksLog stands in for the log owner: it makes each entry that the state appends
// durable, in order, with the Reserve and Seal records the entry holds.
type ckClocksLog struct {
	entries chan []log.Record
	unknown atomic.Int64
	// failed holds the first error that Durable returned.
	failed chan error
}

func (l *ckClocksLog) append(e *log.Entry) {
	var (
		d    log.Decoder
		recs []log.Record
	)
	if _, err := d.Reset(e.Bytes()); err != nil {
		l.unknown.Add(1)
		return
	}
	for {
		r, ok, err := d.Next()
		if err != nil {
			l.unknown.Add(1)
			return
		}
		if !ok {
			break
		}
		switch r := r.(type) {
		case *log.Reserve:
			c := *r
			recs = append(recs, &c)
		case *log.Seal:
			c := *r
			recs = append(recs, &c)
		default:
			l.unknown.Add(1)
		}
	}
	l.entries <- recs
}

// ckClocksOpen opens and runs a state whose head holds ckClocksKey with a segment of
// clock 9, one of clock 4, and another of clock 9, and then more.
func ckClocksOpen(ctx context.Context, more ...state.Segment) *state.State {
	GinkgoHelper()
	segs := append([]state.Segment{
		ckClocksSegment(1, 9, 100),
		ckClocksSegment(2, 4, 200),
		ckClocksSegment(3, 9, 300),
	}, more...)
	l := &ckClocksLog{
		entries: make(chan []log.Record, 64),
		failed:  make(chan error, 1),
	}
	s := MustSucceed(state.Open(state.Config{
		Versions: set.New[uint16](1),
		Version:  testutil.Version(1),
		Append:   l.append,
		Executor: func(f func()) { f() },
		OnHead:   func(uint64, *state.Snapshot) {},
	}, &state.Snapshot{
		Sequence: 1,
		Limits:   state.Limits{Segments: 1000, Alignments: 1000},
		Channels: []*state.Channel{state.NewChannel(ckClocksKey, segs...)},
	}))
	runCtx, stop := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- s.Run(runCtx) }()
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		seq := uint64(1)
		for recs := range l.entries {
			seq++
			if err := s.Durable(seq, recs); err != nil {
				select {
				case l.failed <- err:
				default:
				}
			}
		}
	}()
	DeferCleanup(func() {
		Expect(l.failed).ToNot(Receive())
		stop()
		Eventually(ran).Should(Receive(Not(HaveOccurred())))
		close(l.entries)
		Eventually(delivered).Should(BeClosed())
		Expect(l.unknown.Load()).To(BeZero())
	})
	return s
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
		s := ckClocksOpen(context.Background())
		Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
		snap := MustSucceed(s.Snapshot())
		Expect(snap.Channels).To(HaveLen(1))
		Expect(snap.Channels[0].Clocks()).To(Equal([]uint32{4, 9}))
	})

	It(
		"Should add the clock of a new segment and leave a held Channel as it was",
		func() {
			ctx := context.Background()
			s := ckClocksOpen(ctx)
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
		func() {
			ctx := context.Background()
			s := ckClocksOpen(ctx)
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
		func() {
			ctx := context.Background()
			s := ckClocksOpen(ctx)
			w := ckClocksWriter(ctx, s, 4, 1000)
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
			MustSucceed2(w.TakeBack())
			Expect(s.Channel(ckClocksKey).Clocks()).To(Equal([]uint32{4, 9}))
		},
	)

	It(
		"Should leave a held Channel as it was when a clock joins after a removal",
		func() {
			ctx := context.Background()
			s := ckClocksOpen(ctx)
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
		s := ckClocksOpen(context.Background(), text(4, 400))
		Expect(s.Channel(ckClocksKey).Variable()).To(BeTrue())
	})

	It("Should follow the segments of a writer of a variable type", func() {
		ctx := context.Background()
		s := ckClocksOpen(ctx)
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
