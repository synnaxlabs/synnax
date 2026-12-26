// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package loop_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/loop"
)

var _ = Describe("Loop", func() {
	var (
		steps chan struct{}
		ends  bool
		step  = func() bool {
			steps <- struct{}{}
			return ends
		}
		// open returns the loop of an owner that runs step and then calls Done with
		// its result.
		open = func(
			step func() bool, exec func(func()), after <-chan struct{},
		) (l *loop.Loop) {
			l = loop.New(func() { l.Done(step()) }, exec, after)
			return l
		}
		// start runs l, and returns the end of its context, its calls of stop, and the
		// end of Run.
		start = func(ctx context.Context, l *loop.Loop) (
			context.CancelFunc, <-chan struct{}, <-chan struct{},
		) {
			ctx, cancel := context.WithCancel(ctx)
			stops, ended := make(chan struct{}, 2), make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(ended)
				l.Run(ctx, func() { stops <- struct{}{} })
			}()
			return cancel, stops, ended
		}
	)
	BeforeEach(func() { steps, ends = make(chan struct{}, 10), false })

	It("Should run a step for a Wake before Run and for each one after a step", func(
		ctx SpecContext,
	) {
		l := open(step, nil, nil)
		l.Wake()
		cancel, _, ended := start(ctx, l)
		Eventually(steps).Should(Receive())
		l.Wake()
		Eventually(steps).Should(Receive())
		cancel()
		Eventually(ended).Should(BeClosed())
	})

	It("Should run one step for the Wakes that come during a step", func(
		ctx SpecContext,
	) {
		started, free := make(chan struct{}, 10), make(chan struct{})
		after := make(chan struct{})
		l := open(func() bool {
			started <- struct{}{}
			<-free
			return false
		}, nil, after)
		l.Wake()
		cancel, _, ended := start(ctx, l)
		Eventually(started).Should(Receive())
		l.Wake()
		l.Wake()
		l.Wake()
		close(free)
		Eventually(started).Should(Receive())
		Consistently(started).ShouldNot(Receive())
		cancel()
		close(after)
		Eventually(ended).Should(BeClosed())
		By("Running only the last step after the second one")
		Expect(started).To(HaveLen(1))
	})

	It("Should call stop once, before the last step", func(ctx SpecContext) {
		var calls []string
		l := open(func() bool {
			calls = append(calls, "step")
			return false
		}, nil, nil)
		runCtx, cancel := context.WithCancel(ctx)
		cancel()
		l.Run(runCtx, func() { calls = append(calls, "stop") })
		Expect(calls).To(Equal([]string{"stop", "step"}))
	})

	It("Should go on after its context ends until after closes", func(ctx SpecContext) {
		after := make(chan struct{})
		l := open(step, nil, after)
		cancel, stops, ended := start(ctx, l)
		cancel()
		Consistently(ended).ShouldNot(BeClosed())
		l.Wake()
		Eventually(steps).Should(Receive())
		Expect(stops).To(BeEmpty())
		close(after)
		Eventually(ended).Should(BeClosed())
		Expect(stops).To(HaveLen(1))
		Expect(steps).To(HaveLen(1))
	})

	It("Should not stop while its context is live, also once after closed", func(
		ctx SpecContext,
	) {
		after := make(chan struct{})
		close(after)
		l := open(step, nil, after)
		cancel, stops, ended := start(ctx, l)
		l.Wake()
		Eventually(steps).Should(Receive())
		Consistently(ended).ShouldNot(BeClosed())
		Expect(stops).To(BeEmpty())
		cancel()
		Eventually(ended).Should(BeClosed())
	})

	It("Should end at once with no stop when a step ends it", func(ctx SpecContext) {
		ends = true
		l := open(step, nil, make(chan struct{}))
		l.Wake()
		cancel, stops, ended := start(ctx, l)
		defer cancel()
		Eventually(ended).Should(BeClosed())
		Expect(stops).To(BeEmpty())
		Expect(steps).To(HaveLen(1))
	})

	It("Should run each step on the executor and wait for its end", func(
		ctx SpecContext,
	) {
		queue := make(chan func(), 10)
		l := open(step, func(f func()) { queue <- f }, nil)
		l.Wake()
		cancel, _, ended := start(ctx, l)
		var f func()
		Eventually(queue).Should(Receive(&f))
		l.Wake()
		Consistently(queue).ShouldNot(Receive())
		Expect(steps).To(BeEmpty())
		f()
		Expect(steps).To(HaveLen(1))
		Eventually(queue).Should(Receive(&f))
		cancel()
		f()
		Eventually(queue).Should(Receive(&f))
		f()
		Eventually(ended).Should(BeClosed())
		Expect(steps).To(HaveLen(3))
	})
})
