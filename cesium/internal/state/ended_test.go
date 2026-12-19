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

var _ = Describe("EndedOn", func() {
	var (
		a    *appended
		s    *state.State
		data *state.Writer
	)

	open := func(cfg state.WriterConfig) *state.Writer {
		GinkgoHelper()
		return MustSucceed(s.OpenWriter(context.Background(), cfg))
	}

	// stamp opens a writer of clock at first, commits one durable stamp there, and
	// returns the writer with the number of its stretch.
	stamp := func(clock uint32, first int64) (*state.Writer, uint32) {
		GinkgoHelper()
		w := open(clockWriter(first, false, clock))
		seg := MustSucceed(w.NewSegment(clock))
		n := MustSucceed(w.NewAlignment())
		c := commit(1, n, 0, first, first, slot(seg, 8))
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		Expect(a.durable([]log.Record{create(seg, clock, clock), c})).To(Succeed())
		return w, n
	}

	// keep closes w, a writer of the stretch n with one stamp at last, keeping it.
	keep := func(w *state.Writer, n uint32, last int64) {
		GinkgoHelper()
		Expect(w.CloseKeeping(state.Stretch{
			Number: n,
			Next:   1,
			Last:   telem.TimeStamp(last),
		})).To(Succeed())
	}

	// BeforeEach opens data, a writer of key 6 against the stamps of clock 5.
	BeforeEach(func() {
		a = &appended{}
		h := head(10, 4)
		s = MustSucceed(state.Open(config(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
		data = open(state.WriterConfig{
			Keys:  []state.WriterKey{{Key: 6, DataType: 4}},
			Clock: 5,
			Start: 100,
		})
	})

	It("Should report a stretch that a closed writer of the clock it names kept as "+
		"ended without kept, and as not ended with it", func() {
		w, n := stamp(7, 200)
		keep(w, n, 200)
		Expect(data.EndedOn(7, n, telem.TimeRangeZero, false)).To(BeTrue())
		Expect(data.EndedOn(7, n, telem.TimeRangeZero, true)).To(BeFalse())
		Expect(data.Ended(n, telem.TimeRangeZero)).To(BeTrue())
	})

	It("Should report a stretch of the clock it names as not ended without kept "+
		"while an open writer of that clock can stamp it or a time in gap", func() {
		w, n := stamp(7, 200)
		Expect(data.EndedOn(7, n, telem.TimeRangeZero, false)).To(BeFalse())
		Expect(w.Close()).To(Succeed())
		later := open(clockWriter(300, false, 7))
		claimed := telem.TimeRange{Start: 250, End: 301}
		Expect(data.EndedOn(7, n, claimed, false)).To(BeFalse())
		Expect(data.EndedOn(7, n, claimed, true)).To(BeFalse())
		free := telem.TimeRange{Start: 250, End: 300}
		Expect(data.EndedOn(7, n, free, false)).To(BeTrue())
		Expect(data.Ended(n, claimed)).To(BeTrue())
		Expect(later.Close()).To(Succeed())
	})

	DescribeTable(
		"Should answer with kept as Ended does for the clock of the writer",
		func(setup func() (uint32, telem.TimeRange), ended bool) {
			n, gap := setup()
			Expect(data.Ended(n, gap)).To(Equal(ended))
			Expect(data.EndedOn(0, n, gap, true)).To(Equal(ended))
			Expect(data.EndedOn(5, n, gap, true)).To(Equal(ended))
		},
		Entry(
			"while a writer of the stretch is open",
			func() (uint32, telem.TimeRange) {
				_, n := stamp(5, 200)
				return n, telem.TimeRangeZero
			},
			false,
		),
		Entry("once the clock keeps the stretch", func() (uint32, telem.TimeRange) {
			w, n := stamp(5, 200)
			keep(w, n, 200)
			return n, telem.TimeRangeZero
		}, false),
		Entry("once no writer or kept stretch holds it", func() (
			uint32,
			telem.TimeRange,
		) {
			w, n := stamp(5, 200)
			Expect(w.Close()).To(Succeed())
			return n, telem.TimeRangeZero
		}, true),
		Entry("while an open writer of the clock claims a time in gap", func() (
			uint32,
			telem.TimeRange,
		) {
			w, n := stamp(5, 200)
			Expect(w.Close()).To(Succeed())
			open(clockWriter(300, false, 5))
			return n, telem.TimeRange{Start: 250, End: 301}
		}, false),
	)
})
