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

	open := func(ctx context.Context, cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(ctx, cfg))
	}

	// stampClock commits three stamps of clock from first to first + 20, and closes its
	// writer.
	stampClock := func(
		ctx context.Context,
		clock uint32,
		first int64,
	) (uint64, *log.Commit) {
		GinkgoHelper()
		w := open(ctx, clockWriter(first, false, clock))
		seg := MustSucceed(w.NewSegment(clock))
		stamps := commit(3, MustSucceed(w.NewAlignment()), 0, first, first+20,
			slot(seg, 24))
		Expect(w.Commit(nil, stamps)).Error().To(Succeed())
		Expect(w.Close()).To(Succeed())
		return seg, stamps
	}

	// BeforeEach opens data, a writer of key 6 against the stamps of clock 5 from 100,
	// with durable samples on the stamps from 100 to 120.
	BeforeEach(func(ctx SpecContext) {
		a = &appended{}
		h := head(10, 4)
		s = MustSucceed(state.Open(config(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
		var stamps *log.Commit
		clockID, stamps = stampClock(ctx, 5, 100)
		data = open(ctx, state.WriterConfig{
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

	Describe("WaitStamps", func() {
		var (
			other  *state.Writer
			seg    uint64
			stamps *log.Commit
			need   *log.Commit
		)

		// BeforeEach commits three stamps of clock 7 from 200 to 220 that are not
		// durable, and keeps their writer open. need is a commit of one sample on the
		// stamp at 210, which data has not made.
		BeforeEach(func(ctx SpecContext) {
			other = open(ctx, clockWriter(200, false, 7))
			seg = MustSucceed(other.NewSegment(7))
			m := MustSucceed(other.NewAlignment())
			stamps = commit(3, m, 0, 200, 220, slot(seg, 24))
			Expect(other.Commit(nil, stamps)).Error().To(Succeed())
			need = commit(1, m, 1, 210, 210)
		})

		It("Should wait on another clock than that of the writer until its stamps "+
			"are durable", func(ctx SpecContext) {
			waited := make(chan error, 1)
			go func() {
				waited <- data.WaitStamps(ctx, 7, need)
			}()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			durable(create(seg, 7, 7), stamps)
			Eventually(waited).Should(Receive(BeNil()))
			Expect(data.WaitStamps(ctx, 5, need)).To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring("clock 5 took back the stamps")),
			))
		})

		It("Should fail the wait when the other clock takes its stamps back", func(
			ctx SpecContext,
		) {
			waited := make(chan error, 1)
			go func() {
				waited <- data.WaitStamps(ctx, 7, need)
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

		It("Should end the wait at its context, and leave the writer open", func(
			ctx SpecContext,
		) {
			short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			Expect(data.WaitStamps(short, 7, need)).To(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring(
					"clock 7 has not made the stamps from 210 to 210 durable",
				)),
			))
			durable(create(seg, 7, 7), stamps)
			Expect(data.WaitStamps(ctx, 7, need)).To(Succeed())
			Expect(data.Close()).To(Succeed())
		})
	})

	Describe("MoveClock", func() {
		// first and second hold stamps of clock 5 and clock 9.
		first := telem.TimeRange{Start: 100, End: 120}
		second := telem.TimeRange{Start: 300, End: 320}
		var nextID uint64
		BeforeEach(func(ctx SpecContext) {
			var stamps *log.Commit
			nextID, stamps = stampClock(ctx, 9, 300)
			durable(create(nextID, 9, 9), stamps)
		})

		It("Should pin the new clock from first, and release the pin of the old clock",
			func(ctx SpecContext) {
				expectEnd(s, 5, first, first.Start)
				Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
				expectEnd(s, 5, first, first.End)
				expectEnd(s, 9, second, second.Start)
				Expect(data.Close()).To(Succeed())
				expectEnd(s, 9, second, second.End)
			})

		It("Should release the open segments of the writer, and start the next "+
			"segment of each key on the new clock", func(ctx SpecContext) {
			Expect(MustBeOK(MustSucceed2(data.Held(6))).ID).To(Equal(id))
			Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
			_, ok := MustSucceed2(data.Held(6))
			Expect(ok).To(BeFalse())
			next := MustSucceed(data.NewSegment(6))
			Expect(next).ToNot(Equal(id))
			seg := MustBeOK(MustSucceed2(data.Held(6)))
			Expect(seg.ID).To(Equal(next))
			Expect(seg.Clock).To(Equal(uint32(9)))
			Expect(data.Close()).To(Succeed())
		})

		It("Should keep a parked wait of the writer on the old clock", func(
			ctx SpecContext,
		) {
			clock := open(ctx, clockWriter(130, false, 5))
			m := MustSucceed(clock.NewAlignment())
			stamps := commit(3, m, 0, 130, 150, slot(clockID, 48))
			Expect(clock.Commit(nil, stamps)).Error().To(Succeed())
			waited := make(chan error, 1)
			go func() {
				waited <- data.WaitStamps(ctx, 5, commit(1, m, 1, 140, 140))
			}()
			Consistently(waited, 50*time.Millisecond).ShouldNot(Receive())
			Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
			durable(stamps)
			Eventually(waited).Should(Receive(BeNil()))
		})

		It("Should let the next writer of the key claim after the last commit", func(
			ctx SpecContext,
		) {
			next := open(ctx, state.WriterConfig{
				Keys:       []state.WriterKey{{Key: 6, DataType: 4}},
				Clock:      5,
				Start:      110,
				Inheriting: true,
			})
			Expect(data.MoveClock(ctx, 9, 200)).To(Succeed())
			Expect(data.Close()).To(Succeed())
			Expect(next.ClaimFree(ctx, []uint32{6})).To(Equal([]uint32{6}))
			expectClaimFrom(ctx, s, 6, 121)
		})

		DescribeTable(
			"Should refuse a move, and keep the pin of the old clock",
			func(
				ctx SpecContext,
				setup func(context.Context) *state.Writer,
				refusal types.GomegaMatcher,
			) {
				w := setup(ctx)
				Expect(w.MoveClock(ctx, 9, 200)).To(refusal)
				expectEnd(s, 5, first, first.Start)
			},
			Entry("of a writer of its clock", func(ctx context.Context) *state.Writer {
				return open(ctx, clockWriter(200, false, 5))
			}, MatchError(ContainSubstring(
				"writer of clock 5 cannot move to another clock",
			))),
			Entry(
				"to a clock with a live delete intent",
				func(context.Context) *state.Writer {
					durable(&log.Intent{Key: 9})
					return data
				},
				SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("channel <9>: has a delete intent")),
				),
			),
		)

		It("Should wait for a delete of the new clock that the pin reaches, and move "+
			"once the delete ends", func(ctx SpecContext) {
			d := MustSucceed(beginDelete(s, []uint32{9}, s.Drops(), 300, 320))
			moved := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				moved <- data.MoveClock(ctx, 9, 200)
			}()
			Consistently(moved, 50*time.Millisecond).ShouldNot(Receive())
			Expect(d.Release()).To(Succeed())
			Eventually(moved).Should(Receive(BeNil()))
			expectEnd(s, 9, second, second.Start)
		})

		It("Should return the error of ctx when it ends during the wait for a delete",
			func(ctx SpecContext) {
				d := MustSucceed(beginDelete(s, []uint32{9}, s.Drops(), 300, 320))
				short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				Expect(data.MoveClock(short, 9, 200)).
					To(MatchError(context.DeadlineExceeded))
				Expect(d.Release()).To(Succeed())
			})
	})
})
