// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package plumber

import (
	"github.com/samber/lo"
	cfs "github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/set"
)

// Stitch is the method a router uses to stitch together the segments specified in its
// route.
type Stitch byte

const (
	// StitchUnary is the default stitching method. It means the router will create a
	// single stream and connected it to all input sink and source segments.
	StitchUnary Stitch = iota
	// StitchWeave is a stitching method that means the router will create a stream for
	// each unique combination of sink and source.
	StitchWeave
	// StitchConvergent is a stitching where a router creates a stream for each sink and
	// connects it to all input sources.
	StitchConvergent
)

type UnaryRouter[V cfs.Value] struct {
	SourceTarget string
	SinkTarget   string
	Capacity     int
}

func (u UnaryRouter[V]) Route(p *Pipeline) error {
	return p.route(u.SourceTarget, u.SinkTarget, cfs.NewStream[V](u.Capacity))
}

func (u UnaryRouter[V]) MustRoute(p *Pipeline) {
	lo.Must0(u.Route(p))
}

func (p *Pipeline) MustConnect[V cfs.Value](
	source, sink string,
	capacity int,
) {
	UnaryRouter[V]{
		SourceTarget: source,
		SinkTarget:   sink,
		Capacity:     capacity,
	}.MustRoute(p)
}

type MultiRouter[V cfs.Value] struct {
	SourceTargets []string
	SinkTargets   []string
	Capacity      int
	Stitch        Stitch
}

func (m MultiRouter[V]) Route(p *Pipeline) error {
	switch m.Stitch {
	case StitchUnary:
		return m.linear(p)
	case StitchWeave:
		return m.weave(p)
	case StitchConvergent:
		return m.convergent(p)
	default:
		panic("[confluence.Router] - invalid stitch provided")
	}
}

func (m MultiRouter[V]) MustRoute(p *Pipeline) {
	lo.Must0(m.Route(p))
}

func (m MultiRouter[V]) linear(p *Pipeline) error {
	stream := cfs.NewStream[V](m.Capacity)
	return m.iterAddresses(func(from, to string) error {
		return p.route(from, to, stream)
	})
}

func (m MultiRouter[V]) weave(p *Pipeline) error {
	return m.iterAddresses(func(from, to string) error {
		return UnaryRouter[V]{from, to, m.Capacity}.Route(p)
	})
}

func (m MultiRouter[V]) convergent(p *Pipeline) error {
	return iter(m.SinkTargets, func(to string) error {
		stream := cfs.NewStream[V](m.Capacity)
		return iter(m.SourceTargets, func(from string) error {
			return p.route(from, to, stream)
		})
	})
}

func (m MultiRouter[V]) iterAddresses(
	f func(source, sink string) error,
) error {
	return iter(m.SourceTargets, func(source string) error {
		return iter(m.SinkTargets, func(sink string) error {
			return f(source, sink)
		})
	})
}

func iter(targets []string, f func(to string) error) error {
	for _, toAddr := range targets {
		if err := f(toAddr); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pipeline) route[V cfs.Value](
	sourceTarget, sinkTarget string,
	stream *cfs.Stream[V],
) error {
	source, err := p.GetSource[V](sourceTarget)
	if err != nil {
		return err
	}
	sink, err := p.GetSink[V](sinkTarget)
	if err != nil {
		return err
	}
	stream.SetInletAddress(sinkTarget)
	source.OutTo(stream)
	if p.sources[stream] == nil {
		p.sources[stream] = set.New[string]()
	}
	p.sources[stream].Add(sourceTarget)
	if p.feeders[sinkTarget] == nil {
		p.feeders[sinkTarget] = set.New[string]()
	}
	p.feeders[sinkTarget].Add(sourceTarget)
	stream.SetOutletAddress(sourceTarget)
	sink.InFrom(stream)
	return nil
}
