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
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cursor", func() {
	var s *state.State
	BeforeEach(func() {
		a, h := &appended{}, head(5, 3)
		s = MustSucceed(state.Open(config(a), h))
		a.s, a.seq = s, h.Sequence
		DeferCleanup(run(s))
	})
	open := func(cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(context.Background(), cfg))
	}
	// data opens a writer of key 6 against the stamps of clock 5 from 150.
	data := func() *state.Writer {
		GinkgoHelper()
		return open(state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 150,
		})
	}
	next := telem.NewAlignment(3, 7)

	It(
		"Should return the alignment that the writer of the clock published last",
		func() {
			clock := open(clockWriter(100, false, 5))
			clock.Publish(telem.NewAlignment(3, 2))
			clock.Publish(next)
			cursor, ok := MustSucceed2(data().Cursor(150))
			Expect(ok).To(BeTrue())
			Expect(cursor.Next).To(Equal(next))
		},
	)

	It("Should return where the uncommitted stamps of the writer of the clock lie",
		func() {
			clock := open(clockWriter(100, false, 5))
			id := MustSucceed(clock.NewSegment(5))
			n := MustSucceed(clock.NewAlignment())
			clock.Publish(telem.NewAlignment(n, 3))
			d := data()
			before, ok := MustSucceed2(d.Cursor(150))
			Expect(ok).To(BeTrue())
			Expect(before.Uncommitted).To(Equal(telem.NewAlignment(n, 0)))
			Expect(before.Segment.ID).To(Equal(id))
			Expect(before.Segment.Length).To(BeZero())
			Expect(
				clock.Commit(nil, commit(2, n, 0, 100, 101, slot(id, 16))),
			).Error().To(Succeed())
			after, ok := MustSucceed2(d.Cursor(150))
			Expect(ok).To(BeTrue())
			Expect(after.Next).To(Equal(telem.NewAlignment(n, 3)))
			Expect(after.Uncommitted).To(Equal(telem.NewAlignment(n, 2)))
			Expect(after.Segment.ID).To(Equal(id))
			Expect(after.Segment.Length).To(Equal(uint32(16)))
			Expect(after.Segment.Pointers.Len()).To(BeZero())
			Expect(after.Same(before)).To(BeFalse())
		},
	)

	It("Should return the same Cursor while the writer of the clock only writes",
		func() {
			clock := open(clockWriter(100, false, 5))
			MustSucceed(clock.NewSegment(5))
			n := MustSucceed(clock.NewAlignment())
			clock.Publish(telem.NewAlignment(n, 1))
			d := data()
			first, _ := MustSucceed2(d.Cursor(150))
			clock.Publish(telem.NewAlignment(n, 2))
			second, _ := MustSucceed2(d.Cursor(150))
			Expect(second.Same(first)).To(BeTrue())
			Expect(second.Next).To(Equal(telem.NewAlignment(n, 2)))
		},
	)

	DescribeTable(
		"Should return no alignment",
		func(publish telem.Alignment, at telem.TimeStamp) {
			clock := open(clockWriter(100, false, 5))
			clock.Publish(publish)
			cursor, ok := MustSucceed2(data().Cursor(at))
			Expect(ok).To(BeFalse())
			Expect(cursor.Next).To(BeZero())
		},
		Entry(
			"before the writer of the clock publishes",
			telem.Alignment(0),
			telem.TimeStamp(150),
		),
		Entry("before the claim of the writer of the clock", next, telem.TimeStamp(99)),
	)

	It("Should return no alignment once the writer of the clock closes", func() {
		clock := open(clockWriter(100, false, 5))
		clock.Publish(next)
		Expect(clock.Close()).To(Succeed())
		_, ok := MustSucceed2(data().Cursor(150))
		Expect(ok).To(BeFalse())
	})

	It("Should return no alignment of the writer itself", func() {
		clock := open(clockWriter(100, false, 5))
		clock.Publish(next)
		_, ok := MustSucceed2(clock.Cursor(150))
		Expect(ok).To(BeFalse())
	})
})
