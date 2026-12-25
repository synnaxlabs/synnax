// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("TimeStamp", func() {
	Describe("Now", func() {
		It("Should return the current time", func() {
			// time.Now moves only on each system tick on Windows, so each bound
			// gets one tick of slack.
			const tick = 20 * time.Millisecond
			before := time.Now()
			now := telem.Now().Time()
			after := time.Now()
			Expect(now).To(BeTemporally(">=", before.Add(-tick)))
			Expect(now).To(BeTemporally("<=", after.Add(tick)))
		})

		It("Should advance in steps finer than 0.1 ms", func() {
			const limit = 100 * telem.Microsecond
			// A paused goroutine lengthens one step, so only the finest step counts. A
			// CI VM clock can tick coarsely for a few milliseconds, so the budget is
			// clock time, not a sample count.
			finest := telem.TimeSpanMax
			start := time.Now()
			prev := telem.Now()
			for finest >= limit && time.Since(start) < time.Second {
				now := telem.Now()
				if step := prev.Span(now); step > 0 {
					finest, prev = min(finest, step), now
				}
			}
			Expect(finest).To(BeNumerically("<", limit))
		})
	})

	Describe("NewTimeStamp", func() {
		It(
			"Should construct a timestamp with nanosecond precision from a time.Time",
			func() {
				t := time.Now()
				ts := telem.NewTimeStamp(t)
				Expect(ts).To(Equal(telem.TimeStamp(t.UnixNano())))
				Expect(ts.Time()).To(BeTemporally("==", t))
			},
		)
	})

	Describe("Since", func() {
		It("Should return a positive TimeSpan for a timestamp in the past", func() {
			past := telem.Now().Add(-telem.Second)
			elapsed := telem.Since(past)
			Expect(elapsed).To(BeNumerically(">=", telem.Second))
			Expect(elapsed).To(BeNumerically("<", 2*telem.Second))
		})

		It("Should return approximately zero for a timestamp equal to now", func() {
			now := telem.Now()
			elapsed := telem.Since(now)
			Expect(elapsed).To(BeNumerically(">=", 0))
			Expect(elapsed).To(BeNumerically("<=", now.Span(telem.Now())))
		})

		It("Should return a negative TimeSpan for a timestamp in the future", func() {
			future := telem.Now().Add(telem.Second)
			elapsed := telem.Since(future)
			Expect(elapsed).To(BeNumerically("<", 0))
			Expect(elapsed).To(BeNumerically(">", -2*telem.Second))
		})
	})
})
