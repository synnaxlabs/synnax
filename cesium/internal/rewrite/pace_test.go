// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rewrite_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/x/telem"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Pace", func() {
	var (
		clock *timetestutil.Clock
		begin time.Time
	)
	BeforeEach(func() {
		begin = time.Unix(100, 0)
		clock = timetestutil.NewClock(begin)
	})

	Describe("Limiter", func() {
		It("Should return when the work counted so far fits the rate", func() {
			l := rewrite.NewLimiter(clock, 100)
			Expect(l.Reserve(200)).To(Equal(begin.Add(2 * time.Second)))
			Expect(l.Reserve(100)).To(Equal(begin.Add(3 * time.Second)))
			clock.Advance(10 * time.Second)
			Expect(l.Reserve(100)).To(Equal(begin.Add(11 * time.Second)))
		})

		It("Should count only later work at a new rate", func() {
			l := rewrite.NewLimiter(clock, 100)
			l.Reserve(200)
			l.SetRate(200)
			Expect(l.Reserve(200)).To(Equal(begin.Add(3 * time.Second)))
			l.SetRate(50)
			Expect(l.Reserve(100)).To(Equal(begin.Add(5 * time.Second)))
		})
	})

	Describe("Pacer", func() {
		It("Should wait for the work of each owner of its limiter", func(
			ctx SpecContext,
		) {
			l := rewrite.NewLimiter(clock, 100)
			l.Reserve(200)
			done, p := make(chan error, 1), rewrite.NewPacer(clock, l)
			go func() { done <- p.Pace(ctx, 100) }()
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(2 * time.Second)
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			clock.Advance(time.Second)
			Eventually(done).Should(Receive(Succeed()))
		})

		It("Should return the error of a context that ends during the wait", func(
			specCtx SpecContext,
		) {
			ctx, cancel := context.WithCancel(specCtx)
			done := make(chan error, 1)
			p := rewrite.NewPacer(clock, rewrite.NewLimiter(clock, 100))
			go func() { done <- p.Pace(ctx, 100) }()
			Eventually(clock.Pending).Should(Equal(1))
			cancel()
			Eventually(done).Should(Receive(MatchError(context.Canceled)))
			Expect(p.Wait(ctx, begin)).To(MatchError(context.Canceled))
		})
	})

	Describe("GCConfig", func() {
		whole := rewrite.GCConfig{
			TryInterval: time.Second, Threshold: 0.2, Rate: 100, Waiting: 10,
		}

		It("Should take each field that the override sets", func() {
			Expect(rewrite.GCConfig{}.Override(whole)).To(Equal(whole))
			Expect(whole.Override(rewrite.GCConfig{})).To(Equal(whole))
			Expect(whole.Override(rewrite.GCConfig{Waiting: 5}).Waiting).
				To(Equal(telem.Size(5)))
		})
	})
})
