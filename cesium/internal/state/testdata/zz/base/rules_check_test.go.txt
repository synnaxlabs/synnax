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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/claim"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: state", func() {
	var (
		a *appended
		s *state.State
		// now is the time of the clock of the state that start opens.
		now telem.TimeStamp
	)
	BeforeEach(func() { now = 0 })

	// start opens and runs a state on h whose Reserves become durable as it appends
	// them, as a log does.
	start := func(h *state.Snapshot) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		cfg.Now = func() telem.TimeStamp { return now }
		s = MustSucceed(state.Open(cfg, h))
		a.s, a.seq = s, h.Sequence
		run(s)
	}

	// logged hands the state an entry of records as durable, as the log owner does
	// after its frame is synced.
	logged := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		MustSucceed(s.Snapshot())
	}

	// switched switches the state to generation 2, and returns the Seals that it
	// appended.
	switched := func() []log.Seal {
		GinkgoHelper()
		Expect(s.Switch(2)).To(Succeed())
		Eventually(a.switched).Should(HaveLen(1))
		return a.seals()
	}

	live := func(start int64, bounded bool) state.WriterConfig {
		return state.WriterConfig{
			Keys:    []state.WriterKey{{Key: 5, DataType: 4}},
			Clock:   5,
			Start:   telem.TimeStamp(start),
			Bounded: bounded,
		}
	}

	It("Should give out segment identities from 1 on a head that reserved none",
		func() {
			start(&state.Snapshot{})
			w := MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
			Expect(w.NewSegment(5)).To(BeNumerically(">=", 1))
		})

	It("Should refuse a commit over stored data that a backfill wrote earlier in "+
		"the segment", func() {
		start(head(5, 3))
		w := MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
		id := MustSucceed(w.NewSegment(5))
		n1 := MustSucceed(w.NewAlignment())
		Expect(
			w.Commit(nil, commit(2, n1, 0, 100, 110, slot(id, 16))),
		).Error().
			To(Succeed())
		n2 := MustSucceed(w.NewAlignment())
		Expect(MustSucceed(w.Commit(nil, commit(2, n2, 0, 50, 60, slot(id, 32))))).
			To(Equal([]state.Backfill{{Key: 5}}))
		n3 := MustSucceed(w.NewAlignment())
		Expect(
			w.Commit(nil, commit(2, n3, 0, 55, 58, slot(id, 48))),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("overlaps its stored data from 50 to 60")),
				MatchError(ContainSubstring("write conflict")),
			))
	})

	It("Should refuse a writer that starts inside stored data that a backfill wrote",
		func() {
			start(head(5, 3))
			w := MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
			id := MustSucceed(w.NewSegment(5))
			n1 := MustSucceed(w.NewAlignment())
			c1 := commit(2, n1, 0, 100, 110, slot(id, 16))
			Expect(w.Commit(nil, c1)).Error().To(Succeed())
			n2 := MustSucceed(w.NewAlignment())
			c2 := commit(2, n2, 0, 50, 60, slot(id, 32))
			Expect(MustSucceed(w.Commit(nil, c2))).
				To(Equal([]state.Backfill{{Key: 5}}))
			logged(create(id, 5, 5), c1, c2)
			Expect(w.Close()).To(Succeed())
			Expect(
				s.OpenWriter(context.Background(), live(55, true)),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("inside its stored data from 50 to 60"),
					),
					MatchError(ContainSubstring("write conflict")),
				))
		})

	It("Should refuse a commit whose stamps go back inside its stretch", func() {
		start(head(5, 3))
		w := MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
		id := MustSucceed(w.NewSegment(5))
		n := MustSucceed(w.NewAlignment())
		Expect(
			w.Commit(nil, commit(2, n, 0, 100, 110, slot(id, 16))),
		).Error().
			To(Succeed())
		Expect(
			w.Commit(nil, commit(1, n, 2, 50, 50, slot(id, 24))),
		).Error().
			To(SatisfyAny(
				SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("write conflict")),
				),
				MatchError(ContainSubstring("refused by the state")),
			))
		Expect(pointerList(segments(s.Channel(5))[0].Pointers)).To(HaveEach(
			Satisfy(func(p state.Pointer) bool { return p.First <= p.Last }),
		))
	})

	DescribeTable("Should open again on the head of a state that it replayed",
		func(records ...log.Record) {
			r := MustSucceed(state.Open(config(&appended{}), head(20, 10)))
			if r.Replay(1, append([]log.Record{create(5, 5, 5)}, records...)) != nil {
				return
			}
			run(r)
			snap := MustSucceed(r.Snapshot())
			Expect(state.Open(config(&appended{}), snap)).Error().ToNot(HaveOccurred())
		},
		Entry("a commit over a backfill in the same segment",
			commit(2, 1, 0, 100, 110, slot(5, 16)),
			commit(2, 2, 0, 50, 60, slot(5, 32)),
			commit(2, 3, 0, 55, 58, slot(5, 48)),
		),
		Entry("a commit whose stamps go back inside its stretch",
			commit(2, 1, 0, 100, 110, slot(5, 16)),
			commit(1, 1, 2, 50, 50, slot(5, 24)),
		),
		Entry("a commit of fewer bytes than samples",
			commit(4, 1, 0, 100, 110, slot(5, 2)),
		),
	)

	It("Should release every open segment that a writer took over at its Close",
		func() {
			// The clock is more than 7 days past both segments, so a switch seals each
			// one that no writer holds.
			now = 100 + telem.TimeStamp(7*telem.Day) + 1
			start(head(5, 3))
			first := MustSucceed(s.OpenWriter(context.Background(), live(10, true)))
			idA := MustSucceed(first.NewSegment(5))
			nA := MustSucceed(first.NewAlignment())
			cA := commit(2, nA, 0, 10, 20, slot(idA, 16))
			Expect(first.Commit(nil, cA)).Error().To(Succeed())
			second := MustSucceed(s.OpenWriter(context.Background(), live(100, true)))
			idB := MustSucceed(second.NewSegment(5))
			nB := MustSucceed(second.NewAlignment())
			cB := commit(2, nB, 0, 100, 110, slot(idB, 16))
			Expect(second.Commit(nil, cB)).Error().To(Succeed())
			logged(create(idA, 5, 5), create(idB, 5, 5), cA, cB)
			Expect(first.Close()).To(Succeed())
			Expect(second.Close()).To(Succeed())
			later := MustSucceed(s.OpenWriter(context.Background(), live(200, false)))
			Expect(later.Close()).To(Succeed())
			Expect(switched()).To(HaveLen(2))
		})

	It("Should keep the state when the log takes the Seals of a switch after a "+
		"writer whose commit was refused closes", func() {
		start(head(5, 3))
		MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
		b := MustSucceed(s.OpenWriter(context.Background(), live(50, true)))
		id := MustSucceed(b.NewSegment(5))
		n := MustSucceed(b.NewAlignment())
		Expect(b.Commit(nil, commit(2, n, 0, 60, 120, slot(id, 16)))).Error().
			To(SatisfyAll(
				MatchError(claim.ErrHeld),
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"commit of key 5 from 60 to 120 reaches the claim of another writer "+
						"from 100",
				)),
			))
		Expect(b.Close()).To(Succeed())
		// The switch logs a Seal for each open segment that no writer holds.
		seals := switched()
		records := make([]log.Record, len(seals))
		for i := range seals {
			records[i] = &seals[i]
		}
		if len(records) > 0 {
			logged(records...)
		}
		Expect(s.Err()).To(Succeed())
	})

	It("Should keep the state when the log takes the Seals of a take back of a "+
		"segment whose Create it never got", func() {
		start(head(5, 3))
		w := MustSucceed(s.OpenWriter(context.Background(), live(100, false)))
		id := MustSucceed(w.NewSegment(5))
		n := MustSucceed(w.NewAlignment())
		Expect(
			w.Commit(nil, commit(2, n, 0, 100, 110, slot(id, 16))),
		).Error().
			To(Succeed())
		// The sync of the segment fails: the writer sends no Commit, takes its samples
		// back, and logs the Seals that TakeBack returns.
		seals, taken := MustSucceed2(w.TakeBack())
		// Readers saw the samples at 100 and 110, so the take back names them.
		Expect(taken).To(ConsistOf(Satisfy(func(t state.Taken) bool {
			return t.Key == 5 && t.TimeRange.Start <= 100 && t.TimeRange.End > 110
		})))
		records := make([]log.Record, len(seals))
		for i := range seals {
			records[i] = &seals[i]
		}
		logged(records...)
		Expect(s.Err()).To(Succeed())
	})
})
