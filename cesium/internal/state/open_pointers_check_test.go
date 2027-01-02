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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Open pointer bound check", func() {
	var (
		s *state.State
		a *appended
	)
	// start runs a state whose switch seals while the durable pointers of unheld open
	// segments pass bound pointers.
	start := func(bound int) {
		GinkgoHelper()
		a = &appended{}
		cfg := config(a)
		cfg.OpenPointers = bound
		cfg.Now = func() telem.TimeStamp { return 1000 }
		s = MustSucceed(state.Open(cfg, head(1, 1)))
		a.s = s
		run(s)
	}
	// segment makes an open segment of key on a clock of its own, with n durable
	// pointers, and returns its identity and the writer that holds it.
	segment := func(ctx context.Context, key uint32, n int) (uint64, *state.Writer) {
		GinkgoHelper()
		w := MustSucceed(
			s.OpenWriter(ctx, clockWriter(100, false, key)),
		)
		id := MustSucceed(w.NewSegment(key))
		records := make([]log.Record, 0, n+1)
		records = append(records, create(id, key, key))
		for i := range n {
			at := int64(100 + i)
			c := commit(
				1,
				MustSucceed(w.NewAlignment()),
				0,
				at,
				at,
				slot(id, uint32(8*(i+1))),
			)
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			records = append(records, c)
		}
		Expect(a.durable(records)).To(Succeed())
		return id, w
	}
	// switched switches s and returns the segments that it sealed.
	switched := func() []uint64 {
		GinkgoHelper()
		Expect(s.Switch(2)).To(Succeed())
		Eventually(a.switched).Should(HaveLen(1))
		seals := a.seals()
		ids := make([]uint64, 0, len(seals))
		for _, seal := range seals {
			ids = append(ids, seal.Segment)
		}
		return ids
	}

	DescribeTable("Should seal at a switch the unheld open segments with the most "+
		"pointers, largest first, while their pointers pass the bound",
		func(ctx SpecContext, bound int, counts, sealed []int) {
			start(bound)
			ids := make([]uint64, len(counts))
			for i, n := range counts {
				var w *state.Writer
				ids[i], w = segment(ctx, uint32(10+i), n)
				Expect(w.Close()).To(Succeed())
			}
			want := make([]uint64, len(sealed))
			for i, j := range sealed {
				want[i] = ids[j]
			}
			Expect(switched()).To(ConsistOf(want))
		},
		Entry("at the bound", 10, []int{6, 4}, []int{}),
		Entry("one past the bound", 10, []int{6, 5}, []int{0}),
		Entry("the largest first", 10, []int{3, 6, 4}, []int{1}),
		Entry("until the rest fit", 3, []int{4, 2, 5}, []int{2, 0}),
		Entry("equal counts in order of identity", 10, []int{5, 5, 3}, []int{0}),
	)

	It("Should count no pointer of a held segment", func(ctx SpecContext) {
		start(10)
		_, held := segment(ctx, 10, 8)
		_, w := segment(ctx, 11, 6)
		Expect(w.Close()).To(Succeed())
		Expect(switched()).To(BeEmpty())
		Expect(held.Close()).To(Succeed())
	})

	It("Should never seal the segment that a takeover gives a writer in the step of "+
		"a switch", func(ctx SpecContext) {
		for range 50 {
			start(1)
			id, w := segment(ctx, 10, 4)
			Expect(w.Close()).To(Succeed())
			opened := make(chan *state.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(
					s.OpenWriter(ctx, clockWriter(200, false, 10)),
				)
			}()
			ids := switched()
			var later *state.Writer
			Eventually(opened).Should(Receive(&later))
			_, held := MustSucceed2(later.Held(10))
			Expect(held).To(Equal(!slices.Contains(ids, id)))
			Expect(later.Close()).To(Succeed())
		}
	})
})
