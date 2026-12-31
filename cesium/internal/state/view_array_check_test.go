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
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// In race and invariant builds, the state checks after each change of the views of a
// segment that the visible view and the durable view do not add to one array. These
// specs reach the changes in which one view takes the pointers of the other while the
// durable view still adds, with room left in its array.
var _ = Describe("Check: the arrays of the views of a segment", func() {
	var (
		a         *appended
		s         *state.State
		w         *state.Writer
		clk, data uint64
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(config(a), head(5, 3)))
		a.s = s
		run(s)
		w = MustSucceed(s.OpenWriter(
			context.Background(),
			clockWriter(100, false, 5, 6),
		))
		clk, data = MustSucceed(w.NewSegment(5)), MustSucceed(w.NewSegment(6))
	})
	// durable hands the state records as durable at the next sequence, and waits until
	// the state applies them.
	durable := func(records ...log.Record) {
		GinkgoHelper()
		Expect(a.durable(records)).To(Succeed())
		Expect(MustSucceed(s.Snapshot()).Sequence).To(BeNumerically(">=", a.last()))
		Expect(s.Err()).To(Succeed())
	}
	// next commits sample i of each segment at second i, in a new alignment, so that it
	// starts a new pointer.
	next := func(i uint32) *log.Commit {
		GinkgoHelper()
		stamp := int64(i) * int64(telem.SecondTS)
		c := commit(
			1,
			MustSucceed(w.NewAlignment()),
			0,
			stamp,
			stamp,
			slot(clk, 8*i),
			slot(data, 4*i),
		)
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		return c
	}
	// pointerOf returns the pointer of the data key that c, the commit of sample i,
	// adds.
	pointerOf := func(c *log.Commit, i uint32) state.Pointer {
		number := telem.Alignment(c.Alignment).DomainIndex()
		return pointer(number, 0, c.First, c.Last, 4*(i-1), 4, 1)
	}
	// visible returns the pointers of the data key that readers see.
	visible := func() []state.Pointer {
		GinkgoHelper()
		return pointerList(segments(s.Channel(6))[0].Pointers)
	}
	// stored returns the pointers of the data key in the durable view.
	stored := func() []state.Pointer {
		GinkgoHelper()
		return pointerList(segments(MustSucceed(s.Snapshot()).Channels[1])[0].Pointers)
	}

	DescribeTable("Should keep the views of a segment apart when a take back gives "+
		"the visible view the durable pointers", func(n uint32) {
		records := []log.Record{create(clk, 5, 5), create(data, 6, 5)}
		var want []state.Pointer
		for i := uint32(1); i <= n; i++ {
			c := next(i)
			records = append(records, c)
			want = append(want, pointerOf(c, i))
		}
		durable(records...)
		next(n + 1)
		seals, _ := MustSucceed2(w.TakeBack())
		Expect(seals).To(HaveLen(2))
		seg := segments(s.Channel(6))[0]
		Expect(seg.Sealed).To(BeTrue())
		Expect(pointerList(seg.Pointers)).To(Equal(want))
		Expect(stored()).To(Equal(want))
	},
		Entry("4 durable pointers", uint32(4)),
		Entry("6 durable pointers", uint32(6)),
	)

	It("Should keep the views of a segment apart when a durable Tombstone cuts the "+
		"durable pointers below a visible sample that no record covers yet, and "+
		"when its record then comes", func() {
		records := []log.Record{create(clk, 5, 5), create(data, 6, 5)}
		var want []state.Pointer
		for i := uint32(1); i <= 3; i++ {
			c := next(i)
			records = append(records, c)
			want = append(want, pointerOf(c, i))
		}
		durable(records...)
		pending := next(4)
		want = append(want[1:], pointerOf(pending, 4))
		durable(&log.Tombstone{Key: 6, Start: 0, End: int64(telem.SecondTS) + 1})
		Expect(visible()).To(Equal(want))
		durable(pending)
		Expect(visible()).To(Equal(want))
		Expect(stored()).To(Equal(want))
	})
})
