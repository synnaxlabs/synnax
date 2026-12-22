// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signal_test

import (
	"context"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
)

var errRoutineFailed = errors.New("routine failed")

func immediatelyReturnError(context.Context) error {
	return errRoutineFailed
}

func immediatelyPanic() error { panic("routine panicked") }

func immediatelyReturnNil(context.Context) error { return nil }

// goMaskedFailure starts a routine that returns context.Canceled once ctx is cancelled
// and closes siblingReturned, and a routine that returns errRoutineFailed once release
// closes.
func goMaskedFailure(
	ctx signal.Context,
) (release chan struct{}, siblingReturned <-chan struct{}) {
	release = make(chan struct{})
	returned := make(chan struct{})
	ctx.Go(func(ctx context.Context) error {
		<-ctx.Done()
		close(returned)
		return ctx.Err()
	})
	ctx.Go(func(context.Context) error {
		<-release
		return errRoutineFailed
	})
	return release, returned
}

var _ = Describe("Signal", func() {
	Describe("Coordination", func() {
		Describe("CancelOnFail", func() {
			It(
				"Should cancel the context when the first routine exits with an error",
				func() {
					ctx, cancel := signal.Isolated()
					ctx.Go(immediatelyReturnNil, signal.CancelOnFail())
					ctx.Go(immediatelyReturnError, signal.CancelOnFail())
					cancel()
					Expect(ctx.Wait()).To(MatchError(errRoutineFailed))
					Eventually(ctx.Stopped()).Should(BeClosed())
				},
			)
		})

		Context("Context already cancelled", func() {
			It("Should run the routine with the canceled context", func() {
				ctx, cancel := signal.Isolated()
				cancel()
				var routineErr error
				ctx.Go(func(ctx context.Context) error {
					routineErr = ctx.Err()
					return nil
				})
				Expect(ctx.Wait()).To(Succeed())
				Expect(routineErr).To(MatchError(context.Canceled))
			})

			It("Should release what the routine owns through its deferrals", func() {
				ctx, cancel := signal.Isolated()
				cancel()
				released := false
				ctx.Go(
					func(ctx context.Context) error { return ctx.Err() },
					signal.Defer(func() { released = true }),
				)
				Expect(ctx.Wait()).To(MatchError(context.Canceled))
				Expect(released).To(BeTrue())
			})

			It("Should stop and record the routine as canceled", func() {
				ctx, cancel := signal.Isolated()
				cancel()
				ctx.Go(
					func(ctx context.Context) error { return ctx.Err() },
					signal.WithKey("canceled"),
				)
				Expect(ctx.Wait()).To(MatchError(context.Canceled))
				Eventually(ctx.Stopped()).Should(BeClosed())
				routines := ctx.Routines()
				Expect(routines).To(HaveLen(1))
				Expect(routines[0].State).To(Equal(signal.RoutineStateContextCanceled))
				Expect(routines[0].FailureReason).ToNot(HaveOccurred())
			})
		})

		// Regression: when a routine fails with a genuine (non-context) error and
		// cancels the context, sibling routines return context.Canceled. The
		// underlying errgroup records only the first returned error, so a sibling's
		// context.Canceled can win the race and mask the real failure. Wait must still
		// surface the genuine failure rather than the incidental cancellation.
		Describe("Genuine failure masked by sibling cancellation", func() {
			It(
				"Should report the genuine failure when a sibling's context.Canceled is recorded first",
				func() {
					ctx, cancel := signal.Isolated()
					release, siblingReturned := goMaskedFailure(ctx)
					cancel()
					Eventually(siblingReturned).Should(BeClosed())
					close(release)
					Expect(ctx.Wait()).To(MatchError(errRoutineFailed))
				},
			)

			It(
				"Should let NewHardShutdown surface the genuine failure instead of skipping it as a cancellation",
				func() {
					ctx, cancel := signal.Isolated()
					release, siblingReturned := goMaskedFailure(ctx)
					go func() {
						<-siblingReturned
						close(release)
					}()
					closer := signal.NewHardShutdown(ctx, cancel)
					Expect(closer.Close()).To(MatchError(errRoutineFailed))
				},
			)
		})
	})

	Describe("Go Utilities", func() {
		Describe("GoRange", func() {
			It("Should range over a channel until the context is cancelled", func() {
				v := make(chan int, 3)
				ctx, cancel := signal.Isolated()
				var c atomic.Int32
				signal.GoRange(ctx, v, func(ctx context.Context, v int) error {
					c.Add(1)
					return nil
				})
				v <- 1
				v <- 2
				Eventually(c.Load).Should(Equal(int32(2)))
				cancel()
				v <- 3
				Expect(ctx.Wait()).To(MatchError(context.Canceled))
				Eventually(ctx.Stopped()).Should(BeClosed())
			})

			It("Should exit when the channel is closed", func() {
				v := make(chan int, 3)
				ctx, cancel := signal.Isolated()
				defer cancel()
				var c atomic.Int32
				signal.GoRange(ctx, v, func(ctx context.Context, v int) error {
					c.Add(1)
					return nil
				})
				v <- 1
				v <- 2
				Eventually(c.Load).Should(Equal(int32(2)))
				close(v)
				Expect(ctx.Wait()).To(Succeed())
				Eventually(ctx.Stopped()).Should(BeClosed())
			})

			It("Should exit if the function returns a non-nil error", func() {
				v := make(chan int, 3)
				ctx, cancel := signal.Isolated()
				defer cancel()
				var (
					c   atomic.Int32
					err = errors.New("routine failed")
				)
				signal.GoRange(ctx, v, func(ctx context.Context, v int) error {
					c.Add(1)
					return err
				})
				v <- 1
				v <- 2
				Eventually(c.Load).Should(Equal(int32(1)))
				Expect(ctx.Wait()).To(MatchError(err))
				Eventually(ctx.Stopped()).Should(BeClosed())
			})
		})

		Describe("GoTick", func() {
			It("Should tick until the context is cancelled", func() {
				ctx, cancel := signal.Isolated()
				defer cancel()
				var c atomic.Int32
				signal.GoTick(
					ctx,
					500*time.Microsecond,
					func(ctx context.Context, t time.Time) error {
						c.Add(1)
						return nil
					},
				)
				Eventually(
					c.Load,
				).Should(BeNumerically(">", int32(3)))
				cancel()
				Expect(ctx.Wait()).To(MatchError(context.Canceled))
				Eventually(ctx.Stopped()).Should(BeClosed())
			})
		})
	})

	Describe("GoOptions", func() {
		Describe("Defer", func() {
			It("Should defer a function until the routine exit", func() {
				ctx, cancel := signal.Isolated()
				defer cancel()
				var c atomic.Int32
				ctx.Go(immediatelyReturnNil, signal.Defer(func() {
					c.Add(1)
				}))
				Eventually(c.Load).Should(Equal(int32(1)))
				Expect(ctx.Wait()).To(Succeed())
				Eventually(ctx.Stopped()).Should(BeClosed())
			})
		})
	})

	Describe("Profiler Labels", func() {
		It("Should add a profiler label with the routine key", func() {
			ctx, cancel := signal.Isolated()
			defer cancel()
			ctx.Go(func(ctx context.Context) error {
				defer GinkgoRecover()
				v, ok := pprof.Label(ctx, "routine")
				Expect(ok).To(BeTrue())
				Expect(v).To(Equal("routine-1"))
				return nil
			}, signal.WithKey("routine-1"))
			Expect(ctx.Wait()).To(Succeed())
		})
	})

	Describe("Census", func() {
		It("Should return the routines running under the context", func() {
			ctx, cancel := signal.Isolated()
			defer cancel()
			ctx.Go(immediatelyReturnNil)
			Expect(ctx.Wait()).To(Succeed())
			Expect(ctx.Routines()).To(HaveLen(1))
		})
	})

	Describe("SendUnderContext", func() {
		It("Should send a value to the channel", func() {
			v := make(chan int, 1)
			Expect(signal.SendUnderContext(context.Background(), v, 1)).To(Succeed())
			Expect(v).To(Receive(Equal(1)))
		})

		It(
			"Should not send a value to the channel if the context is cancelled",
			func(specCtx SpecContext) {
				ctx, cancel := signal.WithTimeout(specCtx, 500*time.Microsecond)
				v := make(chan int)
				Expect(signal.SendUnderContext(ctx, v, 1)).
					To(MatchError(context.DeadlineExceeded))
				cancel()
				Expect(v).ToNot(Receive())
			},
		)
	})

	Describe("Panic recovery", func() {
		// We cannot test with a test case that a goroutine indeed panics when it is
		// instructed to propagate its panic since there is no way to capture a panic
		// in another goroutine. However, we have manually tested that it indeed
		// panics the whole program.
		// We can test all other cases where panics are recovered.

		It(
			"Should still propagate the panic error when there is no breaker even if the context is cancelled",
			func() {
				ctx, cancel := signal.Isolated()
				ctx.Go(func(ctx context.Context) error {
					panic("important error")
				}, signal.RecoverWithErrOnPanic())
				cancel()
				Expect(ctx.Wait()).To(MatchError(ContainSubstring("important error")))
			},
		)

		It("Should error a panic when instructed", func() {
			ctx, _ := signal.Isolated()
			ctx.Go(func(ctx context.Context) error {
				return immediatelyPanic()
			}, signal.RecoverWithErrOnPanic())

			Expect(ctx.Wait()).To(MatchError(ContainSubstring("routine panicked")))
		})

		It("Should not error when instructed to not error", func() {
			ctx, _ := signal.Isolated()
			ctx.Go(func(ctx context.Context) error {
				return immediatelyPanic()
			}, signal.RecoverWithoutErrOnPanic())

			Expect(ctx.Wait()).To(Succeed())
		})

		It("Should wrap an error panic with routine key", func() {
			ctx, _ := signal.Isolated()
			originalErr := errors.New("original panic error")
			ctx.Go(func(ctx context.Context) error {
				panic(originalErr)
			}, signal.RecoverWithErrOnPanic(), signal.WithKey("test-routine"))
			Expect(ctx.Wait()).To(SatisfyAll(
				MatchError(originalErr),
				MatchError(ContainSubstring("routine test-routine recovered")),
				MatchError(ContainSubstring("original panic error")),
			))
		})

		It("Should try to restart when instructed to", func() {
			var (
				counter int
				inc1    = func(context.Context) error {
					counter += 1
					panic("panicking once")
				}
			)

			ctx, _ := signal.Isolated()
			ctx.Go(
				inc1,
				signal.WithRetryOnPanic(100),
				signal.WithBaseRetryInterval(time.Millisecond),
				signal.RecoverWithErrOnPanic(),
			)

			Expect(ctx.Wait()).To(MatchError(ContainSubstring("panicking once")))
			Expect(counter).To(Equal(101))
		})

		It(
			"Should try to restart when instructed to and follow the panic policy",
			func() {
				var (
					counter = 0
					inc1    = func(context.Context) error {
						counter += 1
						panic("panicking once")
					}
				)

				ctx, _ := signal.Isolated()
				ctx.Go(
					inc1,
					signal.WithRetryOnPanic(100),
					signal.WithBaseRetryInterval(time.Millisecond),
					signal.RecoverWithoutErrOnPanic(),
				)

				Expect(ctx.Wait()).To(Succeed())
				Expect(counter).To(Equal(101))
			},
		)

		It("Should indefinitely restart", func() {
			var (
				done = make(chan struct{})
				wg   sync.WaitGroup
				f    = func(ctx context.Context) error {
					select {
					case <-ctx.Done():
						return nil
					default:
						panic("panicking")
					}
				}
			)

			ctx, cancel := signal.Isolated()
			ctx.Go(
				f,
				signal.WithRetryOnPanic(),
				signal.WithBaseRetryInterval(time.Millisecond),
			)

			wg.Go(func() {
				defer GinkgoRecover()
				Expect(ctx.Wait()).To(MatchError(context.Canceled))
				close(done)
			})

			cancel()
			wg.Wait()
			Eventually(done).Should(BeClosed())
		})

		It("Should report a restarted routine as running", func() {
			var (
				attempts atomic.Int32
				running  = make(chan struct{})
			)
			ctx, cancel := signal.Isolated()
			ctx.Go(
				func(ctx context.Context) error {
					if attempts.Add(1) == 1 {
						panic("panicking once")
					}
					close(running)
					<-ctx.Done()
					return ctx.Err()
				},
				signal.WithKey("retried"),
				signal.WithRetryOnPanic(),
				signal.WithBaseRetryInterval(time.Millisecond),
			)
			Eventually(running).Should(BeClosed())
			Expect(ctx.Routines()).To(ConsistOf(And(
				HaveField("Key", "retried"),
				HaveField("State", signal.RoutineStateRunning),
			)))
			cancel()
			Expect(ctx.Wait()).To(MatchError(context.Canceled))
		})
	})

	Describe("Breaker configuration", func() {
		It("Should return an invalid config error from Wait", func() {
			ctx, cancel := signal.Isolated()
			defer cancel()
			var called atomic.Bool
			ctx.Go(func(context.Context) error {
				called.Store(true)
				return nil
			}, signal.WithRetryOnPanic(-2))
			Expect(ctx.Wait()).To(MatchError(validate.ErrValidation))
			Expect(called.Load()).To(BeFalse())
			Eventually(ctx.Stopped()).Should(BeClosed())
		})

		It("Should run deferrals and cancel siblings on an invalid config", func() {
			ctx, cancel := signal.Isolated()
			defer cancel()
			ctx.Go(func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			})
			var deferred atomic.Bool
			ctx.Go(
				func(context.Context) error { return nil },
				signal.WithRetryOnPanic(-2),
				signal.CancelOnFail(),
				signal.Defer(func() { deferred.Store(true) }),
			)
			Expect(ctx.Wait()).To(MatchError(validate.ErrValidation))
			Expect(deferred.Load()).To(BeTrue())
		})

		It("Should return an invalid config error after a sibling cancels", func() {
			ctx, cancel := signal.Isolated()
			ctx.Go(func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			})
			cancel()
			Eventually(ctx.Stopped()).Should(BeClosed())
			ctx.Go(
				func(context.Context) error { return nil },
				signal.WithKey("invalid"),
				signal.WithRetryOnPanic(-2),
			)
			Expect(ctx.Wait()).To(MatchError(validate.ErrValidation))
			Expect(ctx.Routines()).To(ContainElement(And(
				HaveField("Key", "invalid"),
				HaveField("State", signal.RoutineStateFailed),
			)))
		})
	})

	Describe("Regression", func() {
		// This test was added to address the bug where if maxRestart is set, even in
		// the case where the goroutine did not panic, it would attempt to restart. This
		// is not the desired behavior since a goroutine should not attempt to restart
		// if it did not panic.
		It("Should NOT restart if there was not a panic - definite restart", func() {
			var (
				counter int
				f       = func(context.Context) error { counter += 1; return nil }
			)

			ctx, _ := signal.Isolated()
			ctx.Go(f, signal.WithRetryOnPanic(100))

			Expect(ctx.Wait()).To(Succeed())
			Expect(counter).To(Equal(1))
		})

		It("Should NOT restart if there was not a panic - infinite restart", func() {
			var (
				counter int
				f       = func(context.Context) error { counter += 1; return nil }
			)

			ctx, _ := signal.Isolated()
			ctx.Go(f, signal.WithRetryOnPanic())

			Expect(ctx.Wait()).To(Succeed())
			Expect(counter).To(Equal(1))
		})
	})

	Describe("Stopped", func() {
		It("Should not close while a routine runs its deferrals", func() {
			ctx, cancel := signal.Isolated()
			defer cancel()
			inDefer := make(chan struct{})
			release := make(chan struct{})
			ctx.Go(immediatelyReturnNil, signal.Defer(func() {
				close(inDefer)
				<-release
			}))
			Eventually(inDefer).Should(BeClosed())
			ctx.Go(immediatelyReturnNil)
			Consistently(ctx.Stopped(), 50*time.Millisecond).ShouldNot(BeClosed())
			close(release)
			Expect(ctx.Wait()).To(Succeed())
			Eventually(ctx.Stopped()).Should(BeClosed())
		})

		It("Should not close while a routine waits to retry after a panic", func() {
			ctx, cancel := signal.Isolated()
			var attempts atomic.Int32
			ctx.Go(func(ctx context.Context) error {
				if attempts.Add(1) == 1 {
					panic("first attempt")
				}
				<-ctx.Done()
				return ctx.Err()
			},
				signal.WithRetryOnPanic(),
				signal.WithBaseRetryInterval(100*time.Millisecond),
			)
			Eventually(attempts.Load).Should(Equal(int32(1)))
			ctx.Go(immediatelyReturnNil)
			Consistently(ctx.Stopped(), 50*time.Millisecond).ShouldNot(BeClosed())
			cancel()
			Expect(ctx.Wait()).To(MatchError(context.Canceled))
			Eventually(ctx.Stopped()).Should(BeClosed())
		})
	})

	Describe("Shutdown Closers", func() {
		It(
			"NewHardShutdown should cancel context and wait for routines, skipping context.Canceled error",
			func() {
				ctx, cancel := signal.Isolated()
				done := make(chan struct{})
				ctx.Go(func(ctx context.Context) error {
					<-ctx.Done()
					close(done)
					return ctx.Err()
				})
				closer := signal.NewHardShutdown(ctx, cancel)
				// context.Canceled should be skipped
				Expect(closer.Close()).To(Succeed())
				Eventually(done).Should(BeClosed())
				Eventually(ctx.Stopped()).Should(BeClosed())
			},
		)

		It("NewHardShutdown should return the error of a deferral", func() {
			ctx, cancel := signal.Isolated()
			ctx.Go(func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}, signal.DeferErr(func() error { return errRoutineFailed }))
			closer := signal.NewHardShutdown(ctx, cancel)
			Expect(closer.Close()).To(MatchError(errRoutineFailed))
		})

		It(
			"NewHardShutdown should return a deferral error after a context error",
			func() {
				ctx, cancel := signal.Isolated()
				ctx.Go(
					func(ctx context.Context) error {
						<-ctx.Done()
						return ctx.Err()
					},
					signal.DeferErr(func() error { return errRoutineFailed }),
					signal.DeferErr(func() error { return context.Canceled }),
				)
				closer := signal.NewHardShutdown(ctx, cancel)
				Expect(closer.Close()).To(MatchError(errRoutineFailed))
			},
		)

		It(
			"NewHardShutdown should return a deferral error joined with a context error",
			func() {
				ctx, cancel := signal.Isolated()
				ctx.Go(func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}, signal.DeferErr(func() error {
					return errors.Join(context.Canceled, errRoutineFailed)
				}))
				closer := signal.NewHardShutdown(ctx, cancel)
				err := closer.Close()
				Expect(err).To(MatchError(errRoutineFailed))
				Expect(err).ToNot(MatchError(context.Canceled))
			},
		)

		It(
			"NewGracefulShutdown should wait for routines and then cancel context",
			func() {
				ctx, cancel := signal.Isolated()
				release := make(chan struct{})
				exit := make(chan struct{})
				ctx.Go(func(ctx context.Context) error {
					select {
					case <-release:
						close(exit)
						return nil
					case <-ctx.Done():
					}
					return ctx.Err()
				})
				closer := signal.NewGracefulShutdown(ctx, cancel)
				close(release)
				Expect(closer.Close()).To(Succeed())
				Eventually(exit).Should(BeClosed())
				Eventually(ctx.Stopped()).Should(BeClosed())
			},
		)
	})
})
