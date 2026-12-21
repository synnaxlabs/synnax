// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package timegroup finds the channels that an Arc program always writes together, so
// that they can share one time series.
package timegroup

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
)

// sinkType is the type of the node that writes the value of a flow to a channel.
const sinkType = "write"

// Analyze returns the groups of channels that prog always writes together: in each
// cycle, a write to one channel of a group comes with a write of the same number of
// samples to each other channel of the group. indirect holds the key of each node that
// reaches its channel through a parameter or an alias. Each group holds two or more
// channels in ascending order, and the groups are in ascending order of their first
// channel. Analyze returns nil when no channels share a group.
func Analyze(ctx context.Context, prog ir.IR, indirect set.Set[string]) []ir.TimeGroup {
	a := &analysis{
		ctx:      ctx,
		prog:     prog,
		indirect: indirect,
		segments: make(map[uint32][]int),
		loose:    make(set.Set[uint32]),
		writers:  make(map[uint32]int),
		from:     make(map[ir.Handle][]ir.Edge),
		into:     make(map[string][]ir.Edge),
	}
	for _, e := range prog.Edges {
		a.from[e.Source] = append(a.from[e.Source], e)
		a.into[e.Target.Node] = append(a.into[e.Target.Node], e)
	}
	functions := make(map[string]ir.Function, len(prog.Functions))
	for _, fn := range prog.Functions {
		functions[fn.Key] = fn
	}
	ports := make(map[ir.Handle][]ir.Node)
	for _, n := range prog.Nodes {
		if len(n.Channels.Write) == 0 {
			continue
		}
		for key := range n.Channels.Write {
			a.writers[key]++
		}
		if fn, ok := functions[n.Type]; ok {
			a.addFunction(fn, n)
			continue
		}
		if port, ok := a.sinkPort(n); ok {
			ports[port] = append(ports[port], n)
			continue
		}
		a.loosen(n)
	}
	places := placeNodes(&prog.Root)
	for port, sinks := range ports {
		if !a.merges(port, sinks, places) {
			for _, s := range sinks {
				a.loosen(s)
			}
			continue
		}
		segment := make([]uint32, 0, len(sinks))
		for _, s := range sinks {
			for key := range s.Channels.Write {
				segment = append(segment, key)
			}
		}
		a.addSegment(segment)
	}
	return a.groups()
}

type analysis struct {
	ctx      context.Context
	prog     ir.IR
	indirect set.Set[string]
	// segments holds the numbers of the segments that write each channel. A segment
	// writes all of its channels or none of them, the same number of times.
	segments map[uint32][]int
	// loose holds the channels that share no group.
	loose set.Set[uint32]
	// writers counts the nodes that write each channel.
	writers map[uint32]int
	from    map[ir.Handle][]ir.Edge
	into    map[string][]ir.Edge
	count   int
}

func (a *analysis) addSegment(channels []uint32) {
	for _, key := range channels {
		a.segments[key] = append(a.segments[key], a.count)
	}
	a.count++
}

func (a *analysis) loosen(n ir.Node) {
	for key := range n.Channels.Write {
		a.loose.Add(key)
	}
}

// addFunction adds the segments of the body of fn that node n runs.
func (a *analysis) addFunction(fn ir.Function, n ir.Node) {
	b, ok := walkBody(a.ctx, a.prog.TypeMap, fn)
	if !ok {
		a.loosen(n)
		return
	}
	written := make(set.Set[uint32], len(b.counts)+len(b.dirty))
	for key := range b.counts {
		written.Add(key)
	}
	written.Add(b.dirty.Slice()...)
	// Every write of the body must name its channel, so that n writes the channels
	// that the body names.
	if !sameKeys(fn.Channels.Write, written) || !sameKeys(n.Channels.Write, written) {
		a.loosen(n)
		return
	}
	for key, count := range b.counts {
		if count > 1 {
			a.loose.Add(key)
		}
	}
	a.loose.Add(b.dirty.Slice()...)
	for _, segment := range b.segments {
		a.addSegment(segment)
	}
}

