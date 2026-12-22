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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Source", func() {
	var (
		a           *appended
		s           *state.State
		data        *state.Writer
		id, clockID uint64
	)

	durable := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		Expect(s.Err()).To(Succeed())
	}

	open := func(cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(context.Background(), cfg))
	}

	// stampClock commits three stamps of clock from first to first + 20, and closes its
	// writer.
	stampClock := func(clock uint32, first int64) (uint64, *log.Commit) {
		GinkgoHelper()
		w := open(clockWriter(first, false, clock))
		seg := MustSucceed(w.NewSegment(clock))
		stamps := commit(3, MustSucceed(w.NewAlignment()), 0, first, first+20,
			slot(seg, 24))
		Expect(w.Commit(nil, stamps)).Error().To(Succeed())
		Expect(w.Close()).To(Succeed())
		return seg, stamps
	}

	// BeforeEach opens data, a writer of key 6 against the stamps of clock 5 from 100,
	// with durable samples on the stamps from 100 to 120.
	BeforeEach(func() {
		a = &appended{}
		h := head(10, 4)
		s = MustSucceed(state.Open(config(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
		var stamps *log.Commit
		clockID, stamps = stampClock(5, 100)
		data = open(state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 100,
		})
		id = MustSucceed(data.NewSegment(6))
		n := telem.Alignment(stamps.Alignment).DomainIndex()
		samples := commit(3, n, 0, 100, 120, slot(id, 24))
		Expect(data.Commit(nil, samples)).Error().To(Succeed())
		durable(create(clockID, 5, 5), create(id, 6, 5), stamps, samples)
	})

	Describe("WaitStampsOn", func() {
		var (
			other  *state.Writer
			seg    uint64
			stamps *log.Commit
			need   *log.Commit
		)

		// BeforeEach commits three stamps of clock 7 from 200 to 220 that are not
		// durable, and keeps their writer open. need is a commit of one sample on the
		// stamp at 210, which data has not made.
		BeforeEach(func() {
			other = open(clockWriter(200, false, 7))
			seg = MustSucceed(other.NewSegment(7))
			m := MustSucceed(other.NewAlignment())
			stamps = commit(3, m, 0, 200, 220, slot(seg, 24))
			Expect(other.Commit(nil, stamps)).Error().To(Succeed())
			need = commit(1, m, 1, 210, 210)
		})

		It("Should wait on another clock than that of the writer until its stamps "+
			"are durable", func() {
			waited := make(chan error, 1)
			go func() {
				waited <- data.WaitStampsOn(context.Background(), 7, need)
			}()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			durable(create(seg, 7, 7), stamps)
			Eventually(waited).Should(Receive(BeNil()))
			Expect(data.WaitStamps(context.Background(), need)).To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("clock 5 took back the stamps")),
			))
		})

		It("Should fail the wait when the other clock takes its stamps back", func() {
			waited := make(chan error, 1)
			go func() {
				waited <- data.WaitStampsOn(context.Background(), 7, need)
			}()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			MustSucceed2(other.TakeBack())
			Eventually(waited).Should(Receive(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				Not(MatchError(state.ErrStampsNotDurable)),
				MatchError(
					ContainSubstring("clock 7 took back the stamps from 210 to 210"),
				),
			)))
		})

		It("Should end the wait at its context, and leave the writer open", func() {
			ctx, cancel := context.WithTimeout(
				context.Background(),
				50*time.Millisecond,
			)
			defer cancel()
			Expect(data.WaitStampsOn(ctx, 7, need)).To(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring(
					"clock 7 has not made the stamps from 210 to 210 durable",
				)),
			))
			durable(create(seg, 7, 7), stamps)
			Expect(data.WaitStampsOn(context.Background(), 7, need)).To(Succeed())
			Expect(data.Close()).To(Succeed())
		})
	})

	Describe("HolderClock", func() {
		DescribeTable("Should return the clock of the open writer whose claim on key "+
			"reaches a time from first to last, or zero", func(
			key uint32,
			first, last telem.TimeStamp,
			clock uint32,
		) {
			Expect(s.HolderClock(key, first, last)).To(Equal(clock))
		},
			Entry("a time inside the claim", uint32(6),
				telem.TimeStamp(150), telem.TimeStamp(150), uint32(5)),
			Entry("a range that ends at the start of the claim", uint32(6),
				telem.TimeStamp(50), telem.TimeStamp(100), uint32(5)),
			Entry("a range that ends before the claim", uint32(6),
				telem.TimeStamp(50), telem.TimeStamp(99), uint32(0)),
			Entry("a key that no writer claims", uint32(8),
				telem.TimeStamp(0), telem.TimeStampMax, uint32(0)),
			Entry("a clock that only the pin of a writer of data claims", uint32(5),
				telem.TimeStamp(0), telem.TimeStampMax, uint32(0)),
		)

		It("Should return zero once the writer that claims key closes", func() {
			Expect(data.Close()).To(Succeed())
			Expect(s.HolderClock(6, 0, telem.TimeStampMax)).To(BeZero())
		})
	})

	Describe("MoveClock", func() {
		// pinned matches the refusal of a delete of key from 300 to 320 that a pin
		// from start reaches.
		pinned := func(key uint32, start telem.TimeStamp) types.GomegaMatcher {
			return held(
				key,
				telem.TimeRange{Start: start, End: telem.TimeStampMax},
				telem.TimeRange{Start: 300, End: 320},
				false,
				BeNil(),
			)
		}
		var nextID uint64
		BeforeEach(func() {
			var stamps *log.Commit
			nextID, stamps = stampClock(9, 300)
			durable(create(nextID, 9, 9), stamps)
		})

		It("Should pin the new clock from first, and release the pin of the old clock",
			func(ctx SpecContext) {
				Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(held(
					5,
					telem.TimeRange{Start: 100, End: telem.TimeStampMax},
					telem.TimeRange{Start: 100, End: 120},
					false,
					BeNil(),
				))
				Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
				d := MustSucceed(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120))
				Expect(d.Release()).To(Succeed())
				Expect(s.BeginDelete([]uint32{9}, s.Drops(), 300, 320)).Error().
					To(pinned(9, 200))
				Expect(data.Close()).To(Succeed())
				d = MustSucceed(s.BeginDelete([]uint32{9}, s.Drops(), 300, 320))
				Expect(d.Release()).To(Succeed())
			})

		It("Should release the open segments of the writer, and start the next "+
			"segment of each key on the new clock", func(ctx SpecContext) {
			Expect(MustBeOk(MustSucceed2(data.Held(6))).ID).To(Equal(id))
			Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
			_, ok := MustSucceed2(data.Held(6))
			Expect(ok).To(BeFalse())
			next := MustSucceed(data.NewSegment(6))
			Expect(next).ToNot(Equal(id))
			seg := MustBeOk(MustSucceed2(data.Held(6)))
			Expect(seg.ID).To(Equal(next))
			Expect(seg.Clock).To(Equal(uint32(9)))
			Expect(data.Close()).To(Succeed())
		})

		It("Should let the next writer of the key claim after the last commit", func(
			ctx SpecContext,
		) {
			next := open(state.WriterConfig{
				Keys:       []state.WriterKey{{Key: 6, DataType: 4}},
				Clock:      5,
				Start:      110,
				Inheriting: true,
			})
			Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
			Expect(data.Close()).To(Succeed())
			Expect(next.ClaimFree(ctx, []uint32{6})).To(Equal([]uint32{6}))
			Expect(s.HolderClock(6, 0, 120)).To(BeZero())
			Expect(s.HolderClock(6, 121, 121)).To(Equal(uint32(5)))
		})

		DescribeTable("Should refuse a move, and keep the pin of the old clock", func(
			ctx SpecContext,
			setup func() *state.Writer,
			refusal types.GomegaMatcher,
		) {
			w := setup()
			Expect(w.MoveClock(ctx, 9, 200)).To(refusal)
			Expect(s.BeginDelete([]uint32{5}, s.Drops(), 100, 120)).Error().To(held(
				5,
				telem.TimeRange{Start: 100, End: telem.TimeStampMax},
				telem.TimeRange{Start: 100, End: 120},
				false,
				BeNil(),
			))
		},
			Entry("of a writer of its clock", func() *state.Writer {
				return open(clockWriter(200, false, 5))
			}, MatchError(ContainSubstring(
				"writer of clock 5 cannot move to another clock",
			))),
			Entry("to a clock with a live delete intent", func() *state.Writer {
				durable(&log.Intent{Key: 9})
				return data
			}, SatisfyAll(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("key 9 has a delete intent")),
			)),
		)

		It("Should wait for a delete of the new clock that the pin reaches, and move "+
			"once the delete ends", func(ctx SpecContext) {
			d := MustSucceed(s.BeginDelete([]uint32{9}, s.Drops(), 300, 320))
			moved := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				moved <- data.MoveClock(ctx, 9, 200)
			}()
			Consistently(moved, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(moved).Should(Receive(BeNil()))
			Expect(s.BeginDelete([]uint32{9}, s.Drops(), 300, 320)).Error().
				To(pinned(9, 200))
		})

		It("Should return the error of ctx when it ends during the wait for a delete",
			func(ctx SpecContext) {
				d := MustSucceed(s.BeginDelete([]uint32{9}, s.Drops(), 300, 320))
				short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				Expect(data.MoveClock(short, 9, 200)).
					To(MatchError(context.DeadlineExceeded))
				Expect(d.Release()).To(Succeed())
			})
	})
})
