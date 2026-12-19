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

	// stamp opens a writer of clock 7 at first, commits one durable stamp there, and
	// returns the writer with the number of its stretch.
	stamp := func(first int64) (*state.Writer, uint32) {
		GinkgoHelper()
		w := open(clockWriter(first, false, 7))
		seg := MustSucceed(w.NewSegment(7))
		n := MustSucceed(w.NewAlignment())
		c := commit(1, n, 0, first, first, slot(seg, 8))
		Expect(w.Commit(nil, c)).Error().To(Succeed())
		Expect(a.durable([]log.Record{create(seg, 7, 7), c})).To(Succeed())
		return w, n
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

	It("Should report a stretch of the clock that it names, not of the clock of the "+
		"writer, as not ended while a writer of it is open or the clock keeps it",
		func() {
			w, n := stamp(200)
			Expect(data.Ended(n, telem.TimeRangeZero)).To(BeTrue())
			Expect(data.EndedOn(7, n, telem.TimeRangeZero, true)).To(BeFalse())
			Expect(data.EndedOn(7, n, telem.TimeRangeZero, false)).To(BeFalse())
			Expect(w.CloseKeeping(state.Stretch{Number: n, Next: 1, Last: 200})).
				To(Succeed())
			Expect(data.EndedOn(7, n, telem.TimeRangeZero, true)).To(BeFalse())
			Expect(data.EndedOn(7, n, telem.TimeRangeZero, false)).To(BeTrue())
		})

	It("Should report a stretch that the clock does not keep as not ended while an "+
		"open writer of the clock claims a time in gap", func() {
		w, n := stamp(200)
		Expect(w.Close()).To(Succeed())
		later := open(clockWriter(300, false, 7))
		claimed := telem.TimeRange{Start: 250, End: 301}
		Expect(data.EndedOn(7, n, claimed, false)).To(BeFalse())
		Expect(data.EndedOn(7, n, claimed, true)).To(BeFalse())
		free := telem.TimeRange{Start: 250, End: 300}
		Expect(data.EndedOn(7, n, free, false)).To(BeTrue())
		Expect(later.Close()).To(Succeed())
	})
})
