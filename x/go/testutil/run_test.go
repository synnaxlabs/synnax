// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sync/errgroup"
)

var _ = Describe("StartRun", func() {
	It("ends the run at cleanup and waits for it to return", func() {
		var returned atomic.Bool
		DeferCleanup(func() { Expect(returned.Load()).To(BeTrue()) })
		started := make(chan context.Context, 1)
		StartRun(func(ctx context.Context) error {
			started <- ctx
			<-ctx.Done()
			returned.Store(true)
			return nil
		})
		var runCtx context.Context
		Eventually(started).Should(Receive(&runCtx))
		Consistently(runCtx.Done()).ShouldNot(BeClosed())
	})

	It("returns once the run blocks", func() {
		var blocked atomic.Bool
		StartRun(func(ctx context.Context) error {
			blocked.Store(true)
			<-ctx.Done()
			return nil
		})
		Expect(blocked.Load()).To(BeTrue())
	})

	It("ends the run when stop is called", func() {
		var returned atomic.Bool
		stop := StartRun(func(ctx context.Context) error {
			<-ctx.Done()
			returned.Store(true)
			return nil
		})
		stop()
		Expect(returned.Load()).To(BeTrue())
	})

	It("accepts an error that satisfies the matchers", func() {
		StartRun(func(ctx context.Context) error {
			<-ctx.Done()
			return errors.New("stopped")
		}, MatchError("stopped"))
	})

	It("fails when the run returns an error and there are no matchers", func() {
		var failures *[]string
		DeferCleanup(func() { Expect(*failures).To(HaveLen(1)) })
		failures = interceptCleanupFailures()
		StartRun(func(context.Context) error { return errors.New("failed") })
	})

	Describe("From a setup node", func() {
		var runCtx context.Context
		BeforeEach(func(ctx SpecContext) {
			started := make(chan context.Context, 1)
			StartRun(func(ctx context.Context) error {
				started <- ctx
				<-ctx.Done()
				return nil
			})
			Eventually(started).WithContext(ctx).Should(Receive(&runCtx))
		})

		It("keeps the run going after the setup node ends", func() {
			Expect(runCtx.Err()).To(Succeed())
		})
	})
})

