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
	"runtime/pprof"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/confluence"
	. "github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/signal"
)

// sliceSource sends each of values, then returns and closes its output.
type sliceSource struct {
	confluence.AbstractUnarySource[int]
	values []int
}

// Flow satisfies confluence.Source. The specs call Run.
func (*sliceSource) Flow(signal.Context, ...confluence.Option) {}

func (s *sliceSource) Run(ctx context.Context) error {
	defer s.Out.Close()
	for _, v := range s.values {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case s.Out.Inlet() <- v:
		}
	}
	return nil
}

// endlessSource sends until its context ends.
type endlessSource struct {
	confluence.AbstractUnarySource[int]
}

func (*endlessSource) Flow(signal.Context, ...confluence.Option) {}

func (s *endlessSource) Run(ctx context.Context) error {
	defer s.Out.Close()
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case s.Out.Inlet() <- 1:
		}
	}
}

// lateFailure forwards each value, and fails with err once its input closes.
type lateFailure struct {
	confluence.LinearTransform[int, int]
	err error
}

func newLateFailure(err error) *lateFailure {
	f := &lateFailure{err: err}
	f.Transform = func(_ context.Context, v int) (int, bool, error) {
		return v, true, nil
	}
	return f
}

func (f *lateFailure) Run(ctx context.Context) error {
	return errors.Combine(f.LinearTransform.Run(ctx), f.err)
}

// flowSink has Flow but no Run.
type flowSink struct {
	confluence.AbstractUnarySink[int]
}

func (*flowSink) Flow(signal.Context, ...confluence.Option) {}

