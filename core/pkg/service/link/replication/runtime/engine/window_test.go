// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Window", func() {
	DescribeTable("Should follow the time that a part took",
		func(span telem.TimeSpan, took time.Duration, next telem.TimeSpan) {
			w := engine.Window{Span: span, Min: telem.Second}
			w.Took(took)
			Expect(w.Span).To(Equal(next))
		},
		Entry("of a minute", telem.Hour, time.Minute, telem.Hour),
		Entry("that was short", telem.Hour, 30*time.Second, 2*telem.Hour),
		Entry("that was long", telem.Hour, 2*time.Minute, 30*telem.Minute),
		Entry("of no time", telem.Hour, time.Duration(0), 8*telem.Hour),
		Entry("of a day", telem.Hour, 24*time.Hour, telem.Hour/8),
		Entry("at the shortest", telem.Second, time.Hour, telem.Second),
		Entry("at the longest", 100*telem.Day, time.Second, 100*telem.Day),
	)

	It("Should start again with the shortest part after a reset", func() {
		w := engine.Window{Span: telem.Day, Min: telem.Second}
		w.Reset()
		Expect(w.Span).To(Equal(telem.Second))
	})

	It("Should halve down to the shortest part", func() {
		w := engine.Window{Span: 3 * telem.Second, Min: telem.Second}
		Expect(w.Halve()).To(BeTrue())
		Expect(w.Span).To(Equal(1500 * telem.Millisecond))
		Expect(w.Halve()).To(BeTrue())
		Expect(w.Span).To(Equal(telem.Second))
		Expect(w.Halve()).To(BeFalse())
		Expect(w.Span).To(Equal(telem.Second))
	})
})
