// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package debounce_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/debounce"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Keyed", func() {
	Describe("KeyedConfig", func() {
		Describe("Validate", func() {
			It("Should reject a zero delay", func() {
				cfg := debounce.KeyedConfig[string]{
					Clock:    xtime.Real,
					Callback: func(context.Context, string) {},
				}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("delay")))
			})
			It("Should reject a nil callback", func() {
				cfg := debounce.KeyedConfig[string]{
					Delay: time.Millisecond,
					Clock: xtime.Real,
				}
				Expect(cfg.Validate()).To(MatchError(ContainSubstring("callback")))
			})
		})
	})

	Describe("NewKeyed", func() {
		It("Should return a validation error for an invalid config", func() {
			Expect(debounce.NewKeyed[string]()).Error().
				To(MatchError(ContainSubstring("delay")))
		})
	})

	Describe("Run", func() {
		var (
			clk   *timetestutil.Clock
			fired chan string
		)

		BeforeEach(func() {
			clk = &timetestutil.Clock{}
			fired = make(chan string, 16)
		})

		open := func(cfg debounce.KeyedConfig[string]) *debounce.Keyed[string] {
			GinkgoHelper()
			cfg.Clock = clk
			if cfg.Callback == nil {
				cfg.Callback = func(_ context.Context, key string) { fired <- key }
			}
			return MustSucceed(debounce.NewKeyed(cfg))
		}

		newKeyed := func(cfg debounce.KeyedConfig[string]) *debounce.Keyed[string] {
			GinkgoHelper()
			k := open(cfg)
			StartRun(k.Run)
			return k
		}

		It("Should fire the callback with the key after the delay", func() {
			k := newKeyed(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(fired).Should(Receive(Equal("a")))
		})

		It("Should fire a trigger made before Run starts", func() {
			k := open(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Consistently(fired, 20*time.Millisecond).ShouldNot(Receive())
			StartRun(k.Run)
			Eventually(fired).Should(Receive(Equal("a")))
		})

		It("Should coalesce rapid triggers into a single fire", func() {
			k := newKeyed(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(5 * time.Millisecond)
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(fired).Should(Receive(Equal("a")))
			Consistently(fired, 50*time.Millisecond, 10*time.Millisecond).
				ShouldNot(Receive())
		})

		It("Should track deadlines for different keys independently", func() {
			k := newKeyed(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(4 * time.Millisecond)
			Expect(k.Trigger("b")).To(Succeed())
			clk.Advance(6 * time.Millisecond)
			Eventually(fired).Should(Receive(Equal("a")))
			clk.Advance(4 * time.Millisecond)
			Eventually(fired).Should(Receive(Equal("b")))
		})

		It("Should cap the total delay under sustained triggers", func() {
			k := newKeyed(debounce.KeyedConfig[string]{
				Delay:    10 * time.Millisecond,
				MaxDelay: 25 * time.Millisecond,
			})
			for range 5 {
				Expect(k.Trigger("a")).To(Succeed())
				clk.Advance(5 * time.Millisecond)
			}
			Eventually(fired).Should(Receive(Equal("a")))
		})

		It("Should discard a pending fire on Forget", func() {
			k := newKeyed(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Trigger("a")).To(Succeed())
			k.Forget("a")
			clk.Advance(20 * time.Millisecond)
			Consistently(fired, 50*time.Millisecond, 10*time.Millisecond).
				ShouldNot(Receive())
		})

		It("Should run one callback at a time", func() {
			release := make(chan struct{})
			k := newKeyed(debounce.KeyedConfig[string]{
				Delay: 10 * time.Millisecond,
				Callback: func(_ context.Context, key string) {
					fired <- key
					<-release
				},
			})
			Expect(k.Trigger("a")).To(Succeed())
			Expect(k.Trigger("b")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(fired).Should(Receive())
			Consistently(fired, 50*time.Millisecond, 10*time.Millisecond).
				ShouldNot(Receive())
			release <- struct{}{}
			Eventually(fired).Should(Receive())
			close(release)
		})

		It("Should cancel the running callback of a key on its next fire", func() {
			causes := make(chan error, 2)
			k := newKeyed(debounce.KeyedConfig[string]{
				Delay: 10 * time.Millisecond,
				Callback: func(ctx context.Context, key string) {
					fired <- key
					<-ctx.Done()
					causes <- context.Cause(ctx)
				},
			})
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(fired).Should(Receive(Equal("a")))
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(
				causes,
			).Should(Receive(MatchError(ContainSubstring("superseded"))))
			Eventually(fired).Should(Receive(Equal("a")))
		})

		It("Should cancel running callbacks, wait for them, and fail later triggers "+
			"when ctx ends", func(ctx SpecContext) {
			var (
				started   = make(chan struct{})
				cancelled = make(chan struct{})
			)
			k := open(debounce.KeyedConfig[string]{
				Delay: 10 * time.Millisecond,
				Callback: func(ctx context.Context, _ string) {
					close(started)
					<-ctx.Done()
					close(cancelled)
				},
			})
			stop := StartRun(k.Run)
			Expect(k.Trigger("a")).To(Succeed())
			clk.Advance(10 * time.Millisecond)
			Eventually(started).Should(BeClosed())
			stop()
			Expect(cancelled).To(BeClosed())
			Expect(k.Trigger("b")).To(MatchError(debounce.ErrStopped))
		})

		It("Should return an error from a second Run", func(ctx SpecContext) {
			k := newKeyed(debounce.KeyedConfig[string]{Delay: 10 * time.Millisecond})
			Expect(k.Run(ctx)).To(MatchError(ContainSubstring("twice")))
		})
	})
})
