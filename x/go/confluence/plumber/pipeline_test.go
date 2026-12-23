// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package plumber_test

import (
	"context"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/confluence"
	. "github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

// startedContext records that a routine has started.
type startedContext struct {
	signal.Context
	started atomic.Bool
}

func (c *startedContext) Go(
	f func(ctx context.Context) error,
	opts ...signal.RoutineOption,
) {
	c.started.Store(true)
	c.Context.Go(f, opts...)
}

// sequentialSource sends one value. It flows only after every routine that has started
// exits.
type sequentialSource struct {
	confluence.AbstractUnarySource[int]
	ctx *startedContext
}

func (s *sequentialSource) Flow(ctx signal.Context, opts ...confluence.Option) {
	GinkgoHelper()
	if s.ctx.started.Load() {
		Eventually(ctx.Stopped()).Should(BeClosed())
	}
	o := confluence.NewOptions(opts)
	o.AttachClosables(s.Out)
	ctx.Go(func(context.Context) error {
		s.Out.Inlet() <- 1
		return nil
	}, o.Signal...)
}

type panicSink struct{ confluence.UnarySink[int] }

func (*panicSink) Flow(signal.Context, ...confluence.Option) { panic("bad flow") }

var _ = Describe("Pipeline", func() {
	var pipe *Pipeline
	BeforeEach(func() { pipe = New() })
	Describe("Basic Usage", func() {
		It("Should set and get a source", func() {
			emitter := &testutil.Emitter[int]{}
			pipe.SetSource("source", emitter)
			source := MustSucceed(pipe.GetSource[int]("source"))
			Expect(source).To(Equal(emitter))
		})

		It("Should set and get a sink", func() {
			unarySink := &confluence.UnarySink[int]{}
			pipe.SetSink("sink", unarySink)
			sink := MustSucceed(pipe.GetSink[int]("sink"))
			Expect(sink).To(Equal(unarySink))
		})
	})

	Describe("Panic in Flow", func() {
		It("Should start the routines of the segments that flowed", func() {
			ran := make(chan struct{})
			source := &confluence.LinearTransform[int, int]{}
			source.Transform = func(context.Context, int) (int, bool, error) {
				close(ran)
				return 0, false, nil
			}
			in := confluence.NewStream[int](1)
			in.Inlet() <- 1
			source.InFrom(in)
			pipe.SetSource("source", source)
			pipe.SetSink("sink", &panicSink{})
			pipe.MustConnect[int]("source", "sink", 1)
			sCtx, cancel := signal.Isolated()
			Expect(func() { pipe.Flow(sCtx) }).To(PanicWith("bad flow"))
			Eventually(ran).Should(BeClosed())
			cancel()
			Expect(sCtx.Wait()).To(MatchError(context.Canceled))
		})
	})

	Describe("Shared outlets", func() {
		It("Should stay open until every source has flowed", func() {
			sCtx, cancel := signal.Isolated()
			defer cancel()
			var (
				ctx   = &startedContext{Context: sCtx}
				pipe  = New()
				addrs = []address.Address{"first", "second"}
			)
			for _, addr := range addrs {
				pipe.SetSource(addr, &sequentialSource{ctx: ctx})
			}
			pipe.SetSink("sink", &confluence.UnarySink[int]{
				Sink: func(context.Context, int) error { return nil },
			})
			MultiRouter[int]{
				SourceTargets: addrs,
				SinkTargets:   []address.Address{"sink"},
				Capacity:      len(addrs),
				Stitch:        StitchUnary,
			}.MustRoute(pipe)
			pipe.Flow(
				ctx,
				confluence.CloseOutputInletsOnExit(),
				confluence.RecoverWithErrOnPanic(),
			)
			Expect(sCtx.Wait()).To(Succeed())
		})
	})

	Describe("NewHardShutdown Chain", func() {
		It("Should shutdown the pipe as segments close their inlets", func() {
			t1 := &confluence.LinearTransform[int, int]{}
			t1.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, true, nil
			}
			pipe.SetSegment[int, int]("t1", t1, confluence.CloseOutputInletsOnExit())

			t2 := &confluence.LinearTransform[int, int]{}
			t2.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, true, nil
			}
			pipe.SetSegment[int, int]("t2", t2, confluence.CloseOutputInletsOnExit())

			Expect(UnaryRouter[int]{
				SourceTarget: "t1",
				SinkTarget:   "t2",
			}.Route(pipe)).To(Succeed())

			seg := &Segment[int, int]{Pipeline: pipe}
			Expect(seg.RouteInletTo("t1")).To(Succeed())
			Expect(seg.RouteOutletFrom("t2")).To(Succeed())

			input := confluence.NewStream[int](1)
			output := confluence.NewStream[int](2)
			seg.InFrom(input)
			seg.OutTo(output)

			ctx, cancel := signal.Isolated()
			defer cancel()
			seg.Flow(ctx)

			input.Inlet() <- 1
			input.Close()
			Expect(ctx.Wait()).To(Succeed())
			Expect(output.Outlet()).To(Receive(Equal(4)))
			Expect(output.Outlet()).To(BeClosed())
		})
	})

	Describe("GetSink", func() {
		It("Should return an error if the sink is not found", func() {
			Expect(pipe.GetSink[int]("sink")).Error().
				To(MatchError(ContainSubstring("at address sink not found")))
		})
		It("Should return an error if the sink is of the wrong type", func() {
			pipe.SetSink[int]("sink", &confluence.UnarySink[int]{})
			Expect(pipe.GetSink[[]int]("sink")).Error().
				To(MatchError(ContainSubstring("at address sink to have")))
		})
	})
	Describe("GetSource", func() {
		It("Should return an error if the source is not found", func() {
			Expect(pipe.GetSource[int]("source")).Error().
				To(MatchError(ContainSubstring("at address source not found")))
		})
		It("Should return an error if the source is of the wrong type", func() {
			pipe.SetSource[int]("source", &testutil.Emitter[int]{})
			Expect(pipe.GetSource[[]int]("source")).Error().
				To(MatchError(ContainSubstring("at address source to have")))
		})
	})

	Describe("Complex Pipeline", func() {
		It("Should construct and operate the pipe correctly", func() {
			emitterOne := &testutil.Emitter[int]{Interval: 1 * time.Millisecond}
			c1 := 0
			emitterOne.Emit = func(ctx context.Context) (int, error) {
				c1++
				if c1 == 5 {
					return 0, errors.New("done counting")
				}
				return c1, nil
			}
			pipe.SetSource[int]("emitterOne", emitterOne)

			emitterTwo := &testutil.Emitter[int]{Interval: 1 * time.Millisecond}
			c2 := 0
			emitterTwo.Emit = func(ctx context.Context) (int, error) {
				c2++
				if c2 == 6 {
					return 0, errors.New("done counting")
				}
				return c2, nil
			}
			pipe.SetSource[int]("emitterTwo", emitterTwo)

			t1 := &confluence.LinearTransform[int, int]{}
			t1.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 2, true, nil
			}
			pipe.SetSegment[int, int]("t1", t1)

			t2 := &confluence.LinearTransform[int, int]{}
			t2.Transform = func(ctx context.Context, v int) (int, bool, error) {
				return v * 3, true, nil
			}
			pipe.SetSegment[int, int]("t2", t2)

			var evens, odds []int

			evenSink := &confluence.UnarySink[int]{}
			evenSink.Sink = func(ctx context.Context, v int) error {
				evens = append(evens, v)
				return nil
			}
			pipe.SetSink[int]("even", evenSink)

			oddSink := &confluence.UnarySink[int]{}
			oddSink.Sink = func(ctx context.Context, v int) error {
				odds = append(odds, v)
				return nil
			}
			pipe.SetSink[int]("odd", oddSink)

			sw := &testutil.Switch[int]{}
			sw.Switch = func(ctx context.Context, v int) (address.Address, bool, error) {
				if v%2 == 0 {
					return "even", true, nil
				}
				return "odd", true, nil
			}
			pipe.SetSegment[int, int]("switch", sw)

			MultiRouter[int]{
				SourceTargets: []address.Address{"emitterOne", "emitterTwo"},
				SinkTargets:   []address.Address{"t1", "t2"},
				Stitch:        StitchUnary,
			}.MustRoute(pipe)

			MultiRouter[int]{
				SourceTargets: []address.Address{"t1", "t2"},
				SinkTargets:   []address.Address{"switch"},
				Stitch:        StitchUnary,
			}.MustRoute(pipe)

			MultiRouter[int]{
				SourceTargets: []address.Address{"switch"},
				SinkTargets:   []address.Address{"even", "odd"},
				Stitch:        StitchWeave,
			}.MustRoute(pipe)

			ctx, cancel := signal.Isolated()
			defer cancel()
			pipe.Flow(ctx, confluence.CloseOutputInletsOnExit())

			Expect(ctx.Wait()).To(MatchError("done counting"))

			Expect(len(evens) + len(odds)).To(Equal(9))
		})
	})
})