var _ = Describe("GoRun", func() {
	DescribeTable(
		"adds the states of the goroutines of the run to each progress report while "+
			"it waits",
		func(start func(run func(ctx context.Context) error)) {
			added := func() []string {
				var reports []string
				for _, r := range CurrentSpecReport().ProgressReports {
					reports = append(reports, r.AdditionalReports...)
				}
				return reports
			}
			var first, second sync.Mutex
			first.Lock()
			second.Lock()
			unlockFirst := sync.OnceFunc(first.Unlock)
			go func() {
				defer GinkgoRecover()
				defer second.Unlock()
				defer unlockFirst()
				Eventually(added).WithTimeout(10 * time.Second).Should(ContainElement(
					SatisfyAll(
						ContainSubstring("have not settled"),
						ContainSubstring("[sync.Mutex.Lock]"),
					),
				))
				unlockFirst()
				// The run now waits for its end, and a goroutine it started waits
				// for second.
				Eventually(added).WithTimeout(10 * time.Second).Should(ContainElement(
					SatisfyAll(
						ContainSubstring("[chan receive]"),
						ContainSubstring("[sync.Mutex.Lock]"),
					),
				))
			}()
			start(func(ctx context.Context) error {
				first.Lock()
				defer first.Unlock()
				locked := make(chan struct{})
				go func() {
					second.Lock()
					defer second.Unlock()
					close(locked)
				}()
				<-ctx.Done()
				<-locked
				return nil
			})
			Eventually(func() []string {
				reports := CurrentSpecReport().ProgressReports
				return reports[len(reports)-1].AdditionalReports
			}).WithTimeout(10 * time.Second).Should(BeEmpty())
		},
		Entry(
			"from StartRun",
			PollProgressAfter(100*time.Millisecond),
			PollProgressInterval(100*time.Millisecond),
			func(run func(ctx context.Context) error) { StartRun(run) },
		),
		Entry(
			"from GoRun under the context that Ginkgo ends at cleanup",
			PollProgressAfter(100*time.Millisecond),
			PollProgressInterval(100*time.Millisecond),
			func(run func(ctx context.Context) error) {
				DeferCleanup(GoRun(GinkgoT().Context(), run))
			},
		),
	)

	It("returns the error of the run from every stop", func(ctx SpecContext) {
		var blocked atomic.Bool
		stop := GoRun(ctx, func(ctx context.Context) error {
			blocked.Store(true)
			<-ctx.Done()
			return errors.New("stopped")
		})
		Expect(blocked.Load()).To(BeTrue())
		Expect(stop()).To(MatchError("stopped"))
		Expect(stop()).To(MatchError("stopped"))
	})

	It("returns once the goroutines that the run nests are blocked", func(
		ctx SpecContext,
	) {
		var nestedStarted atomic.Bool
		stop := GoRun(ctx, func(ctx context.Context) error {
			var g errgroup.Group
			g.Go(func() error {
				g.Go(func() error {
					nestedStarted.Store(true)
					<-ctx.Done()
					return nil
				})
				<-ctx.Done()
				return nil
			})
			return g.Wait()
		})
		Expect(nestedStarted.Load()).To(BeTrue())
		Expect(stop()).To(Succeed())
	})

	It("waits for a run that waits for a lock before it starts a goroutine", func(
		ctx SpecContext,
	) {
		var (
			mu           sync.Mutex
			childStarted atomic.Bool
		)
		mu.Lock()
		time.AfterFunc(50*time.Millisecond, mu.Unlock)
		stop := GoRun(ctx, func(ctx context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			var g errgroup.Group
			g.Go(func() error {
				childStarted.Store(true)
				<-ctx.Done()
				return nil
			})
			return g.Wait()
		})
		Expect(childStarted.Load()).To(BeTrue())
		Expect(stop()).To(Succeed())
	})

	It("waits for a goroutine that the run starts after a short sleep", func(
		ctx SpecContext,
	) {
		var childStarted atomic.Bool
		stop := GoRun(ctx, func(ctx context.Context) error {
			time.Sleep(100 * time.Microsecond)
			var g errgroup.Group
			g.Go(func() error {
				childStarted.Store(true)
				<-ctx.Done()
				return nil
			})
			return g.Wait()
		})
		Expect(childStarted.Load()).To(BeTrue())
		Expect(stop()).To(Succeed())
	})

	It("puts the goroutines that the run starts in the baseline of a later leak "+
		"check", func(ctx SpecContext) {
		var failures *[]string
		DeferCleanup(func() { Expect(*failures).To(BeEmpty()) })
		failures = interceptCleanupFailures()
		DeferCleanup(GoRun(ctx, func(ctx context.Context) error {
			var g errgroup.Group
			for range 8 {
				g.Go(func() error {
					g.Go(func() error {
						<-ctx.Done()
						return nil
					})
					<-ctx.Done()
					return nil
				})
			}
			return g.Wait()
		}))
		ShouldNotLeakGoroutines()
	})

	It("leaves a goroutine that outlives the run to the leak check", func(
		ctx SpecContext,
	) {
		block := make(chan struct{})
		done := make(chan struct{})
		var failures *[]string
		DeferCleanup(func() {
			close(block)
			Eventually(done).Should(BeClosed())
			Expect(*failures).To(ConsistOf(SatisfyAll(
				ContainSubstring("not to leak 1 goroutines"),
				ContainSubstring("run_test.go"),
			)))
		})
		failures = interceptCleanupFailures()
		ShouldNotLeakGoroutines()
		stop := GoRun(ctx, func(ctx context.Context) error {
			go func() {
				defer close(done)
				<-block
			}()
			<-ctx.Done()
			return nil
		})
		Expect(stop()).To(Succeed())
	})

	It("returns once a goroutine with pprof labels is blocked", func(ctx SpecContext) {
		stop := GoRun(ctx, func(ctx context.Context) error {
			pprof.Do(
				ctx,
				pprof.Labels("routine", "labeled"),
				func(ctx context.Context) {
					<-ctx.Done()
				},
			)
			return nil
		})
		Expect(stop()).To(Succeed())
	})

	It("waits until the run settles while its context has not ended", func() {
		var mu sync.Mutex
		mu.Lock()
		unlock := sync.OnceFunc(mu.Unlock)
		DeferCleanup(unlock)
		returned := make(chan func() error, 1)
		go func() {
			defer GinkgoRecover()
			returned <- GoRun(context.Background(), func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				return nil
			})
		}()
		Consistently(returned).WithTimeout(200 * time.Millisecond).ShouldNot(Receive())
		unlock()
		var stop func() error
		Eventually(returned).Should(Receive(&stop))
		Expect(stop()).To(Succeed())
	})

	It("panics with the states of a run that has not settled by its deadline", func(
		ctx SpecContext,
	) {
		var mu sync.Mutex
		mu.Lock()
		DeferCleanup(mu.Unlock)
		runCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		Expect(func() {
			GoRun(runCtx, func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				return nil
			})
		}).To(PanicWith(MatchError(SatisfyAll(
			MatchRegexp(`did not settle within \d+ms`),
			ContainSubstring("[sync.Mutex.Lock]"),
		))))
	})

	It(
		"removes the states of the goroutines of the run from progress reports when it "+
			"panics",
		func(ctx SpecContext) {
			var mu sync.Mutex
			mu.Lock()
			DeferCleanup(mu.Unlock)
			runCtx, cancel := context.WithCancel(ctx)
			cancel()
			Expect(func() {
				GoRun(runCtx, func(context.Context) error {
					mu.Lock()
					defer mu.Unlock()
					return nil
				})
			}).To(PanicWith(MatchError(ContainSubstring("did not settle"))))
			before := len(CurrentSpecReport().ProgressReports)
			Eventually(func(g Gomega) {
				reports := CurrentSpecReport().ProgressReports
				g.Expect(len(reports)).To(BeNumerically(">", before))
				g.Expect(reports[len(reports)-1].AdditionalReports).To(BeEmpty())
			}).WithTimeout(10 * time.Second).Should(Succeed())
		},
		PollProgressAfter(100*time.Millisecond),
		PollProgressInterval(100*time.Millisecond),
	)
})
