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
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A delete of several time ranges", func() {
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
	// open opens a bounded writer of key on clock 5 from start on. It waits for a
	// delete
	// that holds that time.
	open := func(
		ctx context.Context,
		key uint32,
		start telem.TimeStamp,
	) (*state.Writer, error) {
		return s.OpenWriter(ctx, state.WriterConfig{
			Keys:    []state.WriterKey{{Key: key, DataType: 4}},
			Clock:   5,
			Start:   start,
			Bounded: true,
		})
	}
	begin := func(keys []uint32, bounds ...telem.TimeStamp) (*state.Delete, error) {
		times := make([]telem.TimeRange, len(bounds)/2)
		for i := range times {
			times[i] = bounds[2*i].Range(bounds[2*i+1])
		}
		return s.BeginDelete(keys, nil, s.Drops(), times, 5)
	}

	DescribeTable("Should claim each of them and not the time between them",
		func(ctx SpecContext, start telem.TimeStamp) {
			d := MustSucceed(begin([]uint32{6}, 0, 15, 35, 60, 80, 100))
			between := MustSucceed(open(ctx, 6, 70))
			Expect(between.Close()).To(Succeed())
			opened := make(chan *state.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(open(ctx, 6, start))
			}()
			Consistently(opened, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			var w *state.Writer
			Eventually(opened).Should(Receive(&w))
			Expect(w.Close()).To(Succeed())
		},
		Entry("in the second one", telem.TimeStamp(50)),
		Entry("in the last one", telem.TimeStamp(90)),
	)

	It("Should claim none of them when a writer holds one", func(ctx SpecContext) {
		MustOpen(open(ctx, 7, 70))
		Expect(begin([]uint32{7}, 0, 30, 60, 100)).Error().To(SatisfyAll(
			MatchError(claim.ErrHeld),
			MatchError(ContainSubstring("delete of key 7 from 60 to 100")),
		))
		MustOpen(open(ctx, 7, 20))
	})

	It(
		"Should refuse a delete that reaches one of them, and make one between them wait",
		func() {
			d := MustSucceed(begin([]uint32{6}, 0, 15, 25, 100))
			Expect(begin([]uint32{6}, 10, 20)).Error().To(MatchError(claim.ErrHeld))
			begun := make(chan *state.Delete, 1)
			go func() {
				defer GinkgoRecover()
				begun <- MustSucceed(begin([]uint32{6}, 15, 25))
			}()
			Consistently(begun, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			var between *state.Delete
			Eventually(begun).Should(Receive(&between))
			Expect(between.Release()).To(Succeed())
		},
	)

	It("Should make a commit that reaches one of them wait, and take one between them",
		func(ctx SpecContext) {
			d := MustSucceed(s.BeginDelete(
				[]uint32{6},
				nil,
				s.Drops(),
				[]telem.TimeRange{{Start: 0, End: 35}, {Start: 45, End: 100}},
			))
			w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
				Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
				Clock: 5,
				Start: 300,
			}))
			seg, ok := MustSucceed2(w.Held(6))
			Expect(ok).To(BeTrue(), "the writer takes over open segment 3")
			// The writer writes against the stamps of clock 5 at 40 and 50.
			Expect(w.Commit(
				nil, commit(1, 2, 0, 40, 40, slot(seg.ID, seg.Length+4)),
			)).Error().ToNot(HaveOccurred())
			committed := make(chan error, 1)
			go func() {
				_, err := w.Commit(
					nil, commit(1, 2, 1, 50, 50, slot(seg.ID, seg.Length+8)),
				)
				committed <- err
			}()
			Consistently(committed, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(committed).Should(Receive(BeNil()))
		})

	It("Should find the pointers at the ends of each one that holds data, last first",
		func() {
			p := pointer(1, 0, 10, 30, 0, 12, 3)
			d := MustSucceed(begin([]uint32{6}, 0, 12, 18, 25, 32, 40))
			Expect(d.Ends).To(HaveExactElements(
				SatisfyAll(
					HaveField("TimeRange", telem.TimeRange{Start: 18, End: 25}),
					HaveField("Left.Ref.Pointer", p),
					HaveField("Right.Ref.Pointer", p),
				),
				SatisfyAll(
					HaveField("TimeRange", telem.TimeRange{Start: 0, End: 12}),
					HaveField("Left", BeNil()),
					HaveField("Right.Ref.Pointer", p),
				),
			))
			Expect(d.Release()).To(Succeed())
		})

	It("Should free the stamps in each of them and not those between them", func() {
		d := MustSucceed(begin([]uint32{6}, 0, 15, 25, 45))
		Expect(d.Free).To(ConsistOf(
			HaveField("TimeRange", telem.TimeRange{Start: 0, End: 15}),
			HaveField("TimeRange", telem.TimeRange{Start: 25, End: 45}),
		))
		Expect(d.Release()).To(Succeed())
	})

	It("Should log the Tombstones of all of them in one entry", func() {
		d := MustSucceed(begin([]uint32{6, 5}, 0, 10, 31, 100))
		Expect(d.Log([]*log.Tombstone{
			{Key: 5, Start: 31, End: 100},
			{Key: 5, Start: 0, End: 10},
		})).To(Succeed())
		Expect(a.tombstones()).To(HaveExactElements(HaveLen(2)))
	})

	It("Should end only the ones that a live recording needs", func() {
		w := MustOpen(s.OpenWriter(context.Background(), clockWriter(60, false, 9, 6)))
		c9, c6 := MustSucceed(w.NewSegment(9)), MustSucceed(w.NewSegment(6))
		n := MustSucceed(w.NewAlignment())
		c := commit(2, n, 0, 60, 70, slot(c9, 16), slot(c6, 8))
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		Expect(a.durable([]log.Record{create(c9, 9, 9), create(c6, 6, 9), c})).
			To(Succeed())
		d := MustSucceed(begin([]uint32{6, 5}, 0, 20, 25, 65, 68, 100))
		Expect(d.Times(6)).To(Equal([]telem.TimeRange{
			{Start: 0, End: 20}, {Start: 25, End: 65}, {Start: 68, End: 70},
		}))
		Expect(d.Times(5)).To(Equal([]telem.TimeRange{
			{Start: 0, End: 20}, {Start: 25, End: 65}, {Start: 68, End: 100},
		}))
		Expect(d.Release()).To(Succeed())
	})
})
