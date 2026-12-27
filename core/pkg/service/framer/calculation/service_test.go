// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	Describe("Run", func() {
		var svc *calculation.Service
		BeforeEach(func(ctx SpecContext) {
			svc = DeferClose(MustSucceed(calculation.OpenService(ctx, config)))
		})
		// open creates a calculation of twice base, and requests it from svc.
		open := func(ctx context.Context) (
			base, output channel.Channel,
			w source,
			out stream,
		) {
			GinkgoHelper()
			base = virtual(ctx, telem.Int64T)
			output = calculate(ctx, "return %s * 2", base)
			openRequest(ctx, svc, output)
			return base, output, openSource(ctx, []channel.Channel{base}),
				openStream(output)
		}

		It("Should start a calculation requested before Run", func(ctx SpecContext) {
			base, output, w, out := open(ctx)
			StartRun(svc.Run)
			w.writeUntil(base, ints(1, 2), out, output, ints(2, 4))
		})

		It("Should fail a request after Run returns", func(ctx SpecContext) {
			output := calculate(ctx, "return %s", virtual(ctx, telem.Int64T))
			StartRun(svc.Run)()
			rm := svc.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{output.Key()})).
				To(MatchError(ContainSubstring("calculation service stopped")))
			Expect(rm.Close()).To(Succeed())
		})

		It("Should stop running calculations when Run returns", func(ctx SpecContext) {
			stop := StartRun(svc.Run)
			base, output, w, out := open(ctx)
			w.writeOnce(base, ints(1, 2))
			out.expect(output, ints(2, 4))
			stop()
			w.writeOnce(base, ints(3, 4))
			Consistently(out.out, 50*time.Millisecond).ShouldNot(Receive())
		})

		It("Should return the cause when a request ends before Run takes it", func(
			ctx SpecContext,
		) {
			output := calculate(ctx, "return %s * 2", virtual(ctx, telem.Int64T))
			compiling, release := make(chan struct{}), make(chan struct{})
			block := sync.OnceFunc(func() { close(compiling); <-release })
			unblock := sync.OnceFunc(func() { close(release) })
			blocked := openService(ctx, calculation.ServiceConfig{
				Compile: compileWith(func(
					_ channel.Key,
					compile func() (compiler.Module, error),
				) (compiler.Module, error) {
					block()
					return compile()
				}),
			})
			DeferCleanup(unblock)
			// set requests output on a goroutine of its own.
			set := func(ctx context.Context) (*calculation.RequestManager, chan error) {
				rm, errs := blocked.OpenRequestManager(), make(chan error, 1)
				go func() { errs <- rm.Set(ctx, channel.Keys{output.Key()}) }()
				return rm, errs
			}
			held, heldErrs := set(ctx)
			Eventually(compiling).Should(BeClosed())
			ended := errors.New("request ended")
			reqCtx, cancelReq := context.WithCancelCause(ctx)
			canceled, canceledErrs := set(reqCtx)
			cancelReq(ended)
			Eventually(canceledErrs).Should(Receive(MatchError(ended)))
			unblock()
			Eventually(heldErrs).Should(Receive(BeNil()))
			Expect(canceled.Close()).To(Succeed())
			Expect(held.Close()).To(Succeed())
		})

		It("Should return an error when called twice", func(ctx SpecContext) {
			StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})

		It("Should not close while Run runs", func() {
			StartRun(svc.Run)
			Expect(svc.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})

		It("Should return an error when called after Close", func(ctx SpecContext) {
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("Changes", func() {
		DescribeTable("Should run an edited expression", func(
			ctx SpecContext,
			// edited is the index of the input that the edit reads.
			edited int,
		) {
			inputs := virtuals(ctx, telem.Int64T, 2)
			output := calculate(ctx, "return %s * 2", inputs[0])
			openRequest(ctx, live, output)
			w := openSource(ctx, inputs)
			out := openStream(output)
			w.writeOnce(inputs[0], ints(1, 2))
			Expect(out.expect(output, ints(2, 4)).KeysSlice()).
				To(ConsistOf(output.Key()))
			save(ctx, output, "return %s * 3", inputs[edited])
			w.writeUntil(inputs[edited], ints(1, 2), out, output, ints(3, 6))
			w.writeOnce(inputs[edited], ints(1, 2))
			Expect(out.expect(output, ints(3, 6)).KeysSlice()).
				To(ConsistOf(output.Key()))
			Consistently(out.out, 10*time.Millisecond).ShouldNot(Receive())
		},
			Entry("of the same input", 0),
			Entry("of another input", 1),
		)

		It("Should stop an output whose calculation is deleted", func(ctx SpecContext) {
			base := virtual(ctx, telem.Int64T)
			output := calculate(ctx, "return %s * 2", base)
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(output)
			w.writeOnce(base, ints(1, 2))
			out.expect(output, ints(2, 4))
			commit(ctx, func(tx gorp.Tx) error { return undefine(ctx, tx, output) })
			settle(ctx)
			for range 5 {
				w.writeOnce(base, ints(3))
			}
			Consistently(out.out, 500*time.Millisecond).ShouldNot(Receive())
		})

		It("Should keep a window through a rename", func(ctx SpecContext) {
			base := virtual(ctx, telem.Int64T)
			output := calculateWith(ctx, calctestutil.Calculation{
				Expression: expr("return %s", base),
				Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{
					Window: calcsvc.Window{Duration: new(telem.Hour)},
				}}},
			})
			openRequest(ctx, live, output)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(output)
			w.writeOnce(base, ints(10, 30, 20))
			out.expect(output, ints(30))
			// A rename compiles the calculation again with an equal window in a new
			// record. A restart of the group would clear the maximum.
			rename(ctx, output)
			settle(ctx)
			w.writeOnce(base, ints(5, 7))
			out.expect(output, ints(30))
		})
	})

	Describe("Lookups that change during a compile", func() {
		// changingService is a service whose compiles of its targets report a change of
		// their lookups while changes is positive.
		type changingService struct {
			*calculation.Service
			changes atomic.Int32
			// changed gets each compile that reports a change.
			changed chan struct{}
		}
		// open runs during, when set, before a compile reports a change.
		open := func(
			ctx context.Context,
			retryDelay telem.TimeSpan,
			during func(),
			targets ...channel.Channel,
		) *changingService {
			GinkgoHelper()
			c := &changingService{changed: make(chan struct{}, 10)}
			keys := channel.KeysFromChannels(targets)
			c.Service = openService(ctx, calculation.ServiceConfig{
				RetryDelay: retryDelay,
				Compile: compileWith(func(
					output channel.Key,
					compile func() (compiler.Module, error),
				) (compiler.Module, error) {
					if !keys.Contains(output) || c.changes.Add(-1) < 0 {
						return compile()
					}
					c.changed <- struct{}{}
					if during != nil {
						during()
					}
					return compiler.Module{}, resolver.ErrLookupsChanged
				}),
			})
			return c
		}

		It("Should start a request at its retry, unless it closes before", func(
			ctx SpecContext,
		) {
			const retryDelay = 200 * telem.Millisecond
			base := virtual(ctx, telem.Int64T)
			steady := calculate(ctx, "return %s * 2", base)
			target := calculate(ctx, "return %s * 3", base)
			closed := calculate(ctx, "return %s * 4", base)
			svc := open(ctx, retryDelay, nil, target, closed)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(steady, target, closed)
			svc.changes.Store(1)
			openRequest(ctx, svc.Service, closed).Close()
			Expect(svc.changed).To(Receive())
			svc.changes.Store(1)
			openRequest(ctx, svc.Service, steady, target)
			Expect(svc.changed).To(Receive())
			w.writeUntil(base, ints(1, 2), out, target, ints(3, 6))
			w.writeOnce(base, ints(1, 2))
			out.expect(steady, ints(2, 4))
			// The retry of target was the later one, so the one of closed is over.
			Consistently(func(g Gomega) {
				w.writeOnce(base, ints(1, 2))
				g.Expect(out.next().Get(closed.Key()).Series).To(BeEmpty())
			}, 2*retryDelay.Duration()).Should(Succeed())
		})

		DescribeTable("Should compile nothing at the retry when the channel is deleted",
			func(
				ctx SpecContext,
				during func(ctx context.Context, target channel.Channel),
			) {
				const retryDelay = 500 * telem.Millisecond
				target := calculate(ctx, "return %s * 2", virtual(ctx, telem.Int64T))
				svc := open(ctx, retryDelay, sync.OnceFunc(func() {
					defer GinkgoRecover()
					during(ctx, target)
				}), target)
				svc.changes.Store(10)
				openRequest(ctx, svc.Service, target)
				Expect(svc.changed).To(Receive())
				Consistently(svc.changed, 3*retryDelay.Duration()).ShouldNot(Receive())
			},
			Entry("during the compile", deleteChannel),
			// The rename starts a change that waits for the compile. It reads the
			// calculations after its wait, so it requests nothing.
			Entry("while a change waits", func(
				ctx context.Context,
				target channel.Channel,
			) {
				rename(ctx, target)
				// No hook marks a change that waits.
				time.Sleep(time.Second)
				deleteChannel(ctx, target)
			}),
		)

		It("Should run an edit that comes while two requests wait for a retry", func(
			ctx SpecContext,
		) {
			base := virtual(ctx, telem.Int64T)
			target := calculate(ctx, "return %s * 2", base)
			svc := open(ctx, 500*telem.Millisecond, nil, target)
			w := openSource(ctx, []channel.Channel{base})
			out := openStream(target)
			svc.changes.Store(1)
			openRequest(ctx, svc.Service, target)
			Expect(svc.changed).To(Receive())
			openRequest(ctx, svc.Service, target)
			svc.changes.Store(1)
			save(ctx, target, "return %s * 3", base)
			Eventually(svc.changed).Should(Receive())
			w.writeUntil(base, ints(1, 2), out, target, ints(3, 6))
		})

		It("Should run an edit after several retries, and take requests in between",
			func(ctx SpecContext) {
				const retryDelay = 300 * telem.Millisecond
				base := virtual(ctx, telem.Int64T)
				target := calculate(ctx, "return %s * 2", base)
				svc := open(ctx, retryDelay, nil, target)
				openRequest(ctx, svc.Service, target)
				w := openSource(ctx, []channel.Channel{base})
				out := openStream(target)
				w.writeOnce(base, ints(1, 2))
				out.expect(target, ints(2, 4))
				svc.changes.Store(3)
				save(ctx, target, "return %s * 3", base)
				Eventually(svc.changed).Should(Receive())
				// A request runs on the goroutine of Run, so it returns well before the
				// retry when Run does not block on the retry wait.
				start := time.Now()
				openRequest(ctx, svc.Service, base)
				Expect(time.Since(start)).
					To(BeNumerically("<", retryDelay.Duration()/2))
				w.writeUntil(base, ints(1, 2), out, target, ints(3, 6))
				Expect(svc.changes.Load()).To(BeNumerically("<", 0))
			},
		)
	})
})
