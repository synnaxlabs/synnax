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
	"runtime"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xtime "github.com/synnaxlabs/x/time"
)

var _ = Describe("Uptime", func() {
	It("Should advance as the monotonic clock does while the host is awake", func() {
		outer := time.Now()
		first := xtime.Uptime()
		inner := time.Now()
		Eventually(func() time.Duration {
			return time.Since(inner)
		}).Should(BeNumerically(">", 5*time.Millisecond))
		least := time.Since(inner)
		second := xtime.Uptime()
		most := time.Since(outer)
		// The rate of the two clocks can differ, and Windows ticks every 0.5 ms or
		// more.
		Expect(
			second - first,
		).To(BeNumerically(">=", least-least/10-20*time.Millisecond))
		Expect(second - first).To(BeNumerically("<=", most+most/10+20*time.Millisecond))
	})

	It("Should not go back while other goroutines take the processor", func() {
		// A pause between the clock reads of a call must not put its result past the
		// end
		// of the call, where the next call would be lower.
		var (
			wg   sync.WaitGroup
			done = make(chan struct{})
		)
		for range 4 * runtime.GOMAXPROCS(0) {
			wg.Go(func() {
				for {
					select {
					case <-done:
						return
					default:
						xtime.Uptime()
					}
				}
			})
		}
		last := xtime.Uptime()
		for start := time.Now(); time.Since(start) < 200*time.Millisecond; {
			next := xtime.Uptime()
			Expect(next).To(BeNumerically(">=", last))
			last = next
		}
		close(done)
		wg.Wait()
	})
})

func BenchmarkUptime(b *testing.B) {
	for b.Loop() {
		xtime.Uptime()
	}
}
