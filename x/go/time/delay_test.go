// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package time_test

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Delay", func() {
	const (
		second = time.Second
		// latency is the usual delay of the link in these specs.
		latency = 10 * time.Millisecond
		// skew is how far the clock of the receiver is ahead of that of the sender.
		skew = 5 * time.Hour
	)
	var delay *xtime.Delay
	// send observes a message that left at sent and took extra longer than usual.
	send := func(sent, extra time.Duration) time.Duration {
		return delay.Observe(sent, sent+skew+latency+extra)
	}
	BeforeEach(func() { delay = &xtime.Delay{} })

	DescribeTable(
		"Should cancel the difference of the clocks",
		func(skew time.Duration) {
			Expect(delay.Observe(second, second+skew)).To(BeZero())
			Expect(delay.Observe(2*second, 2*second+skew+3*second)).
				To(BeNumerically("~", 3*second, 5*time.Millisecond))
		},
		Entry("receiver ahead", 5*time.Hour),
		Entry("receiver behind", -5*time.Hour),
		Entry("same", time.Duration(0)),
	)

	It("Should give each message that a stalled link held its own delay", func() {
		Expect(send(0, 0)).To(BeZero())
		for i := range 12 {
			sent := time.Duration(i+1) * second
			Expect(send(sent, 13*second-sent)).
				To(BeNumerically("~", 13*second-sent, 20*time.Millisecond))
		}
		Expect(send(14*second, 0)).To(BeZero())
	})

	It("Should see a stall that lasts longer than its windows", func() {
		Expect(send(0, 0)).To(BeZero())
		Expect(send(second, 10*time.Minute)).
			To(BeNumerically("~", 10*time.Minute, 5*time.Millisecond))
	})

	It("Should see a delay after a long quiet spell", func() {
		Expect(send(0, 0)).To(BeZero())
		Expect(send(10*time.Minute, 12*second)).
			To(BeNumerically("~", 12*second, second))
	})

	It("Should give too little, not too much, after a slow first message", func() {
		Expect(send(0, 8*second)).To(BeZero())
		Expect(send(second, 8*second)).To(BeZero())
		Expect(send(2*second, 0)).To(BeZero())
		Expect(send(3*second, 4*second)).
			To(BeNumerically("~", 4*second, 5*time.Millisecond))
	})

	It("Should not age a message after both hosts count a sleep of the sender", func() {
		Expect(send(0, 0)).To(BeZero())
		Expect(send(time.Hour, 0)).To(BeZero())
		Expect(send(time.Hour+second, 0)).To(BeZero())
	})

	It("Should start again with a new stream", func() {
		Expect(send(0, 0)).To(BeZero())
		delay = &xtime.Delay{}
		Expect(send(second, 30*second)).To(BeZero())
	})

	It("Should not age a message for one that overtook it", func() {
		Expect(send(2*second, 0)).To(BeZero())
		Expect(send(second, 0)).To(BeZero())
		Expect(send(3*second, 0)).To(BeZero())
	})

	DescribeTable("Should not age a message for the drift of the clocks",
		func(gap time.Duration, rate float64) {
			for i := range 200 {
				sent := time.Duration(i) * gap
				received := sent + time.Duration(rate*float64(sent))
				Expect(delay.Observe(sent, received)).To(BeZero())
			}
		},
		Entry("busy stream, slow sender", 100*time.Millisecond, 9e-4),
		Entry("quiet stream, slow sender", 24*time.Hour, 9e-4),
	)

	It("Should add at most the drift of two windows when the sender is fast", func() {
		for i := range 2000 {
			sent := time.Duration(i) * 100 * time.Millisecond
			received := sent - time.Duration(9e-4*float64(sent))
			Expect(delay.Observe(sent, received)).
				To(BeNumerically("<", 150*time.Millisecond))
		}
	})

	It(
		"Should recover within two windows when the clock of the sender stopped",
		func() {
			for i := range 10 {
				Expect(send(time.Duration(i)*second, 0)).To(BeZero())
			}
			// The offset grows for good, as it does when a virtual machine pauses.
			var late time.Duration
			for i := range 120 {
				sent := time.Duration(i+10) * second
				if send(sent, 40*second) > 0 {
					late = sent
				}
			}
			Expect(late).To(BeNumerically("<=", 70*second))
		},
	)

	It("Should not age a message when the clock of the receiver stopped", func() {
		Expect(send(0, 0)).To(BeZero())
		Expect(send(second, -40*second)).To(BeZero())
		Expect(send(2*second, -40*second)).To(BeZero())
	})
})

func BenchmarkDelay(b *testing.B) {
	var (
		delay xtime.Delay
		sent  time.Duration
	)
	for b.Loop() {
		sent += time.Millisecond
		delay.Observe(sent, sent)
	}
}
