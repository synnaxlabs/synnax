// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package plumber builds Confluence pipelines. It holds sources, sinks, and segments by
// address and connects them with streams through routers.
package plumber

import (
	"context"
	"runtime/pprof"
	"sync"

	"github.com/synnaxlabs/x/address"
	cfs "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
)

type Segment[I, O cfs.Value] struct {
	*Pipeline
	cfs.AbstractUnarySink[I]
	cfs.AbstractUnarySource[O]
	RouteInletsTo    []address.Address
	RouteOutletsFrom []address.Address
}

func (s *Segment[I, O]) constructEndpointRoutes() {
	for _, addr := range s.RouteInletsTo {
		sink, err := s.GetSink[I](addr)
		if err != nil {
			panic(err)
		}
		sink.InFrom(s.In)
	}
	for _, addr := range s.RouteOutletsFrom {
		source, err := s.GetSource[O](addr)
		if err != nil {
			panic(err)
		}
		source.OutTo(s.Out)
	}
}

func (s *Segment[I, O]) RouteInletTo(targets ...address.Address) error {
	s.RouteInletsTo = targets
	for _, addr := range s.RouteInletsTo {
		if _, err := s.GetSink[I](addr); err != nil {
			return err
		}
	}
	return nil
}

func (s *Segment[I, O]) RouteOutletFrom(targets ...address.Address) error {
	s.RouteOutletsFrom = targets
	for _, addr := range targets {
		if _, err := s.GetSource[O](addr); err != nil {
			return err
		}
	}
	return nil
}

func (s *Segment[I, O]) Flow(ctx signal.Context, opts ...cfs.Option) {
	s.constructEndpointRoutes()
	s.Pipeline.Flow(ctx, opts...)
}

// Run routes the endpoints of the segment and runs its pipeline. It closes its output
// on return.
func (s *Segment[I, O]) Run(ctx context.Context) error {
	s.constructEndpointRoutes()
	if s.Out != nil {
		// Each source routed to the output closes it on return.
		s.Out.Acquire(int32(len(s.RouteOutletsFrom)))
		defer s.Out.Close()
	}
	return s.Pipeline.Run(ctx)
}

type Pipeline struct {
	Sources map[address.Address]entry
	Sinks   map[address.Address]entry
	// sources holds the addresses of the sources routed to each stream.
	sources map[cfs.Closable]set.Set[address.Address]
	// feeders holds the addresses of the sources routed to each sink.
	feeders map[address.Address]set.Set[address.Address]
}

type entry struct {
	flow    cfs.Flow
	options []cfs.Option
}

func (e entry) Flow(ctx signal.Context, opts ...cfs.Option) {
	e.flow.Flow(ctx, append(e.options, opts...)...)
}

func (p *Pipeline) Flow(ctx signal.Context, opts ...cfs.Option) {
	held := &heldContext{Context: ctx}
	// A transport recovers a panic in Flow, and these routines release what they own.
	defer held.release()
	for addr, e := range p.Sources {
		e.Flow(held, append(opts, cfs.WithAddress(addr))...)
	}
	for addr, e := range p.Sinks {
		if _, ok := p.Sources[addr]; !ok {
			e.Flow(held, append(opts, cfs.WithAddress(addr))...)
		}
	}
}

// Run runs every segment in its own goroutine, waits for each to return, and returns
// the first error. An error cancels the segments that feed the failed one, and each
// segment with no source in the pipeline. The others run until their inputs close, so
// they deliver what they already hold. The segments must not form a cycle. Each segment
// must implement confluence.Runner. Run ignores the options of Flow. For profiles and
// tracebacks, it labels the goroutine of each segment with the "routine" label of ctx,
// if any, and the address of the segment, joined with a dot.
func (p *Pipeline) Run(ctx context.Context) error {
	runners := make(map[address.Address]cfs.Runner, len(p.Sources)+len(p.Sinks))
	for _, entries := range []map[address.Address]entry{p.Sources, p.Sinks} {
		for addr, e := range entries {
			r, ok := e.flow.(cfs.Runner)
			if !ok {
				return errors.Newf(
					"[plumber] - segment at %s does not implement Run",
					addr,
				)
			}
			runners[addr] = r
		}
	}
	// Each source closes its streams on return, so a stream closes after its last one.
	for stream, sources := range p.sources {
		stream.Acquire(int32(len(sources)))
	}
	var (
		wg      sync.WaitGroup
		once    sync.Once
		first   error
		ctxs    = make(map[address.Address]context.Context, len(runners))
		cancels = make(map[address.Address]context.CancelFunc, len(runners))
	)
	pCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	for addr := range runners {
		ctxs[addr], cancels[addr] = context.WithCancel(pCtx)
	}
	parent, nested := pprof.Label(ctx, "routine")
	if nested {
		parent += "."
	}
	for addr, r := range runners {
		wg.Go(func() {
			var err error
			pprof.Do(
				ctxs[addr],
				pprof.Labels("routine", parent+string(addr)),
				func(ctx context.Context) { err = r.Run(ctx) },
			)
			if err == nil {
				return
			}
			once.Do(func() { first = err })
			p.cancelFeeders(addr, cancels)
		})
	}
	wg.Wait()
	return first
}

