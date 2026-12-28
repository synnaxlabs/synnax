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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A delete with an end for each key", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), sample()))
		a.s, a.seq = s, sample().Sequence
		run(s)
	})
	// open opens a writer of key on clock 5 from start on. It waits for a delete that
	// holds that time until ctx ends.
	open := func(
		ctx context.Context,
		key uint32,
		start telem.TimeStamp,
	) (*state.Writer, error) {
		return s.OpenWriter(ctx, state.WriterConfig{
			Keys:  []state.WriterKey{{Key: key, DataType: 4}},
			Clock: 5,
			Start: start,
		})
	}
	// begin begins a delete from 0 to 100 of keys, with ends.
	begin := func(
		keys []uint32,
		ends map[uint32]telem.TimeStamp,
		clocks ...uint32,
	) (*state.Delete, error) {
		all := telem.TimeRange{Start: 0, End: 100}
		early := make(map[uint32][]telem.TimeRange, len(ends))
		for key, end := range ends {
			early[key] = []telem.TimeRange{{Start: all.Start, End: end}}
		}
		return s.BeginDelete(
			keys,
			early,
			s.Drops(),
			[]telem.TimeRange{all},
			clocks...,
		)
	}

	It("Should claim each key up to its own end", func(ctx SpecContext) {
		h := sample()
		h.Channels = append(h.Channels, state.NewChannel(7, state.Segment{
			ID: 5, Clock: 5, Version: 1, DataType: 4, Length: 12, TailCRC: 4,
			Pointers: state.NewPointers(pointer(1, 0, 10, 30, 0, 12, 3)),
		}))
		s = MustSucceed(state.Open(config(a), h))
		a.s = s
		run(s)
		// waits checks that a writer of key from start waits for the delete.
		waits := func(key uint32, start telem.TimeStamp) {
			GinkgoHelper()
			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			Expect(open(short, key, start)).Error().
				To(MatchError(context.DeadlineExceeded))
		}
		w := MustSucceed(open(ctx, 6, 60))
		d := MustSucceed(begin([]uint32{6, 7}, map[uint32]telem.TimeStamp{6: 60}))
		Expect(endOf(d, 6)).To(Equal(telem.TimeStamp(60)))
		Expect(endOf(d, 7)).To(Equal(telem.TimeStamp(100)))
		waits(6, 59)
		waits(7, 99)
		MustOpen(open(ctx, 7, 100))
		Expect(d.Release()).To(Succeed())
		Expect(w.Close()).To(Succeed())
		MustOpen(open(ctx, 6, 59))
	})

	It("Should claim none of its keys when a writer holds one of them", func(
		ctx SpecContext,
	) {
		MustOpen(s.OpenWriter(ctx, state.WriterConfig{
			Keys:    []state.WriterKey{{Key: 7, DataType: 4}},
			Clock:   5,
			Start:   40,
			Bounded: true,
		}))
		Expect(begin([]uint32{6, 7}, map[uint32]telem.TimeStamp{6: 25})).Error().
			To(MatchError(claim.ErrHeld))
		Expect(begin([]uint32{6, 7}, map[uint32]telem.TimeStamp{7: 41})).Error().
			To(MatchError(ContainSubstring(
				"delete of key 7 from 0 to 41 reaches the claim of another writer",
			)))
		MustOpen(open(ctx, 6, 0))
	})

	It("Should find the pointer that holds the end of each key, and end a clock where "+
		"the samples that another key keeps start", func() {
		d := MustSucceed(begin([]uint32{6, 5}, map[uint32]telem.TimeStamp{6: 25}))
		Expect(d.Ends).To(ConsistOf(
			SatisfyAll(
				HaveField("Key", uint32(6)),
				HaveField("Right.Ref.Pointer", pointer(1, 0, 10, 30, 0, 12, 3)),
				HaveField("Next.Pointer", pointer(1, 0, 10, 30, 0, 12, 3)),
			),
			SatisfyAll(
				HaveField("Key", uint32(5)),
				HaveField("Right.Ref.Pointer", pointer(1, 0, 10, 30, 0, 24, 3)),
				HaveField("Next.Pointer", pointer(1, 0, 10, 30, 0, 24, 3)),
			),
		))
		Expect(endOf(d, 5)).To(Equal(telem.TimeStamp(25)))
		Expect(d.Release()).To(Succeed())
	})

	It("Should end a clock where the samples of a key that left the delete start",
		func() {
			d := MustSucceed(begin([]uint32{5}, map[uint32]telem.TimeStamp{6: 0}))
			Expect(endOf(d, 5)).To(Equal(telem.TimeStamp(10)))
			Expect(d.Release()).To(Succeed())
		})

	It("Should not free the stamps of the samples that a key keeps", func() {
		d := MustSucceed(begin([]uint32{6}, map[uint32]telem.TimeStamp{6: 25}, 5))
		Expect(d.Free).To(ConsistOf(
			SatisfyAll(
				HaveField("TimeRange.Start", telem.TimeStamp(0)),
				HaveField("TimeRange.End", telem.TimeStamp(25)),
			),
			SatisfyAll(
				HaveField("TimeRange.Start", telem.TimeStamp(31)),
				HaveField("TimeRange.End", telem.TimeStamp(100)),
			),
		))
		Expect(d.Release()).To(Succeed())
	})

	It("Should log a Tombstone of each key up to its own end", func() {
		d := MustSucceed(begin([]uint32{6, 5}, map[uint32]telem.TimeStamp{
			6: 10, 5: 10,
		}))
		Expect(d.Ends).To(BeEmpty())
		Expect(d.Release()).To(Succeed())
		d = MustSucceed(begin([]uint32{6, 5}, map[uint32]telem.TimeStamp{6: 40}))
		Expect(d.Log([]*log.Tombstone{
			{Key: 6, Start: 0, End: 40},
			{Key: 5, Start: 0, End: 100},
		})).To(Succeed())
		Expect(a.tombstones()).To(HaveExactElements(HaveLen(2)))
	})

	Describe("The pointer after the range", func() {
		// store opens a state in which key 6 holds ptrs, in a segment of length bytes.
		store := func(length uint32, ptrs ...state.Pointer) {
			GinkgoHelper()
			s = MustSucceed(state.Open(config(&appended{}), sample(func(d *draft) {
				d.five = []state.Segment{{
					ID: 2, Clock: 5, Version: 1, DataType: 7, Length: 80, TailCRC: 1,
					Pointers: state.NewPointers(
						pointer(1, 0, 10, 50, 0, 40, 5),
						pointer(2, 0, 60, 70, 40, 40, 5),
					),
				}}
				d.six[0].Length = length
				d.six[0].Pointers = state.NewPointers(ptrs...)
			})))
			run(s)
		}
		// find returns the pointer that the delete of key 6 from 0 to end finds after
		// it.
		find := func(end telem.TimeStamp) *state.Edge {
			GinkgoHelper()
			d := MustSucceed(beginDelete(s, []uint32{6}, s.Drops(), 0, end))
			Expect(d.Release()).To(Succeed())
			Expect(d.Ends).To(HaveLen(1))
			Expect(d.Ends[0].Right).To(BeNil())
			return d.Ends[0].Next
		}
		// next returns the pointer after the delete of key 6 from 0 to 20, when key 6
		// holds a pointer from 10 to 12 and then after.
		next := func(after ...state.Pointer) *state.Edge {
			GinkgoHelper()
			before := pointer(1, 0, 10, 12, 0, 12, 3)
			store(40, append([]state.Pointer{before}, after...)...)
			return find(20)
		}

		DescribeTable("Should be the one that continues the last sample of the delete",
			func(after state.Pointer) {
				Expect(next(after)).To(PointTo(SatisfyAll(
					HaveField("Segment.ID", uint64(3)),
					HaveField("Pointer", after),
					HaveField("Stamps", BeEmpty()),
				)))
			},
			Entry("in the same clock segment", pointer(1, 3, 40, 50, 12, 8, 2)),
			Entry("at the start of a clock segment", pointer(2, 0, 60, 70, 12, 8, 2)),
		)

		DescribeTable("Should be the one that a commit that is not durable continues",
			func(ctx SpecContext, c *log.Commit, after state.Pointer, stamps int) {
				before := pointer(1, 0, 10, 30, 0, 12, 3)
				store(12, before)
				w := MustOpen(open(ctx, 6, 31))
				Expect(w.Commit(nil, c)).Error().To(Succeed())
				Expect(find(31)).To(PointTo(SatisfyAll(
					HaveField("Segment.Length", uint32(20)),
					HaveField("Pointer", after),
					HaveField("Stamps", HaveLen(stamps)),
				)))
			},
			Entry(
				"with the durable part of the pointer that it extends",
				commit(2, 1, 3, 40, 50, slot(3, 20)),
				pointer(1, 0, 10, 30, 0, 12, 3),
				1,
			),
			Entry(
				"with the pointer that it adds",
				commit(2, 2, 0, 60, 70, slot(3, 20)),
				pointer(2, 0, 60, 70, 12, 8, 2),
				0,
			),
		)

		DescribeTable(
			"Should be nil when no pointer continues it",
			func(after ...state.Pointer) { Expect(next(after...)).To(BeNil()) },
			Entry("with none after it"),
			Entry("with dropped bytes between them", pointer(1, 3, 40, 50, 16, 8, 2)),
			Entry("with dropped samples between them", pointer(1, 4, 50, 50, 12, 4, 1)),
			Entry(
				"with samples inside a clock segment",
				pointer(2, 1, 62, 70, 12, 8, 2),
			),
		)
	})
})
