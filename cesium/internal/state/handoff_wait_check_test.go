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
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/x/testutil"
)

// Key 6 has stored samples from 10 to 30 on clock 5. A writer that gets the claim on
// it, and that starts at 10, claims it only after 30.
var _ = Describe("Check: a claim that starts after the stored data of its key", func() {
	var s *state.State
	open := func(edits ...func(*draft)) {
		GinkgoHelper()
		a := &appended{}
		h := sample(edits...)
		s = MustSucceed(state.Open(config(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
	}
	inheriting := func(ctx context.Context, keys ...uint32) *state.Writer {
		GinkgoHelper()
		cfg := clockWriter(10, false, keys...)
		cfg.Inheriting = true
		return MustOpen(s.OpenWriter(ctx, cfg))
	}

	DescribeTable("Should not wait for a delete of the samples before it",
		func(
			ctx SpecContext,
			clock uint32,
			take func(ctx context.Context, from, to *state.Writer) error,
		) {
			open()
			from := MustSucceed(s.OpenWriter(ctx, clockWriter(100, false, 5, 6)))
			closed := false
			DeferCleanup(func() {
				if !closed {
					Expect(from.Close()).To(Succeed())
				}
			})
			to := inheriting(ctx, clock, 6)
			Expect(to.Unclaimed(6)).To(MatchError(claim.ErrHeld))
			if clock == 7 {
				Expect(from.Close()).To(Succeed())
				closed = true
			}
			d := MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 12, 20))
			DeferCleanup(func() { Expect(d.Release()).To(Succeed()) })
			soon, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			Expect(take(soon, from, to)).To(Succeed())
			Expect(to.Unclaimed(6)).To(Succeed())
		},
		Entry("when a writer of the same clock hands it over", uint32(5),
			func(ctx context.Context, from, to *state.Writer) error {
				moved, err := from.HandTo(ctx, to, []uint32{5, 6})
				if err == nil {
					Expect(moved).To(BeTrue())
				}
				return err
			},
		),
		Entry("when a writer of another clock moves it", uint32(9),
			func(ctx context.Context, from, to *state.Writer) error {
				moved, err := from.MoveTo(ctx, to, []uint32{6})
				if err == nil {
					Expect(moved).To(BeTrue())
				}
				return err
			},
		),
		Entry("when the other writer closed before", uint32(7),
			func(ctx context.Context, _, to *state.Writer) error {
				claimed, err := to.ClaimFree(ctx, []uint32{6})
				if err == nil {
					Expect(claimed).To(Equal([]uint32{6}))
				}
				return err
			},
		),
	)

	It("Should go on in the open segment of its clock when a writer of another clock "+
		"moves the key", func(ctx SpecContext) {
		open(func(d *draft) {
			d.six = append(d.six, state.Segment{
				ID: 8, Clock: 9, Version: 1, DataType: 4, Length: 4, TailCRC: 5,
				Pointers: state.NewPointers(pointer(3, 0, 60, 60, 0, 4, 1)),
			})
		})
		from := MustOpen(s.OpenWriter(ctx, clockWriter(100, false, 5, 6)))
		to := inheriting(ctx, 9, 6)
		Expect(from.MoveTo(ctx, to, []uint32{6})).To(BeTrue())
		Expect(MustBeOk(MustSucceed2(to.Held(6))).ID).To(Equal(uint64(8)))
	})
})
