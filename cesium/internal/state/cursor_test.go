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
		a := &appended{}
		s = MustSucceed(state.Open(config(a), head(5, 3)))
		a.s, a.seq = s, 3
		run(s)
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
			Expect(cursor).To(Equal(next))
		},
	)

	DescribeTable(
		"Should return no alignment",
		func(publish telem.Alignment, at telem.TimeStamp) {
			clock := open(clockWriter(100, false, 5))
			clock.Publish(publish)
			cursor, ok := MustSucceed2(data().Cursor(at))
			Expect(ok).To(BeFalse())
			Expect(cursor).To(BeZero())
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