// sinkPort returns the output port that feeds n when n writes the value of a flow to
// the channel that it names.
func (a *analysis) sinkPort(n ir.Node) (ir.Handle, bool) {
	if n.Type != sinkType || a.indirect.Contains(n.Key) || len(n.Inputs) != 2 ||
		len(n.Channels.Write) != 1 {
		return ir.Handle{}, false
	}
	input, channel := n.Inputs[0], n.Inputs[1]
	if input.Name != ir.DefaultInputParam || channel.Name != "channel" {
		return ir.Handle{}, false
	}
	key, ok := channel.Value.(uint32)
	if !ok {
		return ir.Handle{}, false
	}
	if _, ok = n.Channels.Write[key]; !ok {
		return ir.Handle{}, false
	}
	edges := a.into[n.Key]
	if len(edges) != 1 || edges[0].Target.Param != ir.DefaultInputParam {
		return ir.Handle{}, false
	}
	return edges[0].Source, true
}

// merges reports whether sinks, the sinks that port feeds, write their channels
// together.
func (a *analysis) merges(
	port ir.Handle,
	sinks []ir.Node,
	places map[string][]place,
) bool {
	if len(sinks) < 2 {
		return false
	}
	for _, e := range a.from[port] {
		if e.Kind != ir.EdgeKindContinuous {
			return false
		}
	}
	source, ok := a.prog.Nodes.Find(port.Node)
	if !ok {
		return false
	}
	output, ok := source.Outputs.Get(port.Param)
	if !ok {
		return false
	}
	var (
		scope  *ir.Scope
		lo, hi = len(places), -1
	)
	for _, s := range sinks {
		for key := range s.Channels.Write {
			// A channel that another node writes would take more samples than the
			// others.
			if a.writers[key] != 1 {
				return false
			}
		}
		input, channel := s.Inputs[0], s.Inputs[1]
		if !types.Equal(output.Type, input.Type) ||
			!types.Equal(output.Type, channel.Type.Unwrap()) {
			return false
		}
		path := places[s.Key]
		if len(path) == 0 {
			return false
		}
		last := path[len(path)-1]
		if last.step || (scope != nil && scope != last.scope) {
			return false
		}
		scope, lo, hi = last.scope, min(lo, last.pos), max(hi, last.pos)
	}
	// A source that runs between two sinks reaches the earlier one on the next pass,
	// which the scope can skip by exiting.
	for _, p := range places[port.Node] {
		if p.scope == scope && p.pos > lo && p.pos < hi {
			return false
		}
	}
	return true
}

// groups returns the channels that the same segments write, as groups.
func (a *analysis) groups() []ir.TimeGroup {
	classes := make(map[string][]uint32)
	for key, segments := range a.segments {
		if a.loose.Contains(key) {
			continue
		}
		class := fmt.Sprint(segments)
		classes[class] = append(classes[class], key)
	}
	var groups []ir.TimeGroup
	for _, channels := range classes {
		if len(channels) < 2 {
			continue
		}
		slices.Sort(channels)
		groups = append(groups, ir.TimeGroup{Channels: channels})
	}
	slices.SortFunc(groups, func(x, y ir.TimeGroup) int {
		return cmp.Compare(x.Channels[0], y.Channels[0])
	})
	return groups
}

func sameKeys(m map[uint32]string, keys set.Set[uint32]) bool {
	if len(m) != len(keys) {
		return false
	}
	for key := range m {
		if !keys.Contains(key) {
			return false
		}
	}
	return true
}

// place is where a member sits in a scope: its scope and its position in the order
// that the scope runs its members in.
type place struct {
	scope *ir.Scope
	pos   int
	step  bool
}

// placeNodes returns the places of each node from root down to the node. A scope runs
// its strata, then its active step.
func placeNodes(root *ir.Scope) map[string][]place {
	places := make(map[string][]place)
	var walk func(s *ir.Scope, path []place)
	walk = func(s *ir.Scope, path []place) {
		pos := 0
		visit := func(m ir.Member, step bool) {
			p := append(slices.Clip(path), place{scope: s, pos: pos, step: step})
			pos++
			if m.Scope != nil {
				walk(m.Scope, p)
			} else if m.NodeKey != nil {
				places[*m.NodeKey] = p
			}
		}
		for _, stratum := range s.Strata {
			for _, m := range stratum {
				visit(m, false)
			}
		}
		for _, m := range s.Steps {
			visit(m, true)
		}
	}
	walk(root, nil)
	return places
}