var _ = Describe("Run", func() {
	It("Should close a shared stream after its last source returns",
		func(ctx SpecContext) {
			var (
				pipe     = New()
				addrs    = []address.Address{"first", "second"}
				received []int
			)
			pipe.SetSource(addrs[0], &sliceSource{values: []int{1}})
			pipe.SetSource(addrs[1], &sliceSource{values: []int{2, 3}})
			pipe.SetSink("sink", &confluence.UnarySink[int]{
				Sink: func(_ context.Context, v int) error {
					received = append(received, v)
					return nil
				},
			})
			MultiRouter[int]{
				SourceTargets: addrs,
				SinkTargets:   []address.Address{"sink"},
				Stitch:        StitchUnary,
			}.MustRoute(pipe)
			Expect(pipe.Run(ctx)).To(Succeed())
			Expect(received).To(ConsistOf(1, 2, 3))
		})
	It("Should cancel the other segments on the first error", func(ctx SpecContext) {
		failed := errors.New("failed")
		pipe := New()
		pipe.SetSource("source", &sliceSource{values: []int{1, 2}})
		pipe.SetSink("sink", &confluence.UnarySink[int]{
			Sink: func(context.Context, int) error { return failed },
		})
		pipe.MustConnect[int]("source", "sink", 0)
		Expect(pipe.Run(ctx)).To(MatchError(failed))
	})
	It("Should deliver what a segment sent before it failed", func(ctx SpecContext) {
		var (
			failed   = errors.New("failed")
			pipe     = New()
			release  = make(chan struct{})
			received []int
			ended    = make(chan error, 1)
		)
		pipe.SetSource("source", &sliceSource{values: []int{1, 2, 3}})
		pipe.SetSegment("segment", newLateFailure(failed))
		pipe.SetSink("sink", &confluence.UnarySink[int]{
			Sink: func(ctx context.Context, v int) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
					received = append(received, v)
					return nil
				}
			},
		})
		pipe.MustConnect[int]("source", "segment", 3)
		pipe.MustConnect[int]("segment", "sink", 3)
		go func() { ended <- pipe.Run(ctx) }()
		Consistently(ended).ShouldNot(Receive())
		close(release)
		Eventually(ended).Should(Receive(MatchError(failed)))
		Expect(received).To(Equal([]int{1, 2, 3}))
	})
	It("Should cancel an endless source that does not feed the failed segment",
		func(ctx SpecContext) {
			failed := errors.New("failed")
			pipe := New()
			discard := func(context.Context, int) error { return nil }
			pipe.SetSource("endless", &endlessSource{})
			pipe.SetSink("sink", &confluence.UnarySink[int]{Sink: discard})
			pipe.MustConnect[int]("endless", "sink", 0)
			pipe.SetSource("source", &sliceSource{values: []int{1}})
			pipe.SetSink("failing", &confluence.UnarySink[int]{
				Sink: func(context.Context, int) error { return failed },
			})
			pipe.MustConnect[int]("source", "failing", 0)
			Expect(pipe.Run(ctx)).To(MatchError(failed))
		})
	It("Should cancel each segment upstream of the failed one", func(ctx SpecContext) {
		failed := errors.New("failed")
		pipe := New()
		pipe.SetSource("source", &sliceSource{values: []int{1, 2, 3, 4}})
		pipe.SetSegment("segment", newLateFailure(nil))
		pipe.SetSink("sink", &confluence.UnarySink[int]{
			Sink: func(context.Context, int) error { return failed },
		})
		pipe.MustConnect[int]("source", "segment", 0)
		pipe.MustConnect[int]("segment", "sink", 0)
		Expect(pipe.Run(ctx)).To(MatchError(failed))
	})
	It("Should run a segment and close its output after its last source returns",
		func(ctx SpecContext) {
			seg := &Segment[int, int]{Pipeline: New()}
			for _, addr := range []address.Address{"first", "second"} {
				seg.SetSegment(addr, &confluence.LinearTransform[int, int]{
					Transform: func(_ context.Context, v int) (int, bool, error) {
						return v * 2, true, nil
					},
				})
			}
			Expect(seg.RouteInletTo("first", "second")).To(Succeed())
			Expect(seg.RouteOutletFrom("first", "second")).To(Succeed())
			var (
				pipe     = New()
				received []int
			)
			pipe.SetSource("source", &sliceSource{values: []int{1, 2, 3}})
			pipe.SetSegment("segment", seg)
			pipe.SetSink("sink", &confluence.UnarySink[int]{
				Sink: func(_ context.Context, v int) error {
					received = append(received, v)
					return nil
				},
			})
			pipe.MustConnect[int]("source", "segment", 0)
			pipe.MustConnect[int]("segment", "sink", 0)
			Expect(pipe.Run(ctx)).To(Succeed())
			Expect(received).To(ConsistOf(2, 4, 6))
		})
	It("Should label the goroutine of each segment with its address",
		func(ctx SpecContext) {
			var label string
			pipe := New()
			pipe.SetSource("source", &sliceSource{values: []int{1}})
			pipe.SetSink("sink", &confluence.UnarySink[int]{
				Sink: func(ctx context.Context, _ int) error {
					label, _ = pprof.Label(ctx, "routine")
					return nil
				},
			})
			pipe.MustConnect[int]("source", "sink", 0)
			Expect(pipe.Run(ctx)).To(Succeed())
			Expect(label).To(Equal("sink"))
		})
	It("Should put the label of the caller before the address in a nested pipeline",
		func(ctx SpecContext) {
			var label string
			seg := &Segment[int, int]{Pipeline: New()}
			seg.SetSegment("inner", &confluence.LinearTransform[int, int]{
				Transform: func(ctx context.Context, v int) (int, bool, error) {
					label, _ = pprof.Label(ctx, "routine")
					return v, true, nil
				},
			})
			Expect(seg.RouteInletTo("inner")).To(Succeed())
			Expect(seg.RouteOutletFrom("inner")).To(Succeed())
			pipe := New()
			pipe.SetSource("source", &sliceSource{values: []int{1}})
			pipe.SetSegment("outer", seg)
			pipe.SetSink("sink", &confluence.UnarySink[int]{
				Sink: func(context.Context, int) error { return nil },
			})
			pipe.MustConnect[int]("source", "outer", 0)
			pipe.MustConnect[int]("outer", "sink", 0)
			labels := pprof.Labels("routine", "frame_writer")
			Expect(pipe.Run(pprof.WithLabels(ctx, labels))).To(Succeed())
			Expect(label).To(Equal("frame_writer.outer.inner"))
		})
	It("Should return an error for a segment with no Run", func(ctx SpecContext) {
		pipe := New()
		pipe.SetSink("sink", &flowSink{})
		Expect(pipe.Run(ctx)).To(MatchError(ContainSubstring("does not implement Run")))
	})
})
