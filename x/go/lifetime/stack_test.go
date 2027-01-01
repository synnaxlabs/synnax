// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lifetime_test

import (
	"context"
	"runtime/pprof"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
)

// recorder runs a component that blocks until its context ends, and records the order
// in which the components see their context end.
type recorder struct {
	mu      sync.Mutex
	stopped []string
}

func (r *recorder) run(name string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		<-ctx.Done()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stopped = append(r.stopped, name)
		return nil
	}
}

func (r *recorder) order() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

var _ = Describe("Stack", func() {
	It("stops the newest lifetime first and waits for each run", func(ctx SpecContext) {
		var r recorder
		s := lifetime.NewStack()
		storage := s.Go(ctx, "storage", r.run("storage"), nil)
		service := s.Go(storage, "service", r.run("service"), nil)
		s.Go(service, "server", r.run("server"), nil)
		Expect(s.Stop(ctx)).To(Succeed())
		Expect(r.order()).To(Equal([]string{"server", "service", "storage"}))
	})

	It("keeps the outer lifetimes running while an inner run drains", func(
		ctx SpecContext,
	) {
		var r recorder
		s := lifetime.NewStack()
		outer := s.Go(ctx, "outer", r.run("outer"), nil)
		var outerErr error
		s.Go(outer, "inner", func(ctx context.Context) error {
			<-ctx.Done()
			outerErr = outer.Err()
			return nil
		}, nil)
		Expect(s.Stop(ctx)).To(Succeed())
		Expect(outerErr).ToNot(HaveOccurred())
		Expect(r.order()).To(Equal([]string{"outer"}))
	})

	It("nests each lifetime inside the one before it", func(ctx SpecContext) {
		parent, cancel := context.WithCancel(ctx)
		var r recorder
		s := lifetime.NewStack()
		outer := s.Go(parent, "outer", r.run("outer"), nil)
		s.Go(outer, "inner", r.run("inner"), nil)
		cancel()
		Eventually(r.order).Should(ConsistOf("outer", "inner"))
		Expect(s.Stop(ctx)).To(Succeed())
	})

	It("labels each goroutine with the name of its run", func(ctx SpecContext) {
		label := make(chan string, 1)
		s := lifetime.NewStack()
		s.Go(ctx, "storage", func(ctx context.Context) error {
			v, _ := pprof.Label(ctx, "routine")
			label <- v
			<-ctx.Done()
			return nil
		}, nil)
		Eventually(label).Should(Receive(Equal("storage")))
		Expect(s.Stop(ctx)).To(Succeed())
	})

	Describe("Close", func() {
		It(
			"closes each lifetime after its run and before the next older run ends",
			func(
				ctx SpecContext,
			) {
				var r recorder
				closeFn := func(name string) func(context.Context) error {
					return func(context.Context) error {
						r.mu.Lock()
						defer r.mu.Unlock()
						r.stopped = append(r.stopped, name+" close")
						return nil
					}
				}
				s := lifetime.NewStack()
				storage := s.Go(ctx, "storage", r.run("storage"), closeFn("storage"))
				s.Go(storage, "service", r.run("service"), closeFn("service"))
				Expect(s.Stop(ctx)).To(Succeed())
				Expect(r.order()).To(Equal([]string{
					"service", "service close", "storage", "storage close",
				}))
			},
		)

		It("passes the ctx of Stop to each closer", func(ctx SpecContext) {
			stopCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			want, _ := stopCtx.Deadline()
			var got time.Time
			s := lifetime.NewStack()
			s.Go(ctx, "storage", func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			}, func(ctx context.Context) error {
				got, _ = ctx.Deadline()
				return nil
			})
			Expect(s.Stop(stopCtx)).To(Succeed())
			Expect(got).To(Equal(want))
		})

		It("closes a lifetime whose run failed", func(ctx SpecContext) {
			closed := false
			s := lifetime.NewStack()
			s.Go(ctx, "service", func(context.Context) error {
				return errors.New("disk full")
			}, func(context.Context) error {
				closed = true
				return nil
			})
			Eventually(s.Failed()).Should(BeClosed())
			Expect(s.Stop(ctx)).To(MatchError(ContainSubstring("service: disk full")))
			Expect(closed).To(BeTrue())
		})

		It("joins the close errors and closes the older lifetimes", func(
			ctx SpecContext,
		) {
			var r recorder
			s := lifetime.NewStack()
			flush := func(context.Context) error { return errors.New("flush failed") }
			storage := s.Go(ctx, "storage", r.run("storage"), flush)
			s.Go(storage, "service", r.run("service"), func(context.Context) error {
				return errors.New("table busy")
			})
			err := s.Stop(ctx)
			Expect(err).To(MatchError(ContainSubstring("service close: table busy")))
			Expect(err).To(MatchError(ContainSubstring("storage close: flush failed")))
			Expect(r.order()).To(Equal([]string{"service", "storage"}))
		})

		It("does not close a lifetime whose run did not return", func(
			ctx SpecContext,
		) {
			var (
				release = make(chan struct{})
				stuck   = make(chan struct{})
				closed  []string
			)
			DeferCleanup(func() {
				close(release)
				Eventually(stuck).Should(BeClosed())
			})
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			}, func(context.Context) error {
				closed = append(closed, "storage")
				return nil
			})
			service := s.Go(storage, "service", func(context.Context) error {
				defer close(stuck)
				<-release
				return nil
			}, func(context.Context) error {
				closed = append(closed, "service")
				return nil
			})
			s.Go(service, "server", func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			}, func(context.Context) error {
				closed = append(closed, "server")
				return nil
			})
			stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			Expect(s.Stop(stopCtx)).To(MatchError(context.DeadlineExceeded))
			Expect(closed).To(Equal([]string{"server"}))
		})
	})

	It("ends each lifetime with a cause that names it", func(ctx SpecContext) {
		causes := make(chan error, 1)
		s := lifetime.NewStack()
		s.Go(ctx, "storage", func(ctx context.Context) error {
			<-ctx.Done()
			causes <- context.Cause(ctx)
			return nil
		}, nil)
		Expect(s.Stop(ctx)).To(Succeed())
		Expect(causes).To(Receive(MatchError("storage stopped")))
	})

	It("re-raises a closer panic with its stack and closes no older lifetime", func(
		ctx SpecContext,
	) {
		storageClosed := false
		s := lifetime.NewStack()
		storage := s.Go(ctx, "storage", func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		}, func(context.Context) error {
			storageClosed = true
			return nil
		})
		s.Go(storage, "service", func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		}, func(context.Context) error { panic("disk gone") })
		Expect(func() { Expect(s.Stop(ctx)).To(Succeed()) }).To(PanicWith(And(
			ContainSubstring("service close: disk gone"),
			ContainSubstring("lifetime/stack_test.go"),
		)))
		Expect(storageClosed).To(BeFalse())
		Expect(s.Closed("service")).To(BeFalse())
	})

	Describe("Close deadline", func() {
		It("returns at the deadline and names a closer that did not return", func(
			ctx SpecContext,
		) {
			var (
				release       = make(chan struct{})
				closerReturns = make(chan struct{})
				storageClosed = false
				storageDone   = make(chan struct{})
			)
			DeferCleanup(func() {
				close(release)
				Eventually(closerReturns).Should(BeClosed())
			})
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", func(ctx context.Context) error {
				defer close(storageDone)
				<-ctx.Done()
				return nil
			}, func(context.Context) error {
				storageClosed = true
				return nil
			})
			s.Go(storage, "service", func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			}, func(context.Context) error {
				defer close(closerReturns)
				<-release
				return nil
			})
			stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			err := s.Stop(stopCtx)
			Expect(err).To(MatchError(context.DeadlineExceeded))
			Expect(err).To(MatchError(ContainSubstring(
				"service did not close, 1 older lifetime left open",
			)))
			Expect(err).ToNot(MatchError(ContainSubstring("storage")))
			Eventually(storageDone).Should(BeClosed())
			Expect(storageClosed).To(BeFalse())
			Expect(s.Closed("storage")).To(BeFalse())
		})

		It("ends the older lifetimes with the deadline error as the cause", func(
			ctx SpecContext,
		) {
			var (
				release = make(chan struct{})
				stuck   = make(chan struct{})
				causes  = make(chan error, 1)
			)
			DeferCleanup(func() {
				close(release)
				Eventually(stuck).Should(BeClosed())
			})
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", func(ctx context.Context) error {
				<-ctx.Done()
				causes <- context.Cause(ctx)
				return nil
			}, nil)
			s.Go(storage, "service", func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			}, func(context.Context) error {
				defer close(stuck)
				<-release
				return nil
			})
			stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			Expect(s.Stop(stopCtx)).To(MatchError(context.DeadlineExceeded))
			Eventually(causes).Should(Receive(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring("service did not close")),
			)))
		})
	})

	Describe("Closed", func() {
		run := func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		}
		closeNil := func(context.Context) error { return nil }
		It("reports a lifetime whose closer returned nil", func(ctx SpecContext) {
			s := lifetime.NewStack()
			s.Go(ctx, "storage", run, closeNil)
			Expect(s.Stop(ctx)).To(Succeed())
			Expect(s.Closed("storage")).To(BeTrue())
		})

		It(
			"reports a lifetime that closed after a newer closer failed with a deadline",
			func(
				ctx SpecContext,
			) {
				s := lifetime.NewStack()
				storage := s.Go(ctx, "storage", run, closeNil)
				s.Go(storage, "service", run, func(context.Context) error {
					return errors.Wrap(context.DeadlineExceeded, "flush")
				})
				Expect(s.Stop(ctx)).To(MatchError(context.DeadlineExceeded))
				Expect(s.Closed("storage")).To(BeTrue())
				Expect(s.Closed("service")).To(BeFalse())
			},
		)
	})

	Describe("Failed", func() {
		It("closes when a run returns an error", func(ctx SpecContext) {
			var r recorder
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", r.run("storage"), nil)
			s.Go(storage, "service", func(context.Context) error {
				return errors.New("disk full")
			}, nil)
			Eventually(s.Failed()).Should(BeClosed())
			Expect(s.Stop(ctx)).To(MatchError(ContainSubstring("service: disk full")))
			Expect(r.order()).To(Equal([]string{"storage"}))
		})

		It("stays open when a run returns nil before Stop", func(ctx SpecContext) {
			var (
				r        recorder
				returned = make(chan struct{})
			)
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", func(context.Context) error {
				close(returned)
				return nil
			}, nil)
			s.Go(storage, "service", r.run("service"), nil)
			Eventually(returned).Should(BeClosed())
			Consistently(s.Failed()).ShouldNot(BeClosed())
			Expect(r.order()).To(BeEmpty())
			Expect(s.Stop(ctx)).To(Succeed())
			Expect(r.order()).To(Equal([]string{"service"}))
		})
	})

	Describe("Await", func() {
		It("returns true once each channel closes", func(ctx SpecContext) {
			s := lifetime.NewStack()
			first, second := make(chan struct{}), make(chan struct{})
			awaited := make(chan bool, 1)
			go func() { awaited <- s.Await(ctx, first, second) }()
			close(first)
			Consistently(awaited).ShouldNot(Receive())
			close(second)
			Eventually(awaited).Should(Receive(BeTrue()))
		})

		It("returns false when ctx ends first", func(ctx SpecContext) {
			s := lifetime.NewStack()
			awaitCtx, cancel := context.WithCancel(ctx)
			cancel()
			Expect(s.Await(awaitCtx, make(chan struct{}))).To(BeFalse())
		})

		It("returns false when a run fails first", func(ctx SpecContext) {
			s := lifetime.NewStack()
			s.Go(ctx, "service", func(context.Context) error {
				return errors.New("disk full")
			}, nil)
			Expect(s.Await(ctx, make(chan struct{}))).To(BeFalse())
			Expect(s.Stop(ctx)).To(MatchError(ContainSubstring("service: disk full")))
		})
	})

	Describe("Deadline", func() {
		It("ends every lifetime and names the runs that did not return", func(
			ctx SpecContext,
		) {
			var (
				r       recorder
				release = make(chan struct{})
				stuck   = make(chan struct{})
			)
			DeferCleanup(func() {
				close(release)
				Eventually(stuck).Should(BeClosed())
			})
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", r.run("storage"), nil)
			service := s.Go(storage, "service", func(context.Context) error {
				defer close(stuck)
				<-release
				return nil
			}, nil)
			s.Go(service, "server", r.run("server"), nil)
			stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			err := s.Stop(stopCtx)
			Expect(err).To(MatchError(context.DeadlineExceeded))
			Expect(err).To(MatchError(ContainSubstring("service")))
			Expect(err).To(MatchError(ContainSubstring("did not return")))
			Expect(err).ToNot(MatchError(ContainSubstring("server")))
			Eventually(r.order).Should(Equal([]string{"server", "storage"}))
		})

		It("joins the errors of the runs that returned", func(ctx SpecContext) {
			release := make(chan struct{})
			stuck := make(chan struct{})
			DeferCleanup(func() {
				close(release)
				Eventually(stuck).Should(BeClosed())
			})
			s := lifetime.NewStack()
			storage := s.Go(ctx, "storage", func(context.Context) error {
				defer close(stuck)
				<-release
				return nil
			}, nil)
			s.Go(storage, "server", func(ctx context.Context) error {
				<-ctx.Done()
				return errors.New("drain failed")
			}, nil)
			stopCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer cancel()
			err := s.Stop(stopCtx)
			Expect(err).To(MatchError(ContainSubstring("server: drain failed")))
			Expect(err).To(MatchError(ContainSubstring(
				"storage did not return, 0 older lifetimes left open",
			)))
			Expect(err).To(MatchError(context.DeadlineExceeded))
		})
	})
})