// cancelFeeders cancels each segment upstream of failed, which can block on a send to
// it, and each segment with no source, which can run without end.
func (p *Pipeline) cancelFeeders(
	failed address.Address,
	cancels map[address.Address]context.CancelFunc,
) {
	for addr, cancel := range cancels {
		if len(p.feeders[addr]) == 0 {
			cancel()
		}
	}
	var (
		seen  = set.New(failed)
		queue = []address.Address{failed}
	)
	for len(queue) > 0 {
		addr := queue[0]
		queue = queue[1:]
		for feeder := range p.feeders[addr] {
			if seen.Contains(feeder) {
				continue
			}
			seen.Add(feeder)
			cancels[feeder]()
			queue = append(queue, feeder)
		}
	}
}

// heldContext holds back the routines of a Pipeline until each of its segments has
// flowed. A shared stream closes when its count of acquired sources reaches zero, and a
// source acquires it in Flow, so a routine that exits early would otherwise close the
// stream on a source that has not flowed yet.
type heldContext struct {
	signal.Context
	held     []func()
	released bool
}

// Go implements signal.Go.
func (c *heldContext) Go(
	f func(ctx context.Context) error,
	opts ...signal.RoutineOption,
) {
	if c.released {
		c.Context.Go(f, opts...)
		return
	}
	c.held = append(c.held, func() { c.Context.Go(f, opts...) })
}

func (c *heldContext) release() {
	c.released = true
	for _, start := range c.held {
		start()
	}
	c.held = nil
}

func New() *Pipeline {
	return &Pipeline{
		Sources: make(map[address.Address]entry),
		Sinks:   make(map[address.Address]entry),
		sources: make(map[cfs.Closable]set.Set[address.Address]),
		feeders: make(map[address.Address]set.Set[address.Address]),
	}
}

func (p *Pipeline) SetSource[V cfs.Value](
	addr address.Address,
	source cfs.Source[V],
	opts ...cfs.Option,
) {
	p.Sources[addr] = entry{flow: source, options: opts}
}

func (p *Pipeline) SetSegment[I, O cfs.Value](
	addr address.Address,
	segment cfs.Segment[I, O],
	opts ...cfs.Option,
) {
	p.SetSink(addr, segment, opts...)
	p.SetSource(addr, segment, opts...)
}

func (p *Pipeline) SetSink[V cfs.Value](
	addr address.Address,
	sink cfs.Sink[V],
	opts ...cfs.Option,
) {
	p.Sinks[addr] = entry{flow: sink, options: opts}
}

func (p *Pipeline) GetSource[V cfs.Value](addr address.Address) (cfs.Source[V], error) {
	rs, ok := p.Sources[addr]
	if !ok {
		return nil, notFound(addr)
	}
	s, ok := rs.flow.(cfs.Source[V])
	if !ok {
		return nil, wrongType[struct{}, V](addr, rs.flow)
	}
	return s, nil
}

func (p *Pipeline) GetSink[V cfs.Value](addr address.Address) (cfs.Sink[V], error) {
	rs, ok := p.Sinks[addr]
	if !ok {
		return nil, notFound(addr)
	}
	s, ok := rs.flow.(cfs.Sink[V])
	if !ok {
		return nil, wrongType[V, struct{}](addr, rs.flow)
	}
	return s, nil
}

func notFound(addr address.Address) error {
	return errors.Newf(
		"[plumber] - entity (segment, source, sink) at address %s not found",
		addr,
	)
}

func wrongType[I, O cfs.Value](addr address.Address, actual any) error {
	return errors.Newf(
		`[plumber] - Expected entity (segment, source, sink)  at address %s to have
				inlet type %T and outlet type %T, but got entity of type %T`,
		addr,
		*new(I),
		*new(O),
		actual,
	)
}
